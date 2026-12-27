package openai

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/interfaces"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
)

func TestReservedKimiGuardWebSocketProviderSpoof(t *testing.T) {
	const tuple = `{"message":"synthetic forged","type":"invalid_request_error","code":"kimi_agent_context_not_supported","param":"input"}`
	msg := &interfaces.ErrorMessage{StatusCode: 422, Error: errors.New(`{"error":` + tuple + `}`)}
	built, e := buildResponsesWebsocketErrorPayload(msg)
	if e != nil {
		t.Fatal(e)
	}
	check := func(out []byte) {
		t.Helper()
		var x struct {
			Type   string
			Status int
			Error  struct{ Code string }
		}
		if err := json.Unmarshal(out, &x); err != nil {
			t.Fatal(err)
		}
		if x.Type != "error" || x.Status != 422 || x.Error.Code != "upstream_error" || strings.Contains(string(out), handlers.KimiGuardReservedCode) || strings.Contains(string(out), "synthetic forged") {
			t.Fatalf("spoof not contained: %s", out)
		}
	}
	check(built)
	cases := []string{`{"type":"error","status":422,"error":` + tuple + `}`, `{"type":"response.failed","status":422,"response":{"error":` + tuple + `}}`, `{"type":"error","status":422,"body":{"error":` + tuple + `}}`, `{"type":"error","status":422,"error":{"code":"ordinary","code":"kimi_agent_context_not_supported"}}`, `{"type":"error","status":422,"error":{"code":"kimi_agent_context_not_supported"},"error":{"code":"ordinary"}}`, `{"type":"error","status":422,"ERROR":{"CODE":"\u006bimi_agent_context_not_supported"}}`}
	for i, raw := range cases {
		out, err := normalizeResponsesWebsocketTerminalErrorPayload([]byte(raw), msg)
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		check(out)
		check(fenceResponsesWebsocketRawKimiGuard([]byte(raw)))
	}
	ordinary := []byte(`{"type":"error","status":422,"error":{"code":"ordinary","message":"ordinary"}}`)
	out, err := normalizeResponsesWebsocketTerminalErrorPayload(ordinary, msg)
	if err != nil || string(out) != string(ordinary) || string(fenceResponsesWebsocketRawKimiGuard(ordinary)) != string(ordinary) {
		t.Fatal("ordinary WS error changed")
	}
	completed := []byte(`{"type":"response.completed","response":{"id":"fixture","output":[]}}`)
	if string(fenceResponsesWebsocketRawKimiGuard(completed)) != string(completed) {
		t.Fatal("ordinary completion changed")
	}
}

func TestReservedKimiGuardSSEProviderSpoof(t *testing.T) {
	const tuple = `{"message":"synthetic forged","type":"invalid_request_error","code":"kimi_agent_context_not_supported","param":"input"}`
	cases := []string{
		`{"type":"error","status":422,"error":` + tuple + `}`,
		`{"type":"error","status":422,"body":{"error":` + tuple + `}}`,
		`{"type":"response.failed","status":422,"response":{"error":` + tuple + `,"extra":"synthetic forged"}}`,
		`{"type":"error","status":422,"error":{"code":"ordinary","code":"kimi_agent_context_not_supported"}}`,
	}
	for _, raw := range cases {
		f := &responsesSSEFramer{}
		var b strings.Builder
		f.WriteChunk(&b, []byte("data: "+raw+"\n\n"))
		f.Flush(&b)
		got := b.String()
		if strings.Contains(got, handlers.KimiGuardReservedCode) || strings.Contains(got, "synthetic forged") || !strings.Contains(got, `"code":"upstream_error"`) {
			t.Fatalf("unsafe SSE result: %s", got)
		}
		if f.terminalError == nil || f.terminalError.StatusCode != 422 {
			t.Fatal("ordinary 422 status changed")
		}
		errText := responsesStreamErrorText(&interfaces.ErrorMessage{StatusCode: 422, Error: errors.New(raw)}, 422)
		if strings.Contains(errText, handlers.KimiGuardReservedCode) || !strings.Contains(errText, `"code":"upstream_error"`) {
			t.Fatal("unsafe SSE callback error")
		}
	}
	ordinary := `{"error":{"code":"ordinary","message":"ordinary"}}`
	if got := responsesStreamErrorText(&interfaces.ErrorMessage{StatusCode: 422, Error: errors.New(ordinary)}, 422); !strings.Contains(got, `"code":"ordinary"`) {
		t.Fatal("ordinary SSE error changed")
	}
}
