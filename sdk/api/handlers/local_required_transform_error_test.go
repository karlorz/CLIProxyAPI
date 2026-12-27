package handlers

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestLocalRequiredTransformFailureErrorSanitizesDownstreamMessage(t *testing.T) {
	cause := errors.New("RAW_INTERNAL_DETAIL_SHOULD_STAY_INTERNAL_9F2")
	err := NewLocalRequiredTransformFailureError(cause)
	if err.Error() != LocalRequiredTransformFailurePublicMessage {
		t.Fatalf("Error() = %q, want static public message %q", err.Error(), LocalRequiredTransformFailurePublicMessage)
	}
	if strings.Contains(err.Error(), "RAW_INTERNAL_DETAIL") {
		t.Fatalf("Error() leaked internal cause text: %q", err.Error())
	}
	if !errors.Is(err, cause) {
		t.Fatal("errors.Is through Unwrap did not reach internal cause")
	}
	if !IsLocalRequiredTransformFailureError(err) {
		t.Fatal("marked error did not satisfy IsLocalRequiredTransformFailureError")
	}
	if IsLocalRequiredTransformFailureError(cause) {
		t.Fatal("unmarked cause satisfied marker predicate")
	}
	if IsLocalRequiredTransformFailureError(errors.New(LocalRequiredTransformFailurePublicMessage)) {
		t.Fatal("plain error with identical message text must not satisfy marker predicate")
	}
	if IsLocalRequiredTransformFailureError(nil) {
		t.Fatal("nil error satisfied marker predicate")
	}
}

func TestNewLocalRequiredTransformFailureErrorNilCause(t *testing.T) {
	err := NewLocalRequiredTransformFailureError(nil)
	if !IsLocalRequiredTransformFailureError(err) {
		t.Fatal("nil-cause marker error not recognized")
	}
	if err.Error() != LocalRequiredTransformFailurePublicMessage {
		t.Fatalf("nil-cause Error() = %q", err.Error())
	}
}

type reqStreamTestFullHost struct {
	fn        func(context.Context, pluginapi.StreamChunkInterceptRequest, string) (pluginapi.StreamChunkInterceptResponse, error)
	baseCalls int
	gotSkip   string
}

func (h *reqStreamTestFullHost) InterceptRequestBeforeAuth(_ context.Context, req pluginapi.RequestInterceptRequest) pluginapi.RequestInterceptResponse {
	return pluginapi.RequestInterceptResponse{Body: req.Body}
}
func (h *reqStreamTestFullHost) InterceptRequestAfterAuth(_ context.Context, req pluginapi.RequestInterceptRequest) pluginapi.RequestInterceptResponse {
	return pluginapi.RequestInterceptResponse{Body: req.Body}
}
func (h *reqStreamTestFullHost) InterceptResponse(_ context.Context, req pluginapi.ResponseInterceptRequest) pluginapi.ResponseInterceptResponse {
	return pluginapi.ResponseInterceptResponse{Body: req.Body}
}
func (h *reqStreamTestFullHost) InterceptStreamChunk(_ context.Context, req pluginapi.StreamChunkInterceptRequest) pluginapi.StreamChunkInterceptResponse {
	h.baseCalls++
	return pluginapi.StreamChunkInterceptResponse{Body: req.Body}
}
func (h *reqStreamTestFullHost) InterceptStreamChunkRequired(ctx context.Context, req pluginapi.StreamChunkInterceptRequest, skip string) (pluginapi.StreamChunkInterceptResponse, error) {
	h.gotSkip = skip
	if h.fn != nil {
		return h.fn(ctx, req, skip)
	}
	return pluginapi.StreamChunkInterceptResponse{Body: req.Body, Headers: req.ResponseHeaders}, nil
}

type reqStreamTestBaseOnlyHost struct {
	baseCalls int
}

func (h *reqStreamTestBaseOnlyHost) InterceptRequestBeforeAuth(_ context.Context, req pluginapi.RequestInterceptRequest) pluginapi.RequestInterceptResponse {
	return pluginapi.RequestInterceptResponse{Body: req.Body}
}
func (h *reqStreamTestBaseOnlyHost) InterceptRequestAfterAuth(_ context.Context, req pluginapi.RequestInterceptRequest) pluginapi.RequestInterceptResponse {
	return pluginapi.RequestInterceptResponse{Body: req.Body}
}
func (h *reqStreamTestBaseOnlyHost) InterceptResponse(_ context.Context, req pluginapi.ResponseInterceptRequest) pluginapi.ResponseInterceptResponse {
	return pluginapi.ResponseInterceptResponse{Body: req.Body}
}
func (h *reqStreamTestBaseOnlyHost) InterceptStreamChunk(_ context.Context, req pluginapi.StreamChunkInterceptRequest) pluginapi.StreamChunkInterceptResponse {
	h.baseCalls++
	return pluginapi.StreamChunkInterceptResponse{Body: req.Body}
}

