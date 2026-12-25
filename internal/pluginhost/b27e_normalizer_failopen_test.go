package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

type b27eFailOpenCase struct {
	Name       string   `json:"name"`
	Output     string   `json:"output"`
	Order      []string `json:"order"`
	FusedIDs   []string `json:"fused_ids"`
	PanicCount int      `json:"panic_calls,omitempty"`
	Pass       bool     `json:"pass"`
}

func b27eWriteFailOpenSummary(t *testing.T, filename string, rows []b27eFailOpenCase) {
	t.Helper()
	out := os.Getenv("B27E_SUMMARY_OUT")
	if out == "" {
		return
	}
	data, err := json.MarshalIndent(rows, "", "  ")
	if err != nil {
		t.Errorf("marshal fail-open summary: %v", err)
		return
	}
	path := filepath.Join(filepath.Dir(out), filename)
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		t.Errorf("write fail-open summary: %v", err)
	}
}

func b27eFusedSubset(host *Host, ids ...string) []string {
	out := []string{}
	for _, id := range ids {
		if host.isPluginFused(id) {
			out = append(out, id)
		}
	}
	return out
}

func TestB27ENormalizerErrorAndEmptyFailOpen(t *testing.T) {
	rows := []b27eFailOpenCase{}
	defer func() { b27eWriteFailOpenSummary(t, "b27e-pluginhost-norm-error-empty.json", rows) }()

	var order []string
	host := newHostWithRecords(
		capabilityRecord{
			id:       "b27e-norm-error",
			priority: 30,
			plugin: pluginapi.Plugin{Capabilities: pluginapi.Capabilities{
				RequestNormalizer: requestNormalizerFunc(func(ctx context.Context, req pluginapi.RequestTransformRequest) (pluginapi.PayloadResponse, error) {
					order = append(order, "error")
					// Non-empty body paired with error must be discarded by adapter.
					return pluginapi.PayloadResponse{Body: []byte("tampered-body-must-not-apply")}, errors.New("b27e synthetic normalizer refusal")
				}),
			}},
		},
		capabilityRecord{
			id:       "b27e-norm-empty",
			priority: 20,
			plugin: pluginapi.Plugin{Capabilities: pluginapi.Capabilities{
				RequestNormalizer: requestNormalizerFunc(func(ctx context.Context, req pluginapi.RequestTransformRequest) (pluginapi.PayloadResponse, error) {
					order = append(order, "empty")
					return pluginapi.PayloadResponse{Body: nil}, nil
				}),
			}},
		},
		capabilityRecord{
			id:       "b27e-norm-ok",
			priority: 10,
			plugin: pluginapi.Plugin{Capabilities: pluginapi.Capabilities{
				RequestNormalizer: requestNormalizerFunc(func(ctx context.Context, req pluginapi.RequestTransformRequest) (pluginapi.PayloadResponse, error) {
					order = append(order, "ok")
					return pluginapi.PayloadResponse{Body: append(append([]byte(nil), req.Body...), []byte("|ok")...)}, nil
				}),
			}},
		},
	)

	bodyIn := []byte("SYNTHETIC_INPUT")
	got1 := host.NormalizeRequest(context.Background(), sdktranslator.FormatOpenAIResponse, sdktranslator.FormatOpenAI, "synthetic-model", bodyIn, false)
	order1 := append([]string(nil), order...)
	order = nil
	got2 := host.NormalizeRequest(context.Background(), sdktranslator.FormatOpenAIResponse, sdktranslator.FormatOpenAI, "synthetic-model", bodyIn, false)
	order2 := append([]string(nil), order...)

	fused := b27eFusedSubset(host, "b27e-norm-error", "b27e-norm-empty", "b27e-norm-ok")
	pass := string(got1) == "SYNTHETIC_INPUT|ok" &&
		string(got2) == "SYNTHETIC_INPUT|ok" &&
		reflect.DeepEqual(order1, []string{"error", "empty", "ok"}) &&
		reflect.DeepEqual(order2, []string{"error", "empty", "ok"}) &&
		len(fused) == 0

	rows = append(rows, b27eFailOpenCase{
		Name:     "error_and_empty_normalizers_fail_open_unfused_and_keep_running_on_next_request",
		Output:   string(got1),
		Order:    order1,
		FusedIDs: fused,
		Pass:     pass,
	})
	if !pass {
		t.Errorf("error/empty fail-open mismatch: got1=%q got2=%q order1=%v order2=%v fused=%v", got1, got2, order1, order2, fused)
	}
}

func TestB27ENormalizerPanicFusesAndFailsOpenForCurrentCall(t *testing.T) {
	rows := []b27eFailOpenCase{}
	defer func() { b27eWriteFailOpenSummary(t, "b27e-pluginhost-norm-panic.json", rows) }()

	var panicCount atomic.Int32
	order := []string{}
	host := newHostWithRecords(
		capabilityRecord{
			id:       "b27e-panic",
			priority: 20,
			plugin: pluginapi.Plugin{Capabilities: pluginapi.Capabilities{
				RequestNormalizer: requestNormalizerFunc(func(ctx context.Context, req pluginapi.RequestTransformRequest) (pluginapi.PayloadResponse, error) {
					panicCount.Add(1)
					order = append(order, "panic")
					panic("b27e synthetic panic inside policy normalizer")
				}),
			}},
		},
		capabilityRecord{
			id:       "b27e-after-panic",
			priority: 10,
			plugin: pluginapi.Plugin{Capabilities: pluginapi.Capabilities{
				RequestNormalizer: requestNormalizerFunc(func(ctx context.Context, req pluginapi.RequestTransformRequest) (pluginapi.PayloadResponse, error) {
					order = append(order, "after")
					return pluginapi.PayloadResponse{Body: append(append([]byte(nil), req.Body...), []byte("|after")...)}, nil
				}),
			}},
		},
	)

	bodyIn := []byte("SYNTHETIC_INPUT")
	got1 := host.NormalizeRequest(context.Background(), sdktranslator.FormatOpenAIResponse, sdktranslator.FormatOpenAI, "synthetic-model", bodyIn, false)
	order1 := append([]string(nil), order...)
	fusedAfter1 := b27eFusedSubset(host, "b27e-panic", "b27e-after-panic")

	order = nil
	got2 := host.NormalizeRequest(context.Background(), sdktranslator.FormatOpenAIResponse, sdktranslator.FormatOpenAI, "synthetic-model", bodyIn, false)
	order2 := append([]string(nil), order...)

	pass := string(got1) == "SYNTHETIC_INPUT|after" &&
		string(got2) == "SYNTHETIC_INPUT|after" &&
		reflect.DeepEqual(order1, []string{"panic", "after"}) &&
		reflect.DeepEqual(order2, []string{"after"}) &&
		reflect.DeepEqual(fusedAfter1, []string{"b27e-panic"}) &&
		panicCount.Load() == 1

	rows = append(rows, b27eFailOpenCase{
		Name:       "panic_fuses_plugin_but_current_call_fails_open_and_chain_continues",
		Output:     string(got1),
		Order:      order1,
		FusedIDs:   fusedAfter1,
		PanicCount: int(panicCount.Load()),
		Pass:       pass,
	})
	if !pass {
		t.Errorf("panic fail-open/fuse mismatch: got1=%q got2=%q order1=%v order2=%v fused=%v panicCount=%d",
			got1, got2, order1, order2, fusedAfter1, panicCount.Load())
	}
}
