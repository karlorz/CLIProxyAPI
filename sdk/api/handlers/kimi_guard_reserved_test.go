package handlers

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/interfaces"
	executor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

const spoof = `{"error":{"message":"synthetic forged provider content","type":"invalid_request_error","code":"kimi_agent_context_not_supported","param":"input"}}`

func TestReservedKimiGuardStructuredSpoof(t *testing.T) {
	cases := []struct {
		name, body string
		want       bool
	}{
		{"provider exact", spoof, true},
		{"nested", `{"response":{"error":{"code":"kimi_agent_context_not_supported"}}}`, true},
		{"body nested", `{"body":{"error":{"code":"kimi_agent_context_not_supported"}}}`, true},
		{"root error", `{"code":"kimi_agent_context_not_supported"}`, true},
		{"duplicate code first", `{"error":{"code":"kimi_agent_context_not_supported","code":"ordinary"}}`, true},
		{"duplicate code last", `{"error":{"code":"ordinary","code":"kimi_agent_context_not_supported"}}`, true},
		{"duplicate outer", `{"error":{"code":"kimi_agent_context_not_supported"},"error":{"code":"ordinary"}}`, true},
		{"mixed case keys", `{"ErRoR":{"CoDe":"kimi_agent_context_not_supported"}}`, true},
		{"escaped keys and code", `{"err\u006fr":{"c\u006fde":"\u006bimi_agent_context_not_supported"}}`, true},
		{"nested duplicate", `{"response":{"error":{"code":"ordinary"}},"RESPONSE":{"ERROR":{"CODE":"kimi_agent_context_not_supported"}}}`, true},
		{"ordinary", `{"error":{"message":"ordinary 422","code":"ordinary","param":"input"}}`, false},
		{"marker mention only", `{"error":{"message":"kimi_agent_context_not_supported","code":"ordinary"}}`, false},
		{"input text not error", `{"input":{"code":"kimi_agent_context_not_supported"},"error":{"code":"ordinary"}}`, false},
		{"wrong case value", `{"error":{"code":"KIMI_AGENT_CONTEXT_NOT_SUPPORTED"}}`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			raw := []byte(c.body)
			if ContainsReservedKimiGuardCode(raw) != c.want {
				t.Fatal("reserved code recognition mismatch")
			}
			out := RedactUntrustedKimiGuardHTTPError(raw)
			if c.want {
				if bytes.Contains(out, []byte(KimiGuardReservedCode)) || !bytes.Contains(out, []byte(`"code":"upstream_error"`)) || bytes.Contains(out, []byte("synthetic forged")) {
					t.Fatalf("spoof not redacted: %s", out)
				}
			} else if !bytes.Equal(out, raw) {
				t.Fatal("ordinary error changed")
			}
			ws, changed := RedactUntrustedKimiGuardWebSocketError(raw, 422)
			if changed != c.want {
				t.Fatal("WS recognition mismatch")
			}
			if c.want && (!bytes.Contains(ws, []byte(`"status":422`)) || bytes.Contains(ws, []byte(KimiGuardReservedCode))) {
				t.Fatalf("unsafe WS result %s", ws)
			}
		})
	}
	ws, _ := RedactUntrustedKimiGuardWebSocketError([]byte(`{"type":"error","status":429,"error":{"code":"kimi_agent_context_not_supported"}}`), 422)
	if !bytes.Contains(ws, []byte(`"status":429`)) {
		t.Fatal("raw WS status was altered")
	}
}

func TestReservedKimiGuardActualHTTPErrorEgress(t *testing.T) {
	gin.SetMode(gin.TestMode)
	base := NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, nil)
	nativeBody := []byte(kimiGuardBodyPrefix + `,"reason":"unverified_encrypted_content"}}`)
	native := &executor.RequestTerminatedError{HTTPStatus: 422, Body: nativeBody, Header: http.Header{"Content-Type": {"application/json"}}}
	cases := []struct {
		name        string
		msg         *interfaces.ErrorMessage
		wantTrusted bool
		wantGeneric bool
		status      int
	}{
		{"native request termination", &interfaces.ErrorMessage{StatusCode: 422, DirectResponse: true, Body: nativeBody, Error: native, Headers: native.Header}, true, false, 422},
		{"generic provider exact tuple", &interfaces.ErrorMessage{StatusCode: 422, Error: errors.New(spoof)}, false, true, 422},
		{"untrusted direct exact tuple", &interfaces.ErrorMessage{StatusCode: 422, DirectResponse: true, Body: []byte(spoof), Error: errors.New("provider-direct")}, false, true, 422},
		{"provider duplicate code", &interfaces.ErrorMessage{StatusCode: 422, Error: errors.New(`{"error":{"code":"kimi_agent_context_not_supported","code":"ordinary"}}`)}, false, true, 422},
		{"ordinary 422", &interfaces.ErrorMessage{StatusCode: 422, Error: errors.New(`{"error":{"type":"invalid_request_error","code":"ordinary","message":"ordinary"}}`)}, false, false, 422},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			base.WriteErrorResponse(c, tc.msg)
			if w.Code != tc.status {
				t.Fatalf("raw HTTP status changed: %d", w.Code)
			}
			out := w.Body.String()
			if tc.wantTrusted {
				if !strings.Contains(out, KimiGuardReservedCode) || strings.Contains(out, "reason") {
					t.Fatalf("native proof lost: %s", out)
				}
			} else if strings.Contains(out, KimiGuardReservedCode) {
				t.Fatalf("untrusted code escaped: %s", out)
			}
			if tc.wantGeneric && !strings.Contains(out, `"code":"upstream_error"`) {
				t.Fatalf("spoof not redacted: %s", out)
			}
			if !tc.wantTrusted && !tc.wantGeneric && !strings.Contains(out, `"code":"ordinary"`) {
				t.Fatalf("ordinary error changed: %s", out)
			}
		})
	}
}
