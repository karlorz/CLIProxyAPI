package auth

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/MoeForge/moego/ojson"
	internalconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

// Proves the exact conductor gate chain for K2 terminal refusals: K2 returns
// RequestTerminatedError with HTTP 422; isRequestScopedError treats preserved
// terminal responses as request-scoped (conductor_cooldown.go:4538-4549), which
// makes isRequestInvalidError true (conductor_cooldown.go:6214-6216), which stops
// shouldRetryAfterErrorWithAttempted at its first status gate before Home or
// credential-selection failover (conductor_selection.go:2136-2138).
func TestKimiPlaintextTerminalRefusalNeverRetriesCredential(t *testing.T) {
	bodyDoc := ojson.NewDocString(`{"error":{"type":"invalid_request_error","code":"kimi_plaintext_chat_contract_refused","param":"input","reason":"upstream_status_refused","message":"refused"}}`)
	err := &cliproxyexecutor.RequestTerminatedError{
		HTTPStatus: http.StatusUnprocessableEntity,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       bodyDoc.Bytes(),
	}

	if !isRequestTerminatedError(err) {
		t.Fatal("isRequestTerminatedError = false")
	}
	if !isRequestScopedError(err) {
		t.Fatal("isRequestScopedError = false")
	}
	if !isRequestInvalidError(err) {
		t.Fatal("isRequestInvalidError = false")
	}
	if isCredentialRetryRoundStatus(http.StatusUnprocessableEntity) {
		t.Fatal("422 unexpectedly classified as credential retry round status")
	}
	if !isCredentialRetryRoundStatus(http.StatusBadGateway) {
		t.Fatal("sanity: 502 should be a credential retry round status")
	}

	m := &Manager{}
	wait, retry := m.shouldRetryAfterErrorWithAttempted(context.Background(), cliproxyexecutor.Options{}, err, 0, []string{"kimi"}, "k2.7-code", time.Second, 5, 5, nil)
	if retry || wait != 0 {
		t.Fatalf("K2 refusal retried: wait=%s retry=%v", wait, retry)
	}

	// Also verify credential-scoped plugin termination refuses retry (defense-in-depth).
	credErr := &credentialTerminatedError{terminal: err}
	_, credRetry := m.shouldRetryAfterErrorWithAttempted(context.Background(), cliproxyexecutor.Options{}, credErr, 0, []string{"kimi"}, "k2.7-code", time.Second, 5, 5, nil)
	if credRetry || !isCredentialTerminatedError(credErr) {
		t.Fatal("credential-terminated error was retryable or not classified")
	}
}

type k2PreferredFirstSelector struct {
	firstID string
}

func (s *k2PreferredFirstSelector) Pick(_ context.Context, _, _ string, _ cliproxyexecutor.Options, auths []*Auth) (*Auth, error) {
	for _, a := range auths {
		if a != nil && a.ID == s.firstID {
			return a, nil
		}
	}
	if len(auths) == 0 {
		return nil, &Error{Code: "auth_not_found", Message: "no auth candidates"}
	}
	return auths[0], nil
}

type k2TerminalHookRecorder struct {
	NoopHook
	mu      sync.Mutex
	results []Result
}

func (h *k2TerminalHookRecorder) OnResult(_ context.Context, r Result) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.results = append(h.results, r)
}

func (h *k2TerminalHookRecorder) snapshot() []Result {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]Result, len(h.results))
	copy(out, h.results)
	return out
}

type k2TwoCredentialExecutor struct {
	provider   string
	refusingID string
	healthyID  string
	refusal    error

	mu    sync.Mutex
	calls map[string]int
}

func (e *k2TwoCredentialExecutor) Identifier() string { return e.provider }

func (e *k2TwoCredentialExecutor) record(auth *Auth) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if auth != nil {
		e.calls[auth.ID]++
	}
}

func (e *k2TwoCredentialExecutor) callCount(id string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.calls[id]
}

func (e *k2TwoCredentialExecutor) Execute(_ context.Context, auth *Auth, _ cliproxyexecutor.Request, _ cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	e.record(auth)
	if auth != nil && auth.ID == e.refusingID {
		return cliproxyexecutor.Response{}, e.refusal
	}
	return cliproxyexecutor.Response{Payload: []byte(`{"id":"healthy-k2","status":"completed"}`)}, nil
}

func (e *k2TwoCredentialExecutor) ExecuteStream(_ context.Context, auth *Auth, _ cliproxyexecutor.Request, _ cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	e.record(auth)
	if auth != nil && auth.ID == e.refusingID {
		return nil, e.refusal
	}
	ch := make(chan cliproxyexecutor.StreamChunk, 1)
	ch <- cliproxyexecutor.StreamChunk{Payload: []byte(`{"id":"healthy-k2","status":"completed"}`)}
	close(ch)
	return &cliproxyexecutor.StreamResult{Chunks: ch}, nil
}

func (e *k2TwoCredentialExecutor) Refresh(_ context.Context, auth *Auth) (*Auth, error) {
	return auth, nil
}

func (e *k2TwoCredentialExecutor) CountTokens(_ context.Context, _ *Auth, _ cliproxyexecutor.Request, _ cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{}, nil
}

func (e *k2TwoCredentialExecutor) HttpRequest(_ context.Context, _ *Auth, _ *http.Request) (*http.Response, error) {
	return nil, nil
}

