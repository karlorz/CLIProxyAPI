package openai

import (
	"bytes"
	"errors"
	"net/http"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/interfaces"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

const kimiGuardWSBodyPrefix = `{"error":{"message":"Kimi fallback cannot safely preserve this agent-message context. Use a compatible provider or a new verified plain-text task.","type":"invalid_request_error","code":"kimi_agent_context_not_supported","param":"input"`
const kimiGuardWSBody = kimiGuardWSBodyPrefix + `}}`

// Only the exact finite canonical envelopes emitted by the trusted local
// after-auth guard are supported. The native RequestTerminatedError is made
// by the conductor for a request-scoped plugin termination; credential scope
// has a different error type. A plain provider JSON string, arbitrary direct
// body, mismatching duplicate body, unknown reason/field or malformed JSON
// cannot grant this trusted wire-code path. Do not copy any upstream fields,
// including diagnostic reason; return a fixed nonsecret error body.
func kimiGuardWebsocketDirectErrorBody(msg *interfaces.ErrorMessage) []byte {
	if msg == nil || !msg.DirectResponse || msg.StatusCode != http.StatusUnprocessableEntity || len(msg.Body) == 0 || len(msg.Body) > 512 {
		return nil
	}
	var terminated *cliproxyexecutor.RequestTerminatedError
	if !errors.As(msg.Error, &terminated) || terminated == nil || terminated.StatusCode() != http.StatusUnprocessableEntity || !bytes.Equal(msg.Body, terminated.Body) {
		return nil
	}
	for _, reason := range []string{"ambiguous_input", "unsupported_agent_message", "unverified_encrypted_content", "agent_message_rewrite_failed"} {
		// Exact ordered JSON is intentional: the plugin marshals a fixed Go
		// struct. This rejects duplicate keys, untrusted metadata, and any
		// text/identifier smuggling without parsing model payloads.
		expected := kimiGuardWSBodyPrefix + `,"reason":"` + reason + `"}}`
		if bytes.Equal(msg.Body, []byte(expected)) {
			return []byte(kimiGuardWSBody)
		}
	}
	return nil
}
