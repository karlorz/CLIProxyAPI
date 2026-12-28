package helps

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/MoeForge/moego/ojson"
	translatorcommon "github.com/router-for-me/CLIProxyAPI/v8/internal/translator/common"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

func testKimiPlaintextRouteAuth(baseURL string) *cliproxyauth.Auth {
	return &cliproxyauth.Auth{
		ID:       "auth-k2-unit",
		Provider: "kimi",
		Attributes: map[string]string{
			"base_url":                         baseURL,
			KimiPlaintextChatContractAttr:      KimiPlaintextChatContractVersion,
			KimiPlaintextChatBaseURLAttr:       baseURL,
			KimiPlaintextChatModelAttr:         "kimi-plaintext-k2",
			KimiPlaintextChatUpstreamModelAttr: "k2.7-code",
		},
	}
}

func TestKimiPlaintextChatRouteGateAndPins(t *testing.T) {
	base := "https://api.moonshot.ai/v1"
	if KimiPlaintextChatEnabled(nil) {
		t.Fatal("nil auth must not enable K2")
	}
	if KimiPlaintextChatEnabled(&cliproxyauth.Auth{Provider: "kimi"}) {
		t.Fatal("missing attribute must not enable K2")
	}
	if _, err := ValidateKimiPlaintextChatRoute(&cliproxyauth.Auth{Provider: "kimi"}, "kimi-plaintext-k2", "kimi-plaintext-k2"); err == nil {
		t.Fatal("missing opt-in must fail route validation")
	}

	route, err := ValidateKimiPlaintextChatRoute(testKimiPlaintextRouteAuth(base), "kimi-plaintext-k2", "kimi-plaintext-k2")
	if err != nil {
		t.Fatalf("valid route rejected: %v", err)
	}
	if route.ChatURL != "https://api.moonshot.ai/v1/chat/completions" || route.UpstreamModel != "k2.7-code" {
		t.Fatalf("unexpected route fields: %+v", route)
	}
	okURL, _ := url.Parse(route.ChatURL)
	if errVerify := route.VerifyFinalResponse(&http.Response{Request: &http.Request{URL: okURL}}); errVerify != nil {
		t.Fatalf("pinned final URL rejected: %v", errVerify)
	}
	for _, bad := range []string{
		"https://api.moonshot.ai/v1/chat/completions?x=1",
		"https://api.moonshot.ai:8443/v1/chat/completions",
		"https://evil.moonshot.ai/v1/chat/completions",
		"http://api.moonshot.ai/v1/chat/completions",
		"https://user@api.moonshot.ai/v1/chat/completions",
		"https://api.moonshot.ai/v1/responses",
	} {
		u, errParse := url.Parse(bad)
		if errParse != nil {
			t.Fatal(errParse)
		}
		if errVerify := route.VerifyFinalResponse(&http.Response{Request: &http.Request{URL: u}}); errVerify == nil {
			t.Fatalf("mismatched final URL accepted: %s", bad)
		}
	}

	typoVersion := testKimiPlaintextRouteAuth(base)
	typoVersion.Attributes[KimiPlaintextChatContractAttr] = "v2"
	if !KimiPlaintextChatEnabled(typoVersion) {
		t.Fatal("non-empty typo version must enter strict gate rather than falling back")
	}
	if _, errTypo := ValidateKimiPlaintextChatRoute(typoVersion, "kimi-plaintext-k2", "kimi-plaintext-k2"); errTypo == nil {
		t.Fatal("typo version must fail validation")
	}

	cases := []struct {
		name      string
		mutate    func(*cliproxyauth.Auth)
		reqModel  string
		reqModels string
	}{
		{"provider mismatch", func(a *cliproxyauth.Auth) { a.Provider = "openai" }, "kimi-plaintext-k2", "kimi-plaintext-k2"},
		{"attribute base_url override", func(a *cliproxyauth.Auth) { a.Attributes["base_url"] = "https://other.example/v1" }, "kimi-plaintext-k2", "kimi-plaintext-k2"},
		{"metadata base_url override", func(a *cliproxyauth.Auth) {
			delete(a.Attributes, "base_url")
			a.Metadata = map[string]any{"base_url": "https://meta-override.example/v1"}
		}, "kimi-plaintext-k2", "kimi-plaintext-k2"},
		{"http scheme pin", func(a *cliproxyauth.Auth) {
			a.Attributes["base_url"] = "http://api.moonshot.ai/v1"
			a.Attributes[KimiPlaintextChatBaseURLAttr] = "http://api.moonshot.ai/v1"
		}, "kimi-plaintext-k2", "kimi-plaintext-k2"},
		{"query in pin", func(a *cliproxyauth.Auth) {
			a.Attributes[KimiPlaintextChatBaseURLAttr] = "https://api.moonshot.ai/v1?x=1"
			a.Attributes["base_url"] = "https://api.moonshot.ai/v1?x=1"
		}, "kimi-plaintext-k2", "kimi-plaintext-k2"},
		{"base model alias mismatch", func(a *cliproxyauth.Auth) {}, "gpt-6.1-sol", "gpt-6.1-sol"},
		{"requested metadata alias mismatch", func(a *cliproxyauth.Auth) {}, "kimi-plaintext-k2", "gpt-6.1-sol"},
		{"gpt model pin rejected", func(a *cliproxyauth.Auth) { a.Attributes[KimiPlaintextChatModelAttr] = "gpt-6.1-sol" }, "gpt-6.1-sol", "gpt-6.1-sol"},
		{"wildcard upstream model", func(a *cliproxyauth.Auth) { a.Attributes[KimiPlaintextChatUpstreamModelAttr] = "*" }, "kimi-plaintext-k2", "kimi-plaintext-k2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := testKimiPlaintextRouteAuth(base)
			tc.mutate(a)
			if _, errCase := ValidateKimiPlaintextChatRoute(a, tc.reqModel, tc.reqModels); errCase == nil {
				t.Fatalf("expected route refusal for %s", tc.name)
			}
		})
	}
}

