package openai

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/interfaces"
	executor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

func TestKimiGuardWebsocketNativeDirectBoundary(t *testing.T) {
	const suffix = `,"reason":"unverified_encrypted_content"}}`
	body := []byte(kimiGuardWSBodyPrefix + suffix)
	native := func(b []byte) *executor.RequestTerminatedError {
		return &executor.RequestTerminatedError{HTTPStatus: 422, Header: http.Header{"Content-Type": {"application/json"}}, Body: b}
	}
	cases := []struct {
		name   string
		direct bool
		status int
		body   []byte
		err    error
		want   bool
	}{
		{"canonical native", true, 422, body, native(body), true},
		{"direct without native provenance", true, 422, body, nil, false},
		{"ordinary provider error", false, 422, body, errors.New("ordinary provider failure"), false},
		{"wrong status", true, 400, body, native(body), false},
		{"mismatch", true, 422, body, native([]byte(`{}`)), false},
		{"malformed", true, 422, []byte(`{"bad"`), native([]byte(`{"bad"`)), false},
		{"unknown field", true, 422, []byte(kimiGuardWSBodyPrefix + `,"reason":"unverified_encrypted_content","payload":"FIXTURE"}}`), native([]byte(kimiGuardWSBodyPrefix + `,"reason":"unverified_encrypted_content","payload":"FIXTURE"}}`)), false},
		{"duplicate", true, 422, []byte(kimiGuardWSBodyPrefix + `,"code":"kimi_agent_context_not_supported","reason":"unverified_encrypted_content"}}`), native([]byte(kimiGuardWSBodyPrefix + `,"code":"kimi_agent_context_not_supported","reason":"unverified_encrypted_content"}}`)), false},
		{"unknown reason", true, 422, []byte(kimiGuardWSBodyPrefix + `,"reason":"FIXTURE"}}`), native([]byte(kimiGuardWSBodyPrefix + `,"reason":"FIXTURE"}}`)), false},
		{"oversize", true, 422, bytes.Repeat([]byte("x"), 513), native(bytes.Repeat([]byte("x"), 513)), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg := &interfaces.ErrorMessage{StatusCode: tc.status, DirectResponse: tc.direct, Body: tc.body, Error: tc.err}
			got := kimiGuardWebsocketDirectErrorBody(msg)
			if (got != nil) != tc.want {
				t.Fatalf("unexpected provenance result: %t", got != nil)
			}
			if tc.want && !bytes.Equal(got, []byte(kimiGuardWSBody)) {
				t.Fatal("unexpected canonical output")
			}
			out, err := buildResponsesWebsocketErrorPayload(msg)
			if err != nil {
				t.Fatal(err)
			}
			var e struct {
				Type   string
				Status int
				Error  struct{ Type, Code, Param string }
			}
			if err = json.Unmarshal(out, &e); err != nil {
				t.Fatal(err)
			}
			if tc.want {
				if e.Status != 422 || e.Type != "error" || e.Error.Type != "invalid_request_error" || e.Error.Code != "kimi_agent_context_not_supported" || e.Error.Param != "input" || strings.Contains(string(out), "reason") {
					t.Fatalf("unexpected redacted shape: %s", out)
				}
			} else if e.Error.Code == "kimi_agent_context_not_supported" {
				t.Fatal("untrusted direct marker was exposed")
			}
			if strings.Contains(string(out), "FIXTURE") {
				t.Fatal("malformed body content exposed")
			}
		})
	}
	for _, reason := range []string{"ambiguous_input", "unsupported_agent_message", "unverified_encrypted_content", "agent_message_rewrite_failed"} {
		b := []byte(kimiGuardWSBodyPrefix + `,"reason":"` + reason + `"}}`)
		if got := kimiGuardWebsocketDirectErrorBody(&interfaces.ErrorMessage{StatusCode: 422, DirectResponse: true, Body: b, Error: native(b)}); !bytes.Equal(got, []byte(kimiGuardWSBody)) {
			t.Fatalf("allowed reason rejected: %s", reason)
		}
	}
}
