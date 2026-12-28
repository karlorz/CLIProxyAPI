package executor

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

const testK2Tools = "[{\"type\":\"namespace\",\"name\":\"agents\",\"description\":\"Agents\",\"tools\":[{\"type\":\"function\",\"name\":\"send_message\",\"description\":\"Send\",\"parameters\":{\"type\":\"object\",\"properties\":{\"message\":{\"type\":\"string\",\"encrypted\":true},\"target\":{\"type\":\"string\"}},\"required\":[\"message\",\"target\"]}},{\"type\":\"function\",\"name\":\"spawn_agent\",\"description\":\"Spawn\",\"parameters\":{\"type\":\"object\",\"properties\":{\"message\":{\"type\":\"string\",\"encrypted\":true},\"task_name\":{\"type\":\"string\"}},\"required\":[\"message\"]}},{\"type\":\"function\",\"name\":\"followup_task\",\"description\":\"Follow\",\"parameters\":{\"type\":\"object\",\"properties\":{\"message\":{\"type\":\"string\",\"encrypted\":true},\"target\":{\"type\":\"string\"}},\"required\":[\"message\",\"target\"]}}]},{\"type\":\"function\",\"name\":\"exec_command\",\"description\":\"Exec\",\"parameters\":{\"type\":\"object\",\"properties\":{\"cmd\":{\"type\":\"string\"}}}}]"
const testK2RoundtripInput = "[{\"type\":\"message\",\"role\":\"user\",\"content\":[{\"type\":\"input_text\",\"text\":\"Spawn worker then ask it for status\"}]},{\"type\":\"function_call\",\"name\":\"spawn_agent\",\"namespace\":\"agents\",\"call_id\":\"call_prev_spawn\",\"arguments\":\"{\\\"message\\\":\\\"earlier task\\\",\\\"task_name\\\":\\\"worker\\\"}\"},{\"type\":\"function_call_output\",\"call_id\":\"call_prev_spawn\",\"output\":[{\"type\":\"input_text\",\"text\":\"Spawned /root/worker successfully\"}]}]"
const testK2FreshInput = "[{\"type\":\"message\",\"role\":\"user\",\"content\":[{\"type\":\"input_text\",\"text\":\"Run fresh task\"}]}]"

func k2ExecPayload(inputJSON string) []byte {
	return []byte(`{"model":"k2.7-code","tools":` + testK2Tools + `,"input":` + inputJSON + `}`)
}

func k2ExecAuth(baseURL string) *cliproxyauth.Auth {
	return &cliproxyauth.Auth{
		ID:       "auth-k2-exec",
		Provider: "kimi",
		Attributes: map[string]string{
			"base_url":                               baseURL,
			helps.KimiPlaintextChatContractAttr:      helps.KimiPlaintextChatContractVersion,
			helps.KimiPlaintextChatBaseURLAttr:       baseURL,
			helps.KimiPlaintextChatModelAttr:         "k2.7-code",
			helps.KimiPlaintextChatUpstreamModelAttr: "k2.7-code",
		},
		Metadata: map[string]any{"access_token": "k2-synthetic-bearer-token"},
	}
}

func cloneK2ExecAuth(a *cliproxyauth.Auth) *cliproxyauth.Auth {
	c := *a
	c.Attributes = make(map[string]string, len(a.Attributes))
	for k, v := range a.Attributes {
		c.Attributes[k] = v
	}
	c.Metadata = make(map[string]any, len(a.Metadata))
	for k, v := range a.Metadata {
		c.Metadata[k] = v
	}
	return &c
}

func k2VerifiedTransport(t *testing.T, srv *httptest.Server, extraPools ...*x509.CertPool) *http.Transport {
	t.Helper()
	pool := x509.NewCertPool()
	if srv != nil && srv.Certificate() != nil {
		pool.AddCert(srv.Certificate())
	}
	for _, p := range extraPools {
		if p != nil {
			pool = p
		}
	}
	return &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
}

func k2CtxWithTransport(base context.Context, rt http.RoundTripper) context.Context {
	return context.WithValue(base, "cliproxy.roundtripper", rt)
}

func k2Opts(stream bool) cliproxyexecutor.Options {
	return cliproxyexecutor.Options{
		SourceFormat: sdktranslator.FormatOpenAIResponse,
		Stream:       stream,
		Headers:      http.Header{"User-Agent": []string{"codex-cli/goal223"}},
	}
}

func decodeK2SSE(t *testing.T, raw []byte) []*ojson.Doc {
	t.Helper()
	var docs []*ojson.Doc
	for _, line := range bytes.Split(raw, []byte("\n")) {
		trim := bytes.TrimSpace(line)
		if !bytes.HasPrefix(trim, []byte("data:")) {
			continue
		}
		data := bytes.TrimSpace(trim[len("data:"):])
		if len(data) == 0 || bytes.Equal(data, []byte("[DONE]")) {
			continue
		}
		if !ojson.ValidBytes(data) {
			t.Fatalf("invalid SSE JSON data: %s", data)
		}
		docs = append(docs, ojson.NewDoc(data))
	}
	return docs
}

func assertExplicitEmptyEFA(t *testing.T, item ojson.Result, want bool) {
	t.Helper()
	efa := item.Get("encrypted_function_args")
	if want {
		if !efa.Exists() || !efa.IsArray() || len(efa.Array()) != 0 || efa.Raw != "[]" {
			t.Fatalf("expected explicit encrypted_function_args: [], got item=%s", item.Raw)
		}
	} else if efa.Exists() {
		t.Fatalf("expected no encrypted_function_args, got item=%s", item.Raw)
	}
}

func assertK2TerminalRefusal(t *testing.T, err error, wantReason string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected terminal refusal (%s), got nil error", wantReason)
	}
	var term *cliproxyexecutor.RequestTerminatedError
	if !errors.As(err, &term) || term == nil {
		t.Fatalf("expected *RequestTerminatedError for %s, got %T: %v", wantReason, err, err)
	}
	if term.StatusCode() != http.StatusUnprocessableEntity || term.HTTPStatus != http.StatusUnprocessableEntity {
		t.Fatalf("expected HTTP 422, got %d", term.StatusCode())
	}
	code := ojson.GetBytesNoCopy(term.ResponseBody(), "error.code").String()
	reason := ojson.GetBytesNoCopy(term.ResponseBody(), "error.reason").String()
	if code != helps.KimiPlaintextChatErrorCode || code == "kimi_agent_context_not_supported" {
		t.Fatalf("unexpected error code %q (body=%s)", code, term.ResponseBody())
	}
	if wantReason != "" && reason != wantReason {
		t.Fatalf("refusal reason got %q want %q (body=%s)", reason, wantReason, term.ResponseBody())
	}
}

