package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

const cancelAccountingDeadline = 5 * time.Second

// cancelAccountingTransient502Error is the executor-vouched 502 transient
// transport classification that canceled paths must still record.
func cancelAccountingTransient502Error() error {
	return &Error{Code: ErrorCodeTransientTransport, Message: "upstream stream reset", HTTPStatus: http.StatusBadGateway}
}

// cancelAccountingExecutorStatusError mirrors the executor statusErr shape:
// the classification is exposed through accessors, not the auth Error type.
type cancelAccountingExecutorStatusError struct {
	status int
	code   string
}

func (cancelAccountingExecutorStatusError) Error() string { return "upstream stream reset" }

func (e cancelAccountingExecutorStatusError) StatusCode() int { return e.status }

func (e cancelAccountingExecutorStatusError) ErrorCode() string { return e.code }

func cancelAccountingExecutorTransient502Error() error {
	return cancelAccountingExecutorStatusError{status: http.StatusBadGateway, code: ErrorCodeTransientTransport}
}

// cancelAccountingRetryAfterError carries an upstream retry hint so the
// existing quota eligibility stays covered.
type cancelAccountingRetryAfterError struct {
	status     int
	retryAfter time.Duration
}

func (e *cancelAccountingRetryAfterError) Error() string { return "quota exceeded" }

func (e *cancelAccountingRetryAfterError) StatusCode() int { return e.status }

func (e *cancelAccountingRetryAfterError) RetryAfter() *time.Duration {
	retryAfter := e.retryAfter
	return &retryAfter
}

type cancelAccountingResultHook struct {
	NoopHook
	results chan Result
	extra   atomic.Int32
}

func (h *cancelAccountingResultHook) OnResult(_ context.Context, result Result) {
	select {
	case h.results <- result:
	default:
		h.extra.Add(1)
	}
}

func newCancelAccountingFixture(t *testing.T, authID string) (*Manager, *Auth, *cancelAccountingResultHook) {
	t.Helper()
	hook := &cancelAccountingResultHook{results: make(chan Result, 8)}
	manager := NewManager(nil, nil, hook)
	auth := &Auth{ID: authID, Provider: "cancel-accounting", Status: StatusActive}
	if _, errRegister := manager.Register(context.Background(), auth); errRegister != nil {
		t.Fatalf("Register() error = %v", errRegister)
	}
	return manager, auth, hook
}

func waitCancelAccountingResult(t *testing.T, results <-chan Result) Result {
	t.Helper()
	select {
	case result := <-results:
		return result
	case <-time.After(cancelAccountingDeadline):
		t.Fatal("timed out waiting for the canceled upstream result")
		return Result{}
	}
}

