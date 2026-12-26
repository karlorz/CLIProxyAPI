package pluginhost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

// Lease lifetime scope: one Host instance across its plugin/config reloads. If an embedder
// replaces the entire Host while old native calls survive, this ledger does NOT claim
// process-wide coverage; bounds remain per-Host by design.

var (
	errStreamTransformBudgetInvalid = errors.New("stream transform budget missing or non-positive")
	errStreamTransformSaturated     = errors.New("stream transform admission saturated")
	errStreamTransformTimeout       = errors.New("required stream transform timed out")
	errStreamTransformFused         = errors.New("required stream transform plugin fused or stale")
	errStreamTransformBodySnapshot  = errors.New("required stream transform request body snapshot unavailable")
)

type streamTransformLeaseKey struct{}

// streamTransformLedger holds non-blocking slot counters owned by Host lifetime.
// Counts are keyed by plugin ID per record so hot reload of a plugin ID does not reset
// in-flight counts, and activeGlobal bounds covered calls across all plugins on this Host.
type streamTransformLedger struct {
	mu             sync.Mutex
	activeGlobal   int
	activeByPlugin map[string]int
	events         chan struct{}
}

func newStreamTransformLedger() *streamTransformLedger {
	return &streamTransformLedger{
		activeByPlugin: make(map[string]int),
		events:         make(chan struct{}, 64),
	}
}

func (l *streamTransformLedger) emitLocked() {
	if l.events != nil {
		select {
		case l.events <- struct{}{}:
		default:
		}
	}
}