func TestKimiPlaintextChatExecutorNonStreamAndStream(t *testing.T) {
	var mu sync.Mutex
	var seenPaths []string
	var seenBodies [][]byte
	var seenAuth []string
	mode := "nonstream"
	nonstreamChat := "{\"id\":\"chatcmpl-k2-nonstream\",\"object\":\"chat.completion\",\"created\":1700000100,\"model\":\"k2.7-code\",\"choices\":[{\"index\":0,\"message\":{\"role\":\"assistant\",\"content\":\"\",\"tool_calls\":[{\"id\":\"call_ns_send\",\"type\":\"function\",\"function\":{\"name\":\"agents__send_message\",\"arguments\":\"{\\\"target\\\":\\\"/root/worker\\\",\\\"message\\\":\\\"status \\\\\\\"now\\\\\\\"\\\\nline\\\"}\"}},{\"id\":\"call_ns_spawn\",\"type\":\"function\",\"function\":{\"name\":\"agents__spawn_agent\",\"arguments\":\"{\\\"message\\\":\\\"build it\\\",\\\"task_name\\\":\\\"w2\\\"}\"}},{\"id\":\"call_ns_exec\",\"type\":\"function\",\"function\":{\"name\":\"exec_command\",\"arguments\":\"{\\\"cmd\\\":\\\"ls -la\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}],\"usage\":{\"prompt_tokens\":31,\"completion_tokens\":12,\"total_tokens\":43}}"
	streamChat := "data: {\"id\":\"chatcmpl-k2-stream\",\"object\":\"chat.completion.chunk\",\"created\":1700000200,\"model\":\"k2.7-code\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"tool_calls\":[{\"index\":0,\"id\":\"call_st_send\",\"type\":\"function\",\"function\":{\"name\":\"agents__send_message\",\"arguments\":\"{\\\"target\\\":\\\"/root/worker\\\",\"}},{\"index\":1,\"id\":\"call_st_exec\",\"type\":\"function\",\"function\":{\"name\":\"exec_command\",\"arguments\":\"{\\\"cmd\\\":\"}}]}}]}\n\ndata: {\"id\":\"chatcmpl-k2-stream\",\"object\":\"chat.completion.chunk\",\"created\":1700000200,\"model\":\"k2.7-code\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"\\\"message\\\":\\\"hello stream\\\"}\"}},{\"index\":1,\"function\":{\"arguments\":\"\\\"ls\\\"}\"}}]}}]}\n\ndata: {\"id\":\"chatcmpl-k2-stream\",\"object\":\"chat.completion.chunk\",\"created\":1700000200,\"model\":\"k2.7-code\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}],\"usage\":{\"prompt_tokens\":21,\"completion_tokens\":9,\"total_tokens\":30}}\n\ndata: [DONE]\n\n"

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		seenPaths = append(seenPaths, r.URL.Path)
		seenBodies = append(seenBodies, b)
		seenAuth = append(seenAuth, r.Header.Get("Authorization"))
		curMode := mode
		mu.Unlock()
		if r.URL.Path != "/v1/chat/completions" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"unexpected path"}`))
			return
		}
		if curMode == "nonstream" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, nonstreamChat)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, streamChat)
	}))
	defer srv.Close()

	ctx := k2CtxWithTransport(t.Context(), k2VerifiedTransport(t, srv))
	exec := NewKimiExecutor(&config.Config{})
	auth := k2ExecAuth(srv.URL + "/v1")

	// Non-stream: roundtrip input with prior spawn call/output plus fresh Kimi chat tool_calls.
	beforeEval := helps.PayloadConfigEvaluationCount()
	resp, err := exec.Execute(ctx, auth, cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(testK2RoundtripInput)}, k2Opts(false))
	if err != nil {
		t.Fatalf("K2 non-stream failed: %v", err)
	}
	if delta := helps.PayloadConfigEvaluationCount() - beforeEval; delta != 1 {
		t.Fatalf("payload config evaluations = %d, want exactly 1", delta)
	}
	if len(resp.Payload) == 0 {
		t.Fatal("empty K2 response")
	}
	outDoc := ojson.NewDoc(resp.Payload)
	if outDoc.Get("status").String() != "completed" {
		t.Fatalf("status = %q, want completed (%s)", outDoc.Get("status").String(), resp.Payload)
	}
	outputs := outDoc.Get("output").Array()
	seenMsg, seenSpawn, seenExec := false, false, false
	for _, item := range outputs {
		name := item.Get("name").String()
		switch name {
		case "send_message":
			seenMsg = true
			if item.Get("namespace").String() != "agents" {
				t.Fatalf("send_message namespace = %q", item.Get("namespace").String())
			}
			assertExplicitEmptyEFA(t, item, true)
			if item.Get("arguments").String() != "{\"target\":\"/root/worker\",\"message\":\"status \\\"now\\\"\\nline\"}" {
				t.Fatalf("send arguments mismatch: %q", item.Get("arguments").String())
			}
		case "spawn_agent":
			seenSpawn = true
			assertExplicitEmptyEFA(t, item, true)
		case "exec_command":
			seenExec = true
			assertExplicitEmptyEFA(t, item, false)
		}
	}
	if !seenMsg || !seenSpawn || !seenExec {
		t.Fatalf("expected three synthesized calls, got %s", resp.Payload)
	}
	if outDoc.Get("usage.input_tokens").Int() != 31 || outDoc.Get("usage.output_tokens").Int() != 12 || outDoc.Get("usage.total_tokens").Int() != 43 {
		t.Fatalf("usage mismatch: %s", resp.Payload)
	}

	mu.Lock()
	pathsSnap := append([]string(nil), seenPaths...)
	bodiesSnap := make([]string, len(seenBodies))
	for i, b := range seenBodies {
		bodiesSnap[i] = string(b)
	}
	authSnap := append([]string(nil), seenAuth...)
	mu.Unlock()
	if len(pathsSnap) != 1 || pathsSnap[0] != "/v1/chat/completions" {
		t.Fatalf("upstream paths = %v, want only /v1/chat/completions", pathsSnap)
	}
	upBody := bodiesSnap[0]
	if authSnap[0] != "Bearer k2-synthetic-bearer-token" {
		t.Fatalf("upstream bearer = %q", authSnap[0])
	}
	if strings.Contains(upBody, `"encrypted":true`) || strings.Contains(upBody, `"encrypted": true`) {
		t.Fatalf("upstream chat schema still has encrypted marker: %s", upBody)
	}
	if !strings.Contains(upBody, "Spawned /root/worker successfully") || !strings.Contains(upBody, `"role":"tool"`) {
		t.Fatalf("upstream chat messages missing tool output roundtrip: %s", upBody)
	}
	if ojson.GetBytesNoCopy([]byte(upBody), "model").String() != "k2.7-code" || ojson.GetBytesNoCopy([]byte(upBody), "stream").Bool() {
		t.Fatalf("upstream model/stream wrong: %s", upBody)
	}

	// Stream: added, done, and completed output items must agree.
	mu.Lock()
	mode = "stream"
	mu.Unlock()
	res, errStream := exec.ExecuteStream(ctx, auth, cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(testK2FreshInput)}, k2Opts(true))
	if errStream != nil || res == nil {
		t.Fatalf("K2 stream start failed: res=%v err=%v", res, errStream)
	}
	var streamPayloads [][]byte
	for ch := range res.Chunks {
		if ch.Err != nil {
			t.Fatalf("unexpected stream error: %v", ch.Err)
		}
		if len(ch.Payload) > 0 {
			streamPayloads = append(streamPayloads, ch.Payload)
		}
	}
	rawSSE := bytes.Join(streamPayloads, nil)
	frames := decodeK2SSE(t, rawSSE)
	byType := map[string]int{}
	for _, d := range frames {
		byType[d.Get("type").String()]++
	}
	if byType["response.output_item.added"] < 2 || byType["response.output_item.done"] != 2 || byType["response.completed"] != 1 {
		t.Fatalf("unexpected SSE event counts %v: %s", byType, rawSSE)
	}
	for _, d := range frames {
		switch d.Get("type").String() {
		case "response.output_item.added", "response.output_item.done":
			item := d.Get("item")
			if item.Get("type").String() != "function_call" {
				continue
			}
			wantStamp := item.Get("name").String() == "send_message"
			assertExplicitEmptyEFA(t, item, wantStamp)
			if wantStamp && item.Get("namespace").String() != "agents" {
				t.Fatalf("stream item namespace lost: %s", item.Raw)
			}
		case "response.completed":
			for _, item := range d.Get("response.output").Array() {
				if item.Get("type").String() != "function_call" {
					continue
				}
				assertExplicitEmptyEFA(t, item, item.Get("name").String() == "send_message")
			}
			if d.Get("response.usage.input_tokens").Int() != 21 || d.Get("response.usage.output_tokens").Int() != 9 || d.Get("response.usage.total_tokens").Int() != 30 {
				t.Fatalf("stream completed usage mismatch: %s", d.String())
			}
		}
	}
	mu.Lock()
	streamBodiesSnap := make([]string, len(seenBodies))
	for i, b := range seenBodies {
		streamBodiesSnap[i] = string(b)
	}
	mu.Unlock()
	if len(streamBodiesSnap) != 2 {
		t.Fatalf("expected 2 upstream chat calls, got %d", len(streamBodiesSnap))
	}
	if ojson.GetBytesNoCopy([]byte(streamBodiesSnap[1]), "stream").Type != ojson.True ||
		ojson.GetBytesNoCopy([]byte(streamBodiesSnap[1]), "stream_options.include_usage").Type != ojson.True {
		t.Fatalf("stream upstream body missing boolean stream/include_usage true: %s", streamBodiesSnap[1])
	}

	// Verify done item and completed output item carry identical arguments and metadata.
	var doneItem, completedItem ojson.Result
	for _, d := range frames {
		if d.Get("type").String() == "response.output_item.done" && d.Get("item.name").String() == "send_message" {
			doneItem = d.Get("item")
		}
		if d.Get("type").String() == "response.completed" {
			for _, item := range d.Get("response.output").Array() {
				if item.Get("call_id").String() == "call_st_send" {
					completedItem = item
				}
			}
		}
	}
	if doneItem.Get("arguments").String() != completedItem.Get("arguments").String() || doneItem.Get("arguments").String() != `{"target":"/root/worker","message":"hello stream"}` {
		t.Fatalf("done/completed arguments disagree: %s vs %s", doneItem.Raw, completedItem.Raw)
	}
}

func TestKimiPlaintextChatExecutorStreamFailuresNeverComplete(t *testing.T) {
	mode := "truncated"
	var modeMu sync.Mutex
	truncBody := "data: {\"id\":\"chatcmpl-k2-trunc\",\"object\":\"chat.completion.chunk\",\"created\":1700000201,\"model\":\"k2.7-code\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_tr\",\"type\":\"function\",\"function\":{\"name\":\"agents__send_message\",\"arguments\":\"{\\\"message\\\":\\\"part\"}}]}}]}\n\n"
	errBody := "event: error\ndata: {\"error\":{\"message\":\"synthetic upstream failure\",\"type\":\"server_error\"}}\n\n"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		modeMu.Lock()
		curMode := mode
		modeMu.Unlock()
		if curMode == "truncated" {
			_, _ = io.WriteString(w, truncBody)
			return
		}
		_, _ = io.WriteString(w, errBody)
	}))
	defer srv.Close()

	ctx := k2CtxWithTransport(t.Context(), k2VerifiedTransport(t, srv))
	exec := NewKimiExecutor(&config.Config{})
	auth := k2ExecAuth(srv.URL + "/v1")

	for _, m := range []string{"truncated", "error_event"} {
		modeMu.Lock()
		mode = m
		modeMu.Unlock()
		res, err := exec.ExecuteStream(ctx, auth, cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(testK2FreshInput)}, k2Opts(true))
		if err != nil || res == nil {
			t.Fatalf("%s: expected stream established then mid-stream failure, got res=%v err=%v", m, res, err)
		}
		var payloadBuf bytes.Buffer
		errCount := 0
		for ch := range res.Chunks {
			if ch.Err != nil {
				errCount++
				continue
			}
			payloadBuf.Write(ch.Payload)
		}
		if errCount != 1 {
			t.Fatalf("%s: expected exactly one terminal Err chunk, got %d", m, errCount)
		}
		if bytes.Contains(payloadBuf.Bytes(), []byte("response.completed")) {
			t.Fatalf("%s: stream failure fabricated response.completed: %s", m, payloadBuf.String())
		}
	}
}

func TestKimiPlaintextChatExecutorFailClosedZeroDispatch(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"should not be reached in pre-dispatch cases"}`))
	}))
	defer srv.Close()

	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	goodTr := func() *http.Transport {
		return &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	}

	cases := []struct {
		name       string
		wantReason string
		expectEval int64
		build      func() (context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options, *config.Config)
	}{
		{"payload override encrypted true", "final_encryption_marker", 1, func() (context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options, *config.Config) {
			cfg := &config.Config{Payload: config.PayloadConfig{OverrideRaw: []config.PayloadRule{{
				Models: []config.PayloadModelRule{{Name: "*", Protocol: "openai"}},
				Params: map[string]any{"tools.0.function.parameters.properties.message.encrypted": "true"},
			}}}}
			return k2CtxWithTransport(context.Background(), goodTr()), k2ExecAuth(srv.URL + "/v1"), cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(testK2FreshInput)}, k2Opts(false), cfg
		}},
		{"payload override model", "final_model_overridden", 1, func() (context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options, *config.Config) {
			cfg := &config.Config{Payload: config.PayloadConfig{Override: []config.PayloadRule{{
				Models: []config.PayloadModelRule{{Name: "*", Protocol: "openai"}},
				Params: map[string]any{"model": "other-model"},
			}}}}
			return k2CtxWithTransport(context.Background(), goodTr()), k2ExecAuth(srv.URL + "/v1"), cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(testK2FreshInput)}, k2Opts(false), cfg
		}},
		{"stream payload override stream false", "final_stream_overridden", 1, func() (context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options, *config.Config) {
			cfg := &config.Config{Payload: config.PayloadConfig{OverrideRaw: []config.PayloadRule{{
				Models: []config.PayloadModelRule{{Name: "*", Protocol: "openai"}},
				Params: map[string]any{"stream": "false"},
			}}}}
			return k2CtxWithTransport(context.Background(), goodTr()), k2ExecAuth(srv.URL + "/v1"), cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(testK2FreshInput)}, k2Opts(true), cfg
		}},
		{"stream payload filter removes include_usage", "final_stream_options_overridden", 1, func() (context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options, *config.Config) {
			cfg := &config.Config{Payload: config.PayloadConfig{Filter: []config.PayloadFilterRule{{
				Models: []config.PayloadModelRule{{Name: "*", Protocol: "openai"}},
				Params: []string{"stream_options.include_usage"},
			}}}}
			return k2CtxWithTransport(context.Background(), goodTr()), k2ExecAuth(srv.URL + "/v1"), cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(testK2FreshInput)}, k2Opts(true), cfg
		}},
		{"stream payload filter removes stream_options object", "final_stream_options_overridden", 1, func() (context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options, *config.Config) {
			cfg := &config.Config{Payload: config.PayloadConfig{Filter: []config.PayloadFilterRule{{
				Models: []config.PayloadModelRule{{Name: "*", Protocol: "openai"}},
				Params: []string{"stream_options"},
			}}}}
			return k2CtxWithTransport(context.Background(), goodTr()), k2ExecAuth(srv.URL + "/v1"), cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(testK2FreshInput)}, k2Opts(true), cfg
		}},
		{"stream payload override include_usage false", "final_stream_options_overridden", 1, func() (context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options, *config.Config) {
			cfg := &config.Config{Payload: config.PayloadConfig{OverrideRaw: []config.PayloadRule{{
				Models: []config.PayloadModelRule{{Name: "*", Protocol: "openai"}},
				Params: map[string]any{"stream_options.include_usage": "false"},
			}}}}
			return k2CtxWithTransport(context.Background(), goodTr()), k2ExecAuth(srv.URL + "/v1"), cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(testK2FreshInput)}, k2Opts(true), cfg
		}},
		{"stream payload override include_usage string true", "final_stream_options_overridden", 1, func() (context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options, *config.Config) {
			cfg := &config.Config{Payload: config.PayloadConfig{OverrideRaw: []config.PayloadRule{{
				Models: []config.PayloadModelRule{{Name: "*", Protocol: "openai"}},
				Params: map[string]any{"stream_options.include_usage": "\"true\""},
			}}}}
			return k2CtxWithTransport(context.Background(), goodTr()), k2ExecAuth(srv.URL + "/v1"), cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(testK2FreshInput)}, k2Opts(true), cfg
		}},
		{"stream payload override stream number one", "final_stream_overridden", 1, func() (context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options, *config.Config) {
			cfg := &config.Config{Payload: config.PayloadConfig{OverrideRaw: []config.PayloadRule{{
				Models: []config.PayloadModelRule{{Name: "*", Protocol: "openai"}},
				Params: map[string]any{"stream": "1"},
			}}}}
			return k2CtxWithTransport(context.Background(), goodTr()), k2ExecAuth(srv.URL + "/v1"), cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(testK2FreshInput)}, k2Opts(true), cfg
		}},
		{"stream payload override stream string true", "final_stream_overridden", 1, func() (context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options, *config.Config) {
			cfg := &config.Config{Payload: config.PayloadConfig{OverrideRaw: []config.PayloadRule{{
				Models: []config.PayloadModelRule{{Name: "*", Protocol: "openai"}},
				Params: map[string]any{"stream": "\"true\""},
			}}}}
			return k2CtxWithTransport(context.Background(), goodTr()), k2ExecAuth(srv.URL + "/v1"), cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(testK2FreshInput)}, k2Opts(true), cfg
		}},
		{"nonstream payload filter removes stream field", "final_stream_overridden", 1, func() (context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options, *config.Config) {
			cfg := &config.Config{Payload: config.PayloadConfig{Filter: []config.PayloadFilterRule{{
				Models: []config.PayloadModelRule{{Name: "*", Protocol: "openai"}},
				Params: []string{"stream"},
			}}}}
			return k2CtxWithTransport(context.Background(), goodTr()), k2ExecAuth(srv.URL + "/v1"), cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(testK2FreshInput)}, k2Opts(false), cfg
		}},
		{"reasoning nonempty encrypted_content input", "encrypted_content_input", 0, func() (context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options, *config.Config) {
			badIn := []byte(`[{"type":"reasoning","summary":[],"encrypted_content":"CIPHER_BLOB"}]`)
			return k2CtxWithTransport(context.Background(), goodTr()), k2ExecAuth(srv.URL + "/v1"), cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(string(badIn))}, k2Opts(false), &config.Config{}
		}},
		{"interleaved user instruction zero dispatch", "interleaved_tool_history", 0, func() (context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options, *config.Config) {
			badIn := []byte(`[{"type":"function_call","name":"send_message","namespace":"agents","call_id":"c1","arguments":"{\"message\":\"hi\"}"},{"type":"message","role":"user","content":"interject"},{"type":"function_call_output","call_id":"c1","output":"ok"}]`)
			return k2CtxWithTransport(context.Background(), goodTr()), k2ExecAuth(srv.URL + "/v1"), cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(string(badIn))}, k2Opts(false), &config.Config{}
		}},
		{"attr base_url override", "resolved_base_url_override", 0, func() (context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options, *config.Config) {
			a := k2ExecAuth(srv.URL + "/v1")
			a.Attributes["base_url"] = "https://other.example/v1"
			return k2CtxWithTransport(context.Background(), goodTr()), a, cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(testK2FreshInput)}, k2Opts(false), &config.Config{}
		}},
		{"metadata base_url override", "resolved_base_url_override", 0, func() (context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options, *config.Config) {
			a := k2ExecAuth(srv.URL + "/v1")
			delete(a.Attributes, "base_url")
			a.Metadata["base_url"] = "https://meta-other.example/v1"
			return k2CtxWithTransport(context.Background(), goodTr()), a, cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(testK2FreshInput)}, k2Opts(false), &config.Config{}
		}},
		{"gpt model alias", "model_contract_mismatch", 0, func() (context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options, *config.Config) {
			p := k2ExecPayload(testK2FreshInput)
			return k2CtxWithTransport(context.Background(), goodTr()), k2ExecAuth(srv.URL + "/v1"), cliproxyexecutor.Request{Model: "gpt-6.1-sol", Payload: p}, k2Opts(false), &config.Config{}
		}},
		{"requested model metadata alias", "model_contract_mismatch", 0, func() (context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options, *config.Config) {
			opts := k2Opts(false)
			opts.Metadata = map[string]any{cliproxyexecutor.RequestedModelMetadataKey: "gpt-6.1-sol"}
			return k2CtxWithTransport(context.Background(), goodTr()), k2ExecAuth(srv.URL + "/v1"), cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(testK2FreshInput)}, opts, &config.Config{}
		}},
		{"insecure skip verify transport", "tls_verification", 1, func() (context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options, *config.Config) {
			tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
			return k2CtxWithTransport(context.Background(), tr), k2ExecAuth(srv.URL + "/v1"), cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(testK2FreshInput)}, k2Opts(false), &config.Config{}
		}},
		{"encrypted history input", "encrypted_content_input", 0, func() (context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options, *config.Config) {
			badIn := []byte(`[{"type":"agent_message","content":[{"type":"encrypted_content","encrypted_content":"OPAQUE"}]}]`)
			return k2CtxWithTransport(context.Background(), goodTr()), k2ExecAuth(srv.URL + "/v1"), cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(string(badIn))}, k2Opts(false), &config.Config{}
		}},
		{"non-responses source format on K2 auth", "format_contract", 0, func() (context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options, *config.Config) {
			opts := k2Opts(false)
			opts.SourceFormat = sdktranslator.FormatClaude
			return k2CtxWithTransport(context.Background(), goodTr()), k2ExecAuth(srv.URL + "/v1"), cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(testK2FreshInput)}, opts, &config.Config{}
		}},
		{"compact alt on K2 auth", "alt_mode", 0, func() (context.Context, *cliproxyauth.Auth, cliproxyexecutor.Request, cliproxyexecutor.Options, *config.Config) {
			opts := k2Opts(false)
			opts.Alt = "responses/compact"
			return k2CtxWithTransport(context.Background(), goodTr()), k2ExecAuth(srv.URL + "/v1"), cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(testK2FreshInput)}, opts, &config.Config{}
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, auth, req, opts, cfg := tc.build()
			exec := NewKimiExecutor(cfg)
			beforeHits := hits.Load()
			beforeEval := helps.PayloadConfigEvaluationCount()
			if opts.Stream {
				res, err := exec.ExecuteStream(ctx, auth, req, opts)
				if res != nil {
					t.Fatal("refused stream returned non-nil StreamResult")
				}
				assertK2TerminalRefusal(t, err, tc.wantReason)
			} else {
				_, err := exec.Execute(ctx, auth, req, opts)
				assertK2TerminalRefusal(t, err, tc.wantReason)
			}
			if delta := helps.PayloadConfigEvaluationCount() - beforeEval; delta != tc.expectEval {
				t.Fatalf("payload evaluations delta = %d, want %d", delta, tc.expectEval)
			}
			if got := hits.Load(); got != beforeHits {
				t.Fatalf("upstream dispatched despite refusal: hits %d -> %d", beforeHits, got)
			}
		})
	}

	// Raw HttpRequest passthrough on an opted-in credential must also be refused.
	exec := NewKimiExecutor(&config.Config{})
	rawReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/responses", bytes.NewReader([]byte(`{}`)))
	beforeRaw := hits.Load()
	if _, errRaw := exec.HttpRequest(k2CtxWithTransport(t.Context(), goodTr()), k2ExecAuth(srv.URL+"/v1"), rawReq); errRaw == nil {
		t.Fatal("HttpRequest raw passthrough allowed on K2 credential")
	}
	if hits.Load() != beforeRaw {
		t.Fatal("HttpRequest dispatched upstream on K2 refusal")
	}
}