func testKimiPlaintextResponsesInput() []byte {
	return []byte(`{
  "model": "kimi-plaintext-k2",
  "tools": [
    {"type": "namespace", "name": "agents", "description": "Agent tools", "tools": [
      {"type": "function", "name": "spawn_agent", "parameters": {"type": "object", "properties": {"message": {"type": "string", "encrypted": true}, "task_name": {"type": "string"}}, "required": ["message"]}},
      {"type": "function", "name": "send_message", "parameters": {"type": "object", "properties": {"message": {"type": "string", "encrypted": true}, "target": {"type": "string"}}, "required": ["message", "target"]}},
      {"type": "function", "name": "followup_task", "parameters": {"type": "object", "properties": {"message": {"type": "string", "encrypted": true}, "target": {"type": "string"}}, "required": ["message", "target"]}}
    ]},
    {"type": "function", "name": "exec_command", "parameters": {"type": "object", "properties": {"cmd": {"type": "string"}}}}
  ],
  "input": [
    {"type": "message", "role": "user", "content": [{"type": "input_text", "text": "Start worker and ask status"}]},
    {"type": "function_call", "name": "spawn_agent", "namespace": "agents", "call_id": "call_spawn_1", "arguments": "{\"message\":\"build task\",\"task_name\":\"worker\"}", "encrypted_function_args": []},
    {"type": "function_call_output", "call_id": "call_spawn_1", "output": [{"type": "input_text", "text": "Spawned agent /root/worker (id=123)"}]},
    {"type": "function_call", "name": "send_message", "namespace": "agents", "call_id": "call_send_2", "arguments": "{\"target\":\"/root/worker\",\"message\":\"status?\"}"},
    {"type": "function_call_output", "call_id": "call_send_2", "output": "Message queued to /root/worker"},
    {"type": "agent_message", "author": "/root/worker", "recipient": "/root", "content": [{"type": "input_text", "text": "Message Type: PLAIN\nPayload:\nWorker is healthy"}]}
  ]
}`)
}

func TestKimiPlaintextChatInputPreflightAndRoundtrip(t *testing.T) {
	norm, allowed, err := PrepareKimiPlaintextChatResponsesInput(testKimiPlaintextResponsesInput())
	if err != nil {
		t.Fatalf("supported input refused: %v", err)
	}
	for _, key := range []string{"agents\x00spawn_agent", "agents\x00send_message", "agents\x00followup_task"} {
		if _, ok := allowed[key]; !ok {
			t.Fatalf("expected stamp target %q present, got %v", key, allowed)
		}
	}
	if len(allowed) != 3 {
		t.Fatalf("unexpected stamp target set: %v", allowed)
	}
	if got := ojson.GetBytesNoCopy(norm, "input.5.type").String(); got != "message" {
		t.Fatalf("plaintext agent_message not normalized to message: %s", got)
	}
	if got := ojson.GetBytesNoCopy(norm, "input.5.role").String(); got != "user" {
		t.Fatalf("plaintext agent_message role: %s", got)
	}

	chatEnv := sdktranslator.TranslateRequestEnvelopeDoc(context.Background(), sdktranslator.FormatOpenAIResponse, sdktranslator.FormatOpenAI, sdktranslator.RequestEnvelope{
		Format: sdktranslator.FormatOpenAIResponse,
		Model:  "k2.7-code",
		Stream: false,
		Body:   norm,
	})
	if chatEnv.Err != nil {
		t.Fatalf("chat translation error: %v", chatEnv.Err)
	}
	doc, errDoc := PrepareKimiPlaintextChatBody(chatEnv.Doc, "k2.7-code", false)
	if errDoc != nil {
		t.Fatalf("chat body prep failed: %v", errDoc)
	}
	if errVal := ValidateKimiPlaintextChatFinalDoc(doc, "k2.7-code", false); errVal != nil {
		t.Fatalf("clean chat doc failed final validation: %v", errVal)
	}
	chatBody := doc.Bytes()
	if strings.Contains(string(chatBody), `"encrypted":true`) || strings.Contains(string(chatBody), `"encrypted": true`) {
		t.Fatalf("encrypted schema marker survived normalization: %s", chatBody)
	}
	// Meaningful tool outputs must survive as tool messages.
	if !bytes.Contains(chatBody, []byte("Spawned agent /root/worker (id=123)")) || !bytes.Contains(chatBody, []byte("Message queued to /root/worker")) {
		t.Fatalf("tool outputs missing from chat messages: %s", chatBody)
	}

	wantArgs := "{\"target\":\"/root/worker\",\"message\":\"exact \\\"quoted\\\"\\nline snow\"}"
	chatResp := []byte("{\"id\":\"chatcmpl-k2-1\",\"object\":\"chat.completion\",\"created\":1700000000,\"model\":\"k2.7-code\",\"choices\":[{\"index\":0,\"message\":{\"role\":\"assistant\",\"content\":\"\",\"tool_calls\":[{\"id\":\"call_new_send\",\"type\":\"function\",\"function\":{\"name\":\"agents__send_message\",\"arguments\":\"{\\\"target\\\":\\\"/root/worker\\\",\\\"message\\\":\\\"exact \\\\\\\"quoted\\\\\\\"\\\\nline snow\\\"}\"}},{\"id\":\"call_exec\",\"type\":\"function\",\"function\":{\"name\":\"exec_command\",\"arguments\":\"{\\\"cmd\\\":\\\"ls\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}],\"usage\":{\"prompt_tokens\":19,\"completion_tokens\":8,\"total_tokens\":27}}")
	var param any
	out := sdktranslator.TranslateNonStream(context.Background(), sdktranslator.FormatOpenAI, sdktranslator.FormatOpenAIResponse, "kimi-plaintext-k2", norm, chatBody, chatResp, &param)
	stamped, errStamp := StampKimiPlaintextChatNonStream(out, allowed)
	if errStamp != nil {
		t.Fatalf("nonstream stamp failed: %v", errStamp)
	}
	stampDoc := ojson.NewDoc(stamped)
	outputs := stampDoc.Get("output").Array()
	foundSend := false
	foundExec := false
	for _, item := range outputs {
		name := item.Get("name").String()
		if name == "send_message" {
			foundSend = true
			if item.Get("namespace").String() != "agents" || item.Get("call_id").String() != "call_new_send" {
				t.Fatalf("identity lost on send_message: %s", item.Raw)
			}
			if !item.Get("encrypted_function_args").Exists() || len(item.Get("encrypted_function_args").Array()) != 0 {
				t.Fatalf("expected explicit [] on synthesized agents send_message: %s", item.Raw)
			}
			if item.Get("arguments").String() != wantArgs {
				t.Fatalf("arguments bytes changed: got %q want %q", item.Get("arguments").String(), wantArgs)
			}
		}
		if name == "exec_command" {
			foundExec = true
			if item.Get("encrypted_function_args").Exists() {
				t.Fatalf("non-message tool must not receive []: %s", item.Raw)
			}
		}
	}
	if !foundSend || !foundExec {
		t.Fatalf("expected both send_message and exec_command in output: %s", stamped)
	}
}