// acquire admits one invocation atomically or returns false without mutation or waiting.
func (l *streamTransformLedger) acquire(recordID string, recordCap, globalCap int) bool {
	if l == nil || recordCap <= 0 || globalCap <= 0 {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.activeGlobal >= globalCap || l.activeByPlugin[recordID] >= recordCap {
		return false
	}
	l.activeGlobal++
	if l.activeByPlugin == nil {
		l.activeByPlugin = make(map[string]int)
	}
	l.activeByPlugin[recordID]++
	l.emitLocked()
	return true
}

func (l *streamTransformLedger) release(recordID string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.activeByPlugin[recordID] > 0 {
		l.activeByPlugin[recordID]--
	}
	if l.activeGlobal > 0 {
		l.activeGlobal--
	}
	l.emitLocked()
}

func (l *streamTransformLedger) counts() (global int, byRecord map[string]int) {
	if l == nil {
		return 0, nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make(map[string]int, len(l.activeByPlugin))
	for k, v := range l.activeByPlugin {
		out[k] = v
	}
	return l.activeGlobal, out
}

// streamTransformLease tracks exactly one invocation's pair of slots.
// State transitions: 0 (worker/unclaimed) -> 1 (native guard owns release) OR 0 -> 2 (released before native).
type streamTransformLease struct {
	ledger      *streamTransformLedger
	recordID    string
	state       atomic.Int32
	releaseOnce sync.Once
	onReleased  func() // optional deterministic test hook, called once after ledger.release
}

func (l *streamTransformLease) releaseNow() {
	if l == nil {
		return
	}
	l.releaseOnce.Do(func() {
		l.ledger.release(l.recordID)
		if l.onReleased != nil {
			l.onReleased()
		}
	})
}

// workerExit releases only when no native guard claimed ownership; otherwise native inner defer releases.
func (l *streamTransformLease) workerExit() {
	if l == nil {
		return
	}
	if l.state.CompareAndSwap(0, 2) {
		l.releaseNow()
	}
}

func (l *streamTransformLease) claimNative() func() {
	if l == nil {
		return nil
	}
	if l.state.CompareAndSwap(0, 1) {
		return l.releaseNow
	}
	return nil
}

func (l *streamTransformLease) abortBeforeNative() {
	if l == nil {
		return
	}
	if l.state.CompareAndSwap(0, 2) {
		l.releaseNow()
	}
}

func streamTransformLeaseFromContext(ctx context.Context) *streamTransformLease {
	if ctx == nil {
		return nil
	}
	lease, _ := ctx.Value(streamTransformLeaseKey{}).(*streamTransformLease)
	return lease
}

func claimStreamTransformLeaseForNative(ctx context.Context) func() {
	lease := streamTransformLeaseFromContext(ctx)
	if lease == nil {
		return nil
	}
	return lease.claimNative()
}

func abortStreamTransformLeaseBeforeNative(ctx context.Context) {
	lease := streamTransformLeaseFromContext(ctx)
	if lease != nil {
		lease.abortBeforeNative()
	}
}

type streamTransformTimer interface {
	Chan() <-chan time.Time
	Stop()
}

type streamTransformClock interface {
	NewTimer(d time.Duration) streamTransformTimer
}

type realStreamTransformClock struct{}

type realStreamTransformTimer struct {
	t *time.Timer
}

func (t realStreamTransformTimer) Chan() <-chan time.Time { return t.t.C }
func (t realStreamTransformTimer) Stop()                  { t.t.Stop() }
func (realStreamTransformClock) NewTimer(d time.Duration) streamTransformTimer {
	return realStreamTransformTimer{t: time.NewTimer(d)}
}

type streamTransformCallBudget struct {
	callTimeout time.Duration
	recordCap   int
	globalCap   int
}

func (h *Host) requiredStreamTransformLedger() *streamTransformLedger {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.streamTransformLedger == nil {
		h.streamTransformLedger = newStreamTransformLedger()
	}
	return h.streamTransformLedger
}

// InterceptStreamChunkRequired implements the narrow Go-only required stream transform path
// for downstream WebSocket turns without changing plugin SDK, C ABI, or fail-open defaults.
func (h *Host) InterceptStreamChunkRequired(ctx context.Context, req pluginapi.StreamChunkInterceptRequest, skipPluginID string) (pluginapi.StreamChunkInterceptResponse, error) {
	callTimeout, recordCap, globalCap, ok := handlers.StreamChunkRequiredBudget(ctx)
	if !ok || callTimeout <= 0 || recordCap <= 0 || globalCap <= 0 {
		return pluginapi.StreamChunkInterceptResponse{}, errStreamTransformBudgetInvalid
	}
	return h.interceptStreamChunkRequiredWithClock(ctx, req, skipPluginID, streamTransformCallBudget{
		callTimeout: callTimeout,
		recordCap:   recordCap,
		globalCap:   globalCap,
	}, realStreamTransformClock{})
}

func runRequiredStreamInterceptorSafely(ctx context.Context, interceptor pluginapi.StreamChunkInterceptor, nextReq pluginapi.StreamChunkInterceptRequest) (out pluginapi.StreamChunkInterceptResponse, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			out = pluginapi.StreamChunkInterceptResponse{}
			err = fmt.Errorf("required stream interceptor panic: %v", recovered)
		}
	}()
	resp, errCall := interceptor.InterceptStreamChunk(ctx, nextReq)
	if errCall != nil {
		return pluginapi.StreamChunkInterceptResponse{}, errCall
	}
	return resp, nil
}

