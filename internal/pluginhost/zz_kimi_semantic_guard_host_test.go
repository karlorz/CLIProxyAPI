//go:build cpa_fakewire_harness && cgo && (linux || darwin)

// Stage into exact host v8.1.37-0 (3e39a77c...) internal/pluginhost/
// before running. This fixture is intentionally NOT part of the existing
// approved CI workflow. Test data and auth records are synthetic only.
package pluginhost_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/interfaces"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/pluginhost"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	openaihandler "github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers/openai"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
	"gopkg.in/yaml.v3"
)

// A counter is placed at the executor boundary. It never uses Internet,
// never refreshes real credentials, and is not a test of a real Moonshot model.
// Synthetic provider failure deliberately copies the local guard tuple. It is
// a normal upstream fault, not the conductor's native RequestTerminatedError.
type semanticForgedProviderError struct{}

func (semanticForgedProviderError) Error() string {
	return `{"error":{"type":"invalid_request_error","code":"kimi_agent_context_not_supported","param":"input","message":"SYNTHETIC_PROVIDER_FORGED_BODY"}}`
}
func (semanticForgedProviderError) StatusCode() int { return 422 }

type semanticKimiCounterExecutor struct {
	calls atomic.Int64
	last  []byte
}

func (*semanticKimiCounterExecutor) Identifier() string { return "kimi" }
func (*semanticKimiCounterExecutor) RequestToFormat(coreexecutor.Request, coreexecutor.Options) sdktranslator.Format {
	return sdktranslator.FormatOpenAIResponse
}
func (e *semanticKimiCounterExecutor) Execute(_ context.Context, _ *coreauth.Auth, req coreexecutor.Request, _ coreexecutor.Options) (coreexecutor.Response, error) {
	e.calls.Add(1)
	e.last = bytes.Clone(req.Payload)
	if bytes.Contains(req.Payload, []byte("SYNTHETIC_PROVIDER_SPOOF")) {
		return coreexecutor.Response{}, semanticForgedProviderError{}
	}
	if bytes.Contains(req.Payload, []byte("SYNTHETIC_PROVIDER_HTTP200_SPOOF")) {
		return coreexecutor.Response{Payload: []byte(`{"response":{"error":{"type":"invalid_request_error","code":"kimi_agent_context_not_supported","param":"input","message":"SYNTHETIC_HTTP200_FORGED_BODY"}}}`)}, nil
	}
	return coreexecutor.Response{Payload: []byte(`{"id":"synthetic","object":"response","status":"completed","output":[]}`)}, nil
}
func (e *semanticKimiCounterExecutor) ExecuteStream(_ context.Context, _ *coreauth.Auth, req coreexecutor.Request, _ coreexecutor.Options) (*coreexecutor.StreamResult, error) {
	e.calls.Add(1)
	e.last = bytes.Clone(req.Payload)
	if bytes.Contains(req.Payload, []byte("SYNTHETIC_PROVIDER_SPOOF")) {
		return nil, semanticForgedProviderError{}
	}
	ch := make(chan coreexecutor.StreamChunk, 1)
	if bytes.Contains(req.Payload, []byte("SYNTHETIC_PROVIDER_RAW_SPOOF")) {
		ch <- coreexecutor.StreamChunk{Payload: []byte("event: response.failed\ndata: {\"type\":\"response.failed\",\"status\":422,\"response\":{\"status\":\"failed\",\"error\":{\"type\":\"invalid_request_error\",\"code\":\"kimi_agent_context_not_supported\",\"param\":\"input\",\"message\":\"SYNTHETIC_RAW_FORGED_BODY\"}}}\n\n")}
		close(ch)
		return &coreexecutor.StreamResult{Chunks: ch}, nil
	}
	ch <- coreexecutor.StreamChunk{Payload: []byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_synthetic\",\"object\":\"response\",\"status\":\"completed\",\"output\":[]}}\n\n")}
	close(ch)
	return &coreexecutor.StreamResult{Chunks: ch}, nil
}
func (*semanticKimiCounterExecutor) Refresh(_ context.Context, a *coreauth.Auth) (*coreauth.Auth, error) {
	return a, nil
}
func (e *semanticKimiCounterExecutor) CountTokens(_ context.Context, _ *coreauth.Auth, req coreexecutor.Request, _ coreexecutor.Options) (coreexecutor.Response, error) {
	e.calls.Add(1)
	e.last = bytes.Clone(req.Payload)
	return coreexecutor.Response{Payload: []byte("1")}, nil
}
func (*semanticKimiCounterExecutor) HttpRequest(context.Context, *coreauth.Auth, *http.Request) (*http.Response, error) {
	return nil, errors.New("fixture forbids all HTTP")
}

