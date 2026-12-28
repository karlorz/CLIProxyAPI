package helps

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/thinking"
	translatorcommon "github.com/router-for-me/CLIProxyAPI/v8/internal/translator/common"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

// Administrator-owned auth.Attributes keys for the opt-in K2 plaintext chat boundary.
// They are never read from client headers or model display names.
const (
	KimiPlaintextChatContractAttr      = "kimi_plaintext_chat_contract"
	KimiPlaintextChatBaseURLAttr       = "kimi_plaintext_chat_base_url"
	KimiPlaintextChatModelAttr         = "kimi_plaintext_chat_model"
	KimiPlaintextChatUpstreamModelAttr = "kimi_plaintext_chat_upstream_model"

	KimiPlaintextChatContractVersion   = "v1"
	KimiPlaintextChatErrorCode         = "kimi_plaintext_chat_contract_refused"
	KimiPlaintextChatMaxResponseBytes  = 64 << 20
	KimiPlaintextChatMaxSSELineBytes   = 8 << 20
	KimiPlaintextChatMaxEventDataBytes = 8 << 20
	KimiPlaintextChatMaxEventDataLines = 1024

	stampKeySeparator = "\x00"
)

// KimiPlaintextChatContractError carries a fixed internal reason token, never upstream or user text.
type KimiPlaintextChatContractError struct {
	Reason string
}

func (e *KimiPlaintextChatContractError) Error() string {
	if e == nil || e.Reason == "" {
		return "kimi plaintext chat contract refused"
	}
	return "kimi plaintext chat contract refused: " + e.Reason
}

func kimiPlaintextContractErr(reason string) error {
	return &KimiPlaintextChatContractError{Reason: reason}
}

func sanitizeKimiPlaintextReason(reason string) string {
	if reason == "" {
		return "contract_refused"
	}
	out := make([]byte, 0, len(reason))
	for i := 0; i < len(reason) && len(out) < 64; i++ {
		c := reason[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		return "contract_refused"
	}
	return string(out)
}

// KimiPlaintextChatRefusalError builds a terminal request-scoped 422 refusal.
// Conductor treats RequestTerminatedError as request-scoped/invalid for retry
// (conductor_cooldown.go isRequestScopedError -> isRequestInvalidError ->
// conductor_selection.go shouldRetryAfterErrorWithAttempted), so it never fails
// over to another credential inside CPA, and handlers emit it as DirectResponse.
func KimiPlaintextChatRefusalError(err error) *cliproxyexecutor.RequestTerminatedError {
	reason := "contract_refused"
	var contractErr *KimiPlaintextChatContractError
	if errors.As(err, &contractErr) && contractErr != nil {
		reason = sanitizeKimiPlaintextReason(contractErr.Reason)
	}
	doc := ojson.NewDocString(`{"error":{"message":"Kimi plaintext chat route refused the request without cross-provider failover.","type":"invalid_request_error","code":"","param":"input","reason":""}}`)
	_ = doc.Set("error.code", KimiPlaintextChatErrorCode)
	_ = doc.Set("error.reason", reason)
	return &cliproxyexecutor.RequestTerminatedError{
		HTTPStatus: http.StatusUnprocessableEntity,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       doc.Bytes(),
	}
}

// KimiPlaintextChatRefusal builds a canonical 422 refusal from a fixed reason token.
func KimiPlaintextChatRefusal(reason string) *cliproxyexecutor.RequestTerminatedError {
	return KimiPlaintextChatRefusalError(kimiPlaintextContractErr(sanitizeKimiPlaintextReason(reason)))
}

// KimiPlaintextChatEnabled reports whether the credential carries a non-empty K2
// opt-in marker. Any non-empty marker enters strict K2 validation so a typo in
// the contract version fails closed instead of falling back to native Responses.
// When absent or empty, all existing executor paths remain untouched.
func KimiPlaintextChatEnabled(auth *cliproxyauth.Auth) bool {
	return auth != nil && auth.Attributes != nil && strings.TrimSpace(auth.Attributes[KimiPlaintextChatContractAttr]) != ""
}

func isKimiPlaintextMessageTool(name string) bool {
	switch name {
	case "spawn_agent", "send_message", "followup_task":
		return true
	default:
		return false
	}
}

// KimiPlaintextChatRoute is the verified per-attempt route and model binding.
type KimiPlaintextChatRoute struct {
	AuthID        string
	Provider      string
	BaseURL       string
	ChatURL       string
	Model         string
	UpstreamModel string

	expectedScheme string
	expectedHost   string
	expectedPath   string
}

func parseKimiPlaintextHTTPSBase(raw string) (*url.URL, error) {
	if raw == "" || strings.TrimSpace(raw) != raw {
		return nil, kimiPlaintextContractErr("base_url_pin_format")
	}
	u, errParse := url.Parse(raw)
	if errParse != nil || u.Scheme != "https" || u.Opaque != "" || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" {
		return nil, kimiPlaintextContractErr("base_url_pin_format")
	}
	if u.Hostname() != strings.ToLower(u.Hostname()) || strings.HasSuffix(u.Hostname(), ".") {
		return nil, kimiPlaintextContractErr("base_url_pin_host")
	}
	if u.Path != "" && (path.Clean(u.Path) != u.Path || strings.HasSuffix(u.Path, "/")) {
		return nil, kimiPlaintextContractErr("base_url_pin_path")
	}
	return u, nil
}