func waitCancelAccountingSignal(t *testing.T, signal <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(cancelAccountingDeadline):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func assertCancelAccountingSingleResult(t *testing.T, hook *cancelAccountingResultHook) {
	t.Helper()
	if extra := hook.extra.Load(); extra != 0 {
		t.Fatalf("hook received %d results beyond the buffer", extra)
	}
	select {
	case duplicate := <-hook.results:
		t.Fatalf("recorded a duplicate result: %+v", duplicate)
	default:
	}
}

func assertCancelAccountingTyped502Recorded(t *testing.T, manager *Manager, authID string, hook *cancelAccountingResultHook) {
	t.Helper()
	recorded := waitCancelAccountingResult(t, hook.results)
	if recorded.Success {
		t.Fatal("recorded result Success = true, want false")
	}
	if recorded.AuthID != authID {
		t.Fatalf("recorded AuthID = %q, want %q", recorded.AuthID, authID)
	}
	if recorded.Error == nil {
		t.Fatal("recorded result Error = nil")
	}
	if recorded.Error.HTTPStatus != http.StatusBadGateway || recorded.Error.Code != ErrorCodeTransientTransport {
		t.Fatalf("recorded result error = (status %d, code %q), want (status 502, code %q)", recorded.Error.HTTPStatus, recorded.Error.Code, ErrorCodeTransientTransport)
	}
	current, ok := manager.GetByID(authID)
	if !ok || current == nil {
		t.Fatalf("GetByID(%q) did not return auth", authID)
	}
	if current.Failed != 1 || current.Success != 0 {
		t.Fatalf("auth accounting = failed %d / success %d, want failed 1 / success 0", current.Failed, current.Success)
	}
	if current.Unavailable || !current.NextRetryAfter.IsZero() || current.Quota.Exceeded || !current.Quota.NextRecoverAt.IsZero() {
		t.Fatalf("auth cooled on typed 502: unavailable=%t next=%v quotaExceeded=%t quotaNext=%v", current.Unavailable, current.NextRetryAfter, current.Quota.Exceeded, current.Quota.NextRecoverAt)
	}
	assertCancelAccountingSingleResult(t, hook)
}

func assertCancelAccountingNoResult(t *testing.T, manager *Manager, authID string, hook *cancelAccountingResultHook) {
	t.Helper()
	if extra := hook.extra.Load(); extra != 0 {
		t.Fatalf("hook received %d unexpected results", extra)
	}
	select {
	case recorded := <-hook.results:
		t.Fatalf("recorded unexpected result: %+v", recorded)
	default:
	}
	current, ok := manager.GetByID(authID)
	if !ok || current == nil {
		t.Fatalf("GetByID(%q) did not return auth", authID)
	}
	if current.Failed != 0 || current.Success != 0 || current.Unavailable {
		t.Fatalf("auth accounting changed: failed=%d success=%d unavailable=%t", current.Failed, current.Success, current.Unavailable)
	}
}

func TestShouldRecordCanceledUpstreamErrorTransientTransport502Eligibility(t *testing.T) {
	provider := "cancel-accounting"
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"typed 502 transient transport", cancelAccountingTransient502Error(), true},
		{"executor-style typed 502 transient transport", cancelAccountingExecutorTransient502Error(), true},
		{"wrapped typed 502 transient transport", fmt.Errorf("stream bootstrap: %w", cancelAccountingTransient502Error()), true},
		{"typed transient transport without status", &Error{Code: ErrorCodeTransientTransport, Message: "dial reset"}, false},
		{"typed transient transport 500", &Error{Code: ErrorCodeTransientTransport, Message: "dial reset", HTTPStatus: http.StatusInternalServerError}, false},
		{"untyped 502", &Error{Message: "bad gateway", HTTPStatus: http.StatusBadGateway}, false},
		{"text 502 transient transport", errors.New("bad gateway: transient_transport"), false},
		{"plain cancellation", context.Canceled, false},
		{"deadline exceeded", context.DeadlineExceeded, false},
		{"typed 502 joined with cancellation", errors.Join(cancelAccountingTransient502Error(), context.Canceled), false},
		{"retry after quota", &cancelAccountingRetryAfterError{status: http.StatusTooManyRequests, retryAfter: time.Minute}, true},
		{"terminal invalid grant", &Error{Code: "invalid_grant", Message: "invalid_grant", HTTPStatus: http.StatusUnauthorized}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldRecordCanceledUpstreamError(provider, tc.err); got != tc.want {
				t.Fatalf("shouldRecordCanceledUpstreamError(%v) = %t, want %t", tc.err, got, tc.want)
			}
		})
	}
}

func TestWrapStreamResultCanceledTypedTransientTransport502RecordsOnce(t *testing.T) {
	manager, auth, hook := newCancelAccountingFixture(t, "cancel-accounting-wrapper-typed-502")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	remaining := make(chan cliproxyexecutor.StreamChunk)
	close(remaining)
	result := manager.wrapStreamResultWithCancel(
		ctx,
		auth,
		auth.Provider,
		"cancel-accounting-model",
		"cancel-accounting-model",
		nil,
		[]cliproxyexecutor.StreamChunk{{Err: cancelAccountingExecutorTransient502Error()}},
		remaining,
		OAuthModelAliasResult{},
		false,
		cliproxyexecutor.Options{Stream: true},
		1,
		nil,
	)
	for range result.Chunks {
	}
	assertCancelAccountingTyped502Recorded(t, manager, auth.ID, hook)
}

func TestWrapStreamResultCanceledPlainErrorsNotRecorded(t *testing.T) {
	cases := []struct {
		name   string
		authID string
		err    error
	}{
		{"plain cancellation", "cancel-accounting-wrapper-plain-cancel", context.Canceled},
		{"untyped 502", "cancel-accounting-wrapper-untyped-502", &Error{Message: "bad gateway", HTTPStatus: http.StatusBadGateway}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manager, auth, hook := newCancelAccountingFixture(t, tc.authID)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			remaining := make(chan cliproxyexecutor.StreamChunk)
			close(remaining)
			result := manager.wrapStreamResultWithCancel(
				ctx,
				auth,
				auth.Provider,
				"cancel-accounting-model",
				"cancel-accounting-model",
				nil,
				[]cliproxyexecutor.StreamChunk{{Err: tc.err}},
				remaining,
				OAuthModelAliasResult{},
				false,
				cliproxyexecutor.Options{Stream: true},
				1,
				nil,
			)
			for range result.Chunks {
			}
			assertCancelAccountingNoResult(t, manager, auth.ID, hook)
		})
	}
}