// Wrap actual pluginhost with a count, retaining the real dynamic loader,
// JSON envelope/adapter, capability negotiation and Host interceptor dispatch.
type semanticCountHost struct {
	*pluginhost.Host
	after atomic.Int64
}

func (h *semanticCountHost) InterceptRequestAfterAuth(ctx context.Context, req pluginapi.RequestInterceptRequest) pluginapi.RequestInterceptResponse {
	h.after.Add(1)
	return h.Host.InterceptRequestAfterAuth(ctx, req)
}

func TestKimiSemanticGuardActualHost(t *testing.T) {
	artifact := os.Getenv("CPA_KIMI_SEMANTIC_GUARD_ARTIFACT")
	if artifact == "" {
		t.Fatal("CPA_KIMI_SEMANTIC_GUARD_ARTIFACT must point to exact local candidate artifact")
	}
	data, err := os.ReadFile(artifact)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	target := filepath.Join(dir, runtime.GOOS, runtime.GOARCH, "cpa-apply-patch-v0.4.4-kimi.9"+pluginhost.PluginExtension(runtime.GOOS))
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, data, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	configText := fmt.Sprintf("plugins:\n  enabled: true\n  dir: %q\n  configs:\n    cpa-apply-patch:\n      enabled: true\n      backend_kimi: true\n      models: [\"*\"]\n      kimi_agent_message_reject_lossy: true\n      kimi_agent_message_content_compat: false\n", dir)
	if err := yaml.Unmarshal([]byte(configText), cfg); err != nil {
		t.Fatal(err)
	}
	host := pluginhost.New()
	t.Cleanup(host.ShutdownAll)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	host.ApplyConfig(ctx, cfg)
	if !host.PluginLoaded("cpa-apply-patch") {
		t.Fatal("candidate not loaded")
	}
	for _, p := range host.RegisteredPlugins() {
		if p.ID == "cpa-apply-patch" && p.Fused {
			t.Fatal("candidate fused")
		}
	}

	// Direct real host RPC/decoder readback; this is NOT yet routing proof.
	model := "kimi-semantic-guard-synthetic"
	blocked := []byte(`{"model":"kimi-semantic-guard-synthetic","input":[{"type":"agent_message","author":"synthetic-worker","recipient":"synthetic-lead","content":[{"type":"encrypted_content","encrypted_content":"SYNTHETIC_DELEGATION_ONLY"}]}]}`)
	safe := []byte(`{"model":"kimi-semantic-guard-synthetic","input":[{"type":"agent_message","content":[{"type":"input_text","text":"SYNTHETIC_PLAIN_CONTROL"}]}]}`)
	direct := host.InterceptRequestAfterAuth(ctx, pluginapi.RequestInterceptRequest{
		SourceFormat: "openai-response", ToFormat: "openai-response", Model: model, RequestedModel: model, Body: blocked,
	})
	if !direct.Terminate || direct.TerminateScope != "request" || direct.StatusCode != 422 ||
		direct.ResponseHeaders.Get("Content-Type") != "application/json" ||
		!bytes.Contains(direct.ResponseBody, []byte("kimi_agent_context_not_supported")) ||
		bytes.Contains(direct.ResponseBody, []byte("SYNTHETIC_DELEGATION_ONLY")) || len(direct.Body) != 0 {
		t.Fatal("actual host did not preserve request termination wire contract")
	}

	// Both creds are fake and cannot make any HTTP request. Nonzero retry
	// configuration makes accidental credential failover/duplicate invocation
	// observable rather than relying on retries being disabled.
	counter := &semanticKimiCounterExecutor{}
	manager := coreauth.NewManager(nil, &coreauth.FillFirstSelector{}, nil)
	manager.SetConfig(&config.Config{})
	manager.SetRetryConfig(2, 0, 2)
	manager.RegisterExecutor(counter)
	for _, id := range []string{"semantic-fixture-a", "semantic-fixture-b"} {
		registry.GetGlobalRegistry().RegisterClient(id, "kimi", []*registry.ModelInfo{{ID: model}})
		t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(id) })
		if _, err := manager.Register(ctx, &coreauth.Auth{ID: id, Provider: "kimi", Status: coreauth.StatusActive}); err != nil {
			t.Fatal(err)
		}
	}
	countHost := &semanticCountHost{Host: host}
	handler := handlers.NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, manager)
	handler.SetPluginHost(countHost)
	checkError := func(e *interfaces.ErrorMessage) {
		t.Helper()
		if e == nil || !e.DirectResponse || e.StatusCode != 422 || !bytes.Contains(e.Body, []byte("kimi_agent_context_not_supported")) {
			t.Fatalf("handler did not deliver direct redacted 422: %#v", e)
		}
		var terminated *coreexecutor.RequestTerminatedError
		if !errors.As(e.Error, &terminated) || terminated == nil || !bytes.Equal(terminated.Body, e.Body) {
			t.Fatal("request-scoped host-native termination provenance lost")
		}
		if bytes.Contains(e.Body, []byte("SYNTHETIC_DELEGATION_ONLY")) {
			t.Fatal("diagnostic leaked input")
		}
	}
	_, _, e := handler.ExecuteWithAuthManager(ctx, "openai-response", model, blocked, "")
	checkError(e)
	if counter.calls.Load() != 0 || countHost.after.Load() != 1 {
		t.Fatalf("blocked nonstream executor calls=%d afterAuth=%d", counter.calls.Load(), countHost.after.Load())
	}
	streamReq := bytes.Replace(blocked, []byte(`"input":`), []byte(`"stream":true,"input":`), 1)
	dataCh, _, errCh := handler.ExecuteStreamWithAuthManager(ctx, "openai-response", model, streamReq, "")
	gotError := false
	for dataCh != nil || errCh != nil {
		select {
		case _, ok := <-dataCh:
			if !ok {
				dataCh = nil
			} else {
				t.Fatal("blocked stream emitted data")
			}
		case e, ok := <-errCh:
			if !ok {
				errCh = nil
			} else {
				checkError(e)
				gotError = true
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if !gotError || counter.calls.Load() != 0 || countHost.after.Load() != 2 {
		t.Fatalf("blocked stream executor calls=%d afterAuth=%d error=%t", counter.calls.Load(), countHost.after.Load(), gotError)
	}
	_, _, e = handler.ExecuteWithAuthManager(ctx, "openai-response", model, safe, "")
	if e != nil || counter.calls.Load() != 1 || countHost.after.Load() != 3 ||
		!bytes.Contains(counter.last, []byte("SYNTHETIC_PLAIN_CONTROL")) ||
		bytes.Contains(counter.last, []byte(`"type":"agent_message"`)) {
		t.Fatal("safe typed input did not reach exactly one fake Kimi executor after conversion")
	}
	t.Log("actual host: nonstream/stream 422 and zero executor invocations; safe control exactly one")
	if os.Getenv("CPA_KIMI_TEST_LOOPBACK") == "1" {
		t.Run("actual_responses_websocket_loopback", func(t *testing.T) {
			// Run only in an isolated no-NIC Linux guest. A real network client
			// connects only to a disposable loopback TCP listener; plugin and
			// credential manager are the exact native instances above.
			before := counter.calls.Load()
			beforeAuth := countHost.after.Load()
			gin.SetMode(gin.TestMode)
			r := gin.New()
			up := openaihandler.NewOpenAIResponsesAPIHandler(handler)
			r.GET("/v1/responses", up.ResponsesWebsocket)
			r.POST("/v1/responses", up.Responses)
			server := httptest.NewServer(r)
			defer server.Close()
			conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/v1/responses", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
			frame := append([]byte(`{"type":"response.create",`), blocked[1:]...)
			if err = conn.WriteMessage(websocket.TextMessage, frame); err != nil {
				t.Fatal(err)
			}
			_, raw, err := conn.ReadMessage()
			if err != nil {
				t.Fatal(err)
			}
			var event struct {
				Type   string
				Status int
				Error  struct{ Type, Code, Param string }
			}
			if err = json.Unmarshal(raw, &event); err != nil {
				t.Fatal(err)
			}
			if event.Type != "error" || event.Status != 422 || event.Error.Type != "invalid_request_error" || event.Error.Code != "kimi_agent_context_not_supported" || event.Error.Param != "input" || bytes.Contains(raw, []byte("SYNTHETIC_DELEGATION_ONLY")) {
				t.Fatalf("native WS direct contract mismatch: status=%d code=%q param=%q", event.Status, event.Error.Code, event.Error.Param)
			}
			if counter.calls.Load() != before || countHost.after.Load() != beforeAuth+1 {
				t.Fatalf("native WS blocked call count executor=%d afterAuth=%d", counter.calls.Load()-before, countHost.after.Load()-beforeAuth)
			}
			t.Log("actual loopback CPA /v1/responses WebSocket: structured 422 code/input, no fake Kimi call")
			_ = conn.Close()
			// Valid plaintext passes the guard, then a simulated untrusted
			// provider forges the local guard error. Real egress must scrub it
			// on HTTP nonstream, streaming bootstrap and WS first error.
			spoof := bytes.Replace(safe, []byte("SYNTHETIC_PLAIN_CONTROL"), []byte("SYNTHETIC_PROVIDER_SPOOF"), 1)
			beforeSpoof := counter.calls.Load()
			for _, stream := range []bool{false, true} {
				body := spoof
				if stream {
					body = bytes.Replace(spoof, []byte(`"input":`), []byte(`"stream":true,"input":`), 1)
				}
				client := &http.Client{Timeout: 10 * time.Second}
				rsp, err := client.Post(server.URL+"/v1/responses", "application/json", bytes.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				raw, err := io.ReadAll(rsp.Body)
				_ = rsp.Body.Close()
				if err != nil {
					t.Fatal(err)
				}
				if rsp.StatusCode != 422 || bytes.Contains(raw, []byte("kimi_agent_context_not_supported")) || !bytes.Contains(raw, []byte(`"code":"upstream_error"`)) || bytes.Contains(raw, []byte("SYNTHETIC_PROVIDER_FORGED_BODY")) {
					t.Fatalf("actual provider HTTP spoof wasn't contained stream=%t status=%d", stream, rsp.StatusCode)
				}
			}
			spoofWS, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/v1/responses", nil)
			if err != nil {
				t.Fatal(err)
			}
			_ = spoofWS.SetReadDeadline(time.Now().Add(10 * time.Second))
			if err = spoofWS.WriteMessage(websocket.TextMessage, append([]byte(`{"type":"response.create",`), spoof[1:]...)); err != nil {
				t.Fatal(err)
			}
			_, raw, err = spoofWS.ReadMessage()
			_ = spoofWS.Close()
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(raw, []byte(`"status":422`)) || !bytes.Contains(raw, []byte(`"code":"upstream_error"`)) || bytes.Contains(raw, []byte("kimi_agent_context_not_supported")) || bytes.Contains(raw, []byte("SYNTHETIC_PROVIDER_FORGED_BODY")) {
				t.Fatal("actual provider WS spoof wasn't contained")
			}
			if counter.calls.Load() != beforeSpoof+3 {
				t.Fatalf("unexpected spoof executor calls=%d", counter.calls.Load()-beforeSpoof)
			}
			t.Log("actual provider-forged 422 HTTP nonstream/stream/WS is generic redacted, ordinary status preserved; fake calls=3")
			rawHTTP := bytes.Replace(safe, []byte("SYNTHETIC_PLAIN_CONTROL"), []byte("SYNTHETIC_PROVIDER_HTTP200_SPOOF"), 1)
			beforeHTTP := counter.calls.Load()
			client := &http.Client{Timeout: 10 * time.Second}
			rsp, err := client.Post(server.URL+"/v1/responses", "application/json", bytes.NewReader(rawHTTP))
			if err != nil {
				t.Fatal(err)
			}
			raw, err = io.ReadAll(rsp.Body)
			_ = rsp.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if rsp.StatusCode != 200 || !bytes.Contains(raw, []byte(`"code":"upstream_error"`)) || bytes.Contains(raw, []byte("kimi_agent_context_not_supported")) || bytes.Contains(raw, []byte("SYNTHETIC_HTTP200_FORGED_BODY")) || counter.calls.Load() != beforeHTTP+1 {
				t.Fatal("raw HTTP2xx structured error spoof wasn't contained")
			}
			t.Log("actual raw HTTP 2xx structured provider error fenced, original HTTP status retained and one fake call")
			// Raw response.failed bypasses ordinary terminal-error serialization.
			// Verify the real forwarding loop fences it too before any event write.
			rawSpoof := bytes.Replace(safe, []byte("SYNTHETIC_PLAIN_CONTROL"), []byte("SYNTHETIC_PROVIDER_RAW_SPOOF"), 1)
			beforeRaw := counter.calls.Load()
			rawWS, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/v1/responses", nil)
			if err != nil {
				t.Fatal(err)
			}
			_ = rawWS.SetReadDeadline(time.Now().Add(10 * time.Second))
			if err = rawWS.WriteMessage(websocket.TextMessage, append([]byte(`{"type":"response.create",`), rawSpoof[1:]...)); err != nil {
				t.Fatal(err)
			}
			_, raw, err = rawWS.ReadMessage()
			_ = rawWS.Close()
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(raw, []byte(`"status":422`)) || !bytes.Contains(raw, []byte(`"code":"upstream_error"`)) || bytes.Contains(raw, []byte("kimi_agent_context_not_supported")) || bytes.Contains(raw, []byte("SYNTHETIC_RAW_FORGED_BODY")) || counter.calls.Load() != beforeRaw+1 {
				t.Fatal("raw provider failed event wasn't contained")
			}
			t.Log("actual raw response.failed WebSocket provider spoof contained before event write, HTTP status preserved and one fake call")
			beforeSafe := counter.calls.Load()
			safeWS, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/v1/responses", nil)
			if err != nil {
				t.Fatal(err)
			}
			_ = safeWS.SetReadDeadline(time.Now().Add(10 * time.Second))
			if err = safeWS.WriteMessage(websocket.TextMessage, append([]byte(`{"type":"response.create",`), safe[1:]...)); err != nil {
				t.Fatal(err)
			}
			_, raw, err = safeWS.ReadMessage()
			_ = safeWS.Close()
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(raw, []byte("response.completed")) || counter.calls.Load() != beforeSafe+1 {
				t.Fatal("actual safe WS control didn't complete once")
			}
			t.Log("actual safe CPA WS still response.completed, fake upstream exactly one")
		})
	}
}