// ValidateKimiPlaintextChatRoute verifies provider, credential attributes,
// post-override resolved base URL, and explicit requested/upstream model pins.
func ValidateKimiPlaintextChatRoute(auth *cliproxyauth.Auth, reqModel, requestedModel string) (*KimiPlaintextChatRoute, error) {
	if auth == nil || auth.Provider != "kimi" {
		return nil, kimiPlaintextContractErr("provider_mismatch")
	}
	if strings.TrimSpace(auth.Attributes[KimiPlaintextChatContractAttr]) != KimiPlaintextChatContractVersion {
		return nil, kimiPlaintextContractErr("contract_version")
	}
	pinnedBase := strings.TrimRight(strings.TrimSpace(auth.Attributes[KimiPlaintextChatBaseURLAttr]), "/")
	baseURL, errBase := parseKimiPlaintextHTTPSBase(pinnedBase)
	if errBase != nil {
		return nil, errBase
	}
	// ResolveKimiBaseURL applies auth.Attributes["base_url"] then auth.Metadata["base_url"].
	resolvedBase := strings.TrimRight(strings.TrimSpace(ResolveKimiBaseURL(auth)), "/")
	if resolvedBase != pinnedBase {
		return nil, kimiPlaintextContractErr("resolved_base_url_override")
	}
	resolvedURL, errResolved := parseKimiPlaintextHTTPSBase(resolvedBase)
	if errResolved != nil || resolvedURL.String() != baseURL.String() {
		return nil, kimiPlaintextContractErr("resolved_base_url_override")
	}

	pinnedModel := strings.TrimSpace(auth.Attributes[KimiPlaintextChatModelAttr])
	if pinnedModel == "" || strings.Contains(pinnedModel, "*") || strings.HasPrefix(strings.ToLower(pinnedModel), "gpt-") {
		return nil, kimiPlaintextContractErr("model_pin_invalid")
	}
	baseModel := strings.TrimSpace(thinking.ParseSuffix(reqModel).ModelName)
	requested := strings.TrimSpace(thinking.ParseSuffix(requestedModel).ModelName)
	if baseModel != pinnedModel || requested != pinnedModel {
		return nil, kimiPlaintextContractErr("model_contract_mismatch")
	}

	upstreamModel := strings.TrimSpace(auth.Attributes[KimiPlaintextChatUpstreamModelAttr])
	if upstreamModel == "" || strings.Contains(upstreamModel, "*") || strings.ContainsAny(upstreamModel, "\r\n") {
		return nil, kimiPlaintextContractErr("upstream_model_pin_invalid")
	}

	chatURL := ResolveKimiChatURL(auth)
	expectedChatURL := resolvedBase + "/v1/chat/completions"
	if strings.HasSuffix(resolvedBase, "/v1") {
		expectedChatURL = resolvedBase + "/chat/completions"
	}
	if chatURL != expectedChatURL {
		return nil, kimiPlaintextContractErr("chat_url_mismatch")
	}
	chatParsed, errChatParse := url.Parse(chatURL)
	if errChatParse != nil || chatParsed.Scheme != "https" || chatParsed.Host != baseURL.Host ||
		chatParsed.User != nil || chatParsed.RawQuery != "" || chatParsed.ForceQuery ||
		chatParsed.Fragment != "" || chatParsed.RawPath != "" {
		return nil, kimiPlaintextContractErr("chat_url_mismatch")
	}

	return &KimiPlaintextChatRoute{
		AuthID:         auth.ID,
		Provider:       auth.Provider,
		BaseURL:        resolvedBase,
		ChatURL:        chatURL,
		Model:          pinnedModel,
		UpstreamModel:  upstreamModel,
		expectedScheme: "https",
		expectedHost:   chatParsed.Host,
		expectedPath:   chatParsed.Path,
	}, nil
}

