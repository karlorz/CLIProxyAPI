package executor_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	executor "github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
	_ "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator/builtin"
)

const (
	b27eTempModel   = "synthetic-temp-model"
	b27eSchemaModel = "synthetic-schema-model"
)

var b27eAnchorSchema = map[string]any{
	"type":                 "object",
	"properties":           map[string]any{"ok": map[string]any{"type": "boolean"}},
	"required":             []any{"ok"},
	"additionalProperties": false,
}

type b27eFixture struct {
	ID                     string         `json:"id"`
	Namespace              string         `json:"namespace"`
	Tool                   map[string]any `json:"tool"`
	SourceParamPath        string         `json:"source_param_path"`
	ExpectPresentResponses bool           `json:"expect_present_responses"`
	ExpectPresentChat      bool           `json:"expect_present_chat"`
	Notes                  string         `json:"notes"`
}

type b27eTempCaseResult struct {
	RuleConfig       string `json:"rule_config"`
	TrafficShape     string `json:"traffic_shape"`
	SourceFormat     string `json:"source_format"`
	Stream           bool   `json:"stream"`
	InputTempPresent bool   `json:"input_temp_present"`
	BaselineTempWire bool   `json:"baseline_temp_on_wire"`
	ExpectedTempWire bool   `json:"expected_temp_on_wire"`
	WireTempPresent  bool   `json:"wire_temp_present"`
	WireTempValue    any    `json:"wire_temp_value,omitempty"`
	UpstreamDelta    int    `json:"upstream_requests"`
	UpstreamPath     string `json:"upstream_path"`
	ExecutorErr      string `json:"executor_err,omitempty"`
	StatusCode       int    `json:"status_code"`
	Pass             bool   `json:"pass"`
}

type b27eSchemaCaseResult struct {
	FixtureID           string   `json:"fixture_id"`
	Lane                string   `json:"lane"`
	SourceFormat        string   `json:"source_format"`
	Stream              bool     `json:"stream"`
	ExpectedPresent     bool     `json:"expected_tool_present"`
	WireToolPresent     bool     `json:"wire_tool_present"`
	WireToolName        string   `json:"wire_tool_name,omitempty"`
	ExpectedWireName    string   `json:"expected_wire_name"`
	WireToolCount       int      `json:"wire_tool_count"`
	SourceParamKey      string   `json:"source_param_key"`
	SourceRootKeys      []string `json:"source_schema_root_keys"`
	SourceRootType      string   `json:"source_root_type,omitempty"`
	SourceHasRootType   bool     `json:"source_has_root_type"`
	OneOfBranches       int      `json:"one_of_branches"`
	AnyOfBranches       int      `json:"any_of_branches"`
	AllOfBranches       int      `json:"all_of_branches"`
	HasEnum             bool     `json:"has_enum"`
	HasConst            bool     `json:"has_const"`
	HasNot              bool     `json:"has_not"`
	SourceSchemaSHA256  string   `json:"source_schema_sha256"`
	WireSchemaSHA256    string   `json:"wire_schema_sha256,omitempty"`
	ParametersDeepEqual bool     `json:"parameters_deep_equal"`
	SourceStrictPresent bool     `json:"source_strict_present"`
	WireStrictPresent   bool     `json:"wire_strict_present"`
	WireStrictValue     any      `json:"wire_strict_value,omitempty"`
	AnchorPresent       bool     `json:"anchor_present"`
	AnchorEqual         bool     `json:"anchor_unchanged"`
	UpstreamDelta       int      `json:"upstream_requests"`
	ExecutorErr         string   `json:"executor_err,omitempty"`
	Pass                bool     `json:"pass"`
}

type b27eRelaxationRow struct {
	ArgsLabel        string `json:"args_label"`
	OriginalAccepted bool   `json:"original_accepted"`
	StrippedAccepted bool   `json:"stripped_accepted"`
}

type b27eRelaxationResult struct {
	Keyword          string              `json:"keyword_removed"`
	ChangedAcceptSet bool                `json:"changed_accepted_set"`
	Rows             []b27eRelaxationRow `json:"rows"`
	Pass             bool                `json:"pass"`
}

type b27eErrorPropResult struct {
	Case          string `json:"case"`
	Stream        bool   `json:"stream"`
	SourceFormat  string `json:"source_format"`
	StatusCode    int    `json:"status_code"`
	UpstreamDelta int    `json:"upstream_requests"`
	GotError      bool   `json:"got_error"`
	Pass          bool   `json:"pass"`
}

type b27eMalformedResult struct {
	Case            string `json:"case"`
	ExecutorErr     string `json:"executor_err,omitempty"`
	GotError        bool   `json:"got_error"`
	UpstreamDelta   int    `json:"upstream_requests"`
	UpstreamDeltaOK bool   `json:"upstream_delta_consistent"`
	Pass            bool   `json:"pass"`
}

type b27eSummary struct {
	WikiRef                   string                 `json:"wiki_ref"`
	WikiSHA256                string                 `json:"wiki_sha256"`
	Scope                     string                 `json:"scope"`
	TemperatureCases          []b27eTempCaseResult   `json:"temperature_cases"`
	SchemaCases               []b27eSchemaCaseResult `json:"schema_cases"`
	RelaxationCounterexamples []b27eRelaxationResult `json:"relaxation_counterexamples"`
	ErrorPropagation          []b27eErrorPropResult  `json:"error_propagation"`
	MalformedInputs           []b27eMalformedResult  `json:"malformed_inputs"`
}