func TestKimiPlaintextChatInputNegativeCases(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"encrypted agent_message", `{"model":"kimi-plaintext-k2","input":[{"type":"agent_message","role":"user","content":[{"type":"encrypted_content","encrypted_content":"CIPHER_SENTINEL"}]}]}`},
		{"encrypted reasoning", `{"model":"kimi-plaintext-k2","input":[{"type":"reasoning","summary":[],"encrypted_content":"CIPHER_REASON"}]}`},
		{"nonempty EFA", `{"model":"kimi-plaintext-k2","input":[{"type":"function_call","call_id":"c1","name":"send_message","namespace":"agents","arguments":"{\"message\":\"CIPHER\"}","encrypted_function_args":["message"]}]}`},
		{"non-array EFA", `{"model":"kimi-plaintext-k2","input":[{"type":"function_call","call_id":"c1","name":"send_message","namespace":"agents","arguments":"{}","encrypted_function_args":"message"}]}`},
		{"image content part", `{"model":"kimi-plaintext-k2","input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":"https://x"}]}]}`},
		{"media tool output part", `{"model":"kimi-plaintext-k2","input":[{"type":"function_call","call_id":"c1","name":"exec_command","arguments":"{}","namespace":"functions"},{"type":"function_call_output","call_id":"c1","output":[{"type":"input_image","image_url":"https://x"}]}]}`},
		{"custom tool call history", `{"model":"kimi-plaintext-k2","input":[{"type":"custom_tool_call","call_id":"c1","name":"apply_patch","input":"***"}]}`},
		{"custom tool declaration", `{"model":"kimi-plaintext-k2","tools":[{"type":"custom","name":"apply_patch"}],"input":[{"type":"message","role":"user","content":"hi"}]}`},
		{"web search tool", `{"model":"kimi-plaintext-k2","tools":[{"type":"web_search"}],"input":"hi"}`},
		{"nested namespace", `{"model":"kimi-plaintext-k2","tools":[{"type":"namespace","name":"a","tools":[{"type":"namespace","name":"b","tools":[]}]}],"input":"hi"}`},
		{"previous_response_id", `{"model":"kimi-plaintext-k2","previous_response_id":"resp_123","input":"hi"}`},
		{"background mode", `{"model":"kimi-plaintext-k2","background":true,"input":"hi"}`},
		{"forced tool choice", `{"model":"kimi-plaintext-k2","tool_choice":{"type":"function","name":"send_message"},"input":"hi"}`},
		{"orphan tool output", `{"model":"kimi-plaintext-k2","input":[{"type":"function_call_output","call_id":"missing","output":"orphan"}]}`},
		{"unpaired call", `{"model":"kimi-plaintext-k2","input":[{"type":"function_call","call_id":"c1","name":"send_message","namespace":"agents","arguments":"{\"message\":\"hi\"}"}]}`},
		{"output before call", `{"model":"kimi-plaintext-k2","input":[{"type":"function_call_output","call_id":"c1","output":"early"},{"type":"function_call","call_id":"c1","name":"send_message","namespace":"agents","arguments":"{\"message\":\"hi\"}"}]}`},
		{"encrypted include", `{"model":"kimi-plaintext-k2","include":["reasoning.encrypted_content"],"input":"hi"}`},
		{"compaction item", `{"model":"kimi-plaintext-k2","input":[{"type":"compaction","encrypted_content":"CIPHER"}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, _, errCase := PrepareKimiPlaintextChatResponsesInput([]byte(tc.body))
			if errCase == nil || out != nil {
				t.Fatalf("expected fail-closed refusal for %s, got err=%v out=%s", tc.name, errCase, out)
			}
		})
	}
}

func TestKimiPlaintextChatFinalDocReadOnlyValidation(t *testing.T) {
	chat := []byte(`{"model":"k2.7-code","stream":false,"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}],"tools":[{"type":"function","function":{"name":"agents__send_message","parameters":{"type":"object","properties":{"message":{"type":"string"}}}}}]}`)
	build := func() *ojson.Doc {
		d, err := PrepareKimiPlaintextChatBody(ojson.NewDoc(chat), "k2.7-code", false)
		if err != nil {
			t.Fatalf("prepare failed: %v", err)
		}
		return d
	}
	if err := ValidateKimiPlaintextChatFinalDoc(build(), "k2.7-code", false); err != nil {
		t.Fatalf("clean doc rejected: %v", err)
	}

	cases := []struct {
		name string
		mut  func(*ojson.Doc)
	}{
		{"override reintroduces encrypted", func(d *ojson.Doc) { _ = d.Set("tools.0.function.parameters.properties.message.encrypted", true) }},
		{"override encrypted string value", func(d *ojson.Doc) { _ = d.Set("tools.0.function.parameters.properties.message.encrypted", "true") }},
		{"override encrypted_function_args", func(d *ojson.Doc) { _ = d.Set("tools.0.encrypted_function_args", []string{}) }},
		{"override encrypted_content", func(d *ojson.Doc) { _ = d.Set("messages.0.encrypted_content", "x") }},
		{"override model", func(d *ojson.Doc) { _ = d.Set("model", "gpt-6.1-sol") }},
		{"override stream flag", func(d *ojson.Doc) { _ = d.Set("stream", true) }},
		{"override custom tool", func(d *ojson.Doc) { _ = d.Set("tools.0.type", "custom") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := build()
			tc.mut(d)
			before := d.Bytes()
			if err := ValidateKimiPlaintextChatFinalDoc(d, "k2.7-code", false); err == nil {
				t.Fatalf("override violation not rejected: %s", tc.name)
			}
			after := d.Bytes()
			if !bytes.Equal(before, after) {
				t.Fatalf("read-only validation mutated payload: before=%s after=%s", before, after)
			}
		})
	}
}

func TestKimiPlaintextChatFinalDocStreamUsageAndBooleanTypes(t *testing.T) {
	chatStream := []byte(`{"model":"k2.7-code","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"hi"}]}`)
	buildStream := func() *ojson.Doc {
		d, err := PrepareKimiPlaintextChatBody(ojson.NewDoc(chatStream), "k2.7-code", true)
		if err != nil {
			t.Fatalf("prepare stream failed: %v", err)
		}
		return d
	}
	if err := ValidateKimiPlaintextChatFinalDoc(buildStream(), "k2.7-code", true); err != nil {
		t.Fatalf("clean stream doc rejected: %v", err)
	}
	streamCases := []struct {
		name       string
		mut        func(*ojson.Doc)
		wantReason string
	}{
		{"stream numeric one", func(d *ojson.Doc) { _ = d.Set("stream", 1) }, "final_stream_overridden"},
		{"stream string true", func(d *ojson.Doc) { _ = d.Set("stream", "true") }, "final_stream_overridden"},
		{"stream numeric zero", func(d *ojson.Doc) { _ = d.Set("stream", 0) }, "final_stream_overridden"},
		{"include_usage missing", func(d *ojson.Doc) { _ = d.Delete("stream_options.include_usage") }, "final_stream_options_overridden"},
		{"include_usage false", func(d *ojson.Doc) { _ = d.Set("stream_options.include_usage", false) }, "final_stream_options_overridden"},
		{"include_usage string true", func(d *ojson.Doc) { _ = d.Set("stream_options.include_usage", "true") }, "final_stream_options_overridden"},
		{"stream_options removed", func(d *ojson.Doc) { _ = d.Delete("stream_options") }, "final_stream_options_overridden"},
	}
	for _, tc := range streamCases {
		t.Run(tc.name, func(t *testing.T) {
			d := buildStream()
			tc.mut(d)
			before := d.Bytes()
			errVal := ValidateKimiPlaintextChatFinalDoc(d, "k2.7-code", true)
			if errVal == nil {
				t.Fatalf("stream violation not rejected: %s", tc.name)
			}
			if ce, ok := errVal.(*KimiPlaintextChatContractError); !ok || ce.Reason != tc.wantReason {
				t.Fatalf("reason got %v want %s", errVal, tc.wantReason)
			}
			if after := d.Bytes(); !bytes.Equal(before, after) {
				t.Fatalf("validator mutated doc: before=%s after=%s", before, after)
			}
		})
	}
	// Non-stream stream field non-boolean also fails closed.
	dn, err := PrepareKimiPlaintextChatBody(ojson.NewDocString(`{"model":"k2.7-code","messages":[{"role":"user","content":"hi"}]}`), "k2.7-code", false)
	if err != nil {
		t.Fatal(err)
	}
	_ = dn.Set("stream", "false")
	if errNonBool := ValidateKimiPlaintextChatFinalDoc(dn, "k2.7-code", false); errNonBool == nil {
		t.Fatal("non-boolean stream string false must be refused")
	}
}

func TestKimiPlaintextChatStampPreservesDeclarationsAndStreamAgreement(t *testing.T) {
	allowed := map[string]struct{}{"agents\x00send_message": {}}
	nonstream := []byte(`{"id":"resp-1","object":"response","status":"completed","output":[{"id":"fc_1","type":"function_call","status":"completed","name":"send_message","namespace":"agents","call_id":"c1","arguments":"{\"message\":\"hi\"}"},{"id":"fc_2","type":"function_call","status":"completed","name":"send_message","namespace":"agents","call_id":"c2","arguments":"{\"message\":\"x\"}","encrypted_function_args":["message"]},{"id":"fc_3","type":"function_call","status":"completed","name":"send_message","namespace":"other","call_id":"c3","arguments":"{\"message\":\"y\"}"}],"usage":{"input_tokens":3,"output_tokens":4,"total_tokens":7}}`)
	out, err := StampKimiPlaintextChatNonStream(nonstream, allowed)
	if err != nil {
		t.Fatal(err)
	}
	arr := ojson.GetBytesNoCopy(out, "output").Array()
	if len(arr[0].Get("encrypted_function_args").Array()) != 0 || !arr[0].Get("encrypted_function_args").Exists() {
		t.Fatalf("item 0 not stamped with []: %s", arr[0].Raw)
	}
	if !arr[1].Get("encrypted_function_args").IsArray() || len(arr[1].Get("encrypted_function_args").Array()) != 1 || arr[1].Get("encrypted_function_args.0").String() != "message" {
		t.Fatalf("existing declaration contents changed: %s", arr[1].Raw)
	}
	if arr[2].Get("encrypted_function_args").Exists() {
		t.Fatalf("undeclared namespace got []: %s", arr[2].Raw)
	}

	if _, errFail := StampKimiPlaintextChatNonStream([]byte(`{"status":"failed","error":{"message":"bad"},"output":[]}`), allowed); errFail == nil {
		t.Fatal("failed response must not be stamped as completed")
	}

	// Item-bearing SSE frames must agree on the item declaration.
	addedItem := `{"id":"fc_1","type":"function_call","status":"in_progress","name":"send_message","namespace":"agents","call_id":"c1","arguments":""}`
	doneItem := `{"id":"fc_1","type":"function_call","status":"completed","name":"send_message","namespace":"agents","call_id":"c1","arguments":"{\"message\":\"hi\"}"}`
	frames := [][]byte{
		translatorcommon.SSEEventData("response.output_item.added", []byte(`{"type":"response.output_item.added","output_index":0,"item":`+addedItem+`}`)),
		translatorcommon.SSEEventData("response.function_call_arguments.delta", []byte(`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_1","delta":"{}"}`)),
		translatorcommon.SSEEventData("response.output_item.done", []byte(`{"type":"response.output_item.done","output_index":0,"item":`+doneItem+`}`)),
		translatorcommon.SSEEventData("response.completed", []byte(`{"type":"response.completed","response":{"status":"completed","output":[`+doneItem+`],"usage":{"input_tokens":3,"output_tokens":4,"total_tokens":7}}}`)),
	}
	for i, frame := range frames {
		got, failed, errFrame := StampKimiPlaintextChatStreamChunk(frame, allowed)
		if errFrame != nil || failed {
			t.Fatalf("unexpected frame result i=%d err=%v failed=%v", i, errFrame, failed)
		}
		if i == 1 {
			if !bytes.Equal(got, frame) {
				t.Fatalf("delta frame should be byte-identical: %q vs %q", got, frame)
			}
			continue
		}
		rawData := ""
		for _, line := range bytes.Split(got, []byte("\n")) {
			if bytes.HasPrefix(line, []byte("data:")) {
				rawData = strings.TrimSpace(string(line[len("data:"):]))
			}
		}
		switch i {
		case 0, 2:
			item := ojson.GetBytesNoCopy([]byte(rawData), "item")
			if !item.Get("encrypted_function_args").Exists() || len(item.Get("encrypted_function_args").Array()) != 0 {
				t.Fatalf("frame %d item missing []: %s", i, rawData)
			}
		case 3:
			item := ojson.GetBytesNoCopy([]byte(rawData), "response.output.0")
			if !item.Get("encrypted_function_args").Exists() || len(item.Get("encrypted_function_args").Array()) != 0 {
				t.Fatalf("completed output missing []: %s", rawData)
			}
			if ojson.GetBytesNoCopy([]byte(rawData), "response.usage.total_tokens").Int() != 7 {
				t.Fatalf("usage not preserved: %s", rawData)
			}
		}
	}

	failFrame := translatorcommon.SSEEventData("response.failed", []byte(`{"type":"response.failed","response":{"status":"failed","output":[]}}`))
	gotFail, failedFlag, errFailFrame := StampKimiPlaintextChatStreamChunk(failFrame, allowed)
	if errFailFrame != nil || !failedFlag || !bytes.Equal(gotFail, failFrame) || bytes.Contains(gotFail, []byte("encrypted_function_args")) {
		t.Fatalf("failed frame handling wrong: got=%s failed=%v err=%v", gotFail, failedFlag, errFailFrame)
	}
}

type failClosedRoundTripper struct{}

func (failClosedRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, io.EOF
}

func TestKimiPlaintextChatHTTPClientTLSAndRedirect(t *testing.T) {
	baseAuthURL := func(raw string) *cliproxyauth.Auth {
		return testKimiPlaintextRouteAuth(raw)
	}

	targetHits := atomic.Int32{}
	var targetAuth atomic.Value
	targetAuth.Store("")
	targetSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		targetAuth.Store(r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"bad"}`))
	}))
	defer targetSrv.Close()

	mode := "ok"
	var modeMu sync.Mutex
	mainHits := atomic.Int32{}
	mainSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mainHits.Add(1)
		modeMu.Lock()
		curMode := mode
		modeMu.Unlock()
		if curMode == "redirect" {
			http.Redirect(w, r, targetSrv.URL+"/v1/chat/completions", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-ok","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer mainSrv.Close()

	pool := x509.NewCertPool()
	pool.AddCert(mainSrv.Certificate())
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}

	newClient := func(transport *http.Transport, baseURL string) (*http.Client, *KimiPlaintextChatRoute, error) {
		route, err := ValidateKimiPlaintextChatRoute(baseAuthURL(baseURL), "kimi-plaintext-k2", "kimi-plaintext-k2")
		if err != nil {
			return nil, nil, err
		}
		base := &http.Client{Transport: transport}
		client, err := NewKimiPlaintextChatHTTPClient(base, route)
		if err != nil {
			return nil, nil, err
		}
		return client, route, nil
	}

	client, route, err := newClient(tr, mainSrv.URL+"/v1")
	if err != nil {
		t.Fatalf("valid TLS client rejected: %v", err)
	}
	req, _ := http.NewRequest(http.MethodPost, route.ChatURL, bytes.NewReader([]byte(`{"model":"k2.7-code","messages":[{"role":"user","content":"hi"}]}`)))
	req.Header.Set("Authorization", "Bearer synthetic-k2-bearer-sentinel")
	resp, errDo := client.Do(req)
	if errDo != nil {
		t.Fatalf("verified HTTPS request failed: %v", errDo)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	errVerify := route.VerifyFinalResponse(resp)
	if resp.StatusCode != http.StatusOK || errVerify != nil {
		t.Fatalf("unexpected response status=%d verify=%v body=%s", resp.StatusCode, errVerify, body)
	}

	// Cross-origin redirect must never deliver the bearer to the target origin.
	modeMu.Lock()
	mode = "redirect"
	modeMu.Unlock()
	redirReq, _ := http.NewRequest(http.MethodPost, route.ChatURL, bytes.NewReader([]byte(`{"model":"k2.7-code","messages":[{"role":"user","content":"hi"}]}`)))
	redirReq.Header.Set("Authorization", "Bearer synthetic-k2-bearer-sentinel")
	redirResp, errRedir := client.Do(redirReq)
	if errRedir != nil {
		t.Fatalf("redirect response with ErrUseLastResponse should return response, got err: %v", errRedir)
	}
	_ = redirResp.Body.Close()
	if redirResp.StatusCode != http.StatusFound || targetHits.Load() != 0 || targetAuth.Load().(string) != "" {
		t.Fatalf("redirect leak guard failed: status=%d targetHits=%d targetAuth=%q", redirResp.StatusCode, targetHits.Load(), targetAuth.Load())
	}

	// InsecureSkipVerify transport must be refused before any request goes out.
	badPoolTr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	beforeMain := mainHits.Load()
	if _, _, errBadTLS := newClient(badPoolTr, mainSrv.URL+"/v1"); errBadTLS == nil {
		t.Fatal("InsecureSkipVerify transport accepted")
	}
	if mainHits.Load() != beforeMain {
		t.Fatal("request dispatched despite TLS config refusal")
	}
	// Custom unverifiable RoundTripper cannot prove TLS verification: fail closed.
	routeOnly, _ := ValidateKimiPlaintextChatRoute(baseAuthURL(mainSrv.URL+"/v1"), "kimi-plaintext-k2", "kimi-plaintext-k2")
	if _, errCustom := NewKimiPlaintextChatHTTPClient(&http.Client{Transport: failClosedRoundTripper{}}, routeOnly); errCustom == nil {
		t.Fatal("unverifiable custom RoundTripper accepted")
	}
}

func TestKimiPlaintextChatReasoningEncryptedContentCompatibility(t *testing.T) {
	// Turn-2 Codex multi-agent history: non-stream None => encrypted_content:null,
	// stream Some("") => encrypted_content:"", and absent EFA on replayed function_call
	// (client.rs:1448 strips EFA on non-OpenAI replay without touching arguments).
	body := `{"model":"kimi-plaintext-k2","tools":[{"type":"namespace","name":"agents","tools":[{"type":"function","name":"send_message","parameters":{"type":"object","properties":{"message":{"type":"string","encrypted":true},"target":{"type":"string"}}}}]}],"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"turn1 task"}]},{"type":"reasoning","id":"rs_ns","summary":[{"type":"summary_text","text":"nonstream plan"}],"encrypted_content":null},{"type":"reasoning","id":"rs_st","summary":[{"type":"summary_text","text":"stream plan"}],"encrypted_content":""},{"type":"reasoning","id":"rs_absent","summary":[]},{"type":"function_call","name":"send_message","namespace":"agents","call_id":"call_t2_send","arguments":"{\"message\":\"ping worker\",\"target\":\"/root/worker\"}"},{"type":"function_call_output","call_id":"call_t2_send","output":[{"type":"input_text","text":"queued ok"}]},{"type":"agent_message","author":"/root/worker","recipient":"/root","content":[{"type":"input_text","text":"worker plaintext reply"}]}]}`
	if !ojson.ValidBytes([]byte(body)) {
		t.Fatalf("reasoning compatibility fixture body is not valid JSON before preflight: len=%d", len(body))
	}
	norm, allowed, err := PrepareKimiPlaintextChatResponsesInput([]byte(body))
	if err != nil {
		t.Fatalf("reasoning null/empty placeholders must be accepted: %v", err)
	}
	if _, ok := allowed["agents\x00send_message"]; !ok {
		t.Fatalf("send_message stamp target missing: %v", allowed)
	}
	if bytes.Contains(norm, []byte("encrypted_content")) {
		t.Fatalf("normalized pre-translation payload still contains encrypted_content: %s", norm)
	}
	inputArr := ojson.GetBytesNoCopy(norm, "input").Array()
	if len(inputArr) != 7 {
		t.Fatalf("normalized input item count = %d, want 7", len(inputArr))
	}
	if inputArr[4].Get("encrypted_function_args").Exists() {
		t.Fatalf("input function_call EFA must not be fabricated by preflight: %s", inputArr[4].Raw)
	}
	if inputArr[6].Get("type").String() != "message" || inputArr[6].Get("role").String() != "user" {
		t.Fatalf("plaintext agent_message not rewritten to user message: %s", inputArr[6].Raw)
	}

	env := sdktranslator.TranslateRequestEnvelopeDoc(context.Background(), sdktranslator.FormatOpenAIResponse, sdktranslator.FormatOpenAI, sdktranslator.RequestEnvelope{
		Format: sdktranslator.FormatOpenAIResponse,
		Model:  "k2.7-code",
		Stream: false,
		Body:   norm,
	})
	if env.Err != nil {
		t.Fatalf("turn2 chat translation failed: %v", env.Err)
	}
	doc, errPrep := PrepareKimiPlaintextChatBody(env.Doc, "k2.7-code", false)
	if errPrep != nil {
		t.Fatalf("turn2 chat body prep failed: %v", errPrep)
	}
	if errVal := ValidateKimiPlaintextChatFinalDoc(doc, "k2.7-code", false); errVal != nil {
		t.Fatalf("turn2 final validation failed: %v", errVal)
	}
	msgs := doc.Get("messages").Array()
	// Expected: user(turn1 task), assistant(tool_call call_t2_send), tool(call_t2_send), user(worker plaintext reply).
	assertK2ChatMessageOrder(t, msgs, []string{
		"user:turn1 task",
		"assistant_calls:call_t2_send",
		"tool:call_t2_send",
		"user:worker plaintext reply",
	})
	if strings.Contains(string(doc.Bytes()), "encrypted_content") {
		t.Fatalf("chat wire still contains encrypted_content: %s", doc.Bytes())
	}

	badValues := []string{`"cipher-blob"`, `["message"]`, `{"x":1}`, `true`, `false`, `0`, `123`}
	for _, bv := range badValues {
		badBody := `{"model":"kimi-plaintext-k2","input":[{"type":"reasoning","summary":[],"encrypted_content":` + bv + `}]}`
		out, _, errBad := PrepareKimiPlaintextChatResponsesInput([]byte(badBody))
		if errBad == nil || out != nil {
			t.Fatalf("reasoning encrypted_content=%s must be refused, got out=%s err=%v", bv, out, errBad)
		}
	}
	otherBad := []string{
		`{"model":"kimi-plaintext-k2","input":[{"type":"reasoning","summary":[{"type":"summary_text","text":"s","encrypted_content":null}]}]}`,
		`{"model":"kimi-plaintext-k2","input":[{"type":"reasoning","summary":[],"encrypted_content":"","meta":{"encrypted_content":null}}]}`,
		`{"model":"kimi-plaintext-k2","input":[{"type":"message","role":"user","content":"hi","encrypted_content":null}]}`,
		`{"model":"kimi-plaintext-k2","input":[{"type":"message","role":"user","content":"hi","encrypted_content":""}]}`,
		`{"model":"kimi-plaintext-k2","input":[{"type":"function_call","name":"exec_command","namespace":"functions","call_id":"c1","arguments":"{}","encrypted_content":""},{"type":"function_call_output","call_id":"c1","output":"ok"}]}`,
	}
	for i, nb := range otherBad {
		out, _, errOther := PrepareKimiPlaintextChatResponsesInput([]byte(nb))
		if errOther == nil || out != nil {
			t.Fatalf("other encrypted_content case %d must be refused, got err=%v", i, errOther)
		}
	}
}

func assertK2ChatMessageOrder(t *testing.T, msgs []ojson.Result, want []string) {
	t.Helper()
	if len(msgs) != len(want) {
		t.Fatalf("chat message count got %d want %d", len(msgs), len(want))
	}
	for i, spec := range want {
		m := msgs[i]
		role := m.Get("role").String()
		var got string
		switch {
		case strings.HasPrefix(spec, "user:"):
			if role != "user" {
				t.Fatalf("chat message[%d] role = %q, want user", i, role)
			}
			if m.Get("content").Type == ojson.String {
				got = "user:" + m.Get("content").String()
			} else {
				got = "user:" + m.Get("content.0.text").String()
			}
		case strings.HasPrefix(spec, "assistant_calls:"):
			if role != "assistant" {
				t.Fatalf("chat message[%d] role = %q, want assistant", i, role)
			}
			ids := make([]string, 0)
			for _, tc := range m.Get("tool_calls").Array() {
				ids = append(ids, tc.Get("id").String())
			}
			got = "assistant_calls:" + strings.Join(ids, ",")
		case strings.HasPrefix(spec, "tool:"):
			if role != "tool" {
				t.Fatalf("chat message[%d] role = %q, want tool", i, role)
			}
			got = "tool:" + m.Get("tool_call_id").String()
		default:
			t.Fatalf("unknown order spec %q", spec)
		}
		if got != spec {
			t.Fatalf("chat message[%d] = %q, want %q", i, got, spec)
		}
	}
}

func TestKimiPlaintextChatToolHistoryInterleavingPreflight(t *testing.T) {
	tools := `,"tools":[{"type":"namespace","name":"agents","tools":[{"type":"function","name":"send_message","parameters":{"type":"object","properties":{"message":{"type":"string"}}}}]}]`
	call := func(id string) string {
		return `{"type":"function_call","name":"send_message","namespace":"agents","call_id":"` + id + `","arguments":"{\"message\":\"hi ` + id + `\"}"}`
	}
	out := func(id string) string {
		return `{"type":"function_call_output","call_id":"` + id + `","output":"result ` + id + `"}`
	}
	usr := func(text string) string {
		return `{"type":"message","role":"user","content":[{"type":"input_text","text":"` + text + `"}]}`
	}
	dev := `{"type":"message","role":"developer","content":"follow policy"}`
	agt := `{"type":"agent_message","author":"/root/w","recipient":"/root","content":[{"type":"input_text","text":"interleaved agent instruction"}]}`
	rz := `{"type":"reasoning","summary":[{"type":"summary_text","text":"mid tool reasoning"}],"encrypted_content":null}`

	positive := []struct {
		name  string
		input string
		want  []string
	}{
		{
			name:  "sequential call output batches with trailing user",
			input: `[` + usr("start") + `,` + call("c_a") + `,` + out("c_a") + `,` + call("c_b") + `,` + out("c_b") + `,` + usr("after") + `]`,
			want:  []string{"user:start", "assistant_calls:c_a", "tool:c_a", "assistant_calls:c_b", "tool:c_b", "user:after"},
		},
		{
			name:  "parallel call batch then parallel outputs then agent_message",
			input: `[` + usr("go") + `,` + call("c_p1") + `,` + call("c_p2") + `,` + out("c_p1") + `,` + out("c_p2") + `,` + agt + `]`,
			want:  []string{"user:go", "assistant_calls:c_p1,c_p2", "tool:c_p1", "tool:c_p2", "user:" + "interleaved agent instruction"},
		},
		{
			name:  "leading reasoning before parallel batch merges cleanly",
			input: `[` + rz + `,` + call("c_r1") + `,` + call("c_r2") + `,` + out("c_r1") + `,` + out("c_r2") + `]`,
			want:  []string{"assistant_calls:c_r1,c_r2", "tool:c_r1", "tool:c_r2"},
		},
	}
	for _, tc := range positive {
		t.Run(tc.name, func(t *testing.T) {
			reqBody := []byte(`{"model":"kimi-plaintext-k2"` + tools + `,"input":` + tc.input + `}`)
			if !ojson.ValidBytes(reqBody) {
				t.Fatalf("positive interleaving fixture bytes are not valid JSON before preflight: len=%d", len(reqBody))
			}
			norm, _, errIn := PrepareKimiPlaintextChatResponsesInput(reqBody)
			if errIn != nil {
				t.Fatalf("supported tool batch refused: %v", errIn)
			}
			env := sdktranslator.TranslateRequestEnvelopeDoc(context.Background(), sdktranslator.FormatOpenAIResponse, sdktranslator.FormatOpenAI, sdktranslator.RequestEnvelope{
				Format: sdktranslator.FormatOpenAIResponse,
				Model:  "k2.7-code",
				Stream: false,
				Body:   norm,
			})
			if env.Err != nil {
				t.Fatalf("translation failed: %v", env.Err)
			}
			doc, errB := PrepareKimiPlaintextChatBody(env.Doc, "k2.7-code", false)
			if errB != nil {
				t.Fatalf("prepare chat body failed: %v", errB)
			}
			assertK2ChatMessageOrder(t, doc.Get("messages").Array(), tc.want)
		})
	}

	negatives := []struct {
		name  string
		input string
	}{
		{"interleaved user instruction", `[` + call("c_a") + `,` + usr("user interject") + `,` + out("c_a") + `]`},
		{"interleaved developer instruction", `[` + call("c_a") + `,` + dev + `,` + out("c_a") + `]`},
		{"interleaved agent_message plaintext", `[` + call("c_a") + `,` + agt + `,` + out("c_a") + `]`},
		{"interleaved reasoning after call", `[` + call("c_a") + `,` + rz + `,` + out("c_a") + `]`},
		{"interleaved reasoning between calls", `[` + call("c_a") + `,` + rz + `,` + call("c_b") + `,` + out("c_a") + `,` + out("c_b") + `]`},
		{"new call batch after outputs started while prior open", `[` + call("c_a") + `,` + call("c_b") + `,` + out("c_a") + `,` + call("c_c") + `,` + out("c_c") + `,` + out("c_b") + `]`},
		{"additional_tools while call open", `[` + call("c_a") + `,{"type":"additional_tools","tools":[{"type":"function","name":"exec_command","parameters":{"type":"object"}}]},` + out("c_a") + `]`},
	}
	for _, tc := range negatives {
		t.Run(tc.name, func(t *testing.T) {
			reqBody := []byte(`{"model":"kimi-plaintext-k2"` + tools + `,"input":` + tc.input + `}`)
			if !ojson.ValidBytes(reqBody) {
				t.Fatalf("negative interleaving fixture bytes are not valid JSON before preflight: len=%d", len(reqBody))
			}
			res, _, errN := PrepareKimiPlaintextChatResponsesInput(reqBody)
			if errN == nil || res != nil {
				t.Fatalf("expected interleaved refusal, got res=%s err=%v", res, errN)
			}
			ce, ok := errN.(*KimiPlaintextChatContractError)
			if !ok || ce.Reason != "interleaved_tool_history" {
				t.Fatalf("expected explicit interleaved_tool_history reason, got %v", errN)
			}
		})
	}
}

func TestKimiPlaintextChatSSEEventCapArithmeticBoundaries(t *testing.T) {
	if KimiPlaintextChatMaxSSELineBytes != 8<<20 || KimiPlaintextChatMaxEventDataBytes != 8<<20 || KimiPlaintextChatMaxEventDataLines != 1024 {
		t.Fatalf("dedicated K2 SSE caps drifted: line=%d bytes=%d lines=%d",
			KimiPlaintextChatMaxSSELineBytes, KimiPlaintextChatMaxEventDataBytes, KimiPlaintextChatMaxEventDataLines)
	}
	maxData := KimiPlaintextChatMaxEventDataBytes
	maxLines := KimiPlaintextChatMaxEventDataLines
	maxInt := int(^uint(0) >> 1)

	cases := []struct {
		name       string
		curB, curL int
		add        int
		want       bool
	}{
		{"first line exact byte cap", 0, 0, maxData, true},
		{"first line over byte cap", 0, 0, maxData + 1, false},
		{"second line separator leaves one byte", maxData - 1, 1, 0, true},
		{"second line separator plus one overflows by one", maxData - 1, 1, 1, false},
		{"zero remaining separator cannot fit", maxData, 1, 0, false},
		{"max remaining with zero lines allows zero byte data", maxData, 0, 0, true},
		{"line count boundary last line allowed", 0, maxLines - 1, 0, true},
		{"line count boundary exceeded by zero-length line", 0, maxLines, 0, false},
		{"line count and byte cap both max", maxData, maxLines, 0, false},
		{"overflow safe maxInt current", maxInt, 1, maxInt, false},
		{"overflow safe maxInt add", 0, 1, maxInt, false},
		{"negative current bytes rejected", -1, 0, 0, false},
		{"negative current lines rejected", 0, -1, 0, false},
		{"negative add rejected", 0, 0, -1, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := KimiPlaintextChatCanAppendEventData(tc.curB, tc.curL, tc.add)
			if got != tc.want {
				t.Fatalf("KimiPlaintextChatCanAppendEventData(%d,%d,%d) = %v, want %v", tc.curB, tc.curL, tc.add, got, tc.want)
			}
		})
	}

	// Simulate per-frame reset across many full-cap empty-line frames: each new
	// frame starts from (0,0) and is accepted independently of prior frames.
	curB, curL := 0, 0
	for frame := 0; frame < 5; frame++ {
		for l := 0; l < maxLines; l++ {
			if !KimiPlaintextChatCanAppendEventData(curB, curL, 0) {
				t.Fatalf("frame %d line %d unexpectedly refused before reset", frame, l)
			}
			curL++
		}
		if KimiPlaintextChatCanAppendEventData(curB, curL, 0) {
			t.Fatalf("frame %d line beyond cap accepted", frame)
		}
		curB, curL = 0, 0
	}
}
