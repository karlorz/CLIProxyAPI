package pluginhost

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	wire "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi/v2"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type leaseTestStreamInterceptor func(context.Context, pluginapi.StreamChunkInterceptRequest) (pluginapi.StreamChunkInterceptResponse, error)

func (f leaseTestStreamInterceptor) InterceptStreamChunk(ctx context.Context, req pluginapi.StreamChunkInterceptRequest) (pluginapi.StreamChunkInterceptResponse, error) {
	return f(ctx, req)
}

type leaseTestNativeClient struct {
	call      func(context.Context, string, []byte) ([]byte, error)
	shutdowns *atomic.Int32
}

func (c *leaseTestNativeClient) Call(ctx context.Context, method string, request []byte) ([]byte, error) {
	if c.call != nil {
		return c.call(ctx, method, request)
	}
	return []byte("{}"), nil
}

func (c *leaseTestNativeClient) Shutdown() {
	if c.shutdowns != nil {
		c.shutdowns.Add(1)
	}
}

type leaseTestBinaryClient struct {
	leaseTestNativeClient
	callV2 func(context.Context, *wire.Frame, func(*wire.Frame) error) error
}

func (b *leaseTestBinaryClient) UsesV2() bool { return true }

func (b *leaseTestBinaryClient) CallV2(ctx context.Context, f *wire.Frame, consume func(*wire.Frame) error) error {
	if b.callV2 != nil {
		return b.callV2(ctx, f, consume)
	}
	return nil
}

type leaseTestManualTimer struct {
	ch chan time.Time
}

func (t *leaseTestManualTimer) Chan() <-chan time.Time { return t.ch }
func (t *leaseTestManualTimer) Stop()                  {}

type leaseTestManualClock struct {
	created chan *leaseTestManualTimer
}

func (c *leaseTestManualClock) NewTimer(_ time.Duration) streamTransformTimer {
	t := &leaseTestManualTimer{ch: make(chan time.Time, 1)}
	c.created <- t
	return t
}

func leaseTestRecord(id string, priority int, ic pluginapi.StreamChunkInterceptor) capabilityRecord {
	return capabilityRecord{
		id:       id,
		priority: priority,
		version:  "v1",
		plugin: pluginapi.Plugin{
			Capabilities: pluginapi.Capabilities{
				StreamChunkInterceptor: ic,
			},
		},
	}
}

func leaseWaitSignal(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for signal: %s", what)
	}
}

func waitLeaseLedgerGlobal(t *testing.T, ledger *streamTransformLedger, want int) {
	t.Helper()
	for {
		global, _ := ledger.counts()
		if global == want {
			return
		}
		select {
		case <-ledger.events:
		case <-time.After(2 * time.Second):
			globalNow, by := ledger.counts()
			t.Fatalf("ledger global count did not reach %d (got global=%d by=%v)", want, globalNow, by)
		}
	}
}