func b27eWriteSummaryFile(t *testing.T, name string, v any) {
	t.Helper()
	out := os.Getenv("B27E_SUMMARY_OUT")
	if out == "" {
		return
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Errorf("marshal summary %s: %v", name, err)
		return
	}
	path := filepath.Join(filepath.Dir(out), name)
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		t.Errorf("write summary %s: %v", path, err)
	}
}

func b27eCanonicalSHA(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

type b27eFakeUpstream struct {
	mu         sync.Mutex
	wireBodies [][]byte
	paths      []string
	forceCode  int
	model      string
}

func (u *b27eFakeUpstream) count() (int, []byte, string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	n := len(u.wireBodies)
	var last []byte
	if n > 0 {
		last = append([]byte(nil), u.wireBodies[n-1]...)
	}
	p := ""
	if len(u.paths) > 0 {
		p = u.paths[len(u.paths)-1]
	}
	return n, last, p
}

func (u *b27eFakeUpstream) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read error", http.StatusBadRequest)
			return
		}
		u.mu.Lock()
		u.wireBodies = append(u.wireBodies, append([]byte(nil), body...))
		u.paths = append(u.paths, r.URL.Path)
		force := u.forceCode
		u.mu.Unlock()

		w.Header().Set("X-Request-Id", "req_b27e_offline")
		if force != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(force)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{
					"message": "SYNTHETIC upstream validation rejection",
					"type":    "invalid_request_error",
				},
			})
			return
		}

		var doc map[string]any
		_ = json.Unmarshal(body, &doc)
		isStream, _ := doc["stream"].(bool)
		if isStream {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusOK)
			frames := []string{
				`data: {"id":"chatcmpl-b27e","object":"chat.completion.chunk","created":1700000000,"model":"` + u.model + `","choices":[{"index":0,"delta":{"role":"assistant","content":"OK"},"finish_reason":null}]}` + "\n\n",
				`data: {"id":"chatcmpl-b27e","object":"chat.completion.chunk","created":1700000000,"model":"` + u.model + `","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":1,"total_tokens":6}}` + "\n\n",
				"data: [DONE]\n\n",
			}
			for _, f := range frames {
				_, _ = io.WriteString(w, f)
			}
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"id":"chatcmpl-b27e","object":"chat.completion","created":1700000000,"model":"`+u.model+`","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":1,"total_tokens":6}}`)
	})
}

type b27eExecResult struct {
	Err          error
	StatusCode   int
	UpstreamN    int
	WireBody     []byte
	WirePath     string
	RespPayload  []byte
	StreamChunks int
	StreamErr    bool
	StreamJoined string
}

func b27eRunExecutor(t *testing.T, cfg *config.Config, model string, payload []byte, src sdktranslator.Format, stream bool, forceCode int) b27eExecResult {
	t.Helper()
	up := &b27eFakeUpstream{forceCode: forceCode, model: model}
	srv := httptest.NewServer(up.handler())
	defer srv.Close()

	ex := executor.NewOpenAICompatExecutor("openai-compat", cfg)
	auth := &cliproxyauth.Auth{
		ID:       "b27e-offline-auth",
		Provider: "openai-compat",
		Metadata: map[string]any{},
		Attributes: map[string]string{
			"base_url": srv.URL,
			"api_key":  "synthetic-b27e-key",
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	req := cliproxyexecutor.Request{Model: model, Payload: payload, Format: src}
	opts := cliproxyexecutor.Options{
		SourceFormat:    src,
		Stream:          stream,
		OriginalRequest: payload,
		Headers:         http.Header{},
	}

	out := b27eExecResult{StatusCode: http.StatusOK}
	if !stream {
		resp, err := ex.Execute(ctx, auth, req, opts)
		out.Err = err
		if err != nil {
			if se, ok := err.(interface{ StatusCode() int }); ok {
				out.StatusCode = se.StatusCode()
			} else {
				out.StatusCode = -1
			}
		} else {
			out.RespPayload = append([]byte(nil), resp.Payload...)
		}
	} else {
		res, err := ex.ExecuteStream(ctx, auth, req, opts)
		out.Err = err
		if err != nil {
			if se, ok := err.(interface{ StatusCode() int }); ok {
				out.StatusCode = se.StatusCode()
			} else {
				out.StatusCode = -1
			}
		} else if res != nil {
			var sb strings.Builder
			loop := true
			for loop {
				select {
				case ch, ok := <-res.Chunks:
					if !ok {
						loop = false
						continue
					}
					if ch.Err != nil {
						out.StreamErr = true
						if out.Err == nil {
							out.Err = ch.Err
							if se, ok := ch.Err.(interface{ StatusCode() int }); ok {
								out.StatusCode = se.StatusCode()
							}
						}
					}
					if len(ch.Payload) > 0 {
						out.StreamChunks++
						sb.Write(ch.Payload)
					}
				case <-ctx.Done():
					out.Err = ctx.Err()
					loop = false
				}
			}
			out.StreamJoined = sb.String()
		}
	}
	n, wb, wp := up.count()
	out.UpstreamN = n
	out.WireBody = wb
	out.WirePath = wp
	return out
}

func b27eDecodeMap(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Errorf("expected JSON object on wire: %v", err)
		return map[string]any{}
	}
	return m
}

func b27eBuildChatPayload(model string, temperature any, withTemp bool, stream bool, tools []map[string]any) []byte {
	m := map[string]any{
		"model": model,
		"messages": []any{
			map[string]any{"role": "user", "content": "SYNTHETIC user prompt"},
		},
		"max_tokens": 16,
		"stream":     stream,
	}
	if withTemp {
		m["temperature"] = temperature
	}
	if tools != nil {
		m["tools"] = tools
	}
	b, _ := json.Marshal(m)
	return b
}

func b27eBuildResponsesPayload(model string, temperature any, withTemp bool, stream bool, topTools []map[string]any, additionalTools []map[string]any) []byte {
	input := []any{
		map[string]any{
			"type": "message",
			"role": "user",
			"content": []any{
				map[string]any{"type": "input_text", "text": "SYNTHETIC user prompt"},
			},
		},
	}
	if additionalTools != nil {
		input = append(input, map[string]any{"type": "additional_tools", "tools": additionalTools})
	}
	m := map[string]any{
		"model":             model,
		"input":             input,
		"max_output_tokens": 16,
		"stream":            stream,
	}
	if withTemp {
		m["temperature"] = temperature
	}
	if topTools != nil {
		m["tools"] = topTools
	}
	b, _ := json.Marshal(m)
	return b
}

func b27eNormalizeFromProto(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "openai-response", "openai-responses", "response":
		return "responses"
	default:
		return strings.ToLower(strings.TrimSpace(s))
	}
}

func b27eSelectorExpectedMatch(sel config.PayloadModelRule, model, targetProto, fromProto string) bool {
	if sel.Name == "" {
		return false
	}
	nameOK := sel.Name == model || sel.Name == "*"
	if !nameOK {
		return false
	}
	ep := strings.TrimSpace(sel.Protocol)
	if ep != "" && !strings.EqualFold(ep, targetProto) {
		return false
	}
	if fp := b27eNormalizeFromProto(sel.FromProtocol); fp != "" {
		if fp != b27eNormalizeFromProto(fromProto) {
			return false
		}
	}
	return true
}

func b27eExpectedTempOnWire(cfg *config.Config, src sdktranslator.Format, model string, inputTempPresent bool) bool {
	// Native translator baseline: Chat->Chat passes temperature through;
	// Responses->Chat native translator on b01badd77 does not copy temperature.
	wireTemp := inputTempPresent
	if src != sdktranslator.FormatOpenAI {
		wireTemp = false
	}
	targetProto := "openai"
	fromProto := src.String()
	for _, ov := range cfg.Payload.Override {
		for _, sel := range ov.Models {
			if b27eSelectorExpectedMatch(sel, model, targetProto, fromProto) {
				if _, ok := ov.Params["temperature"]; ok {
					wireTemp = true
				}
			}
		}
	}
	for _, fl := range cfg.Payload.Filter {
		for _, sel := range fl.Models {
			if b27eSelectorExpectedMatch(sel, model, targetProto, fromProto) {
				for _, p := range fl.Params {
					if p == "temperature" {
						wireTemp = false
					}
				}
			}
		}
	}
	return wireTemp
}

func TestB27EOpenAICompatFinalWire(t *testing.T) {
	sum := b27eSummary{
		WikiRef:    "projects/orca/work/2026-12-25-gateway-ops/cpa-openai-compat-temperature-schema-plugin-2026-12-25.md",
		WikiSHA256: "11d515e0fd7314df1ce65bfdad40cbec7f64bb40e57266d7db5d52adc6fadb32",
		Scope:      "Offline fake-upstream final-wire + isolated hook tests; no PR, no deploy, no live inference, no credential use",
	}
	defer func() {
		b27eWriteSummaryFile(t, "b27e-fakewire-summary.json", sum)
	}()

	type ruleSpec struct {
		name string
		cfg  *config.Config
	}
	targetModel := []config.PayloadModelRule{{Name: b27eTempModel, Protocol: "openai", FromProtocol: "openai"}}
	respSel := []config.PayloadModelRule{{Name: b27eTempModel, Protocol: "openai", FromProtocol: "responses"}}
	bothSel := []config.PayloadModelRule{{Name: b27eTempModel, Protocol: "openai"}}

	ruleSpecs := []ruleSpec{
		{"baseline_no_payload_rules", &config.Config{}},
		{
			"proposal_from_openai_filter",
			&config.Config{Payload: config.PayloadConfig{Filter: []config.PayloadFilterRule{{
				Models: targetModel, Params: []string{"temperature"},
			}}}},
		},
		{
			"from_responses_filter",
			&config.Config{Payload: config.PayloadConfig{Filter: []config.PayloadFilterRule{{
				Models: respSel, Params: []string{"temperature"},
			}}}},
		},
		{
			"from_openai_response_alias_filter",
			&config.Config{Payload: config.PayloadConfig{Filter: []config.PayloadFilterRule{{
				Models: []config.PayloadModelRule{{Name: b27eTempModel, Protocol: "openai", FromProtocol: "openai-response"}}, Params: []string{"temperature"},
			}}}},
		},
		{
			"from_omitted_matches_both_sources",
			&config.Config{Payload: config.PayloadConfig{Filter: []config.PayloadFilterRule{{
				Models: bothSel, Params: []string{"temperature"},
			}}}},
		},
		{
			"unrelated_model_selector_keeps_temp",
			&config.Config{Payload: config.PayloadConfig{Filter: []config.PayloadFilterRule{{
				Models: []config.PayloadModelRule{{Name: "other-unrelated-model", Protocol: "openai", FromProtocol: "openai"}}, Params: []string{"temperature"},
			}}}},
		},
		{
			"protocol_responses_does_not_match_openai_target",
			&config.Config{Payload: config.PayloadConfig{Filter: []config.PayloadFilterRule{{
				Models: []config.PayloadModelRule{{Name: b27eTempModel, Protocol: "responses", FromProtocol: "openai"}}, Params: []string{"temperature"},
			}}}},
		},
		{
			"override_temp1_only",
			&config.Config{Payload: config.PayloadConfig{Override: []config.PayloadRule{{
				Models: bothSel, Params: map[string]any{"temperature": 1},
			}}}},
		},
		{
			"override_temp1_then_filter_removes",
			&config.Config{Payload: config.PayloadConfig{
				Override: []config.PayloadRule{{Models: bothSel, Params: map[string]any{"temperature": 1}}},
				Filter:   []config.PayloadFilterRule{{Models: bothSel, Params: []string{"temperature"}}},
			}},
		},
	}

	type shapeSpec struct {
		name    string
		src     sdktranslator.Format
		stream  bool
		withTmp bool
	}
	shapes := []shapeSpec{
		{"chat_nonstream_temp07", sdktranslator.FormatOpenAI, false, true},
		{"chat_stream_temp07", sdktranslator.FormatOpenAI, true, true},
		{"responses_nonstream_temp07", sdktranslator.FormatOpenAIResponse, false, true},
		{"responses_stream_temp07", sdktranslator.FormatOpenAIResponse, true, true},
		{"chat_nonstream_no_temp", sdktranslator.FormatOpenAI, false, false},
		{"responses_nonstream_no_temp", sdktranslator.FormatOpenAIResponse, false, false},
	}

	t.Run("temperature", func(t *testing.T) {
		for _, rs := range ruleSpecs {
			t.Run(rs.name, func(t *testing.T) {
				for _, sh := range shapes {
					t.Run(sh.name, func(t *testing.T) {
						var payload []byte
						if sh.src == sdktranslator.FormatOpenAI {
							payload = b27eBuildChatPayload(b27eTempModel, 0.7, sh.withTmp, sh.stream, nil)
						} else {
							payload = b27eBuildResponsesPayload(b27eTempModel, 0.7, sh.withTmp, sh.stream, nil, nil)
						}
						res := b27eRunExecutor(t, rs.cfg, b27eTempModel, payload, sh.src, sh.stream, 0)
						resRow := b27eTempCaseResult{
							RuleConfig:       rs.name,
							TrafficShape:     sh.name,
							SourceFormat:     sh.src.String(),
							Stream:           sh.stream,
							InputTempPresent: sh.withTmp,
							ExpectedTempWire: b27eExpectedTempOnWire(rs.cfg, sh.src, b27eTempModel, sh.withTmp),
							UpstreamDelta:    res.UpstreamN,
							UpstreamPath:     res.WirePath,
							StatusCode:       res.StatusCode,
						}
						if res.Err != nil {
							resRow.ExecutorErr = res.Err.Error()
						}
						if len(res.WireBody) > 0 {
							wm := b27eDecodeMap(t, res.WireBody)
							tv, exists := wm["temperature"]
							resRow.WireTempPresent = exists
							resRow.WireTempValue = tv
						}
						if rs.name == "baseline_no_payload_rules" {
							resRow.BaselineTempWire = resRow.WireTempPresent
						} else {
							for _, prev := range sum.TemperatureCases {
								if prev.RuleConfig == "baseline_no_payload_rules" && prev.TrafficShape == sh.name {
									resRow.BaselineTempWire = prev.WireTempPresent
								}
							}
						}
						ok := res.Err == nil && res.UpstreamN == 1 && res.WirePath == "/chat/completions" &&
							resRow.WireTempPresent == resRow.ExpectedTempWire
						if resRow.WireTempPresent && rs.name != "override_temp1_only" {
							// Preserve 0.7 temperature value check where expected present.
							if f, isNum := resRow.WireTempValue.(float64); isNum && f != 0.7 {
								ok = false
							}
						}
						if rs.name == "override_temp1_only" && resRow.WireTempPresent {
							if f, isNum := resRow.WireTempValue.(float64); !isNum || f != 1.0 {
								ok = false
							}
						}
						resRow.Pass = ok
						sum.TemperatureCases = append(sum.TemperatureCases, resRow)
						if !ok {
							t.Errorf("temperature final-wire mismatch: cfg=%s shape=%s expectedTemp=%v gotTemp=%v tempVal=%v upstream=%d err=%v",
								rs.name, sh.name, resRow.ExpectedTempWire, resRow.WireTempPresent, resRow.WireTempValue, res.UpstreamN, res.Err)
						}
					})
				}
			})
		}
	})

	fixtureDir := filepath.Join("testdata", "b27e")
	entries, err := os.ReadDir(fixtureDir)
	if err != nil {
		t.Fatalf("read fixture dir: %v", err)
	}
	anchorToolResp := map[string]any{
		"type":        "function",
		"name":        "synthetic_anchor_control",
		"description": "SYNTHETIC anchor tool",
		"parameters":  b27eAnchorSchema,
	}
	anchorToolChat := map[string]any{
		"type": "function",
		"function": map[string]any{
			"name":        "synthetic_anchor_control",
			"description": "SYNTHETIC anchor tool",
			"parameters":  b27eAnchorSchema,
		},
	}

	t.Run("schema_fixtures", func(t *testing.T) {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(fixtureDir, entry.Name()))
			if err != nil {
				t.Errorf("read fixture %s: %v", entry.Name(), err)
				continue
			}
			var fx b27eFixture
			if err := json.Unmarshal(raw, &fx); err != nil {
				t.Errorf("parse fixture %s: %v", entry.Name(), err)
				continue
			}
			paramKey := fx.SourceParamPath
			if paramKey == "" {
				paramKey = "parameters"
			}
			srcParams, ok := fx.Tool[paramKey]
			if !ok {
				t.Errorf("fixture %s missing param key %s", fx.ID, paramKey)
				continue
			}
			t.Run(fx.ID, func(t *testing.T) {
				type laneSpec struct {
					lane   string
					src    sdktranslator.Format
					stream bool
				}
				lanes := []laneSpec{
					{"chat_nonstream", sdktranslator.FormatOpenAI, false},
					{"chat_stream", sdktranslator.FormatOpenAI, true},
					{"responses_nonstream", sdktranslator.FormatOpenAIResponse, false},
					{"responses_stream", sdktranslator.FormatOpenAIResponse, true},
					{"responses_lite_additional_tools_nonstream", sdktranslator.FormatOpenAIResponse, false},
					{"responses_lite_additional_tools_stream", sdktranslator.FormatOpenAIResponse, true},
				}
				srcRootKeys := b27eSortedKeys(srcParams)
				srcRootMap, _ := srcParams.(map[string]any)
				srcRootType := ""
				hasRootType := false
				if srcRootMap != nil {
					if s, ok := srcRootMap["type"].(string); ok {
						srcRootType = s
						hasRootType = true
					}
				}

				for _, ln := range lanes {
					t.Run(ln.lane, func(t *testing.T) {
						var payload []byte
						expectedPresent := false
						expectedName := ""
						isChatLane := ln.src == sdktranslator.FormatOpenAI
						if isChatLane {
							fn := map[string]any{
								"name":       fx.Tool["name"],
								"parameters": srcParams,
							}
							if d, ok := fx.Tool["description"].(string); ok && d != "" {
								fn["description"] = d
							}
							if st, exists := fx.Tool["strict"]; exists {
								fn["strict"] = st
							}
							chatTool := map[string]any{"type": "function", "function": fn}
							expectedPresent = fx.ExpectPresentChat
							expectedName, _ = fx.Tool["name"].(string)
							payload = b27eBuildChatPayload(b27eSchemaModel, nil, false, ln.stream, []map[string]any{chatTool, anchorToolChat})
						} else {
							responsesDecl := fx.Tool
							var respTools []map[string]any
							if fx.Namespace != "" {
								respTools = []map[string]any{{
									"type":  "namespace",
									"name":  fx.Namespace,
									"tools": []any{responsesDecl},
								}}
							} else {
								respTools = []map[string]any{responsesDecl}
							}
							expectedPresent = fx.ExpectPresentResponses
							expectedName = b27eExpectedResponsesWireName(fx)
							if strings.Contains(ln.lane, "lite_additional_tools") {
								payload = b27eBuildResponsesPayload(b27eSchemaModel, nil, false, ln.stream, nil, append(respTools, anchorToolResp))
							} else {
								payload = b27eBuildResponsesPayload(b27eSchemaModel, nil, false, ln.stream, append(respTools, anchorToolResp), nil)
							}
						}

						cfg := &config.Config{} // NO schema transform applied.
						res := b27eRunExecutor(t, cfg, b27eSchemaModel, payload, ln.src, ln.stream, 0)
						row := b27eSchemaCaseResult{
							FixtureID:           fx.ID,
							Lane:                ln.lane,
							SourceFormat:        ln.src.String(),
							Stream:              ln.stream,
							ExpectedPresent:     expectedPresent,
							ExpectedWireName:    expectedName,
							SourceParamKey:      paramKey,
							SourceRootKeys:      srcRootKeys,
							SourceRootType:      srcRootType,
							SourceHasRootType:   hasRootType,
							SourceSchemaSHA256:  b27eCanonicalSHA(srcParams),
							SourceStrictPresent: func() bool { _, ok := fx.Tool["strict"]; return ok }(),
							UpstreamDelta:       res.UpstreamN,
						}
						if m, ok := srcParams.(map[string]any); ok {
							row.OneOfBranches = b27eArrayLen(m["oneOf"])
							row.AnyOfBranches = b27eArrayLen(m["anyOf"])
							row.AllOfBranches = b27eArrayLen(m["allOf"])
							_, row.HasEnum = m["enum"]
							_, row.HasConst = m["const"]
							_, row.HasNot = m["not"]
						}
						if res.Err != nil {
							row.ExecutorErr = res.Err.Error()
						}

						var wireTools []any
						if len(res.WireBody) > 0 {
							wm := b27eDecodeMap(t, res.WireBody)
							wireTools, _ = wm["tools"].([]any)
						}
						row.WireToolCount = len(wireTools)

						for _, wt := range wireTools {
							wtm, ok := wt.(map[string]any)
							if !ok {
								continue
							}
							fn, ok := wtm["function"].(map[string]any)
							if !ok {
								continue
							}
							fname, _ := fn["name"].(string)
							if fname == "synthetic_anchor_control" {
								row.AnchorPresent = true
								row.AnchorEqual = reflect.DeepEqual(fn["parameters"], b27eAnchorSchema)
							}
							if fname == expectedName && expectedName != "" {
								row.WireToolPresent = true
								row.WireToolName = fname
								if _, exists := fn["parameters"]; exists {
									row.WireSchemaSHA256 = b27eCanonicalSHA(fn["parameters"])
									row.ParametersDeepEqual = reflect.DeepEqual(fn["parameters"], srcParams)
								} else {
									row.ParametersDeepEqual = reflect.DeepEqual(nil, srcParams)
								}
								if st, exists := fn["strict"]; exists {
									row.WireStrictPresent = true
									row.WireStrictValue = st
								}
							}
						}

						ok := res.Err == nil && res.UpstreamN == 1 && res.WirePath == "/chat/completions" &&
							row.WireToolPresent == expectedPresent &&
							row.AnchorPresent && row.AnchorEqual
						if expectedPresent {
							if !row.ParametersDeepEqual {
								ok = false
							}
						}
						if ln.stream {
							if res.StreamChunks == 0 || res.StreamErr {
								ok = false
							}
						} else if len(res.RespPayload) == 0 || !json.Valid(res.RespPayload) {
							ok = false
						}
						row.Pass = ok
						sum.SchemaCases = append(sum.SchemaCases, row)
						if !ok {
							t.Errorf("schema fixture wire mismatch: fixture=%s lane=%s expectedPresent=%v wirePresent=%v paramsEqual=%v anchor=(%v,%v) upstream=%d err=%v",
								fx.ID, ln.lane, expectedPresent, row.WireToolPresent, row.ParametersDeepEqual, row.AnchorPresent, row.AnchorEqual, res.UpstreamN, res.Err)
						}
						t.Logf("b27e_schema_evidence fixture=%s lane=%s present=%v params_equal=%v sha_equal=%v root_keys=%v src_sha=%s wire_sha=%s strict_src=%v strict_wire=%v",
							fx.ID, ln.lane, row.WireToolPresent, row.ParametersDeepEqual, row.SourceSchemaSHA256 == row.WireSchemaSHA256 && row.WireToolPresent, srcRootKeys, row.SourceSchemaSHA256, row.WireSchemaSHA256, row.SourceStrictPresent, row.WireStrictPresent)
					})
				}
			})
		}
	})

	t.Run("schema_relaxation_counterexamples", func(t *testing.T) {
		type caseDef struct {
			keyword string
			schema  map[string]any
			args    []struct {
				label  string
				val    any
				expect bool
			}
		}
		defs := []caseDef{
			{
				keyword: "oneOf",
				schema: map[string]any{
					"oneOf": []any{
						map[string]any{"type": "object", "properties": map[string]any{"by_id": map[string]any{"type": "string"}}, "required": []any{"by_id"}, "additionalProperties": false},
						map[string]any{"type": "object", "properties": map[string]any{"by_name": map[string]any{"type": "string"}}, "required": []any{"by_name"}, "additionalProperties": false},
					},
				},
				args: []struct {
					label  string
					val    any
					expect bool
				}{
					{"empty object", map[string]any{}, false},
					{"by_id string", map[string]any{"by_id": "x"}, true},
					{"by_name string", map[string]any{"by_name": "x"}, true},
					{"both branches", map[string]any{"by_id": "x", "by_name": "y"}, false},
					{"wrong value type", map[string]any{"by_id": 123}, false},
					{"unknown extra field", map[string]any{"by_id": "x", "extra": true}, false},
				},
			},
			{
				keyword: "anyOf",
				schema: map[string]any{
					"type":       "object",
					"properties": map[string]any{"a": map[string]any{"type": "string"}, "b": map[string]any{"type": "string"}},
					"anyOf":      []any{map[string]any{"required": []any{"a"}}, map[string]any{"required": []any{"b"}}},
				},
				args: []struct {
					label  string
					val    any
					expect bool
				}{
					{"neither branch", map[string]any{}, false},
					{"branch a only", map[string]any{"a": "x"}, true},
					{"branch b only", map[string]any{"b": "y"}, true},
				},
			},
			{
				keyword: "allOf",
				schema: map[string]any{
					"type": "object",
					"allOf": []any{
						map[string]any{"properties": map[string]any{"x": map[string]any{"type": "string"}}, "required": []any{"x"}},
						map[string]any{"properties": map[string]any{"y": map[string]any{"type": "integer"}}, "required": []any{"y"}},
					},
				},
				args: []struct {
					label  string
					val    any
					expect bool
				}{
					{"only x", map[string]any{"x": "s"}, false},
					{"both x and y", map[string]any{"x": "s", "y": float64(2)}, true},
					{"wrong y type", map[string]any{"x": "s", "y": "not-int"}, false},
				},
			},
			{
				keyword: "not",
				schema: map[string]any{
					"type":       "object",
					"properties": map[string]any{"x": map[string]any{"type": "string"}},
					"not":        map[string]any{"required": []any{"banned_key"}},
				},
				args: []struct {
					label  string
					val    any
					expect bool
				}{
					{"clean object", map[string]any{"x": "ok"}, true},
					{"has banned_key", map[string]any{"x": "ok", "banned_key": true}, false},
				},
			},
			{
				keyword: "enum",
				schema: map[string]any{
					"type": "string",
					"enum": []any{"alpha", "beta"},
				},
				args: []struct {
					label  string
					val    any
					expect bool
				}{
					{"allowed alpha", "alpha", true},
					{"disallowed gamma", "gamma", false},
					{"wrong type number", float64(3), false},
				},
			},
			{
				keyword: "const",
				schema: map[string]any{
					"type":  "string",
					"const": "fixed-mode",
				},
				args: []struct {
					label  string
					val    any
					expect bool
				}{
					{"exact const", "fixed-mode", true},
					{"different string", "other-mode", false},
					{"wrong type bool", true, false},
				},
			},
		}

		for _, def := range defs {
			t.Run("remove_root_"+def.keyword, func(t *testing.T) {
				stripped := map[string]any{}
				for k, v := range def.schema {
					if k != def.keyword {
						stripped[k] = v
					}
				}
				res := b27eRelaxationResult{Keyword: def.keyword}
				allChanged := false
				allExpect := true
				for _, a := range def.args {
					orig := b27eValidateSchema(def.schema, a.val)
					strip := b27eValidateSchema(stripped, a.val)
					res.Rows = append(res.Rows, b27eRelaxationRow{
						ArgsLabel: a.label, OriginalAccepted: orig, StrippedAccepted: strip,
					})
					if orig != a.expect {
						allExpect = false
					}
					if orig != strip {
						allChanged = true
					}
				}
				res.ChangedAcceptSet = allChanged
				res.Pass = allChanged && allExpect
				sum.RelaxationCounterexamples = append(sum.RelaxationCounterexamples, res)
				if !res.Pass {
					t.Errorf("relaxation counterexample failed for %s: pass=%v rows=%+v", def.keyword, res.Pass, res.Rows)
				}
			})
		}
	})

	t.Run("upstream_error_propagation", func(t *testing.T) {
		cfg := &config.Config{Payload: config.PayloadConfig{Filter: []config.PayloadFilterRule{{
			Models: targetModel, Params: []string{"temperature"},
		}}}}
		cases := []struct {
			name  string
			src   sdktranslator.Format
			model string
			strm  bool
		}{
			{"chat_nonstream_400", sdktranslator.FormatOpenAI, b27eTempModel, false},
			{"chat_stream_400", sdktranslator.FormatOpenAI, b27eTempModel, true},
			{"responses_nonstream_400", sdktranslator.FormatOpenAIResponse, b27eTempModel, false},
			{"responses_stream_400", sdktranslator.FormatOpenAIResponse, b27eTempModel, true},
		}
		for _, tc := range cases {
			var payload []byte
			if tc.src == sdktranslator.FormatOpenAI {
				payload = b27eBuildChatPayload(tc.model, 0.7, true, tc.strm, nil)
			} else {
				payload = b27eBuildResponsesPayload(tc.model, 0.7, true, tc.strm, nil, nil)
			}
			res := b27eRunExecutor(t, cfg, tc.model, payload, tc.src, tc.strm, http.StatusBadRequest)
			row := b27eErrorPropResult{
				Case: tc.name, Stream: tc.strm, SourceFormat: tc.src.String(),
				StatusCode: res.StatusCode, UpstreamDelta: res.UpstreamN, GotError: res.Err != nil,
			}
			row.Pass = row.GotError && row.StatusCode == http.StatusBadRequest && row.UpstreamDelta == 1 && !res.StreamErr
			sum.ErrorPropagation = append(sum.ErrorPropagation, row)
			if !row.Pass {
				t.Errorf("upstream 400 propagation mismatch: %+v streamChunkErr=%v", row, res.StreamErr)
			}
		}
	})

	t.Run("malformed_inputs_recorded", func(t *testing.T) {
		cfg := &config.Config{}
		cases := []struct {
			name string
			src  sdktranslator.Format
			raw  string
		}{
			{"chat_truncated_json", sdktranslator.FormatOpenAI, `{"model":"synthetic-schema-model","messages":[`},
			{"responses_truncated_json", sdktranslator.FormatOpenAIResponse, `{"model":"synthetic-schema-model","input":[`},
			{"chat_tools_wrong_type", sdktranslator.FormatOpenAI, `{"model":"synthetic-schema-model","messages":[{"role":"user","content":"x"}],"tools":"not-an-array"}`},
			{"chat_parameters_wrong_type", sdktranslator.FormatOpenAI, `{"model":"synthetic-schema-model","messages":[{"role":"user","content":"x"}],"tools":[{"type":"function","function":{"name":"use_tool","parameters":"not-an-object"}}]}`},
		}
		for _, tc := range cases {
			res := b27eRunExecutor(t, cfg, b27eSchemaModel, []byte(tc.raw), tc.src, false, 0)
			consistent := (res.Err != nil && res.UpstreamN == 0) || (res.Err == nil && res.UpstreamN == 1)
			row := b27eMalformedResult{
				Case: tc.name, GotError: res.Err != nil, UpstreamDelta: res.UpstreamN, UpstreamDeltaOK: consistent, Pass: consistent,
			}
			if res.Err != nil {
				row.ExecutorErr = res.Err.Error()
			}
			sum.MalformedInputs = append(sum.MalformedInputs, row)
			if !consistent {
				t.Errorf("malformed input consistency failed: %+v", row)
			}
		}
	})
}

func b27eSortedKeys(v any) []string {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func b27eArrayLen(v any) int {
	if a, ok := v.([]any); ok {
		return len(a)
	}
	return 0
}

func b27eExpectedResponsesWireName(fx b27eFixture) string {
	rawName, _ := fx.Tool["name"].(string)
	local := strings.TrimSpace(rawName)
	if fx.Namespace != "" && local != "" {
		return fx.Namespace + "__" + local
	}
	return local
}

// b27eValidateSchema is a test-only stdlib JSON Schema subset validator supporting
// type, properties, required, additionalProperties, oneOf, anyOf, allOf, not, enum, const.
func b27eValidateSchema(schema any, instance any) bool {
	m, ok := schema.(map[string]any)
	if !ok {
		if b, isBool := schema.(bool); isBool {
			return b
		}
		return true
	}

	if tv, hasType := m["type"]; hasType {
		if !b27eMatchesType(tv, instance) {
			return false
		}
	}
	if ev, hasEnum := m["enum"]; hasEnum {
		arr, ok := ev.([]any)
		if !ok {
			return false
		}
		matched := false
		for _, cand := range arr {
			if reflect.DeepEqual(cand, instance) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if cv, hasConst := m["const"]; hasConst {
		if !reflect.DeepEqual(cv, instance) {
			return false
		}
	}

	if im, isObj := instance.(map[string]any); isObj {
		if reqRaw, hasReq := m["required"]; hasReq {
			if reqArr, ok := reqRaw.([]any); ok {
				for _, r := range reqArr {
					key, _ := r.(string)
					if _, exists := im[key]; !exists {
						return false
					}
				}
			}
		}
		if propsRaw, hasProps := m["properties"]; hasProps {
			if props, ok := propsRaw.(map[string]any); ok {
				for k, subSchema := range props {
					if val, exists := im[k]; exists {
						if !b27eValidateSchema(subSchema, val) {
							return false
						}
					}
				}
				if ap, hasAP := m["additionalProperties"]; hasAP {
					if apBool, isBool := ap.(bool); isBool && !apBool {
						for k := range im {
							if _, declared := props[k]; !declared {
								return false
							}
						}
					}
				}
			}
		}
	}

	if oneRaw, hasOne := m["oneOf"]; hasOne {
		arr, _ := oneRaw.([]any)
		count := 0
		for _, sub := range arr {
			if b27eValidateSchema(sub, instance) {
				count++
			}
		}
		if count != 1 {
			return false
		}
	}
	if anyRaw, hasAny := m["anyOf"]; hasAny {
		arr, _ := anyRaw.([]any)
		count := 0
		for _, sub := range arr {
			if b27eValidateSchema(sub, instance) {
				count++
			}
		}
		if count == 0 {
			return false
		}
	}
	if allRaw, hasAll := m["allOf"]; hasAll {
		arr, _ := allRaw.([]any)
		for _, sub := range arr {
			if !b27eValidateSchema(sub, instance) {
				return false
			}
		}
	}
	if notRaw, hasNot := m["not"]; hasNot {
		if b27eValidateSchema(notRaw, instance) {
			return false
		}
	}
	return true
}

func b27eMatchesType(typeSpec any, instance any) bool {
	switch t := typeSpec.(type) {
	case string:
		return b27eSingleTypeMatch(t, instance)
	case []any:
		for _, item := range t {
			if s, ok := item.(string); ok && b27eSingleTypeMatch(s, instance) {
				return true
			}
		}
		return false
	default:
		return true
	}
}

func b27eSingleTypeMatch(t string, instance any) bool {
	switch t {
	case "object":
		_, ok := instance.(map[string]any)
		return ok
	case "array":
		_, ok := instance.([]any)
		return ok
	case "string":
		_, ok := instance.(string)
		return ok
	case "boolean":
		_, ok := instance.(bool)
		return ok
	case "null":
		return instance == nil
	case "integer":
		f, ok := instance.(float64)
		return ok && f == float64(int64(f))
	case "number":
		_, ok := instance.(float64)
		return ok
	default:
		return true
	}
}