func (r *KimiPlaintextChatRoute) matchPinnedURL(u *url.URL) bool {
	return r != nil && u != nil &&
		u.Scheme == r.expectedScheme &&
		u.Host == r.expectedHost &&
		u.Path == r.expectedPath &&
		u.User == nil &&
		u.Opaque == "" &&
		u.RawPath == "" &&
		u.RawQuery == "" &&
		!u.ForceQuery &&
		u.Fragment == ""
}

// VerifyFinalResponse checks the final transport URL (after any client/redirect
// handling) before response bytes are read or emitted.
func (r *KimiPlaintextChatRoute) VerifyFinalResponse(resp *http.Response) error {
	if resp == nil || resp.Request == nil || !r.matchPinnedURL(resp.Request.URL) {
		return kimiPlaintextContractErr("final_url_mismatch")
	}
	return nil
}

// kimiPlaintextTransportVerifiesTLS proves the transport does not disable
// certificate or hostname verification and installs no custom verify bypass.
func kimiPlaintextTransportVerifiesTLS(rt http.RoundTripper, depth int) bool {
	if depth > 8 {
		return false
	}
	if rt == nil {
		return kimiPlaintextTransportVerifiesTLS(http.DefaultTransport, depth+1)
	}
	if tr, ok := rt.(*http.Transport); ok {
		cfg := tr.TLSClientConfig
		return cfg == nil || (!cfg.InsecureSkipVerify && cfg.VerifyPeerCertificate == nil && cfg.VerifyConnection == nil)
	}
	if unwrapper, ok := rt.(interface{ Unwrap() http.RoundTripper }); ok {
		return kimiPlaintextTransportVerifiesTLS(unwrapper.Unwrap(), depth+1)
	}
	return false
}

type kimiPlaintextPinnedRoundTripper struct {
	next  http.RoundTripper
	route *KimiPlaintextChatRoute
}

func (t *kimiPlaintextPinnedRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || !t.route.matchPinnedURL(req.URL) {
		return nil, kimiPlaintextContractErr("request_url_mismatch")
	}
	if !kimiPlaintextTransportVerifiesTLS(t.next, 0) {
		return nil, kimiPlaintextContractErr("tls_verification")
	}
	next := t.next
	if next == nil {
		next = http.DefaultTransport
	}
	return next.RoundTrip(req)
}

// NewKimiPlaintextChatHTTPClient wraps an existing client without weakening its
// transport/TLS settings. Redirects are never followed (http.ErrUseLastResponse),
// so Authorization is never forwarded to a redirect target; non-200 3xx responses
// are then refused by the caller. Timeout is explicitly zero.
func NewKimiPlaintextChatHTTPClient(base *http.Client, route *KimiPlaintextChatRoute) (*http.Client, error) {
	if base == nil || route == nil {
		return nil, kimiPlaintextContractErr("http_client_nil")
	}
	if !kimiPlaintextTransportVerifiesTLS(base.Transport, 0) {
		return nil, kimiPlaintextContractErr("tls_verification")
	}
	clone := *base
	clone.Timeout = 0
	clone.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	clone.Transport = &kimiPlaintextPinnedRoundTripper{next: base.Transport, route: route}
	return &clone, nil
}

func findKimiPlaintextEncryptedContentKey(res ojson.Result, insideProperties bool) string {
	if res.IsObject() {
		found := ""
		res.ForEach(func(k, v ojson.Result) bool {
			if !insideProperties && k.Str == "encrypted_content" {
				found = k.Str
				return false
			}
			if nested := findKimiPlaintextEncryptedContentKey(v, k.Str == "properties"); nested != "" {
				found = nested
				return false
			}
			return true
		})
		return found
	}
	if res.IsArray() {
		for _, child := range res.Array() {
			if nested := findKimiPlaintextEncryptedContentKey(child, false); nested != "" {
				return nested
			}
		}
	}
	return ""
}