func TestStreamTransformLease_GuardedCallTimeoutHoldsUntilInnerReturnNoDoubleRelease(t *testing.T) {
	innerEntered := make(chan struct{})
	innerRelease := make(chan struct{})
	innerReturned := make(chan struct{})
	client := &leaseTestNativeClient{
		call: func(_ context.Context, _ string, _ []byte) ([]byte, error) {
			defer close(innerReturned)
			close(innerEntered)
			<-innerRelease
			return []byte(`{"ok":true}`), nil
		},
	}
	gc := newGuardedPluginClient(client)
	ledger := newStreamTransformLedger()
	if !ledger.acquire("p1", 4, 4) {
		t.Fatal("initial ledger acquire failed")
	}
	released := make(chan struct{}, 4)
	lease := &streamTransformLease{
		ledger:   ledger,
		recordID: "p1",
		onReleased: func() {
			released <- struct{}{}
		},
	}
	baseCtx := context.WithValue(context.Background(), streamTransformLeaseKey{}, lease)
	callCtx, cancelCall := context.WithCancel(baseCtx)
	defer cancelCall()

	guardedDone := make(chan error, 1)
	go func() {
		_, err := guardedCall(callCtx, gc, func(inner pluginClient) ([]byte, error) {
			return inner.Call(callCtx, "stream", []byte("req"))
		})
		guardedDone <- err
	}()

	leaseWaitSignal(t, innerEntered, "inner native entry")
	cancelCall()

	select {
	case err := <-guardedDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("guardedCall err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("guardedCall did not return on caller ctx cancel")
	}

	lease.workerExit()
	global, by := ledger.counts()
	if global != 1 || by["p1"] != 1 {
		t.Fatalf("lease released while inner native call still running: global=%d by=%v", global, by)
	}
	select {
	case <-released:
		t.Fatal("onReleased fired before inner completion")
	default:
	}

	close(innerRelease)
	leaseWaitSignal(t, innerReturned, "inner native return")
	leaseWaitSignal(t, released, "lease release on inner completion")
	global, by = ledger.counts()
	if global != 0 || by["p1"] != 0 {
		t.Fatalf("ledger counts after inner return = (%d, %v), want zero", global, by)
	}
	lease.workerExit()
	lease.abortBeforeNative()
	select {
	case <-released:
		t.Fatal("lease double-released")
	default:
	}
	if globalNow, _ := ledger.counts(); globalNow != 0 {
		t.Fatalf("global count after repeated cleanup = %d, want 0", globalNow)
	}
}

func TestStreamTransformLease_CallV2DirectNonDirectAndAcquireFailure(t *testing.T) {
	var v2Calls atomic.Int32
	bin := &leaseTestBinaryClient{
		callV2: func(_ context.Context, _ *wire.Frame, _ func(*wire.Frame) error) error {
			v2Calls.Add(1)
			return nil
		},
	}

	// Direct branch (ctx.Done() == nil) runs synchronously on caller and releases on return.
	gcDirect := newGuardedPluginClient(bin)
	gcDirect.binary = true
	ledger := newStreamTransformLedger()
	if !ledger.acquire("p2", 2, 2) {
		t.Fatal("acquire for direct lease failed")
	}
	relDirect := &streamTransformLease{ledger: ledger, recordID: "p2"}
	ctxDirect := context.WithValue(context.Background(), streamTransformLeaseKey{}, relDirect)
	if err := gcDirect.CallV2(ctxDirect, &wire.Frame{}, nil); err != nil {
		t.Fatalf("CallV2 direct err = %v", err)
	}
	relDirect.workerExit()
	waitLeaseLedgerGlobal(t, ledger, 0)

	// Non-direct branch (cancelable ctx delegates to guardedCall); inner completion releases once.
	gcND := newGuardedPluginClient(bin)
	gcND.binary = true
	if !ledger.acquire("p2", 2, 2) {
		t.Fatal("acquire for non-direct lease failed")
	}
	relND := &streamTransformLease{ledger: ledger, recordID: "p2"}
	ctxND, cancelND := context.WithCancel(context.WithValue(context.Background(), streamTransformLeaseKey{}, relND))
	if err := gcND.CallV2(ctxND, &wire.Frame{}, nil); err != nil {
		t.Fatalf("CallV2 non-direct err = %v", err)
	}
	cancelND()
	relND.workerExit()
	waitLeaseLedgerGlobal(t, ledger, 0)
	if v2Calls.Load() != 2 {
		t.Fatalf("native CallV2 calls = %d, want 2", v2Calls.Load())
	}

	// Acquire failure before native entry releases via abortBeforeNative with no native call.
	gcClosed := &guardedPluginClient{}
	if !ledger.acquire("p2", 2, 2) {
		t.Fatal("acquire before closed-client test failed")
	}
	relClosed := &streamTransformLease{ledger: ledger, recordID: "p2"}
	ctxClosed := context.WithValue(context.Background(), streamTransformLeaseKey{}, relClosed)
	if _, err := guardedCall(ctxClosed, gcClosed, func(inner pluginClient) ([]byte, error) {
		return inner.Call(ctxClosed, "m", nil)
	}); !errors.Is(err, errPluginClientClosed) {
		t.Fatalf("guardedCall on closed client err = %v, want errPluginClientClosed", err)
	}
	relClosed.workerExit()
	waitLeaseLedgerGlobal(t, ledger, 0)
	if v2Calls.Load() != 2 {
		t.Fatalf("native call happened after failed acquire: v2Calls=%d", v2Calls.Load())
	}
}

func TestStreamTransformRequired_MockClockTimeoutSaturationNoSpawnAndLateWorkerRelease(t *testing.T) {
	entered := make(chan struct{})
	blockInner := make(chan struct{})
	var invocations atomic.Int32
	ic := leaseTestStreamInterceptor(func(_ context.Context, _ pluginapi.StreamChunkInterceptRequest) (pluginapi.StreamChunkInterceptResponse, error) {
		invocations.Add(1)
		close(entered)
		<-blockInner
		return pluginapi.StreamChunkInterceptResponse{Body: []byte("late-transformed")}, nil
	})
	h := newHostWithRecords(leaseTestRecord("p1", 1, ic))
	clock := &leaseTestManualClock{created: make(chan *leaseTestManualTimer, 4)}
	budget := streamTransformCallBudget{callTimeout: time.Hour, recordCap: 1, globalCap: 2}
	req := pluginapi.StreamChunkInterceptRequest{Body: []byte("orig")}

	type callOut struct {
		resp pluginapi.StreamChunkInterceptResponse
		err  error
	}
	out1 := make(chan callOut, 1)
	go func() {
		r, err := h.interceptStreamChunkRequiredWithClock(context.Background(), req, "", budget, clock)
		out1 <- callOut{resp: r, err: err}
	}()

	leaseWaitSignal(t, entered, "first interceptor worker entry")
	tm := <-clock.created
	ledger := h.requiredStreamTransformLedger()

	_, errSat := h.interceptStreamChunkRequiredWithClock(context.Background(), req, "", budget, clock)
	if !errors.Is(errSat, errStreamTransformSaturated) {
		t.Fatalf("expected saturation error while record slot full, got %v", errSat)
	}
	if invocations.Load() != 1 {
		t.Fatalf("saturated admission invoked interceptor; invocations=%d", invocations.Load())
	}

	tm.ch <- time.Unix(1, 0)
	select {
	case out := <-out1:
		if !errors.Is(out.err, errStreamTransformTimeout) {
			t.Fatalf("expected errStreamTransformTimeout, got %v", out.err)
		}
		if len(out.resp.Body) != 0 {
			t.Fatalf("timeout returned non-empty body (fallback risk): %q", out.resp.Body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("required call did not return on mock timer fire")
	}
	if global, _ := ledger.counts(); global != 1 {
		t.Fatalf("timeout released lease before worker finished: global=%d", global)
	}
	if string(req.Body) != "orig" {
		t.Fatalf("input req mutated: %q", req.Body)
	}

	close(blockInner)
	waitLeaseLedgerGlobal(t, ledger, 0)
	if string(req.Body) != "orig" {
		t.Fatalf("late worker mutated original request: %q", req.Body)
	}
}

func TestStreamTransformRequired_LedgerSurvivesReloadRetireAndGlobalCap(t *testing.T) {
	enterA := make(chan struct{})
	relA := make(chan struct{})
	enterB := make(chan struct{})
	relB := make(chan struct{})
	var enterBOnce sync.Once
	var a2Calls, bCalls atomic.Int32

	icA1 := leaseTestStreamInterceptor(func(_ context.Context, _ pluginapi.StreamChunkInterceptRequest) (pluginapi.StreamChunkInterceptResponse, error) {
		close(enterA)
		<-relA
		return pluginapi.StreamChunkInterceptResponse{Body: []byte("a1")}, nil
	})
	icA2 := leaseTestStreamInterceptor(func(_ context.Context, _ pluginapi.StreamChunkInterceptRequest) (pluginapi.StreamChunkInterceptResponse, error) {
		a2Calls.Add(1)
		return pluginapi.StreamChunkInterceptResponse{Body: []byte("a2")}, nil
	})
	icB := leaseTestStreamInterceptor(func(_ context.Context, _ pluginapi.StreamChunkInterceptRequest) (pluginapi.StreamChunkInterceptResponse, error) {
		bCalls.Add(1)
		enterBOnce.Do(func() { close(enterB) })
		<-relB
		return pluginapi.StreamChunkInterceptResponse{Body: []byte("b")}, nil
	})

	recA1 := leaseTestRecord("pa", 1, icA1)
	recB := leaseTestRecord("pb", 1, icB)
	h := newHostWithRecords(recA1, recB)
	ledger := h.requiredStreamTransformLedger()
	clock := &leaseTestManualClock{created: make(chan *leaseTestManualTimer, 16)}
	budget := streamTransformCallBudget{callTimeout: time.Hour, recordCap: 4, globalCap: 2}

	errA := make(chan error, 1)
	go func() {
		_, err := h.interceptStreamChunkRequiredWithClock(context.Background(), pluginapi.StreamChunkInterceptRequest{Body: []byte("reqA")}, "pb", budget, clock)
		errA <- err
	}()
	leaseWaitSignal(t, enterA, "A v1 worker entry")

	errB := make(chan error, 1)
	go func() {
		_, err := h.interceptStreamChunkRequiredWithClock(context.Background(), pluginapi.StreamChunkInterceptRequest{Body: []byte("reqB")}, "pa", budget, clock)
		errB <- err
	}()
	leaseWaitSignal(t, enterB, "B worker entry")

	// Hot reload pa -> v2 and retire old loadedPlugin on the same Host instance.
	h.mu.Lock()
	oldLoaded := h.loaded["pa"]
	h.mu.Unlock()
	recA2 := leaseTestRecord("pa", 1, icA2)
	recA2.version = "v2"
	setHostSnapshotForTest(h, true, recA2, recB)
	h.mu.Lock()
	h.retireLoadedPluginLocked(oldLoaded)
	h.mu.Unlock()

	if h.requiredStreamTransformLedger() != ledger {
		t.Fatal("Host ledger pointer changed across reload/snapshot swap")
	}
	global, by := ledger.counts()
	if global != 2 || by["pa"] != 1 || by["pb"] != 1 {
		t.Fatalf("in-flight leases lost across reload/retire: global=%d by=%v", global, by)
	}

	// Third required call hits global cap (2) immediately without invoking v2 A or B again.
	_, errSat := h.interceptStreamChunkRequiredWithClock(context.Background(), pluginapi.StreamChunkInterceptRequest{Body: []byte("req3")}, "", budget, clock)
	if !errors.Is(errSat, errStreamTransformSaturated) {
		t.Fatalf("expected global saturation after reload, got %v", errSat)
	}
	if a2Calls.Load() != 0 || bCalls.Load() != 1 {
		t.Fatalf("saturated call invoked plugins: a2Calls=%d bCalls=%d", a2Calls.Load(), bCalls.Load())
	}
	if gAfter, _ := ledger.counts(); gAfter != 2 {
		t.Fatalf("failed saturation acquire mutated global count: %d", gAfter)
	}

	close(relA)
	select {
	case err := <-errA:
		if err != nil {
			t.Fatalf("invocation A err = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("invocation A did not finish after release")
	}
	waitLeaseLedgerGlobal(t, ledger, 1)

	close(relB)
	select {
	case err := <-errB:
		if err != nil {
			t.Fatalf("invocation B err = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("invocation B did not finish after release")
	}
	waitLeaseLedgerGlobal(t, ledger, 0)
	_, byFinal := ledger.counts()
	if byFinal["pa"] != 0 || byFinal["pb"] != 0 {
		t.Fatalf("per-record counts not zero at end: %v", byFinal)
	}
}

func TestStreamTransformRequired_ChainSuccessErrorPanicAndFused(t *testing.T) {
	budget := streamTransformCallBudget{callTimeout: time.Hour, recordCap: 4, globalCap: 4}
	newClock := func() *leaseTestManualClock {
		return &leaseTestManualClock{created: make(chan *leaseTestManualTimer, 16)}
	}

	t.Run("chain_success_threads_body_and_headers", func(t *testing.T) {
		icA := leaseTestStreamInterceptor(func(_ context.Context, req pluginapi.StreamChunkInterceptRequest) (pluginapi.StreamChunkInterceptResponse, error) {
			return pluginapi.StreamChunkInterceptResponse{
				Body:    append(append([]byte(nil), req.Body...), []byte("|pa")...),
				Headers: map[string][]string{"X-Chain": {"pa"}},
			}, nil
		})
		icB := leaseTestStreamInterceptor(func(_ context.Context, req pluginapi.StreamChunkInterceptRequest) (pluginapi.StreamChunkInterceptResponse, error) {
			return pluginapi.StreamChunkInterceptResponse{
				Body:    append(append([]byte(nil), req.Body...), []byte("|pb")...),
				Headers: map[string][]string{"X-Chain": {"pb"}},
			}, nil
		})
		h := newHostWithRecords(leaseTestRecord("pa", 10, icA), leaseTestRecord("pb", 1, icB))
		req := pluginapi.StreamChunkInterceptRequest{Body: []byte("orig"), ResponseHeaders: map[string][]string{"X-Keep": {"1"}}}
		resp, err := h.interceptStreamChunkRequiredWithClock(context.Background(), req, "", budget, newClock())
		if err != nil {
			t.Fatalf("chain success err = %v", err)
		}
		if string(resp.Body) != "orig|pa|pb" {
			t.Fatalf("chained body = %q, want %q", resp.Body, "orig|pa|pb")
		}
		if got := resp.Headers.Get("X-Keep"); got != "1" {
			t.Fatalf("preserved header X-Keep = %q, want 1", got)
		}
		if got := resp.Headers.Get("X-Chain"); got != "pb" {
			t.Fatalf("merged header X-Chain = %q, want pb", got)
		}
		if string(req.Body) != "orig" {
			t.Fatalf("caller req.Body mutated: %q", req.Body)
		}
		waitLeaseLedgerGlobal(t, h.requiredStreamTransformLedger(), 0)
	})

	t.Run("second_plugin_error_discards_partial_body_and_wraps_cause", func(t *testing.T) {
		sentinel := errors.New("second plugin raw failure")
		icA := leaseTestStreamInterceptor(func(_ context.Context, req pluginapi.StreamChunkInterceptRequest) (pluginapi.StreamChunkInterceptResponse, error) {
			return pluginapi.StreamChunkInterceptResponse{Body: []byte("partial-pa")}, nil
		})
		icB := leaseTestStreamInterceptor(func(_ context.Context, _ pluginapi.StreamChunkInterceptRequest) (pluginapi.StreamChunkInterceptResponse, error) {
			return pluginapi.StreamChunkInterceptResponse{}, sentinel
		})
		h := newHostWithRecords(leaseTestRecord("pa", 10, icA), leaseTestRecord("pb", 1, icB))
		resp, err := h.interceptStreamChunkRequiredWithClock(context.Background(), pluginapi.StreamChunkInterceptRequest{Body: []byte("orig")}, "", budget, newClock())
		if !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want wrapped sentinel via errors.Is", err)
		}
		if len(resp.Body) != 0 {
			t.Fatalf("partial body leaked on chain error: %q", resp.Body)
		}
		waitLeaseLedgerGlobal(t, h.requiredStreamTransformLedger(), 0)
	})

	t.Run("panic_recovered_as_error_and_slot_released", func(t *testing.T) {
		var pbCalls atomic.Int32
		icA := leaseTestStreamInterceptor(func(_ context.Context, _ pluginapi.StreamChunkInterceptRequest) (pluginapi.StreamChunkInterceptResponse, error) {
			panic("panic-detail-must-not-escape")
		})
		icB := leaseTestStreamInterceptor(func(_ context.Context, req pluginapi.StreamChunkInterceptRequest) (pluginapi.StreamChunkInterceptResponse, error) {
			pbCalls.Add(1)
			return pluginapi.StreamChunkInterceptResponse{Body: req.Body}, nil
		})
		h := newHostWithRecords(leaseTestRecord("pa", 10, icA), leaseTestRecord("pb", 1, icB))
		resp, err := h.interceptStreamChunkRequiredWithClock(context.Background(), pluginapi.StreamChunkInterceptRequest{Body: []byte("orig")}, "", budget, newClock())
		if err == nil {
			t.Fatal("expected error on interceptor panic")
		}
		if len(resp.Body) != 0 {
			t.Fatalf("body returned on panic: %q", resp.Body)
		}
		if pbCalls.Load() != 0 {
			t.Fatalf("later chain plugin ran after panic: pbCalls=%d", pbCalls.Load())
		}
		waitLeaseLedgerGlobal(t, h.requiredStreamTransformLedger(), 0)
	})

	t.Run("fused_plugin_rejected_before_invoke", func(t *testing.T) {
		var paCalls atomic.Int32
		icA := leaseTestStreamInterceptor(func(_ context.Context, req pluginapi.StreamChunkInterceptRequest) (pluginapi.StreamChunkInterceptResponse, error) {
			paCalls.Add(1)
			return pluginapi.StreamChunkInterceptResponse{Body: req.Body}, nil
		})
		h := newHostWithRecords(leaseTestRecord("pa", 10, icA))
		h.fusePlugin("pa", "StreamChunkInterceptor.InterceptStreamChunk", "test fuse")
		_, err := h.interceptStreamChunkRequiredWithClock(context.Background(), pluginapi.StreamChunkInterceptRequest{Body: []byte("orig")}, "", budget, newClock())
		if !errors.Is(err, errStreamTransformFused) {
			t.Fatalf("fused err = %v, want errors.Is(errStreamTransformFused)", err)
		}
		if paCalls.Load() != 0 {
			t.Fatalf("fused plugin was invoked: paCalls=%d", paCalls.Load())
		}
		if g, _ := h.requiredStreamTransformLedger().counts(); g != 0 {
			t.Fatalf("fused rejection leaked lease: global=%d", g)
		}
	})
}