func (h *Host) interceptStreamChunkRequiredWithClock(ctx context.Context, req pluginapi.StreamChunkInterceptRequest, skipPluginID string, budget streamTransformCallBudget, clock streamTransformClock) (pluginapi.StreamChunkInterceptResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if budget.callTimeout <= 0 || budget.recordCap <= 0 || budget.globalCap <= 0 || clock == nil {
		return pluginapi.StreamChunkInterceptResponse{}, errStreamTransformBudgetInvalid
	}
	ledger := h.requiredStreamTransformLedger()
	if ledger == nil {
		return pluginapi.StreamChunkInterceptResponse{}, errStreamTransformBudgetInvalid
	}

	current := pluginapi.StreamChunkInterceptResponse{
		Headers: cloneHeader(req.ResponseHeaders),
		Body:    bytes.Clone(req.Body),
	}
	skipPluginID = strings.TrimSpace(skipPluginID)
	for _, record := range h.activeRecords() {
		interceptor := record.plugin.Capabilities.StreamChunkInterceptor
		if interceptor == nil || current.DropChunk || record.id == skipPluginID {
			continue
		}
		if h.isPluginFused(record.id) || !h.recordCurrent(record) {
			return pluginapi.StreamChunkInterceptResponse{}, fmt.Errorf("%w: %s", errStreamTransformFused, record.id)
		}
		if req.ChunkIndex != pluginapi.StreamChunkHeaderInitIndex &&
			!streamChunkOmitsRequestBodies(record.plugin.SchemaVersion) &&
			handlers.StreamChunkPayloadRequestBodiesUnavailable(ctx) {
			return pluginapi.StreamChunkInterceptResponse{}, fmt.Errorf("%w: %s", errStreamTransformBodySnapshot, record.id)
		}

		nextReq := req
		nextReq.RequestHeaders = cloneHeader(req.RequestHeaders)
		nextReq.ResponseHeaders = cloneHeader(current.Headers)
		omitRequestBodies := (req.ChunkIndex != pluginapi.StreamChunkHeaderInitIndex && streamChunkOmitsRequestBodies(record.plugin.SchemaVersion)) ||
			(req.ChunkIndex == pluginapi.StreamChunkHeaderInitIndex && streamChunkHeaderInitOmitsRequestBodies(record))
		if omitRequestBodies {
			nextReq.OriginalRequest = nil
			nextReq.RequestBody = nil
		} else {
			nextReq.OriginalRequest = streamChunkInterceptorInputBytes(interceptor, req.OriginalRequest)
			nextReq.RequestBody = streamChunkInterceptorInputBytes(interceptor, req.RequestBody)
		}
		nextReq.Body = streamChunkInterceptorInputBytes(interceptor, current.Body)
		if req.ChunkIndex != pluginapi.StreamChunkHeaderInitIndex && streamChunkOmitsHistory(record.plugin.SchemaVersion) {
			nextReq.HistoryChunks = nil
		} else {
			nextReq.HistoryChunks = cloneByteSlices(req.HistoryChunks)
		}
		nextReq.Metadata = cloneInterceptorMetadata(req.Metadata)

		// Non-blocking admission before any worker spawn; no waiting queue.
		if !ledger.acquire(record.id, budget.recordCap, budget.globalCap) {
			return pluginapi.StreamChunkInterceptResponse{}, fmt.Errorf("%w: %s", errStreamTransformSaturated, record.id)
		}
		lease := &streamTransformLease{ledger: ledger, recordID: record.id}
		callCtx, cancelCall := context.WithCancel(ctx)
		leaseCtx := context.WithValue(callCtx, streamTransformLeaseKey{}, lease)

		type outcome struct {
			resp pluginapi.StreamChunkInterceptResponse
			err  error
		}
		resultCh := make(chan outcome, 1)
		tm := clock.NewTimer(budget.callTimeout)

		go func() {
			resp, errCall := runRequiredStreamInterceptorSafely(leaseCtx, interceptor, nextReq)
			lease.workerExit()
			resultCh <- outcome{resp: resp, err: errCall}
		}()

		select {
		case out := <-resultCh:
			tm.Stop()
			cancelCall()
			if out.err != nil {
				return pluginapi.StreamChunkInterceptResponse{}, fmt.Errorf("required stream transform %s failed: %w", record.id, out.err)
			}
			current.Headers = mergeHeaders(current.Headers, out.resp.Headers, out.resp.ClearHeaders)
			if len(out.resp.Body) > 0 {
				current.Body = streamChunkInterceptorOutputBytes(interceptor, out.resp.Body)
			}
			if out.resp.DropChunk {
				current.DropChunk = true
			}
		case <-tm.Chan():
			tm.Stop()
			cancelCall()
			return pluginapi.StreamChunkInterceptResponse{}, fmt.Errorf("%w: %s", errStreamTransformTimeout, record.id)
		case <-ctx.Done():
			tm.Stop()
			cancelCall()
			return pluginapi.StreamChunkInterceptResponse{}, fmt.Errorf("required stream transform %s context done: %w", record.id, ctx.Err())
		}
	}
	return current, nil
}