func validateKimiPlaintextTextContent(content ojson.Result, allowOutputText bool) error {
	if content.Type == ojson.String {
		return nil
	}
	if !content.IsArray() {
		return kimiPlaintextContractErr("content_shape")
	}
	parts := content.Array()
	if len(parts) == 0 {
		return kimiPlaintextContractErr("content_empty_array")
	}
	for _, part := range parts {
		if !part.IsObject() {
			return kimiPlaintextContractErr("content_part_shape")
		}
		typ := strings.TrimSpace(part.Get("type").String())
		if typ != "input_text" && (typ != "output_text" || !allowOutputText) {
			return kimiPlaintextContractErr("unsupported_content_part")
		}
		if part.Get("text").Type != ojson.String {
			return kimiPlaintextContractErr("content_part_text")
		}
	}
	return nil
}

func validateKimiPlaintextTools(tools ojson.Result, namespaceContext string, allowed map[string]struct{}, depth int) error {
	if depth > 4 {
		return kimiPlaintextContractErr("tool_nesting")
	}
	if !tools.IsArray() {
		return kimiPlaintextContractErr("tools_shape")
	}
	for _, tool := range tools.Array() {
		if !tool.IsObject() {
			return kimiPlaintextContractErr("tool_shape")
		}
		typ := strings.TrimSpace(tool.Get("type").String())
		switch typ {
		case "function":
			name := strings.TrimSpace(tool.Get("name").String())
			if name == "" || strings.Contains(name, "*") {
				return kimiPlaintextContractErr("tool_function_name")
			}
			if params := tool.Get("parameters"); params.Exists() && !params.IsObject() {
				return kimiPlaintextContractErr("tool_parameters_shape")
			}
			if namespaceContext != "" && namespaceContext != "functions" && isKimiPlaintextMessageTool(name) {
				allowed[namespaceContext+stampKeySeparator+name] = struct{}{}
			}
		case "namespace":
			if namespaceContext != "" {
				return kimiPlaintextContractErr("nested_namespace")
			}
			ns := strings.TrimSpace(tool.Get("name").String())
			if ns == "" || ns == "functions" {
				return kimiPlaintextContractErr("namespace_reserved")
			}
			if tool.Get("children").Exists() {
				return kimiPlaintextContractErr("namespace_children_key")
			}
			children := tool.Get("tools")
			if !children.Exists() || !children.IsArray() {
				return kimiPlaintextContractErr("namespace_tools_missing")
			}
			if errNested := validateKimiPlaintextTools(children, ns, allowed, depth+1); errNested != nil {
				return errNested
			}
		default:
			return kimiPlaintextContractErr("unsupported_tool_type")
		}
	}
	return nil
}

// KimiPlaintextChatCanAppendEventData reports whether appending one more data: line
// of rawBytes (before trimming/cloning) stays within the dedicated K2 per-event
// raw data byte cap (including 1-byte newline separators) and data-line count cap.
// All arithmetic uses subtraction against non-negative bounds so it cannot wrap.
func KimiPlaintextChatCanAppendEventData(currentBytes, currentLines, rawBytes int) bool {
	if currentBytes < 0 || currentLines < 0 || rawBytes < 0 {
		return false
	}
	if currentLines >= KimiPlaintextChatMaxEventDataLines {
		return false
	}
	if currentBytes > KimiPlaintextChatMaxEventDataBytes {
		return false
	}
	sep := 0
	if currentLines > 0 {
		sep = 1
	}
	remaining := KimiPlaintextChatMaxEventDataBytes - currentBytes
	if sep > remaining {
		return false
	}
	return rawBytes <= remaining-sep
}