// TestKimiPlaintextTerminalManagerTwoCredentialNoFailover runs real Manager.Execute
// and Manager.ExecuteStream with two registered kimi-compatible mock credentials and
// retries enabled, proving a K2 422 RequestTerminatedError stops both in-round and
// cross-round failover: credential 2 call count stays 0 and selected_auth_id never moves.
func TestKimiPlaintextTerminalManagerTwoCredentialNoFailover(t *testing.T) {
	for _, mode := range []string{"execute", "execute_stream"} {
		t.Run(mode, func(t *testing.T) {
			provider := "k2-plaintext-terminal-itest"
			model := "k2.7-code-itest-" + mode
			id1 := "cred-k2-refusing-" + mode
			id2 := "cred-k2-healthy-" + mode

			registry.GetGlobalRegistry().RegisterClient(id1, provider, []*registry.ModelInfo{{ID: model}})
			registry.GetGlobalRegistry().RegisterClient(id2, provider, []*registry.ModelInfo{{ID: model}})
			t.Cleanup(func() {
				registry.GetGlobalRegistry().UnregisterClient(id1)
				registry.GetGlobalRegistry().UnregisterClient(id2)
			})

			bodyDoc := ojson.NewDocString(`{"error":{"type":"invalid_request_error","code":"kimi_plaintext_chat_contract_refused","param":"input","reason":"upstream_status_refused","message":"Kimi plaintext chat route refused"}}`)
			refusal := &cliproxyexecutor.RequestTerminatedError{
				HTTPStatus: http.StatusUnprocessableEntity,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       bodyDoc.Bytes(),
			}

			execMock := &k2TwoCredentialExecutor{
				provider:   provider,
				refusingID: id1,
				healthyID:  id2,
				refusal:    refusal,
				calls:      make(map[string]int),
			}
			hook := &k2TerminalHookRecorder{}
			m := NewManager(nil, &k2PreferredFirstSelector{firstID: id1}, hook)
			m.SetConfig(&internalconfig.Config{Home: internalconfig.HomeConfig{Enabled: false}})
			// Allow generous retries and up to 5 credentials so a non-terminal error
			// would demonstrably fail over; K2 422 must still stop immediately.
			m.SetRetryConfig(5, 0, 5)
			m.RegisterExecutor(execMock)
			if _, errReg := m.Register(context.Background(), &Auth{ID: id1, Provider: provider, Status: StatusActive}); errReg != nil {
				t.Fatalf("register refusing credential: %v", errReg)
			}
			if _, errReg := m.Register(context.Background(), &Auth{ID: id2, Provider: provider, Status: StatusActive}); errReg != nil {
				t.Fatalf("register healthy credential: %v", errReg)
			}

			var selMu sync.Mutex
			selectedIDs := make([]string, 0)
			meta := map[string]any{
				"k2_test": "1",
				cliproxyexecutor.SelectedAuthCallbackMetadataKey: func(id string) {
					selMu.Lock()
					selectedIDs = append(selectedIDs, id)
					selMu.Unlock()
				},
			}
			req := cliproxyexecutor.Request{Model: model, Payload: []byte(`{"model":"k2.7-code-itest","input":"ping"}`)}
			opts := cliproxyexecutor.Options{Stream: mode == "execute_stream", Metadata: meta}

			var finalErr error
			if mode == "execute" {
				_, errExec := m.Execute(context.Background(), []string{provider}, req, opts)
				finalErr = errExec
			} else {
				res, errStream := m.ExecuteStream(context.Background(), []string{provider}, req, opts)
				if errStream != nil {
					finalErr = errStream
				} else if res != nil {
					for ch := range res.Chunks {
						if ch.Err != nil {
							finalErr = ch.Err
							break
						}
					}
				}
			}

			var term *cliproxyexecutor.RequestTerminatedError
			if !errors.As(finalErr, &term) || term == nil {
				t.Fatalf("expected RequestTerminatedError from Manager, got %T %v", finalErr, finalErr)
			}
			if term.StatusCode() != http.StatusUnprocessableEntity || term.HTTPStatus != http.StatusUnprocessableEntity {
				t.Fatalf("expected HTTP 422 from Manager, got %d", term.StatusCode())
			}
			if got := ojson.GetBytesNoCopy(term.ResponseBody(), "error.code").String(); got != "kimi_plaintext_chat_contract_refused" {
				t.Fatalf("unexpected Manager refusal code %q (body=%s)", got, term.ResponseBody())
			}
			if got := execMock.callCount(id1); got != 1 {
				t.Fatalf("refusing credential call count = %d, want 1", got)
			}
			if got := execMock.callCount(id2); got != 0 {
				t.Fatalf("healthy second credential invoked %d times despite K2 terminal refusal", got)
			}

			selMu.Lock()
			selSnap := append([]string(nil), selectedIDs...)
			selMu.Unlock()
			if len(selSnap) == 0 || selSnap[len(selSnap)-1] != id1 {
				t.Fatalf("selected_auth_id callbacks = %v, want all %s", selSnap, id1)
			}
			for _, sel := range selSnap {
				if sel != id1 {
					t.Fatalf("selected_auth_id moved to %q, want only %q (all=%v)", sel, id1, selSnap)
				}
			}
			results := hook.snapshot()
			if len(results) == 0 {
				t.Fatal("expected MarkResult hook results for refusing credential")
			}
			for _, r := range results {
				if r.AuthID != id1 || r.Success {
					t.Fatalf("unexpected hook result auth=%s success=%v (want auth=%s success=false)", r.AuthID, r.Success, id1)
				}
				if sel, _ := r.Options.Metadata[cliproxyexecutor.SelectedAuthMetadataKey].(string); sel != id1 {
					t.Fatalf("hook result selected_auth_id metadata = %q, want %q", sel, id1)
				}
			}
		})
	}
}
