package handlers

import (
	"bytes"
	stdjson "encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/interfaces"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

const KimiGuardReservedCode = "kimi_agent_context_not_supported"
const kimiGuardBodyPrefix = `{"error":{"message":"Kimi fallback cannot safely preserve this agent-message context. Use a compatible provider or a new verified plain-text task.","type":"invalid_request_error","code":"` + KimiGuardReservedCode + `","param":"input"`
const kimiGuardCanonicalBody = kimiGuardBodyPrefix + `}}`
const kimiGuardUntrustedBody = `{"error":{"message":"Upstream returned a reserved local error code.","type":"upstream_error","code":"upstream_error","param":null}}`

// KimiGuardNativeDirectErrorBody authenticates the host-native request-scope
// termination path, not arbitrary provider JSON, pre-auth/direct responses or
// credential-scope failures. The exact finite canonical envelopes are minted
// by the trusted local after-auth guard. No user/provider content is copied.
func KimiGuardNativeDirectErrorBody(msg *interfaces.ErrorMessage) []byte {
	if msg == nil || !msg.DirectResponse || msg.StatusCode != http.StatusUnprocessableEntity || len(msg.Body) == 0 || len(msg.Body) > 512 {
		return nil
	}
	var term *cliproxyexecutor.RequestTerminatedError
	if !errors.As(msg.Error, &term) || term == nil || term.StatusCode() != http.StatusUnprocessableEntity || !bytes.Equal(msg.Body, term.Body) {
		return nil
	}
	for _, reason := range []string{"ambiguous_input", "unsupported_agent_message", "unverified_encrypted_content", "agent_message_rewrite_failed"} {
		expected := kimiGuardBodyPrefix + `,"reason":"` + reason + `"}}`
		if bytes.Equal(msg.Body, []byte(expected)) {
			return []byte(kimiGuardCanonicalBody)
		}
	}
	return nil
}

// objectFieldMatches scans every duplicate occurrence of a field. It does not
// recurse into arbitrary input/reasoning; callers only inspect the known
// OpenAI error object shapes. Decode each value independently so duplicate
// error/code keys (including escaped names/values) cannot evade detection.
func objectFieldMatches(raw []byte, field string, match func(stdjson.RawMessage) bool) bool {
	d := stdjson.NewDecoder(bytes.NewReader(raw))
	t, err := d.Token()
	if err != nil || t != stdjson.Delim('{') {
		return false
	}
	for d.More() {
		k, err := d.Token()
		if err != nil {
			return false
		}
		var val stdjson.RawMessage
		if d.Decode(&val) != nil {
			return false
		}
		if key, ok := k.(string); ok && strings.EqualFold(key, field) && match(val) {
			return true
		}
	}
	return false
}
func isReservedKimiCode(raw stdjson.RawMessage) bool {
	var code string
	return stdjson.Unmarshal(raw, &code) == nil && code == KimiGuardReservedCode
}
func hasReservedKimiErrorObject(raw stdjson.RawMessage) bool {
	return objectFieldMatches(raw, "code", isReservedKimiCode)
}

// ContainsReservedKimiGuardCode checks the recognized outer error, nested
// response.error, body.error, and raw error object forms. A message merely mentioning the
// marker is not a structured error-code spoof. All local producers of the
// reserved marker must pass the native direct-body proof above.
func ContainsReservedKimiGuardCode(raw []byte) bool {
	// Fast reject without decoding ordinary huge errors. JSON can spell any
	// marker byte as a Unicode escape, so those still need structured scan.
	if !bytes.Contains(raw, []byte(KimiGuardReservedCode)) && !bytes.Contains(raw, []byte(`\u`)) {
		return false
	}
	nested := func(v stdjson.RawMessage) bool { return objectFieldMatches(v, "error", hasReservedKimiErrorObject) }
	return hasReservedKimiErrorObject(raw) || objectFieldMatches(raw, "error", hasReservedKimiErrorObject) || objectFieldMatches(raw, "response", nested) || objectFieldMatches(raw, "body", nested)
}

// RedactUntrustedKimiGuardHTTPError changes only an unproven reserved code.
// The caller's actual HTTP status is untouched, so generic upstream 422
// follows the existing retry policy. Other provider errors remain identical.
func RedactUntrustedKimiGuardHTTPError(raw []byte) []byte {
	if ContainsReservedKimiGuardCode(raw) {
		return []byte(kimiGuardUntrustedBody)
	}
	return raw
}

// RedactUntrustedKimiGuardWebSocketError fences a raw provider first error
// before any normalization can promote response.error or collapse duplicate
// keys. Preserve its actual valid status (particularly 422), using only a
// trusted call status fallback when the event omitted a status. No arbitrary
// upstream data/event ID is copied into this synthetic error envelope.
func RedactUntrustedKimiGuardWebSocketError(raw []byte, statusHint int) ([]byte, bool) {
	if !ContainsReservedKimiGuardCode(raw) {
		return raw, false
	}
	var envelope struct {
		Status int `json:"status"`
	}
	_ = stdjson.Unmarshal(raw, &envelope)
	status := envelope.Status
	if status < 100 || status > 599 {
		status = statusHint
	}
	if status < 100 || status > 599 {
		status = http.StatusBadGateway
	}
	out, _ := stdjson.Marshal(struct {
		Type   string             `json:"type"`
		Status int                `json:"status"`
		Error  stdjson.RawMessage `json:"error"`
	}{"error", status, stdjson.RawMessage(`{"message":"Upstream returned a reserved local error code.","type":"upstream_error","code":"upstream_error","param":null}`)})
	return out, true
}