func TestInterceptStreamChunkRequired_CheckedMarkerAndNoLegacyFallback(t *testing.T) {
	rawDetail := "RAW_PLUGIN_FAILURE_DETAIL_55"
	full := &reqStreamTestFullHost{
		fn: func(_ context.Context, _ pluginapi.StreamChunkInterceptRequest, _ string) (pluginapi.StreamChunkInterceptResponse, error) {
			return pluginapi.StreamChunkInterceptResponse{}, errors.New(rawDetail)
		},
	}
	resp, err := interceptStreamChunkRequired(context.Background(), full, pluginapi.StreamChunkInterceptRequest{Body: []byte("input")}, " skip-me ")
	if err == nil {
		t.Fatal("expected explicit error from required interceptor failure")
	}
	if !IsLocalRequiredTransformFailureError(err) {
		t.Fatalf("expected local required-transform marker error, got %v", err)
	}
	if strings.Contains(err.Error(), rawDetail) || err.Error() != LocalRequiredTransformFailurePublicMessage {
		t.Fatalf("error text not sanitized: %q", err.Error())
	}
	if len(resp.Body) != 0 {
		t.Fatalf("expected empty response body on failure, got %q", resp.Body)
	}
	if full.baseCalls != 0 {
		t.Fatalf("legacy InterceptStreamChunk called %d times, want 0", full.baseCalls)
	}
	if full.gotSkip != "skip-me" {
		t.Fatalf("skipPluginID passed to host = %q, want trimmed skip-me", full.gotSkip)
	}

	baseOnly := &reqStreamTestBaseOnlyHost{}
	_, errMissing := interceptStreamChunkRequired(context.Background(), baseOnly, pluginapi.StreamChunkInterceptRequest{Body: []byte("input")}, "")
	if errMissing == nil || !IsLocalRequiredTransformFailureError(errMissing) {
		t.Fatalf("expected explicit marker error for host lacking required interface, got %v", errMissing)
	}
	if baseOnly.baseCalls != 0 {
		t.Fatalf("lacking-interface host fell back to legacy InterceptStreamChunk %d times", baseOnly.baseCalls)
	}
	_, errNilHost := interceptStreamChunkRequired(context.Background(), nil, pluginapi.StreamChunkInterceptRequest{}, "")
	if errNilHost == nil || !IsLocalRequiredTransformFailureError(errNilHost) {
		t.Fatalf("nil host must fail explicitly with marker error, got %v", errNilHost)
	}
}

func TestWithStreamChunkRequiredBudget_ExplicitRoundTripAndNoAutomaticFill(t *testing.T) {
	if _, _, _, ok := StreamChunkRequiredBudget(context.Background()); ok {
		t.Fatal("plain context unexpectedly has stream required budget attached")
	}

	testTimeout := 37 * time.Millisecond
	ctx := WithStreamChunkRequiredBudget(context.Background(), testTimeout, 3, 11)
	gotTimeout, gotRec, gotGlobal, ok := StreamChunkRequiredBudget(ctx)
	if !ok || gotTimeout != testTimeout || gotRec != 3 || gotGlobal != 11 {
		t.Fatalf("budget round trip = (%v, %d, %d, %v), want (%v, 3, 11, true)", gotTimeout, gotRec, gotGlobal, ok, testTimeout)
	}

	// Unbudgeted ctx passed to required interceptor: host receives ctx with NO automatic budget fill.
	sawBudget := true
	fullNoBudget := &reqStreamTestFullHost{
		fn: func(ctx context.Context, _ pluginapi.StreamChunkInterceptRequest, _ string) (pluginapi.StreamChunkInterceptResponse, error) {
			_, _, _, sawBudget = StreamChunkRequiredBudget(ctx)
			return pluginapi.StreamChunkInterceptResponse{}, errors.New("budget missing must surface as error from host")
		},
	}
	_, errNoBudget := interceptStreamChunkRequired(context.Background(), fullNoBudget, pluginapi.StreamChunkInterceptRequest{Body: []byte("in")}, "")
	if sawBudget {
		t.Fatal("interceptStreamChunkRequired automatically attached a live interceptor budget")
	}
	if errNoBudget == nil || !IsLocalRequiredTransformFailureError(errNoBudget) {
		t.Fatalf("expected marker error when host rejects missing budget, got %v", errNoBudget)
	}

	// Explicit injection path (the only allowed use of placeholder constants: explicit test injection).
	explicitCtx := WithStreamChunkRequiredBudget(context.Background(), unsizedPlaceholderWSRequiredCallTimeout, unsizedPlaceholderWSRequiredRecordCap, unsizedPlaceholderWSRequiredGlobalCap)
	sawExplicit := false
	fullExplicit := &reqStreamTestFullHost{
		fn: func(ctx context.Context, _ pluginapi.StreamChunkInterceptRequest, _ string) (pluginapi.StreamChunkInterceptResponse, error) {
			d, rc, gc, okB := StreamChunkRequiredBudget(ctx)
			sawExplicit = okB && d == unsizedPlaceholderWSRequiredCallTimeout && rc == unsizedPlaceholderWSRequiredRecordCap && gc == unsizedPlaceholderWSRequiredGlobalCap
			return pluginapi.StreamChunkInterceptResponse{Body: []byte("ok")}, nil
		},
	}
	respExp, errExp := interceptStreamChunkRequired(explicitCtx, fullExplicit, pluginapi.StreamChunkInterceptRequest{Body: []byte("in")}, "")
	if errExp != nil || !sawExplicit || string(respExp.Body) != "ok" {
		t.Fatalf("explicit test budget injection failed: err=%v sawExplicit=%v", errExp, sawExplicit)
	}
}