// PrepareKimiPlaintextChatResponsesInput validates supported Responses input
// before any translator rewrite and converts only strictly plaintext agent_message
// items into ordinary user messages on a dedicated *ojson.Doc. Encrypted content,
// nonempty encryption metadata, unsupported content parts/tool types, and unpaired
// tool history fail closed rather than being decoded, relabeled, or stripped.
func PrepareKimiPlaintextChatResponsesInput(payload []byte) (normalized []byte, allowed map[string]struct{}, err error) {
	if len(payload) == 0 || !ojson.ValidBytes(payload) {
		return nil, nil, kimiPlaintextContractErr("input_json_invalid")
	}
	doc := ojson.NewDoc(payload)
	allowed = make(map[string]struct{})

	if tools := doc.Get("tools"); tools.Exists() {
		if errTools := validateKimiPlaintextTools(tools, "", allowed, 0); errTools != nil {
			return nil, nil, errTools
		}
	}
	if prev := doc.Get("previous_response_id"); prev.Exists() && prev.Raw != "null" && strings.TrimSpace(prev.String()) != "" {
		return nil, nil, kimiPlaintextContractErr("previous_response_id")
	}
	if bg := doc.Get("background"); bg.Exists() && bg.Bool() {
		return nil, nil, kimiPlaintextContractErr("background_mode")
	}
	for _, key := range []string{"prompt", "conversation", "context_management"} {
		if field := doc.Get(key); field.Exists() && field.Raw != "null" {
			return nil, nil, kimiPlaintextContractErr("stateful_feature")
		}
	}
	if include := doc.Get("include"); include.Exists() {
		if !include.IsArray() {
			return nil, nil, kimiPlaintextContractErr("include_shape")
		}
		for _, entry := range include.Array() {
			if strings.Contains(entry.String(), "encrypted") {
				return nil, nil, kimiPlaintextContractErr("include_encrypted")
			}
		}
	}
	if choice := doc.Get("tool_choice"); choice.Exists() {
		if choice.Type != ojson.String {
			return nil, nil, kimiPlaintextContractErr("tool_choice_shape")
		}
		switch strings.TrimSpace(choice.String()) {
		case "auto", "none", "required":
		default:
			return nil, nil, kimiPlaintextContractErr("tool_choice_value")
		}
	}

	input := doc.Get("input")
	if input.Type == ojson.String {
		if strings.TrimSpace(input.String()) == "" {
			return nil, nil, kimiPlaintextContractErr("empty_input")
		}
		return doc.Bytes(), allowed, nil
	}
	if !input.IsArray() {
		return nil, nil, kimiPlaintextContractErr("input_shape")
	}

	items := input.Array()
	callCounts := make(map[string]int)
	outputCounts := make(map[string]int)
	callPos := make(map[string]int)
	outputPos := make(map[string]int)
	openCalls := make(map[string]struct{})
	outputsStarted := false

	for i, item := range items {
		itemType := strings.TrimSpace(item.Get("type").String())
		if itemType == "" && strings.TrimSpace(item.Get("role").String()) != "" {
			itemType = "message"
		}
		// Codex serde always writes reasoning.encrypted_content (null for None,
		// "" for Some("")). Allow only absent/null/"" on the top-level reasoning
		// field and delete placeholders on the isolated doc before any recursive
		// scan or translation; every other value and every nested key still fails.
		if itemType == "reasoning" {
			if ec := item.Get("encrypted_content"); ec.Exists() {
				if ec.Type != ojson.Null && !(ec.Type == ojson.String && ec.String() == "") {
					return nil, nil, kimiPlaintextContractErr("encrypted_content_input")
				}
				ecPath := fmt.Sprintf("input.%d.encrypted_content", i)
				if errDel := doc.Delete(ecPath); errDel != nil {
					return nil, nil, kimiPlaintextContractErr("input_normalize_failed")
				}
				item = doc.Get(fmt.Sprintf("input.%d", i))
			}
		}
		if findKimiPlaintextEncryptedContentKey(item, false) != "" {
			return nil, nil, kimiPlaintextContractErr("encrypted_content_input")
		}
		// Strict preflight order: while any call awaits its output, refuse any
		// non-call/non-output item (user/agent message, reasoning, extra tools)
		// rather than letting AlignOpenAIToolCallMessages reorder instructions.
		if len(openCalls) > 0 && itemType != "function_call" && itemType != "function_call_output" {
			return nil, nil, kimiPlaintextContractErr("interleaved_tool_history")
		}
		switch itemType {
		case "message":
			role := strings.TrimSpace(item.Get("role").String())
			switch role {
			case "user", "system", "developer", "assistant":
			default:
				return nil, nil, kimiPlaintextContractErr("message_role")
			}
			if errContent := validateKimiPlaintextTextContent(item.Get("content"), role == "assistant"); errContent != nil {
				return nil, nil, errContent
			}
		case "agent_message":
			content := item.Get("content")
			if errContent := validateKimiPlaintextTextContent(content, false); errContent != nil {
				return nil, nil, kimiPlaintextContractErr("agent_message_content")
			}
			if content.Type != ojson.String {
				for _, part := range content.Array() {
					if strings.TrimSpace(part.Get("type").String()) != "input_text" {
						return nil, nil, kimiPlaintextContractErr("agent_message_part_type")
					}
				}
			} else {
				return nil, nil, kimiPlaintextContractErr("agent_message_content_shape")
			}
			basePath := fmt.Sprintf("input.%d", i)
			if errSetType := doc.Set(basePath+".type", "message"); errSetType != nil {
				return nil, nil, kimiPlaintextContractErr("input_normalize_failed")
			}
			if errSetRole := doc.Set(basePath+".role", "user"); errSetRole != nil {
				return nil, nil, kimiPlaintextContractErr("input_normalize_failed")
			}
		case "function_call":
			callID := strings.TrimSpace(translatorcommon.ExtractResponsesCallID(item))
			if callID == "" || strings.TrimSpace(item.Get("name").String()) == "" {
				return nil, nil, kimiPlaintextContractErr("function_call_identity")
			}
			args := item.Get("arguments")
			if args.Type != ojson.String || strings.TrimSpace(args.String()) == "" || !ojson.ValidBytes([]byte(args.String())) {
				return nil, nil, kimiPlaintextContractErr("function_call_arguments")
			}
			if efa := item.Get("encrypted_function_args"); efa.Exists() && !(efa.IsArray() && len(efa.Array()) == 0) {
				return nil, nil, kimiPlaintextContractErr("encrypted_function_args_input")
			}
			callCounts[callID]++
			callPos[callID] = i
			if len(openCalls) > 0 && outputsStarted {
				return nil, nil, kimiPlaintextContractErr("interleaved_tool_history")
			}
			openCalls[callID] = struct{}{}
		case "function_call_output":
			callID := strings.TrimSpace(translatorcommon.ExtractResponsesCallID(item))
			if callID == "" {
				return nil, nil, kimiPlaintextContractErr("tool_output_call_id")
			}
			if errOut := validateKimiPlaintextTextContent(item.Get("output"), true); errOut != nil {
				return nil, nil, kimiPlaintextContractErr("tool_output_content")
			}
			outputCounts[callID]++
			outputPos[callID] = i
			if _, open := openCalls[callID]; open {
				delete(openCalls, callID)
				if len(openCalls) == 0 {
					outputsStarted = false
				} else {
					outputsStarted = true
				}
			}
		case "reasoning":
			if content := item.Get("content"); content.Exists() && content.Raw != "null" && content.Raw != "[]" {
				return nil, nil, kimiPlaintextContractErr("reasoning_content")
			}
			if summary := item.Get("summary"); summary.Exists() {
				if !summary.IsArray() {
					return nil, nil, kimiPlaintextContractErr("reasoning_summary_shape")
				}
				for _, part := range summary.Array() {
					if strings.TrimSpace(part.Get("type").String()) != "summary_text" || part.Get("text").Type != ojson.String {
						return nil, nil, kimiPlaintextContractErr("reasoning_summary_part")
					}
				}
			}
		case "additional_tools":
			tools := item.Get("tools")
			if !tools.Exists() || !tools.IsArray() {
				return nil, nil, kimiPlaintextContractErr("additional_tools_shape")
			}
			if errTools := validateKimiPlaintextTools(tools, "", allowed, 0); errTools != nil {
				return nil, nil, errTools
			}
		default:
			return nil, nil, kimiPlaintextContractErr("unsupported_input_item")
		}
	}

	for id, count := range callCounts {
		if count != 1 || outputCounts[id] != 1 || outputPos[id] < callPos[id] {
			return nil, nil, kimiPlaintextContractErr("unpaired_tool_history")
		}
	}
	for id, count := range outputCounts {
		if count != 1 || callCounts[id] != 1 {
			return nil, nil, kimiPlaintextContractErr("unpaired_tool_history")
		}
	}
	if len(items) == 0 {
		return nil, nil, kimiPlaintextContractErr("empty_input")
	}
	return doc.Bytes(), allowed, nil
}

