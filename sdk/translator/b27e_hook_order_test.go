package translator_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

type b27eHookSummaryCase struct {
	Name      string   `json:"name"`
	Events    []string `json:"events"`
	OutFormat string   `json:"out_format"`
	NormInOut bool     `json:"norm_key_in_body"`
	TransIn   bool     `json:"trans_key_in_body"`
	NativeIn  bool     `json:"native_key_in_body"`
	ErrSet    bool     `json:"err_set"`
	Pass      bool     `json:"pass"`
}

type b27eStubHooks struct {
	normActive  bool
	transActive bool
	transOK     bool
	normCalls   int
	transCalls  int
	events      *[]string
}

func (s *b27eStubHooks) addEvent(e string) {
	if s.events != nil {
		*s.events = append(*s.events, e)
	}
}

func b27eSetFlag(raw []byte, key string, val bool) []byte {
	m := map[string]any{}
	_ = json.Unmarshal(raw, &m)
	m[key] = val
	b, err := json.Marshal(m)
	if err != nil {
		return raw
	}
	return b
}

func (s *b27eStubHooks) NormalizeRequest(ctx context.Context, from, to sdktranslator.Format, model string, body []byte, stream bool) []byte {
	s.normCalls++
	s.addEvent("norm")
	return b27eSetFlag(body, "b27e_norm", true)
}

func (s *b27eStubHooks) TranslateRequest(ctx context.Context, from, to sdktranslator.Format, model string, body []byte, stream bool) ([]byte, bool) {
	s.transCalls++
	s.addEvent("trans")
	if !s.transOK {
		return nil, false
	}
	return b27eSetFlag(body, "b27e_trans", true), true
}

func (s *b27eStubHooks) NormalizeResponseBefore(ctx context.Context, from, to sdktranslator.Format, model string, originalRequestRawJSON, requestRawJSON, body []byte, stream bool) []byte {
	return body
}

func (s *b27eStubHooks) TranslateResponse(ctx context.Context, from, to sdktranslator.Format, model string, originalRequestRawJSON, requestRawJSON, body []byte, stream bool) ([]byte, bool) {
	return nil, false
}

func (s *b27eStubHooks) NormalizeResponseAfter(ctx context.Context, from, to sdktranslator.Format, model string, originalRequestRawJSON, requestRawJSON, body []byte, stream bool) []byte {
	return body
}

func (s *b27eStubHooks) HasActiveRequestNormalizer() bool {
	return s.normActive
}

func (s *b27eStubHooks) HasActiveRequestTranslator() bool {
	return s.transActive
}

func TestB27ETranslatorHookOrder(t *testing.T) {
	var results []b27eHookSummaryCase
	defer func() {
		out := os.Getenv("B27E_SUMMARY_OUT")
		if out == "" {
			return
		}
		data, err := json.MarshalIndent(results, "", "  ")
		if err != nil {
			t.Errorf("marshal hook summary: %v", err)
			return
		}
		path := filepath.Join(filepath.Dir(out), "b27e-translator-hooks-summary.json")
		if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
			t.Errorf("write hook summary: %v", err)
		}
	}()

	from := sdktranslator.Format("b27e-src")
	to := sdktranslator.Format("b27e-dst")
	inputBody := []byte(`{"model":"synthetic-model","tag":"orig"}`)
	ctx := context.Background()

	type spec struct {
		name          string
		native        bool
		normActive    bool
		transActive   bool
		transOK       bool
		wantEvents    []string
		wantNorm      bool
		wantTrans     bool
		wantNative    bool
		wantByteEqual bool
	}
	specs := []spec{
		{
			name:        "native_route_runs_native_then_norm_never_translate_hook",
			native:      true,
			normActive:  true,
			transActive: true,
			transOK:     true,
			wantEvents:  []string{"native", "norm"}, wantNorm: true, wantTrans: false, wantNative: true,
		},
		{
			name:   "native_route_norm_inactive_never_translate_hook",
			native: true, normActive: false, transActive: true, transOK: true,
			wantEvents: []string{"native"}, wantNorm: false, wantTrans: false, wantNative: true,
		},
		{
			name:   "non_native_runs_norm_then_translate",
			native: false, normActive: true, transActive: true, transOK: true,
			wantEvents: []string{"norm", "trans"}, wantNorm: true, wantTrans: true, wantNative: false,
		},
		{
			name:   "non_native_translate_refusal_keeps_normalized_source_body_with_target_format",
			native: false, normActive: true, transActive: true, transOK: false,
			wantEvents: []string{"norm", "trans"}, wantNorm: true, wantTrans: false, wantNative: false,
		},
		{
			name:   "non_native_norm_inactive_runs_translate_only",
			native: false, normActive: false, transActive: true, transOK: true,
			wantEvents: []string{"trans"}, wantNorm: false, wantTrans: true, wantNative: false,
		},
		{
			name:   "non_native_both_inactive_source_body_unchanged",
			native: false, normActive: false, transActive: false, transOK: true,
			wantEvents: []string{}, wantNorm: false, wantTrans: false, wantNative: false, wantByteEqual: true,
		},
	}

	for _, sp := range specs {
		t.Run(sp.name, func(t *testing.T) {
			r := sdktranslator.NewRegistry()
			events := []string{}
			if sp.native {
				r.Register(from, to, func(model string, rawJSON []byte, stream bool) ([]byte, error) {
					events = append(events, "native")
					return b27eSetFlag(rawJSON, "b27e_native", true), nil
				}, sdktranslator.ResponseTransform{})
			}
			hooks := &b27eStubHooks{
				normActive:  sp.normActive,
				transActive: sp.transActive,
				transOK:     sp.transOK,
				events:      &events,
			}
			r.SetPluginHooks(hooks)

			out := r.TranslateRequestEnvelope(ctx, from, to, sdktranslator.RequestEnvelope{
				Format: from,
				Model:  "synthetic-model",
				Stream: false,
				Body:   append([]byte(nil), inputBody...),
			})

			bodyMap := map[string]any{}
			_ = json.Unmarshal(out.Body, &bodyMap)
			_, hasNorm := bodyMap["b27e_norm"]
			_, hasTrans := bodyMap["b27e_trans"]
			_, hasNative := bodyMap["b27e_native"]
			byteEqual := string(out.Body) == string(inputBody)

			wantEvents := sp.wantEvents
			if wantEvents == nil {
				wantEvents = []string{}
			}
			pass := reflect.DeepEqual(events, wantEvents) &&
				out.Format == to &&
				out.Err == nil &&
				hasNorm == sp.wantNorm &&
				hasTrans == sp.wantTrans &&
				hasNative == sp.wantNative &&
				byteEqual == sp.wantByteEqual

			results = append(results, b27eHookSummaryCase{
				Name: sp.name, Events: append([]string(nil), events...), OutFormat: out.Format.String(),
				NormInOut: hasNorm, TransIn: hasTrans, NativeIn: hasNative, ErrSet: out.Err != nil, Pass: pass,
			})
			if !pass {
				t.Errorf("hook order mismatch: name=%s events=%v want=%v format=%s err=%v body=%s",
					sp.name, events, wantEvents, out.Format.String(), out.Err, string(out.Body))
			}
		})
	}
}
