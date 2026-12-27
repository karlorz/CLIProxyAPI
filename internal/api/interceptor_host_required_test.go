package api

import (
	"context"
	"errors"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type delegatedRequiredPrimary struct {
	fn        func(context.Context, pluginapi.StreamChunkInterceptRequest, string) (pluginapi.StreamChunkInterceptResponse, error)
	legacyHit int
}

func (p *delegatedRequiredPrimary) InterceptRequestBeforeAuth(context.Context, pluginapi.RequestInterceptRequest) pluginapi.RequestInterceptResponse {
	return pluginapi.RequestInterceptResponse{}
}

func (p *delegatedRequiredPrimary) InterceptRequestAfterAuth(context.Context, pluginapi.RequestInterceptRequest) pluginapi.RequestInterceptResponse {
	return pluginapi.RequestInterceptResponse{}
}

func (p *delegatedRequiredPrimary) InterceptResponse(context.Context, pluginapi.ResponseInterceptRequest) pluginapi.ResponseInterceptResponse {
	return pluginapi.ResponseInterceptResponse{}
}

func (p *delegatedRequiredPrimary) InterceptStreamChunk(_ context.Context, req pluginapi.StreamChunkInterceptRequest) pluginapi.StreamChunkInterceptResponse {
	p.legacyHit++
	return pluginapi.StreamChunkInterceptResponse{Body: req.Body}
}

func (p *delegatedRequiredPrimary) InterceptStreamChunkRequired(ctx context.Context, req pluginapi.StreamChunkInterceptRequest, skipPluginID string) (pluginapi.StreamChunkInterceptResponse, error) {
	return p.fn(ctx, req, skipPluginID)
}

type delegatedBaseOnlyPrimary struct {
	legacyHit int
}

func (p *delegatedBaseOnlyPrimary) InterceptRequestBeforeAuth(context.Context, pluginapi.RequestInterceptRequest) pluginapi.RequestInterceptResponse {
	return pluginapi.RequestInterceptResponse{}
}

func (p *delegatedBaseOnlyPrimary) InterceptRequestAfterAuth(context.Context, pluginapi.RequestInterceptRequest) pluginapi.RequestInterceptResponse {
	return pluginapi.RequestInterceptResponse{}
}

func (p *delegatedBaseOnlyPrimary) InterceptResponse(context.Context, pluginapi.ResponseInterceptRequest) pluginapi.ResponseInterceptResponse {
	return pluginapi.ResponseInterceptResponse{}
}

func (p *delegatedBaseOnlyPrimary) InterceptStreamChunk(_ context.Context, req pluginapi.StreamChunkInterceptRequest) pluginapi.StreamChunkInterceptResponse {
	p.legacyHit++
	return pluginapi.StreamChunkInterceptResponse{Body: req.Body}
}

func TestDelegatedInterceptorHostInterceptStreamChunkRequiredForwardsToPrimary(t *testing.T) {
	sentinel := errors.New("required primary failure")
	primary := &delegatedRequiredPrimary{
		fn: func(_ context.Context, req pluginapi.StreamChunkInterceptRequest, skip string) (pluginapi.StreamChunkInterceptResponse, error) {
			if string(req.Body) != "in-body" || skip != "skip-id" {
				t.Errorf("unexpected forward args body=%q skip=%q", req.Body, skip)
			}
			return pluginapi.StreamChunkInterceptResponse{}, sentinel
		},
	}
	// pluginHost deliberately nil: method must never touch internal pluginHost.
	h := &delegatedInterceptorHost{primary: primary, pluginHost: nil}
	_, err := h.InterceptStreamChunkRequired(context.Background(), pluginapi.StreamChunkInterceptRequest{Body: []byte("in-body")}, "skip-id")
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want sentinel passthrough", err)
	}
	if primary.legacyHit != 0 {
		t.Fatalf("legacy InterceptStreamChunk called %d times", primary.legacyHit)
	}
}

func TestDelegatedInterceptorHostInterceptStreamChunkRequiredUnsupportedPrimaryNoFallback(t *testing.T) {
	baseOnly := &delegatedBaseOnlyPrimary{}
	h := &delegatedInterceptorHost{primary: baseOnly, pluginHost: nil}
	resp, err := h.InterceptStreamChunkRequired(context.Background(), pluginapi.StreamChunkInterceptRequest{Body: []byte("orig")}, "")
	if err == nil {
		t.Fatal("expected error when primary lacks InterceptStreamChunkRequired")
	}
	if len(resp.Body) != 0 {
		t.Fatalf("non-empty response body on unsupported primary: %q", resp.Body)
	}
	if baseOnly.legacyHit != 0 {
		t.Fatalf("fallback invoked legacy InterceptStreamChunk %d times", baseOnly.legacyHit)
	}

	hNil := &delegatedInterceptorHost{primary: nil, pluginHost: nil}
	if _, errNil := hNil.InterceptStreamChunkRequired(context.Background(), pluginapi.StreamChunkInterceptRequest{}, ""); errNil == nil {
		t.Fatal("expected error for nil primary")
	}
}