// PrepareKimiPlaintextChatBody builds the base chat doc and removes collaboration
// message encryption schema markers before user payload rules run. It never drops
// messages or temperature fields.
func PrepareKimiPlaintextChatBody(doc *ojson.Doc, upstreamModel string, stream bool) (*ojson.Doc, error) {
	if doc == nil || doc.Len() == 0 {
		return nil, kimiPlaintextContractErr("chat_body_invalid")
	}
	messages := doc.Get("messages")
	if !messages.IsArray() || len(messages.Array()) == 0 {
		return nil, kimiPlaintextContractErr("chat_messages_empty")
	}
	if errModel := doc.Set("model", upstreamModel); errModel != nil {
		return nil, kimiPlaintextContractErr("chat_model_set")
	}
	if errStream := doc.Set("stream", stream); errStream != nil {
		return nil, kimiPlaintextContractErr("chat_stream_set")
	}
	if stream {
		if errSO := doc.Set("stream_options.include_usage", true); errSO != nil {
			return nil, kimiPlaintextContractErr("chat_stream_options_set")
		}
	}
	if tools := doc.Get("tools"); tools.IsArray() {
		for i := range tools.Array() {
			for _, p := range []string{
				fmt.Sprintf("tools.%d.function.parameters.properties.message.encrypted", i),
				fmt.Sprintf("tools.%d.parameters.properties.message.encrypted", i),
			} {
				if doc.Get(p).Exists() {
					if errDel := doc.Delete(p); errDel != nil {
						return nil, kimiPlaintextContractErr("chat_schema_normalize")
					}
				}
			}
		}
	}
	return doc, nil
}