func TestKimiPlaintextChatExecutorUpstreamFailureAndRedirectRefusal(t *testing.T) {
	targetHits := atomic.Int32{}
	targetSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"leaked"}`))
	}))
	defer targetSrv.Close()

	statusToReturn := http.StatusInternalServerError
	var statusMu sync.Mutex
	mainHits := atomic.Int32{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mainHits.Add(1)
		statusMu.Lock()
		code := statusToReturn
		statusMu.Unlock()
		if code == http.StatusFound {
			http.Redirect(w, r, targetSrv.URL+"/v1/chat/completions", http.StatusFound)
			return
		}
		w.WriteHeader(code)
		_, _ = w.Write([]byte(`{"error":{"message":"synthetic failure"}}`))
	}))
	defer srv.Close()

	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	ctx := k2CtxWithTransport(t.Context(), &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}})
	exec := NewKimiExecutor(&config.Config{})
	auth := k2ExecAuth(srv.URL + "/v1")

	for _, tc := range []struct {
		code int
		want string
	}{
		{http.StatusInternalServerError, "upstream_status_refused"},
		{http.StatusTooManyRequests, "upstream_status_refused"},
		{http.StatusFound, "upstream_redirect_refused"},
	} {
		statusMu.Lock()
		statusToReturn = tc.code
		statusMu.Unlock()
		before := mainHits.Load()
		_, err := exec.Execute(ctx, auth, cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(testK2FreshInput)}, k2Opts(false))
		assertK2TerminalRefusal(t, err, tc.want)
		if mainHits.Load() != before+1 {
			t.Fatalf("expected exactly one pinned upstream attempt for status %d, hits %d -> %d", tc.code, before, mainHits.Load())
		}
		res, errS := exec.ExecuteStream(ctx, auth, cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(testK2FreshInput)}, k2Opts(true))
		if res != nil {
			t.Fatal("refused non-200 stream returned StreamResult")
		}
		assertK2TerminalRefusal(t, errS, tc.want)
	}
	if targetHits.Load() != 0 {
		t.Fatalf("cross-origin redirect target received %d requests (credential leak!)", targetHits)
	}
}

func TestKimiPlaintextChatDefaultNativePathUnchanged(t *testing.T) {
	nativeBody := []byte("{\"id\":\"resp-native-1\",\"object\":\"response\",\"status\":\"completed\",\"output\":[{\"id\":\"fc_native_1\",\"type\":\"function_call\",\"status\":\"completed\",\"name\":\"send_message\",\"namespace\":\"agents\",\"call_id\":\"c_native_1\",\"arguments\":\"{\\\"message\\\":\\\"native plain\\\"}\"},{\"id\":\"fc_native_2\",\"type\":\"function_call\",\"status\":\"completed\",\"name\":\"send_message\",\"namespace\":\"agents\",\"call_id\":\"c_native_2\",\"arguments\":\"{\\\"message\\\":\\\"native opaque\\\"}\",\"encrypted_function_args\":[\"message\"]}],\"usage\":{\"input_tokens\":5,\"output_tokens\":6,\"total_tokens\":11}}")
	var paths []string
	var pathsMu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pathsMu.Lock()
		paths = append(paths, r.URL.Path)
		pathsMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(nativeBody)
	}))
	defer srv.Close()

	auth := &cliproxyauth.Auth{
		ID:         "auth-default-kimi",
		Provider:   "kimi",
		Attributes: map[string]string{"base_url": srv.URL + "/v1"},
		Metadata:   map[string]any{"access_token": "default-token"},
	}
	exec := NewKimiExecutor(&config.Config{})
	req := cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(testK2FreshInput)}
	opts := k2Opts(false)
	resp, err := exec.Execute(context.Background(), auth, req, opts)
	if err != nil {
		t.Fatalf("default native Kimi Responses failed: %v", err)
	}
	if !bytes.Equal(resp.Payload, nativeBody) {
		t.Fatalf("default native path altered bytes:\ngot  %s\nwant %s", resp.Payload, nativeBody)
	}
	pathsMu.Lock()
	pathsSnap := append([]string(nil), paths...)
	pathsMu.Unlock()
	if len(pathsSnap) != 1 || pathsSnap[0] != "/v1/responses" {
		t.Fatalf("default path hit unexpected endpoints: %v", pathsSnap)
	}
	if got := exec.RequestToFormat(req, opts); got != sdktranslator.FormatOpenAIResponse {
		t.Fatalf("RequestToFormat changed: %v", got)
	}
}

func TestKimiPlaintextChatExecutorStreamUsageGateAndSSECaps(t *testing.T) {
	finishUsage := "data: {\"id\":\"c-b\",\"object\":\"chat.completion.chunk\",\"created\":1700000300,\"model\":\"k2.7-code\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":2,\"total_tokens\":13}}\n\n"
	doneLine := "data: [DONE]\n\n"
	baseLine := "data: {\"id\":\"c-b\",\"object\":\"chat.completion.chunk\",\"created\":1700000300,\"model\":\"k2.7-code\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"boundary\"}}]}"
	exactLine := baseLine + strings.Repeat(" ", helps.KimiPlaintextChatMaxSSELineBytes-len(baseLine))
	if len(exactLine) != helps.KimiPlaintextChatMaxSSELineBytes {
		t.Fatal("bad exactLine length")
	}
	overLine := "data: " + strings.Repeat("z", helps.KimiPlaintextChatMaxSSELineBytes+1-len("data: "))

	// Scanner exact-line fixtures above are separate from event-byte fixtures: exactLine pads with
	// trailing spaces to MaxSSELineBytes and is trimmed before JSON parse (tests line/scanner cap only).
	// Event byte-count definition identical to executePlaintextChatResponsesStream:
	// sseLine has no CR/LF; scanner token = sseLine (ScanLines strips only "\n"); trimmed = bytes.TrimSpace(line);
	// rawData = trimmed[len("data:"):] (spaces after "data:" count in rawData).
	// frameDataBytes = sum(len(rawData_i)) + (k-1) interline newline separators (1 byte per extra line).
	pumpRawLen := func(sseLine string) int {
		if strings.ContainsAny(sseLine, "\r\n") {
			t.Fatalf("fixture SSE line contains CR/LF, not one scanner token")
		}
		trimmed := bytes.TrimSpace([]byte(sseLine))
		if !bytes.HasPrefix(trimmed, []byte("data:")) {
			t.Fatalf("fixture SSE line missing data: prefix")
		}
		return len(trimmed[len("data:"):])
	}

	part1Open := `{"system_fingerprint":"`
	part1Close := `",`
	part2Text := `"id":"chatcmpl-eb","object":"chat.completion.chunk","model":"k2.7-code",`
	part3Text := `"choices":[{"index":0,"delta":{"content":"ok"}}]}`

	// buildEvent3 splits a valid chat.completion.chunk JSON object across 3 data: lines at token
	// boundaries. dataPrefix is only ASCII spaces between "data:" and JSON, so rawData = dataPrefix+content
	// and stored trimmed segment = content. countedTarget = sum(len(rawData)) + 2 separators.
	buildEvent3 := func(dataPrefix string, countedTarget int) (string, [3]int) {
		if strings.Trim(dataPrefix, " ") != "" {
			t.Fatalf("dataPrefix must contain only spaces")
		}
		overhead := 3*len(dataPrefix) + len(part1Open) + len(part1Close) + len(part2Text) + len(part3Text) + 2
		fill := countedTarget - overhead
		if fill <= 0 {
			t.Fatalf("non-positive fixture fill for target %d", countedTarget)
		}
		contents := [3]string{
			part1Open + strings.Repeat("a", fill) + part1Close,
			part2Text,
			part3Text,
		}
		var raws [3]int
		var lines [3]string
		for i := range contents {
			lines[i] = "data:" + dataPrefix + contents[i]
			if len(lines[i]) > helps.KimiPlaintextChatMaxSSELineBytes {
				t.Fatalf("fixture line %d length %d exceeds MaxSSELineBytes", i, len(lines[i]))
			}
			raws[i] = pumpRawLen(lines[i])
			if raws[i] != len(dataPrefix)+len(contents[i]) {
				t.Fatalf("fixture raw length line %d = %d, want %d", i, raws[i], len(dataPrefix)+len(contents[i]))
			}
		}
		counted := raws[0] + raws[1] + raws[2] + 2
		if counted != countedTarget {
			t.Fatalf("fixture counted event bytes = %d, want %d", counted, countedTarget)
		}
		joined := contents[0] + "\n" + contents[1] + "\n" + contents[2]
		if len(joined) != countedTarget-3*len(dataPrefix) {
			t.Fatalf("joined payload length invariant failed: len=%d counted=%d", len(joined), counted)
		}
		if !ojson.ValidBytes([]byte(joined)) {
			t.Fatal("3-line event fixture joined payload is not valid JSON")
		}
		return lines[0] + "\n" + lines[1] + "\n" + lines[2] + "\n\n", raws
	}

	maxEventB := helps.KimiPlaintextChatMaxEventDataBytes
	bodies := map[string]string{
		"missing_usage_before_done":             "data: {\"id\":\"c-u\",\"object\":\"chat.completion.chunk\",\"created\":1700000300,\"model\":\"k2.7-code\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"}}]}\n\ndata: {\"id\":\"c-u\",\"object\":\"chat.completion.chunk\",\"created\":1700000300,\"model\":\"k2.7-code\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" + doneLine,
		"line_cap_plus_one_fails":               overLine + "\n\n" + finishUsage + doneLine,
		"line_exact_cap_passes":                 exactLine + "\n\n" + finishUsage + doneLine,
		"empty_data_lines_over_count_cap":       strings.Repeat("data:\n", helps.KimiPlaintextChatMaxEventDataLines+1),
		"multiline_without_blank_separator_eof": "data: {\"a\":1}\ndata: {\"b\":2}\n",
	}
	wantFail := map[string]bool{
		"missing_usage_before_done":             true,
		"line_cap_plus_one_fails":               true,
		"line_exact_cap_passes":                 false,
		"empty_data_lines_over_count_cap":       true,
		"multiline_without_blank_separator_eof": true,
	}
	orderedNames := []string{
		"missing_usage_before_done",
		"line_cap_plus_one_fails",
		"empty_data_lines_over_count_cap",
		"multiline_without_blank_separator_eof",
		"line_exact_cap_passes",
	}

	// Exact and cap+1 counted-size fixtures with 1 space after "data:", no space, and 3 leading spaces.
	// All over fixtures have rawSum == maxEventB-1 and 2 separators -> counted == maxEventB+1: lines 1-2
	// pass and line 3 is refused by separator-aware pump state. A pump adding only len(rawData) to
	// frameDataBytes would wrongly accept line 3 (asserted explicitly below via buggyCur simulation).
	type eventCapCase struct {
		name       string
		dataPrefix string
		wantFail   bool
	}
	evCases := []eventCapCase{
		{"event_bytes_exact_cap_passes", " ", false},
		{"event_bytes_cap_plus_one_fails", " ", true},
		{"event_bytes_exact_cap_no_space_passes", "", false},
		{"event_bytes_cap_plus_one_no_space_fails", "", true},
		{"event_bytes_exact_cap_leading_spaces_passes", "   ", false},
		{"event_bytes_cap_plus_one_leading_spaces_fails", "   ", true},
	}
	for _, ec := range evCases {
		target := maxEventB
		if ec.wantFail {
			target = maxEventB + 1
		}
		evt, raws := buildEvent3(ec.dataPrefix, target)
		rawSum := raws[0] + raws[1] + raws[2]
		if !helps.KimiPlaintextChatCanAppendEventData(0, 0, raws[0]) ||
			!helps.KimiPlaintextChatCanAppendEventData(raws[0], 1, raws[1]) {
			t.Fatalf("%s: lines 1 and 2 must pass CanAppendEventData", ec.name)
		}
		if !ec.wantFail {
			if rawSum+2 != maxEventB {
				t.Fatalf("%s: exact fixture rawSum+2=%d != %d", ec.name, rawSum+2, maxEventB)
			}
			if !helps.KimiPlaintextChatCanAppendEventData(raws[0]+1+raws[1], 2, raws[2]) {
				t.Fatalf("%s: exact line 3 must pass CanAppendEventData", ec.name)
			}
			// A second full-cap event exercises the per-frame counter reset.
			bodies[ec.name] = evt + evt + finishUsage + doneLine
		} else {
			if rawSum != maxEventB-1 {
				t.Fatalf("%s: over rawSum=%d, want %d", ec.name, rawSum, maxEventB-1)
			}
			if helps.KimiPlaintextChatCanAppendEventData(raws[0]+1+raws[1], 2, raws[2]) {
				t.Fatalf("%s: over line 3 must fail CanAppendEventData", ec.name)
			}
			// Omitting the prior separator would accept this oversized event.
			buggyCur := raws[0] + raws[1]
			if !helps.KimiPlaintextChatCanAppendEventData(buggyCur, 2, raws[2]) {
				t.Fatalf("%s: fixture fails to discriminate missing-separator pump bug", ec.name)
			}
			bodies[ec.name] = evt + finishUsage + doneLine
		}
		wantFail[ec.name] = ec.wantFail
		orderedNames = append(orderedNames, ec.name)
	}

	mode := "missing_usage_before_done"
	var modeMu sync.Mutex
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		modeMu.Lock()
		curMode := mode
		modeMu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, bodies[curMode])
	}))
	defer srv.Close()

	ctx := k2CtxWithTransport(t.Context(), k2VerifiedTransport(t, srv))
	exec := NewKimiExecutor(&config.Config{})
	auth := k2ExecAuth(srv.URL + "/v1")

	for _, name := range orderedNames {
		t.Run(name, func(t *testing.T) {
			modeMu.Lock()
			mode = name
			modeMu.Unlock()
			res, errStream := exec.ExecuteStream(ctx, auth, cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(testK2FreshInput)}, k2Opts(true))
			if errStream != nil || res == nil {
				t.Fatalf("expected established stream for %s, got res=%v err=%v", name, res, errStream)
			}
			errCount := 0
			completedCount := 0
			incompleteCount := 0
			var firstErr error
			var completedUsage ojson.Result
			for ch := range res.Chunks {
				if ch.Err != nil {
					errCount++
					if firstErr == nil {
						firstErr = ch.Err
					}
					continue
				}
				trimmed := ch.Payload
				if idx := bytes.Index(trimmed, []byte("data:")); idx >= 0 {
					trimmed = bytes.TrimSpace(trimmed[idx+len("data:"):])
				}
				switch ojson.GetBytesNoCopy(trimmed, "type").String() {
				case "response.completed":
					completedCount++
					completedUsage = ojson.GetBytesNoCopy(trimmed, "response.usage")
				case "response.incomplete":
					incompleteCount++
				}
			}
			if wantFail[name] {
				if errCount != 1 || completedCount != 0 || incompleteCount != 0 {
					t.Fatalf("%s: got errCount=%d completed=%d incomplete=%d, want exactly one Err and zero terminal events", name, errCount, completedCount, incompleteCount)
				}
				if tr, ok := firstErr.(interface{ IsStreamTruncated() bool }); !ok || !tr.IsStreamTruncated() {
					t.Fatalf("%s: terminal error must be stream-truncated request-scoped statusErr, got %T %v", name, firstErr, firstErr)
				}
			} else {
				if errCount != 0 || completedCount != 1 || incompleteCount != 0 {
					t.Fatalf("%s: got errCount=%d completed=%d incomplete=%d, want clean completed stream", name, errCount, completedCount, incompleteCount)
				}
				if !completedUsage.IsObject() || completedUsage.Get("total_tokens").Int() != 13 {
					t.Fatalf("%s: completed usage missing or wrong: %s", name, completedUsage.Raw)
				}
			}
		})
	}
}