func TestDrainCanceledStreamChunksTypedTransientTransport502BufferedRecordsOnce(t *testing.T) {
	manager, auth, hook := newCancelAccountingFixture(t, "cancel-accounting-drain-buffered-typed-502")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ch := make(chan cliproxyexecutor.StreamChunk, 2)
	ch <- cliproxyexecutor.StreamChunk{Err: cancelAccountingTransient502Error()}
	ch <- cliproxyexecutor.StreamChunk{Err: cancelAccountingTransient502Error()}
	close(ch)
	var outcome atomic.Int32
	recorded := manager.drainCanceledStreamChunks(ctx, auth, nil, auth.Provider, "cancel-accounting-model", "cancel-accounting-model", cliproxyexecutor.Options{Stream: true}, false, 1, ch, &outcome, false)
	if !recorded {
		t.Fatal("drainCanceledStreamChunks() = false, want true for buffered typed 502")
	}
	if got := outcome.Load(); got != streamOutcomeFailure {
		t.Fatalf("outcome = %d, want %d", got, streamOutcomeFailure)
	}
	assertCancelAccountingTyped502Recorded(t, manager, auth.ID, hook)
}

func TestDrainCanceledStreamChunksTypedTransientTransport502DelayedRecordsOnce(t *testing.T) {
	manager, auth, hook := newCancelAccountingFixture(t, "cancel-accounting-drain-delayed-typed-502")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ch := make(chan cliproxyexecutor.StreamChunk)
	var outcome atomic.Int32
	recorded := manager.drainCanceledStreamChunks(ctx, auth, nil, auth.Provider, "cancel-accounting-model", "cancel-accounting-model", cliproxyexecutor.Options{Stream: true}, false, 1, ch, &outcome, false)
	if recorded {
		t.Fatal("drainCanceledStreamChunks() = true with nothing buffered")
	}
	if got := outcome.Load(); got != streamOutcomeNone {
		t.Fatalf("outcome after empty scan = %d, want %d", got, streamOutcomeNone)
	}
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		ch <- cliproxyexecutor.StreamChunk{Err: cancelAccountingExecutorTransient502Error()}
		ch <- cliproxyexecutor.StreamChunk{Err: cancelAccountingExecutorTransient502Error()}
		close(ch)
	}()
	assertCancelAccountingTyped502Recorded(t, manager, auth.ID, hook)
	waitCancelAccountingSignal(t, sent, "delayed drain sender")
	if got := outcome.Load(); got != streamOutcomeFailure {
		t.Fatalf("outcome after delayed drain = %d, want %d", got, streamOutcomeFailure)
	}
	assertCancelAccountingSingleResult(t, hook)
}

func TestDrainCanceledStreamChunksPlainErrorsNotRecorded(t *testing.T) {
	cases := []struct {
		name   string
		authID string
		err    error
	}{
		{"plain cancellation", "cancel-accounting-drain-plain-cancel", context.Canceled},
		{"untyped 502", "cancel-accounting-drain-untyped-502", &Error{Message: "bad gateway", HTTPStatus: http.StatusBadGateway}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manager, auth, hook := newCancelAccountingFixture(t, tc.authID)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			ch := make(chan cliproxyexecutor.StreamChunk, 1)
			ch <- cliproxyexecutor.StreamChunk{Err: tc.err}
			close(ch)
			var outcome atomic.Int32
			if recorded := manager.drainCanceledStreamChunks(ctx, auth, nil, auth.Provider, "cancel-accounting-model", "cancel-accounting-model", cliproxyexecutor.Options{Stream: true}, false, 1, ch, &outcome, false); recorded {
				t.Fatal("drainCanceledStreamChunks() = true, want false")
			}
			if got := outcome.Load(); got != streamOutcomeNone {
				t.Fatalf("outcome = %d, want %d", got, streamOutcomeNone)
			}
			assertCancelAccountingNoResult(t, manager, auth.ID, hook)
		})
	}
}

func TestWrapStreamResultErrorDeliveryThenCancelDelayedTyped502(t *testing.T) {
	manager, auth, hook := newCancelAccountingFixture(t, "cancel-accounting-delivered-then-canceled")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	remaining := make(chan cliproxyexecutor.StreamChunk)
	result := manager.wrapStreamResultWithCancel(ctx, auth, auth.Provider,
		"cancel-accounting-model", "cancel-accounting-model", nil,
		[]cliproxyexecutor.StreamChunk{{Payload: []byte("event: error\n\n")}},
		remaining, OAuthModelAliasResult{}, false, cliproxyexecutor.Options{Stream: true}, 1, nil)
	select {
	case chunk := <-result.Chunks:
		if string(chunk.Payload) != "event: error\n\n" {
			t.Fatalf("first chunk = %#v, want error payload", chunk)
		}
	case <-time.After(cancelAccountingDeadline):
		t.Fatal("error payload was not delivered")
	}
	cancel()
	closed := make(chan struct{})
	go func() {
		for range result.Chunks {
		}
		close(closed)
	}()
	waitCancelAccountingSignal(t, closed, "wrapper cancellation")
	sent := make(chan struct{})
	go func() {
		remaining <- cliproxyexecutor.StreamChunk{Err: cancelAccountingExecutorTransient502Error()}
		close(remaining)
		close(sent)
	}()
	assertCancelAccountingTyped502Recorded(t, manager, auth.ID, hook)
	waitCancelAccountingSignal(t, sent, "terminal sender")
}