func kimiPlaintextHasForbiddenChatField(res ojson.Result, insideProperties bool) bool {
	if res.IsObject() {
		bad := false
		res.ForEach(func(k, v ojson.Result) bool {
			if !insideProperties {
				switch k.Str {
				case "encrypted_content", "encrypted_function_args":
					bad = true
					return false
				case "encrypted":
					if v.Raw != "false" {
						bad = true
						return false
					}
				}
			}
			if kimiPlaintextHasForbiddenChatField(v, k.Str == "properties") {
				bad = true
				return false
			}
			return true
		})
		return bad
	}
	if res.IsArray() {
		for _, child := range res.Array() {
			if kimiPlaintextHasForbiddenChatField(child, false) {
				return true
			}
		}
	}
	return false
}

// ValidateKimiPlaintextChatFinalDoc is strictly read-only and runs after
// ApplyPayloadConfigWithRequestDoc. It refuses overrides that change the pinned
// model/stream, remove messages, inject non-function tools, or reintroduce
// encryption markers; it never mutates the overridden payload.
func ValidateKimiPlaintextChatFinalDoc(doc *ojson.Doc, upstreamModel string, stream bool) error {
	if doc == nil || doc.Len() == 0 {
		return kimiPlaintextContractErr("final_doc_empty")
	}
	model := doc.Get("model")
	if !model.Exists() || model.Type != ojson.String || model.String() != upstreamModel {
		return kimiPlaintextContractErr("final_model_overridden")
	}
	streamField := doc.Get("stream")
	if (streamField.Type != ojson.True && streamField.Type != ojson.False) || streamField.Bool() != stream {
		return kimiPlaintextContractErr("final_stream_overridden")
	}
	if stream {
		includeUsage := doc.Get("stream_options.include_usage")
		if includeUsage.Type != ojson.True {
			return kimiPlaintextContractErr("final_stream_options_overridden")
		}
	}
	messages := doc.Get("messages")
	if !messages.IsArray() || len(messages.Array()) == 0 {
		return kimiPlaintextContractErr("final_messages_empty")
	}
	for _, msg := range messages.Array() {
		if !msg.IsObject() || msg.Get("role").Type != ojson.String {
			return kimiPlaintextContractErr("final_message_role")
		}
		switch strings.TrimSpace(msg.Get("role").String()) {
		case "system", "developer", "user", "assistant", "tool":
		default:
			return kimiPlaintextContractErr("final_message_role")
		}
	}
	if tools := doc.Get("tools"); tools.Exists() {
		if !tools.IsArray() {
			return kimiPlaintextContractErr("final_tools_shape")
		}
		for _, tool := range tools.Array() {
			if !tool.IsObject() || strings.TrimSpace(tool.Get("type").String()) != "function" ||
				tool.Get("function.name").Type != ojson.String || strings.TrimSpace(tool.Get("function.name").String()) == "" {
				return kimiPlaintextContractErr("final_tools_shape")
			}
		}
	}
	if kimiPlaintextHasForbiddenChatField(doc.Get("@this"), false) {
		return kimiPlaintextContractErr("final_encryption_marker")
	}
	return nil
}

// KimiPlaintextChatPrepared carries the verified request artifacts for one attempt.
type KimiPlaintextChatPrepared struct {
	Route        *KimiPlaintextChatRoute
	Body         []byte
	Original     []byte
	HTTPReq      *http.Request
	HTTPClient   *http.Client
	StampTargets map[string]struct{}
}