func TestKimiPlaintextChatExecutorRefSchemaOrderAndTurn2Reasoning(t *testing.T) {
	nonstreamChat := "{\"id\":\"chatcmpl-k2-ref\",\"object\":\"chat.completion\",\"created\":1700000400,\"model\":\"k2.7-code\",\"choices\":[{\"index\":0,\"message\":{\"role\":\"assistant\",\"content\":\"done\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":31,\"completion_tokens\":12,\"total_tokens\":43}}"
	var mu sync.Mutex
	bodies := make([]string, 0)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, nonstreamChat)
	}))
	defer srv.Close()

	ctx := k2CtxWithTransport(t.Context(), k2VerifiedTransport(t, srv))
	exec := NewKimiExecutor(&config.Config{})
	auth := k2ExecAuth(srv.URL + "/v1")

	refTools := `[{"type":"namespace","name":"agents","tools":[{"type":"function","name":"send_message","description":"Send","parameters":{"type":"object","properties":{"message":{"$ref":"#/$defs/msgField"},"target":{"type":"string","description":"recipient path","pattern":"^/root/"}},"$defs":{"msgField":{"type":"string","encrypted":true,"description":"message body"}},"required":["message","target"]}}]}]`
	refPayload := []byte(`{"model":"k2.7-code","tools":` + refTools + `,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"ref schema test"}]}]}`)

	// A benign payload Default rule proves payload config runs once AFTER built-in
	// normalization and is not invoked a second time.
	cfgDefault := &config.Config{Payload: config.PayloadConfig{Default: []config.PayloadRule{{
		Models: []config.PayloadModelRule{{Name: "*", Protocol: "openai"}},
		Params: map[string]any{"temperature": 0.6},
	}}}}
	execCfg := NewKimiExecutor(cfgDefault)

	mu.Lock()
	beforeLen := len(bodies)
	mu.Unlock()
	beforeEval := helps.PayloadConfigEvaluationCount()
	resp, err := execCfg.Execute(ctx, auth, cliproxyexecutor.Request{Model: "k2.7-code", Payload: refPayload}, k2Opts(false))
	if err != nil {
		t.Fatalf("$ref/$defs message tool must be normalized before encrypted strip, got refusal: %v", err)
	}
	if delta := helps.PayloadConfigEvaluationCount() - beforeEval; delta != 1 {
		t.Fatalf("payload config evaluations = %d, want exactly 1", delta)
	}
	if len(resp.Payload) == 0 {
		t.Fatal("empty response on $ref schema request")
	}
	mu.Lock()
	sentSnap := append([]string(nil), bodies[beforeLen:]...)
	mu.Unlock()
	if len(sentSnap) != 1 {
		t.Fatalf("expected 1 upstream dispatch, got %d", len(sentSnap))
	}
	sent := sentSnap[0]
	if strings.Contains(sent, `"encrypted":true`) || strings.Contains(sent, `"encrypted": true`) {
		t.Fatalf("inlined message.encrypted marker reached upstream: %s", sent)
	}
	params := ojson.GetBytesNoCopy([]byte(sent), "tools.0.function.parameters")
	if !params.IsObject() || params.Get("$defs").Exists() || params.Get("properties.message").Get("$ref").Exists() {
		t.Fatalf("$defs/$ref not inlined by normalizeKimiToolsDoc: %s", params.Raw)
	}
	if params.Get("properties.message.encrypted").Exists() {
		t.Fatalf("properties.message.encrypted still present: %s", params.Raw)
	}
	if params.Get("properties.message.type").String() != "string" || params.Get("properties.message.description").String() != "message body" {
		t.Fatalf("unrelated message schema fields lost: %s", params.Raw)
	}
	if params.Get("properties.target.description").String() != "recipient path" || params.Get("properties.target.pattern").String() != "^/root/" {
		t.Fatalf("unrelated target schema constraints lost: %s", params.Raw)
	}
	if ojson.GetBytesNoCopy([]byte(sent), "temperature").Float() != 0.6 {
		t.Fatalf("payload Default rule not applied once: %s", sent)
	}

	// Turn-2 reasoning + call (no EFA key, matching Codex non-OpenAI replay) + output
	// + plaintext agent_message through full executor Execute.
	turn2Input := `[{"type":"reasoning","id":"rs_a","summary":[{"type":"summary_text","text":"plan"}],"encrypted_content":null},{"type":"function_call","name":"send_message","namespace":"agents","call_id":"call_turn2_1","arguments":"{\"message\":\"go\",\"target\":\"/root/w\"}"},{"type":"function_call_output","call_id":"call_turn2_1","output":"sent"},{"type":"reasoning","id":"rs_b","summary":[],"encrypted_content":""},{"type":"agent_message","author":"/root/w","recipient":"/root","content":[{"type":"input_text","text":"agent reply body"}]}]`
	mu.Lock()
	beforeTurn2 := len(bodies)
	mu.Unlock()
	beforeEvalTurn2 := helps.PayloadConfigEvaluationCount()
	resp2, err2 := exec.Execute(ctx, auth, cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(turn2Input)}, k2Opts(false))
	if err2 != nil {
		t.Fatalf("turn2 multi-agent history refused at executor: %v", err2)
	}
	if delta := helps.PayloadConfigEvaluationCount() - beforeEvalTurn2; delta != 1 {
		t.Fatalf("turn2 payload evaluations = %d, want 1", delta)
	}
	if len(resp2.Payload) == 0 {
		t.Fatal("empty turn2 response")
	}
	mu.Lock()
	turn2Sent := append([]string(nil), bodies[beforeTurn2:]...)
	mu.Unlock()
	if len(turn2Sent) != 1 {
		t.Fatalf("turn2 expected 1 upstream dispatch, got %d", len(turn2Sent))
	}
	up2 := turn2Sent[0]
	if strings.Contains(up2, "encrypted_content") || strings.Contains(up2, "encrypted_function_args") {
		t.Fatalf("turn2 chat wire contains encrypted fields: %s", up2)
	}
	if !strings.Contains(up2, `"tool_call_id":"call_turn2_1"`) || !strings.Contains(up2, "agent reply body") {
		t.Fatalf("turn2 chat wire lost tool output or plaintext agent message: %s", up2)
	}

	// Explicit nonempty/array/object/bool/number reasoning encrypted_content values
	// and null on non-reasoning items refuse with zero upstream dispatch.
	for _, tc := range []struct {
		name string
		val  string
		typ  string
	}{
		{"nonempty string", `"cipher text"`, "reasoning"},
		{"array", `["x"]`, "reasoning"},
		{"object", `{"a":1}`, "reasoning"},
		{"bool true", `true`, "reasoning"},
		{"bool false", `false`, "reasoning"},
		{"number", `42`, "reasoning"},
		{"null on message", `null`, "message"},
	} {
		t.Run("refuse "+tc.name, func(t *testing.T) {
			var item string
			if tc.typ == "reasoning" {
				item = `{"type":"reasoning","summary":[],"encrypted_content":` + tc.val + `}`
			} else {
				item = `{"type":"message","role":"user","content":"hi","encrypted_content":` + tc.val + `}`
			}
			mu.Lock()
			beforeHits := len(bodies)
			mu.Unlock()
			beforeE := helps.PayloadConfigEvaluationCount()
			_, errR := exec.Execute(ctx, auth, cliproxyexecutor.Request{Model: "k2.7-code", Payload: k2ExecPayload(`[` + item + `]`)}, k2Opts(false))
			assertK2TerminalRefusal(t, errR, "encrypted_content_input")
			if delta := helps.PayloadConfigEvaluationCount() - beforeE; delta != 0 {
				t.Fatalf("pre-payload refusal ran payload config %d times", delta)
			}
			mu.Lock()
			afterHits := len(bodies)
			mu.Unlock()
			if afterHits != beforeHits {
				t.Fatalf("upstream dispatch occurred on encrypted_content refusal: %d -> %d", beforeHits, afterHits)
			}
		})
	}
}