func stampKimiPlaintextItem(doc *ojson.Doc, item ojson.Result, itemPath string, allowed map[string]struct{}) (bool, error) {
	if item.Get("type").String() != "function_call" {
		return false, nil
	}
	ns := item.Get("namespace").String()
	name := item.Get("name").String()
	if ns == "" {
		return false, nil
	}
	if _, ok := allowed[ns+stampKeySeparator+name]; !ok {
		return false, nil
	}
	if item.Get("encrypted_function_args").Exists() {
		// Never rewrite or downgrade an already-present declaration.
		return false, nil
	}
	if errSet := doc.SetRawBytes(itemPath+".encrypted_function_args", []byte("[]")); errSet != nil {
		return false, kimiPlaintextContractErr("stamp_write_failed")
	}
	return true, nil
}

// StampKimiPlaintextChatNonStream stamps explicit [] only on freshly constructed
// function_call items emitted by this boundary's chat->Responses translation.
// Failed responses are rejected and never stamped as successful output.
func StampKimiPlaintextChatNonStream(payload []byte, allowed map[string]struct{}) ([]byte, error) {
	if len(payload) == 0 || !ojson.ValidBytes(payload) {
		return nil, kimiPlaintextContractErr("nonstream_payload_invalid")
	}
	doc := ojson.NewDoc(payload)
	switch doc.Get("status").String() {
	case "completed", "incomplete":
	default:
		return nil, kimiPlaintextContractErr("nonstream_status_not_completed")
	}
	if output := doc.Get("output"); output.IsArray() {
		for i, item := range output.Array() {
			if _, errStamp := stampKimiPlaintextItem(doc, item, fmt.Sprintf("output.%d", i), allowed); errStamp != nil {
				return nil, errStamp
			}
		}
	}
	return doc.Bytes(), nil
}

// StampKimiPlaintextChatStreamChunk stamps item-bearing Responses SSE events
// (output_item.added, output_item.done, and completed/incomplete response.output)
// identically. Non-item events and failure events are returned byte-unchanged;
// failureFrame reports failure events so the pump can stop without completion.
func StampKimiPlaintextChatStreamChunk(chunk []byte, allowed map[string]struct{}) (out []byte, failureFrame bool, err error) {
	trimmed := bytes.TrimSpace(chunk)
	if len(trimmed) == 0 {
		return chunk, false, nil
	}
	var dataLines [][]byte
	eventName := ""
	for _, line := range bytes.Split(chunk, []byte("\n")) {
		lineTrim := bytes.TrimSpace(line)
		if bytes.HasPrefix(lineTrim, []byte("data:")) {
			dataLines = append(dataLines, bytes.TrimSpace(lineTrim[len("data:"):]))
		} else if bytes.HasPrefix(lineTrim, []byte("event:")) {
			eventName = strings.TrimSpace(string(lineTrim[len("event:"):]))
		}
	}
	if len(dataLines) == 0 {
		return chunk, false, nil
	}
	joined := bytes.Join(dataLines, []byte("\n"))
	if bytes.Equal(bytes.TrimSpace(joined), []byte("[DONE]")) {
		return chunk, false, nil
	}
	if !ojson.ValidBytes(joined) {
		return nil, false, kimiPlaintextContractErr("stream_frame_invalid")
	}
	doc := ojson.NewDoc(joined)
	typ := strings.TrimSpace(doc.Get("type").String())
	if typ == "" {
		typ = eventName
	}
	if eventName == "" {
		eventName = typ
	}

	switch typ {
	case "response.failed", "response.error", "error":
		return chunk, true, nil
	case "response.output_item.added", "response.output_item.done":
		item := doc.Get("item")
		if !item.IsObject() {
			return chunk, false, nil
		}
		changed, errStamp := stampKimiPlaintextItem(doc, item, "item", allowed)
		if errStamp != nil || !changed {
			return chunk, false, errStamp
		}
		return translatorcommon.SSEEventData(eventName, doc.Bytes()), false, nil
	case "response.completed", "response.incomplete":
		output := doc.Get("response.output")
		if !output.IsArray() {
			return chunk, false, nil
		}
		changedAny := false
		for i, item := range output.Array() {
			changed, errStamp := stampKimiPlaintextItem(doc, item, fmt.Sprintf("response.output.%d", i), allowed)
			if errStamp != nil {
				return nil, false, errStamp
			}
			changedAny = changedAny || changed
		}
		if !changedAny {
			return chunk, false, nil
		}
		return translatorcommon.SSEEventData(eventName, doc.Bytes()), false, nil
	default:
		return chunk, false, nil
	}
}
