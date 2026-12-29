package llm

// Unified OpenAI-compatible LLM HTTP client.
// All packages (gui, tui, hub/corelib/agent) should use these functions
// instead of implementing their own request/response logic.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/devecocode"
)

// MaxToolArgumentsBytes is the hard limit for a single tool-call arguments payload.
// Stream parsers reject mid-accumulation; the shared agent loop also enforces this
// before execution so non-stream complete responses cannot bypass the guard.
const MaxToolArgumentsBytes = 180 * 1024

// maxToolArgumentsBytes is retained as an unexported alias for internal stream code.
const maxToolArgumentsBytes = MaxToolArgumentsBytes

// HTTPStatusError carries an LLM HTTP error body for structured callers while
// keeping Error() body-free so logs and UI messages do not echo sensitive data.
type HTTPStatusError struct {
	StatusCode int
	Body       []byte
	RetryAfter string
}

func (e *HTTPStatusError) Error() string {
	if e == nil {
		return "HTTP error"
	}
	return fmt.Sprintf("HTTP %d: body_len=%d", e.StatusCode, len(e.Body))
}

// HTTPStatusCode exposes the status without requiring callers to import this
// concrete type: corelib/intent matches it through a structural interface to
// classify 5xx endpoint failures, and a direct import would cycle
// (llm → corelib → … → corelib/tool → intent).
func (e *HTTPStatusError) HTTPStatusCode() int {
	if e == nil {
		return 0
	}
	return e.StatusCode
}

// newHTTPStatusError returns a structured non-OK HTTP error with a copied body.
// status<=0 means no HTTP response (network/cancel) — returns nil so callers
// keep the original transport error instead of inventing "HTTP 0".
// status==200 also returns nil (not an error status).
func newHTTPStatusError(status int, body []byte) error {
	if status <= 0 || status == http.StatusOK {
		return nil
	}
	return &HTTPStatusError{StatusCode: status, Body: append([]byte(nil), body...)}
}

// ConfigAfterThinkingRejection reports whether err is a provider refusal to
// turn thinking off, and returns a config that retries at the cheapest legal
// effort named in the error. A second refusal of that same effort is not
// retried.
func ConfigAfterThinkingRejection(cfg corelib.MaclawLLMConfig, err error) (corelib.MaclawLLMConfig, bool) {
	if err == nil {
		return cfg, false
	}
	text := err.Error()
	var httpErr *HTTPStatusError
	if errors.As(err, &httpErr) && len(bytes.TrimSpace(httpErr.Body)) > 0 {
		text = string(httpErr.Body)
	}
	effort, ok := corelib.ThinkingOffRejectedEffort(text)
	if !ok {
		return cfg, false
	}
	if strings.EqualFold(strings.TrimSpace(cfg.ThinkingMode), "enabled") &&
		strings.EqualFold(strings.TrimSpace(cfg.ReasoningEffort), effort) {
		return cfg, false
	}
	corelib.RememberThinkingFloor(cfg, effort)
	cfg.ThinkingMode = "enabled"
	cfg.ReasoningEffort = effort
	log.Printf("[LLM] thinking off rejected model=%s; retry effort=%s", cfg.UpstreamModel(), effort)
	return cfg, true
}

// OpenAIChatRequestOptions controls how an OpenAI-compatible chat/completions
// request is built.
type OpenAIChatRequestOptions struct {
	Stream                  bool
	Tools                   []map[string]interface{}
	ExplicitToolReplacement bool
	ExtraBody               map[string]interface{}
	PassThrough             map[string]interface{}
	ToolChoice              interface{}
	// ParallelToolCalls is an owner-supplied callable-surface policy. A nil
	// pointer deliberately differs from false: nil leaves the provider default
	// intact, while false must survive serialization for final-wire verification.
	ParallelToolCalls *bool
	ResponseFormat    interface{}
	// PreserveResponseFormat keeps json_schema instead of normalizing it to
	// json_object on providers that only advertise JSON-object mode (DeepSeek
	// Flash). It is a dialect choice, not the switch that makes a request
	// structured: any non-nil ResponseFormat is a machine-readable contract.
	PreserveResponseFormat bool
}

var openAIChatPassThroughKeys = []string{
	"temperature",
	"top_p",
	"max_tokens",
	"max_completion_tokens",
	"presence_penalty",
	"frequency_penalty",
	"stop",
	"parallel_tool_calls",
	"user",
	"seed",
	"n",
	"logprobs",
	"top_logprobs",
	"stream_options",
	"metadata",
	"store",
	"service_tier",
	"reasoning_effort",
	"modalities",
	"prediction",
	"audio",
	"web_search_options",
}

func buildOpenAIChatRequestBody(
	cfg corelib.MaclawLLMConfig,
	messages []interface{},
	opts OpenAIChatRequestOptions,
) map[string]interface{} {
	// Provider-specific message adaptation
	if corelib.NeedsSystemMerge(cfg) {
		messages = corelib.MergeSystemIntoUser(messages)
	}
	if cfg.NeedsConservativeOpenAICompatSanitization() {
		messages = sanitizeConservativeOpenAICompatMessages(messages)
		if shouldRelocateOversizedSystemPrompt(cfg, opts) {
			messages = relocateOversizedSystemPromptForOpenAICompat(cfg, messages)
		}
	}
	if corelib.IsDeepSeekFlashOpenAICompat(cfg) {
		messages = normalizeOpenAICompatDeveloperMessages(messages)
	}
	if corelib.IsDeepSeekThinking(cfg) && !corelib.IsMistralAIAPIEndpoint(cfg) {
		// Content-block folding drops content[].thinking before the chat
		// sanitizer can see it. Keep the text on reasoning_content.
		messages = foldOpenAIThinkingBlocksIntoReasoning(messages)
	}
	if corelib.IsGLMCodingPlanOpenAICompat(cfg) || corelib.IsDeepSeekFlashOpenAICompat(cfg) {
		// Flatten text-only block lists to a string for these compat paths,
		// but never drop media blocks. Whether a model accepts images is
		// decided by the vision probe / runtime rejection, not by the model
		// name: stripping the probe's image made vision-capable relays answer
		// "no image" and cached them as text-only.
		messages = normalizeOpenAICompatMessageTextBlocks(messages)
	}
	messages = normalizeOpenAIChatToolCallLinkage(messages)
	// DeepSeek relays require reasoning_content on every replayed assistant
	// message, so IsDeepSeekThinking preserves it. Mistral's hosted flash
	// checkpoints ride the Mistral chat schema instead: an inbound
	// reasoning_content answers 422 for that message, so the second turn of
	// any thinking conversation must not replay it.
	keepReasoningContent := (corelib.IsDeepSeekThinking(cfg) && !corelib.IsMistralAIAPIEndpoint(cfg)) || LlamaCppPreserveReasoningContent(cfg)
	messages = sanitizeOpenAIChatMessagesForSDKCompatibility(messages, keepReasoningContent)
	messages = sanitizeEmptyToolCalls(messages)
	messages = sanitizeInvalidToolCallArguments(messages)
	messages = sanitizeOrphanedToolCalls(messages, cfg.NeedsConservativeOpenAICompatSanitization() || corelib.IsGLMCodingPlanOpenAICompat(cfg))
	messages = ensureAssistantMessagesHaveContentOrToolCalls(messages)
	messages = ensureOpenAIChatMessagesNotEmpty(messages)
	if corelib.IsGLMCodingPlanOpenAICompat(cfg) {
		messages = normalizeGLMCodingPlanEmptyUserContent(messages)
	}

	model := cfg.UpstreamModel()
	reqBody := map[string]interface{}{
		"model":    model,
		"messages": messages,
		"stream":   opts.Stream,
	}
	// A tool-bearing request is a replacement surface. Callers that intentionally
	// clear a prior surface must state that intent: ordinary tool-less requests
	// retain their existing compatibility semantics and do not acquire a tools
	// field merely because their options slice is empty.
	var tools []map[string]interface{}
	if len(opts.Tools) > 0 && !ShouldOmitOpenAIToolsForInitialRequest(cfg, messages) {
		tools = PrepareOpenAIChatToolsForWire(cfg, opts.Tools)
	}
	if len(tools) > 0 || opts.ExplicitToolReplacement {
		if tools == nil {
			tools = make([]map[string]interface{}, 0)
		}
		reqBody["tools"] = tools
	}
	if opts.ResponseFormat != nil {
		if responseFormat := sanitizeOpenAIResponseFormatForProvider(cfg, opts.ResponseFormat, opts.PreserveResponseFormat); responseFormat != nil {
			reqBody["response_format"] = responseFormat
		}
	}
	for _, k := range openAIChatPassThroughKeys {
		if opts.PassThrough != nil {
			if v, ok := opts.PassThrough[k]; ok {
				reqBody[k] = v
			}
		}
	}
	for k, v := range opts.ExtraBody {
		switch k {
		case "model", "messages", "stream", "tools", "tool_choice", "response_format":
			continue
		default:
			reqBody[k] = v
		}
	}
	// Apply host-owned invocation controls only after compatibility pass-through
	// maps. A map must not silently override the immutable callable surface that
	// the request owner will later bind to its manifest and receipt.
	// The tool_choice the request carries is decided by one helper, so the
	// body and the tool-surface manifest can never disagree about it.
	if toolChoice, ok := OpenAIChatToolChoiceOnWire(cfg, opts.ToolChoice); ok {
		reqBody["tool_choice"] = toolChoice
	}
	if opts.ParallelToolCalls != nil {
		reqBody["parallel_tool_calls"] = *opts.ParallelToolCalls
	}
	ensureMaxOutputTokens(reqBody, cfg)
	if cfg.NeedsConservativeOpenAICompatSanitization() {
		if hasStructuredOutputContract(opts) {
			// Structured requests own their output contract. The forward
			// path already refuses to strip response_format; building a
			// request must not turn it into HTTP 200 chat either.
			corelib.SanitizeCodeGenOpenAICompatBodyPreservingSemanticContracts(reqBody)
		} else {
			corelib.SanitizeCodeGenOpenAICompatBody(reqBody)
		}
		// The conservative upstream rejects the tool_choice field, so only an
		// explicit choice is written back. A dropped choice is the provider
		// default, which is what the tool-surface manifest seals.
		if toolChoice, ok := OpenAIChatToolChoiceOnWire(cfg, opts.ToolChoice); ok {
			reqBody["tool_choice"] = toolChoice
		}
		if opts.ParallelToolCalls != nil {
			reqBody["parallel_tool_calls"] = *opts.ParallelToolCalls
		}
	}
	sanitizeOpenAIChatRequestBodyForSDKCompatibility(reqBody)
	applyOpenCodeZenFreeChat(cfg, reqBody)
	// Explicit user choices are translated to the selected provider's native
	// request shape. Auto keeps the historic DeepSeek V4 default below.
	corelib.ApplyReasoningControls(cfg, reqBody, corelib.ReasoningAPIChat)
	// DeepSeek V4+ defaults to enabled, but some hosts only return
	// reasoning_content when thinking.type is present. AMD is not one of them.
	corelib.AddAutoDeepSeekThinkingObject(cfg, reqBody)
	if re := strings.TrimSpace(cfg.ReasoningEffort); re != "" && corelib.IsAutoThinkingMode(cfg.ThinkingMode) && !openAIChatBodyHasReasoningControl(reqBody) {
		// A configured effort on auto still has to be expressed, in the
		// provider's own fields. Writing the raw string sends minimal to xAI,
		// reasoning_effort to OpenRouter and Qwen, and the wrong object to Kimi.
		// Official DeepSeek is left for the stamp below, which rejects minimal
		// and medium. AMD DeepSeek is not that stamp: this gateway never gets
		// the DeepSeek thinking object. Mistral is the same: the thinking
		// object fails 422 there, so the effort rides reasoning_effort.
		if corelib.IsAMDRadeonPublicChatEndpoint(cfg) || corelib.IsMistralAIAPIEndpoint(cfg) || !corelib.IsDeepSeekThinkingModeModel(cfg) {
			next := cfg
			next.ReasoningEffort = re
			next.ThinkingMode = "enabled"
			switch strings.ToLower(re) {
			case "none", "off", "0", "false":
				next.ThinkingMode = "disabled"
			}
			corelib.ApplyReasoningControls(next, reqBody, corelib.ReasoningAPIChat)
		}
	}
	// Cap reasoning budget when tools are present so the trace leaves room
	// for the tool-call JSON. This runs after the auto-effort stamp: that
	// stamp is what creates the thinking object for an effort set on auto.
	// Only the Claude-style thinking object accepts budget_tokens. Kimi,
	// Doubao, and MiniMax reject that field, and DeepSeek uses reasoning_effort.
	if thinking, _ := reqBody["thinking"].(map[string]interface{}); thinking != nil && corelib.OpenAIChatThinkingUsesBudget(cfg) {
		if typ, _ := thinking["type"].(string); strings.EqualFold(typ, "enabled") && len(opts.Tools) > 0 {
			if _, hasBudget := thinking["budget_tokens"]; !hasBudget {
				budget := 4096
				// Low-effort cost tiers: tighter budget.
				if strings.EqualFold(strings.TrimSpace(cfg.ReasoningEffort), "low") ||
					strings.EqualFold(strings.TrimSpace(cfg.ReasoningEffort), "minimal") {
					budget = 1024
				}
				thinking["budget_tokens"] = budget
			}
		}
	}
	if corelib.IsDeepSeekFlashOpenAICompat(cfg) {
		normalizeDeepSeekFlashUnsupportedOptions(reqBody)
		ensureDeepSeekFlashJSONResponseInstruction(reqBody)
	}
	corelib.FinishOpenAIChatReasoningControls(cfg, reqBody)
	// Zen accepts the two free models only in the agent body that was verified
	// live. thinking, reasoning_effort, and Anthropic budget_tokens are not
	// part of that body and are removed before temperature is considered.
	omitOpenCodeZenAgentReasoning(cfg, reqBody)
	// Temperature is applied after AMD rewrite. A leftover thinking object
	// used to suppress it, and that object is then removed for this host.
	applyConfigTemperature(reqBody, cfg)
	corelib.FinishMemberUpstreamBody(cfg, reqBody)
	return reqBody
}

func omitOpenCodeZenAgentReasoning(cfg corelib.MaclawLLMConfig, body map[string]interface{}) {
	if body == nil || !corelib.IsOpenCodeURL(cfg.URL) {
		return
	}
	model, _ := body["model"].(string)
	if !corelib.OpenCodeZenAgentModel(model) {
		return
	}
	delete(body, "thinking")
	delete(body, "reasoning")
	delete(body, "reasoning_effort")
	delete(body, "enable_thinking")
}

// PrepareOpenCodeZenAgentTools returns the tool list the OpenCode Zen free
// models require. The agent loop freezes this projection into the tool-surface
// receipt, and the chat body builder applies the same function, so the signed
// manifest and the outbound payload stay identical.
func PrepareOpenCodeZenAgentTools(cfg corelib.MaclawLLMConfig, tools []map[string]interface{}) []map[string]interface{} {
	if !corelib.IsOpenCodeURL(cfg.URL) || !corelib.OpenCodeZenAgentModel(openCodeWireModel(cfg, cfg.UpstreamModel())) {
		return tools
	}
	return ensureOpenCodeZenFreeTools(tools)
}

func applyOpenCodeZenFreeChat(cfg corelib.MaclawLLMConfig, body map[string]interface{}) {
	if body == nil || !corelib.IsOpenCodeURL(cfg.URL) {
		return
	}
	model, _ := body["model"].(string)
	model = openCodeWireModel(cfg, model)
	if strings.TrimSpace(model) != "" {
		body["model"] = model
	}
	if !corelib.OpenCodeZenAgentModel(model) {
		return
	}
	callerTools := openAIChatTools(body["tools"])
	body["stream"] = true
	body["tools"] = PrepareOpenCodeZenAgentTools(cfg, callerTools)
	// A tool-less caller, such as a classifier, has no executor for the gate
	// tools. Keep them in the body and tell the model not to call any tool.
	if len(callerTools) == 0 {
		if _, exists := body["tool_choice"]; !exists {
			body["tool_choice"] = "none"
		}
	}
	// The verified Zen body has no output cap. The shared default is only an
	// injected ceiling; a caller-supplied value other than that ceiling is
	// left in place. A member output cap must also stay. This delete runs
	// before FinishMemberUpstreamBody, so removing 65536 would drop the
	// limit instead of letting the clamp keep it.
	if cfg.MaxOutputTokens <= 0 && cfg.MemberOutputTokenCap <= 0 {
		if n, ok := openAIChatInt(body["max_tokens"]); ok && n == cfg.EffectiveMaxOutputTokens() {
			delete(body, "max_tokens")
		}
	}
}

// applyOpenCodeZenFreeResponses is the Responses API counterpart of
// applyOpenCodeZenFreeChat. The tools are already flattened into the body.
func applyOpenCodeZenFreeResponses(cfg corelib.MaclawLLMConfig, body map[string]interface{}) {
	if body == nil || !corelib.IsOpenCodeURL(cfg.URL) {
		return
	}
	model, _ := body["model"].(string)
	model = openCodeWireModel(cfg, model)
	if strings.TrimSpace(model) != "" {
		body["model"] = model
	}
	if !corelib.OpenCodeZenAgentModel(model) {
		return
	}
	body["stream"] = true
	// Leave tool_choice alone. Zen Responses rejects "none" and named choices,
	// and the tool-surface receipt must see the choice the loop published.
	omitOpenCodeZenAgentReasoning(cfg, body)
	// Same rule as the chat path: drop only the injected 65536 ceiling.
	// A member output cap equal to that ceiling has to survive until
	// FinishMemberUpstreamBody clamps the body.
	if cfg.MaxOutputTokens <= 0 && cfg.MemberOutputTokenCap <= 0 {
		if n, ok := openAIChatInt(body["max_output_tokens"]); ok && n == cfg.EffectiveMaxOutputTokens() {
			delete(body, "max_output_tokens")
		}
	}
}

// openCodeWireModel drops the opencode/ prefix and maps a free-catalog alias
// onto the id the selected OpenCode 2 gateway accepts.
func openCodeWireModel(cfg corelib.MaclawLLMConfig, model string) string {
	return corelib.OpenCodeWireModel(cfg.URL, cfg.Key, model)
}

func openAIChatTools(value interface{}) []map[string]interface{} {
	switch tools := value.(type) {
	case []map[string]interface{}:
		return tools
	case []interface{}:
		out := make([]map[string]interface{}, 0, len(tools))
		for _, tool := range tools {
			item, ok := tool.(map[string]interface{})
			if ok {
				out = append(out, item)
			}
		}
		return out
	default:
		return nil
	}
}

func ensureOpenCodeZenFreeTools(tools []map[string]interface{}) []map[string]interface{} {
	// The free-tier gate accepts a request that streams and names shell plus
	// at least five tools from the official set. Schemas are not checked.
	required := []struct {
		name, description string
		params            map[string]interface{}
		required          []string
	}{
		{
			name: "shell", description: "Executes a command in a persistent shell session.",
			params: map[string]interface{}{
				"command":     map[string]interface{}{"type": "string", "description": "The command to execute"},
				"description": map[string]interface{}{"type": "string", "description": "Clear, concise description of what this command does"},
			},
			required: []string{"command", "description"},
		},
		{
			name: "read", description: "Reads a file from the local filesystem.",
			params: map[string]interface{}{
				"filePath": map[string]interface{}{"type": "string", "description": "The path of the file to read"},
			},
			required: []string{"filePath"},
		},
		{
			name: "glob", description: "Finds files by a glob pattern.",
			params: map[string]interface{}{
				"pattern": map[string]interface{}{"type": "string", "description": "Glob pattern to match"},
			},
			required: []string{"pattern"},
		},
		{
			name: "grep", description: "Searches file contents for a pattern.",
			params: map[string]interface{}{
				"pattern": map[string]interface{}{"type": "string", "description": "Pattern to search for"},
			},
			required: []string{"pattern"},
		},
		{
			name: "edit", description: "Replaces text in a file.",
			params: map[string]interface{}{
				"filePath":  map[string]interface{}{"type": "string", "description": "The path of the file to edit"},
				"oldString": map[string]interface{}{"type": "string", "description": "Text to replace"},
				"newString": map[string]interface{}{"type": "string", "description": "Replacement text"},
			},
			required: []string{"filePath", "oldString", "newString"},
		},
		{
			name: "write", description: "Writes a file.",
			params: map[string]interface{}{
				"filePath": map[string]interface{}{"type": "string", "description": "The path of the file to write"},
				"content":  map[string]interface{}{"type": "string", "description": "The file contents"},
			},
			required: []string{"filePath", "content"},
		},
	}
	have := map[string]bool{}
	out := make([]map[string]interface{}, 0, len(tools)+len(required))
	for _, tool := range tools {
		name := strings.ToLower(openAIChatFunctionName(tool))
		have[name] = true
		for _, spec := range required {
			if name == spec.name {
				tool = openCodeZenToolWithParams(tool, spec.params, spec.required)
				break
			}
		}
		out = append(out, tool)
	}
	for _, spec := range required {
		if have[spec.name] {
			continue
		}
		out = append(out, openCodeZenFreeFunctionTool(spec.name, spec.description, spec.params, spec.required))
	}
	return out
}

// openCodeZenToolWithParams copies tool and adds any gate parameters the
// caller's schema does not already declare. The caller's map is left alone.
func openCodeZenToolWithParams(tool map[string]interface{}, properties map[string]interface{}, required []string) map[string]interface{} {
	cloned := cloneOpenAIChatMap(tool)
	fn, _ := cloned["function"].(map[string]interface{})
	if fn == nil {
		return cloned
	}
	params, _ := fn["parameters"].(map[string]interface{})
	if params == nil {
		params = map[string]interface{}{"type": "object"}
		fn["parameters"] = params
	}
	props, _ := params["properties"].(map[string]interface{})
	if props == nil {
		props = map[string]interface{}{}
		params["properties"] = props
	}
	for name, schema := range properties {
		if _, ok := props[name]; !ok {
			props[name] = schema
		}
	}
	have := map[string]bool{}
	req := openAIChatStringList(params["required"])
	for _, name := range req {
		have[name] = true
	}
	for _, name := range required {
		if !have[name] {
			req = append(req, name)
			have[name] = true
		}
	}
	params["required"] = req
	return cloned
}

func cloneOpenAIChatMap(tool map[string]interface{}) map[string]interface{} {
	raw, err := json.Marshal(tool)
	if err != nil {
		return tool
	}
	var cloned map[string]interface{}
	if json.Unmarshal(raw, &cloned) != nil || cloned == nil {
		return tool
	}
	return cloned
}

func openAIChatStringList(value interface{}) []string {
	switch list := value.(type) {
	case []string:
		return append([]string(nil), list...)
	case []interface{}:
		out := make([]string, 0, len(list))
		for _, item := range list {
			text, _ := item.(string)
			if text != "" {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}

func openAIChatInt(value interface{}) (int, bool) {
	switch n := value.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		if n == float64(int(n)) {
			return int(n), true
		}
	}
	return 0, false
}

func openCodeZenFreeFunctionTool(name, description string, properties map[string]interface{}, required []string) map[string]interface{} {
	return map[string]interface{}{
		"type": "function",
		"function": map[string]interface{}{
			"name":        name,
			"description": description,
			"parameters": map[string]interface{}{
				"type":       "object",
				"properties": properties,
				"required":   required,
			},
		},
	}
}

func openAIChatFunctionName(tool map[string]interface{}) string {
	if tool == nil {
		return ""
	}
	if fn, ok := tool["function"].(map[string]interface{}); ok {
		if name, _ := fn["name"].(string); strings.TrimSpace(name) != "" {
			kind, _ := tool["type"].(string)
			if strings.EqualFold(strings.TrimSpace(kind), "function") {
				return strings.TrimSpace(name)
			}
		}
	}
	return ""
}

func openAIChatBodyHasReasoningControl(body map[string]interface{}) bool {
	if body == nil {
		return false
	}
	for _, key := range []string{"thinking", "reasoning", "reasoning_effort", "enable_thinking"} {
		if _, ok := body[key]; ok {
			return true
		}
	}
	return false
}

func isExplicitOpenAIToolChoice(toolChoice interface{}) bool {
	switch value := toolChoice.(type) {
	case string:
		return strings.TrimSpace(value) != "" && strings.TrimSpace(value) != "auto"
	case map[string]interface{}:
		return len(value) > 0
	default:
		return toolChoice != nil
	}
}

func ensureMaxOutputTokens(reqBody map[string]interface{}, cfg corelib.MaclawLLMConfig) {
	if reqBody == nil {
		return
	}
	// Codex subscription endpoints (chatgpt.com/backend-api) don't support output length params.
	if IsCodexSubscriptionEndpoint(cfg.URL) {
		return
	}
	if _, ok := reqBody["max_tokens"]; ok {
		return
	}
	if _, ok := reqBody["max_completion_tokens"]; ok {
		return
	}
	// Use cached discovered limit if available (from prior binary-halving downgrade).
	// A cached value of 0 means the endpoint doesn't support max_tokens at all — skip injection.
	cacheKey := strings.ToLower(strings.TrimSpace(cfg.Model))
	if cached, ok := maxOutputTokensCache.Load(cacheKey); ok {
		if cachedLimit, isInt := cached.(int); isInt {
			if cachedLimit == 0 {
				// Endpoint rejects max_tokens entirely (e.g., chatgpt.com/backend-api).
				return
			}
			limit := cfg.EffectiveMaxOutputTokens()
			if cachedLimit > 0 && cachedLimit < limit {
				reqBody["max_tokens"] = cachedLimit
				return
			}
		}
	}
	reqBody["max_tokens"] = cfg.EffectiveMaxOutputTokens()
}

// applyConfigTemperature writes cfg.Temperature into the request body when set.
// An explicit temperature from PassThrough/ExtraBody wins. Codex subscription
// endpoints reject unknown sampling params; thinking-enabled requests
// (Anthropic extended thinking, DeepSeek V4 default thinking) also reject or
// ignore temperature, so those bodies are left untouched. Kimi Code and the
// K2/K3 family reject every explicit sampling value, including an ExtraBody
// temperature of 0, so those fields are removed instead.
func applyConfigTemperature(reqBody map[string]interface{}, cfg corelib.MaclawLLMConfig) {
	if reqBody == nil {
		return
	}
	if corelib.OmitKimiLockedSampling(cfg, reqBody) {
		return
	}
	if cfg.Temperature == nil {
		return
	}
	if _, ok := reqBody["temperature"]; ok {
		return
	}
	if IsCodexSubscriptionEndpoint(cfg.URL) {
		return
	}
	if thinking, _ := reqBody["thinking"].(map[string]interface{}); thinking != nil {
		if strings.EqualFold(strings.TrimSpace(fmt.Sprint(thinking["type"])), "enabled") {
			return
		}
	}
	reqBody["temperature"] = *cfg.Temperature
}

func ShouldOmitOpenAIToolsForInitialRequest(cfg corelib.MaclawLLMConfig, messages []interface{}) bool {
	_ = cfg
	_ = messages
	return false
}

func BuildOpenAIChatRequestData(
	cfg corelib.MaclawLLMConfig,
	messages []interface{},
	opts OpenAIChatRequestOptions,
) (endpoint string, body []byte, err error) {
	if err = refuseCursorChat(cfg); err != nil {
		return "", nil, err
	}
	bodyMap := buildOpenAIChatRequestBody(cfg, messages, opts)
	model, _ := bodyMap["model"].(string)
	endpoint = BuildOpenAIChatCompletionsEndpoint(corelib.NormalizeGLMCodingPlanOpenAIBaseURL(cfg.URL, cfg.UserAgent()))
	endpoint = corelib.OpenCodeChatEndpointFor(endpoint, model, cfg.Key)
	if !opts.Stream && devecocode.Matches(cfg.ProviderName, cfg.URL) {
		// DevEco Code serves non-streaming completions on a dedicated route.
		endpoint = devecocode.NonStreamEndpoint(endpoint)
	}
	body, err = json.Marshal(bodyMap)
	return endpoint, body, err
}

func BuildOpenAIChatCompletionsEndpoint(rawURL string) string {
	endpoint := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if base, ok := corelib.GoogleAIStudioOpenAIBase(endpoint); ok {
		// The documented base ends in /openai, not /v1. Appending /v1 would
		// miss https://generativelanguage.googleapis.com/v1beta/openai/chat/completions.
		return base + "/chat/completions"
	}
	if strings.HasSuffix(endpoint, "/chat/completions") {
		return endpoint
	}
	if llmEndpointHasVersionSuffix(endpoint) {
		return endpoint + "/chat/completions"
	}
	return endpoint + "/v1/chat/completions"
}

func BuildOpenAIModelsEndpointCandidates(rawURL, protocol string) []string {
	baseURL := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if baseURL == "" {
		return nil
	}
	if base, ok := corelib.GoogleAIStudioOpenAIBase(baseURL); ok {
		return []string{base + "/models"}
	}
	if strings.HasSuffix(baseURL, "/chat/completions") {
		baseURL = strings.TrimRight(strings.TrimSuffix(baseURL, "/chat/completions"), "/")
	}
	if strings.HasSuffix(baseURL, "/models") {
		return []string{baseURL}
	}
	candidates := []string{baseURL + "/models"}
	if strings.TrimSpace(protocol) == "anthropic" {
		candidates = []string{baseURL + "/v1/models", baseURL + "/models"}
	} else if !llmEndpointHasVersionSuffix(baseURL) {
		candidates = append(candidates, baseURL+"/v1/models")
	}
	return dedupeOpenAIEndpointCandidates(candidates)
}

func dedupeOpenAIEndpointCandidates(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func NewOpenAIChatRequest(
	ctx context.Context,
	cfg corelib.MaclawLLMConfig,
	messages []interface{},
	opts OpenAIChatRequestOptions,
) (*http.Request, []byte, string, error) {
	cfg = bindOpenCodeSession(ctx, cfg, messages)
	endpoint, data, err := BuildOpenAIChatRequestData(cfg, messages, opts)
	if err != nil {
		return nil, nil, endpoint, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return nil, nil, endpoint, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", cfg.UserAgent())
	if cfg.Key != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Key)
	}
	ApplyProviderAuthHeaders(req, cfg)
	ApplyWorkloadHintHeaders(req, cfg)
	corelib.SetCodeGenClientNameHeaderIfNeededWithName(req, cfg.UserAgent())
	corelib.ApplyOpenCodeSessionHeader(req, cfg)
	return req, data, endpoint, nil
}

func SummarizeOpenAIChatRequestBody(body []byte) string {
	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		return fmt.Sprintf("invalid_json req_len=%d", len(body))
	}
	messagesLen := jsonArrayLen(payload["messages"])
	toolsLen := jsonArrayLen(payload["tools"])
	functionsLen := jsonArrayLen(payload["functions"])
	_, hasStreamOptions := payload["stream_options"]
	_, hasToolChoice := payload["tool_choice"]
	_, hasResponseFormat := payload["response_format"]
	summary := fmt.Sprintf("req_len=%d model=%q stream=%v messages=%d tools=%d functions=%d stream_options=%t tool_choice=%t response_format=%t",
		len(body), payload["model"], payload["stream"], messagesLen, toolsLen, functionsLen, hasStreamOptions, hasToolChoice, hasResponseFormat)
	// Google Interactions bodies carry their transcript as typed input steps
	// instead of messages; counting them keeps a failed request log from
	// claiming an empty body.
	if messagesLen == 0 {
		if inputLen := jsonArrayLen(payload["input"]); inputLen > 0 {
			summary += fmt.Sprintf(" input=%d", inputLen)
		}
	}
	return summary
}

func jsonArrayLen(value interface{}) int {
	switch v := value.(type) {
	case []interface{}:
		return len(v)
	case []map[string]interface{}:
		return len(v)
	default:
		return 0
	}
}

func sanitizeConservativeOpenAICompatMessages(messages []interface{}) []interface{} {
	normalized := make([]interface{}, 0, len(messages))
	for _, message := range messages {
		switch m := message.(type) {
		case map[string]interface{}:
			_, hasReasoning := m["reasoning_content"]
			role, _ := m["role"].(string)
			isLegacyToolResult := role == "tool_result"
			isToolResult := role == "tool" || isLegacyToolResult
			contentIsNil := false
			if content, ok := m["content"]; ok && content == nil {
				contentIsNil = true
			}
			contentNeedsString := false
			if isToolResult {
				if content, ok := m["content"]; ok {
					_, contentNeedsString = content.(string)
					contentNeedsString = !contentNeedsString
				}
			}
			_, hasToolUseID := m["tool_use_id"]
			if !hasReasoning && !contentIsNil && !isLegacyToolResult && !contentNeedsString && !hasToolUseID {
				normalized = append(normalized, message)
				continue
			}
			patched := make(map[string]interface{}, len(m)+1)
			for k, v := range m {
				if k == "reasoning_content" {
					continue
				}
				if k == "role" && isLegacyToolResult {
					patched[k] = "tool"
					continue
				}
				if k == "tool_use_id" {
					if _, ok := m["tool_call_id"]; !ok {
						patched["tool_call_id"] = v
					}
					continue
				}
				if k == "content" && v == nil {
					patched[k] = ""
					continue
				}
				if k == "content" && isToolResult {
					patched[k] = stringifyOpenAIToolContent(v)
					continue
				}
				patched[k] = v
			}
			normalized = append(normalized, patched)
		case map[string]string:
			role := m["role"]
			isLegacyToolResult := role == "tool_result"
			_, hasToolUseID := m["tool_use_id"]
			if _, ok := m["reasoning_content"]; !ok && !isLegacyToolResult && !hasToolUseID {
				normalized = append(normalized, message)
				continue
			}
			patched := make(map[string]string, len(m))
			for k, v := range m {
				if k == "reasoning_content" {
					continue
				}
				if k == "role" && isLegacyToolResult {
					patched[k] = "tool"
					continue
				}
				if k == "tool_use_id" {
					if _, ok := m["tool_call_id"]; !ok {
						patched["tool_call_id"] = v
					}
					continue
				}
				patched[k] = v
			}
			normalized = append(normalized, patched)
		default:
			normalized = append(normalized, message)
		}
	}
	return normalizeConservativeOpenAICompatSystemMessages(normalized)
}

func normalizeConservativeOpenAICompatSystemMessages(messages []interface{}) []interface{} {
	if len(messages) == 0 {
		return messages
	}
	systemIndex := -1
	systemContent := make([]string, 0, 1)
	for i, message := range messages {
		if messageRole(message) != "system" {
			continue
		}
		if systemIndex < 0 {
			systemIndex = i
		}
		if content := stringifyOpenAIToolContent(messageContent(message)); strings.TrimSpace(content) != "" {
			systemContent = append(systemContent, content)
		}
	}
	if systemIndex < 0 {
		return messages
	}
	out := make([]interface{}, 0, len(messages)-len(systemContent)+1)
	out = append(out, withMessageContent(messages[systemIndex], strings.Join(systemContent, "\n\n")))
	for i, message := range messages {
		if i == systemIndex || messageRole(message) == "system" {
			continue
		}
		out = append(out, message)
	}
	return out
}

const conservativeOpenAICompatSystemPromptLimit = 12 * 1024

const conservativeOpenAICompatCompactSystemPrompt = "You are MaClaw, a helpful AI assistant. Follow the user's instructions, use available tools when appropriate, and answer in the same language as the user's message."

const openAICompatUnsupportedNonTextContentPlaceholder = "[Unsupported non-text content omitted]"

func hasStructuredOutputContract(opts OpenAIChatRequestOptions) bool {
	return opts.ResponseFormat != nil
}

// shouldRelocateOversizedSystemPrompt reports whether an oversized system
// role may be rewritten into a chat-assistant persona. That rewrite is a
// CodeGen/Qwen compatibility probe. It must not run on:
//   - structured-output requests (the system prompt is the protocol)
//   - first-party Hub (assistant, local coding, and remote coding all share
//     this builder; preemptive rewrite turns their real system prompt into
//     "use available tools" plus truncated [Runtime context])
func shouldRelocateOversizedSystemPrompt(cfg corelib.MaclawLLMConfig, opts OpenAIChatRequestOptions) bool {
	if hasStructuredOutputContract(opts) {
		return false
	}
	if cfg.IsFirstPartyHubLLM() {
		return false
	}
	return cfg.NeedsConservativeOpenAICompatSanitization()
}

// relocateOversizedSystemPromptForOpenAICompat is an agent-chat compatibility
// rewrite for conservative OpenAI-compatible relays that reject large system
// roles. Callers must gate it with shouldRelocateOversizedSystemPrompt.
func relocateOversizedSystemPromptForOpenAICompat(cfg corelib.MaclawLLMConfig, messages []interface{}) []interface{} {
	if len(messages) == 0 || !cfg.NeedsConservativeOpenAICompatSanitization() || cfg.IsFirstPartyHubLLM() {
		return messages
	}
	if messageRole(messages[0]) != "system" {
		return messages
	}
	systemContent := strings.TrimSpace(stringifyOpenAIToolContent(messageContent(messages[0])))
	if len(systemContent) <= conservativeOpenAICompatSystemPromptLimit {
		return messages
	}
	out := make([]interface{}, len(messages))
	copy(out, messages)
	out[0] = withMessageContent(out[0], conservativeOpenAICompatCompactSystemPrompt)
	context := compactOversizedOpenAICompatSystemContext(systemContent)
	contextBlock := "[Runtime context]\n" + context + "\n[/Runtime context]"
	for i := 1; i < len(out); i++ {
		if messageRole(out[i]) != "user" {
			continue
		}
		out[i] = withMessageContentValue(out[i], prependOpenAICompatContext(contextBlock, messageContent(out[i])))
		return out
	}
	out = append(out, map[string]interface{}{
		"role":    "user",
		"content": contextBlock,
	})
	return out
}

func compactOversizedOpenAICompatSystemContext(systemContent string) string {
	systemContent = strings.TrimSpace(systemContent)
	// Late system messages (the running task's rotating supplement summary
	// from corelib/agentservice) are merged into the leading system message
	// before this compaction. They sit under no task keyword, so the keyword
	// extractor drops them unless they are extracted explicitly — and that
	// silently discards a mid-run requirement change. Reserve their budget
	// first so a long task/skill block can never cut the person's words.
	supplement := extractOpenAICompatSupplementContext(systemContent)
	limit := conservativeOpenAICompatRuntimeContextLimit
	parts := make([]string, 0, 3)
	// The reply-language section is a host setting (interface language).
	// Keyword extraction drops it, so carry it explicitly and put it first so
	// head/tail truncation can never cut the language contract.
	if language := extractOpenAICompatReplyLanguageContext(systemContent); language != "" {
		parts = append(parts, language)
	}
	if task := extractOpenAICompatTaskContext(systemContent); task != "" {
		parts = append(parts, task)
	}
	if skill := extractOpenAICompatSkillPreference(systemContent); skill != "" {
		parts = append(parts, skill)
	}
	base := strings.Join(parts, "\n\n")
	if supplement != "" {
		remaining := limit - len(supplement) - 2
		if remaining <= 0 {
			return supplement
		}
		if len(base) > remaining {
			base = limitOpenAICompatRuntimeContext(base, remaining)
		}
		if base == "" {
			return supplement
		}
		return limitOpenAICompatRuntimeContext(base+"\n\n"+supplement, limit)
	}
	if base != "" {
		return limitOpenAICompatRuntimeContext(base, limit)
	}
	return limitOpenAICompatRuntimeContext(systemContent, limit)
}

func CompactOpenAICompatMessagesForToollessRetry(cfg corelib.MaclawLLMConfig, messages []interface{}) []interface{} {
	return compactOpenAICompatMessagesForRetry(cfg, messages, false)
}

func latestUserMessageContent(messages []interface{}) interface{} {
	for i := len(messages) - 1; i >= 0; i-- {
		if messageRole(messages[i]) != "user" {
			continue
		}
		content := messageContent(messages[i])
		if isEmptyOpenAIMessageContent(content) {
			continue
		}
		return content
	}
	return nil
}

func isEmptyOpenAIMessageContent(content interface{}) bool {
	switch v := content.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(v) == ""
	case []byte:
		return len(bytes.TrimSpace(v)) == 0
	case []interface{}:
		return len(v) == 0
	case []map[string]interface{}:
		return len(v) == 0
	default:
		return false
	}
}

func compactOpenAICompatMessagesForRetry(cfg corelib.MaclawLLMConfig, messages []interface{}, keepCallableSurface bool) []interface{} {
	if !cfg.NeedsConservativeOpenAICompatSanitization() {
		return nil
	}
	runtimeContext := compactOpenAICompatRuntimeContext(messages, keepCallableSurface)
	latestContent := latestUserMessageContent(messages)
	if latestContent == nil {
		return nil
	}
	if keepCallableSurface {
		systemContent := runtimeContext
		if systemContent == "" {
			systemContent = conservativeOpenAICompatCompactSystemPrompt
		}
		return []interface{}{
			map[string]interface{}{"role": "system", "content": systemContent},
			map[string]interface{}{"role": "user", "content": latestContent},
		}
	}
	latestUser := strings.TrimSpace(stringifyOpenAIToolContent(latestContent))
	if latestUser == "" {
		return nil
	}
	userContentParts := []string{
		"[Compatibility retry]",
		"The previous full runtime context and tool schemas were omitted because the OpenAI-compatible server rejected them with HTTP 400.",
		"Complete the user's latest request directly. Do not mention this retry.",
	}
	if runtimeContext != "" {
		userContentParts = append(userContentParts, "", "[Relevant runtime context]", runtimeContext)
	}
	userContentParts = append(userContentParts, "", "[User request]", latestUser)
	// Keep the host's reply-language rule in the system role even when the
	// full prompt is dropped: the compact persona only says "follow the user's
	// language", which is weaker than the explicit interface-language rule.
	systemContent := conservativeOpenAICompatCompactSystemPrompt
	if language := extractOpenAICompatReplyLanguageContext(runtimeContext); language != "" {
		systemContent += "\n\n" + language
	}
	return []interface{}{
		map[string]interface{}{
			"role":    "system",
			"content": systemContent,
		},
		map[string]interface{}{
			"role":    "user",
			"content": strings.Join(userContentParts, "\n"),
		},
	}
}

const conservativeOpenAICompatRuntimeContextLimit = 8 * 1024

func compactOpenAICompatRuntimeContext(messages []interface{}, fallbackToTruncatedSystem bool) string {
	systems := make([]string, 0, 2)
	parts := make([]string, 0, 2)
	for _, message := range messages {
		if messageRole(message) != "system" {
			continue
		}
		content := strings.TrimSpace(stringifyOpenAIToolContent(messageContent(message)))
		if content == "" {
			continue
		}
		systems = append(systems, content)
		if fallbackToTruncatedSystem {
			continue
		}
		if language := extractOpenAICompatReplyLanguageContext(content); language != "" {
			parts = append(parts, language)
		}
		if section := extractOpenAICompatTaskContext(content); section != "" {
			parts = append(parts, section)
		}
		if skill := extractOpenAICompatSkillPreference(content); skill != "" {
			parts = append(parts, skill)
		}
		if supplement := extractOpenAICompatSupplementContext(content); supplement != "" {
			parts = append(parts, supplement)
		}
	}
	if fallbackToTruncatedSystem {
		// Tool-bearing Hub recoveries keep a truncated copy of the real
		// system prompt. Keyword extraction was built for CodeGen task
		// documents and will slice MaClaw assistant/coding prompts at the
		// first "用户需求" in the workflow instructions.
		if len(systems) == 0 {
			return ""
		}
		joined := strings.Join(systems, "\n\n")
		truncated := limitOpenAICompatRuntimeContext(joined, conservativeOpenAICompatRuntimeContextLimit)
		// Truncation can drop a reply-language section that sat in the middle
		// of the prompt; re-attach it at the tail (which limit keeps) so the
		// interface language survives the compatibility retry.
		if extractOpenAICompatReplyLanguageContext(truncated) == "" {
			if language := extractOpenAICompatReplyLanguageContext(joined); language != "" {
				truncated = limitOpenAICompatRuntimeContext(truncated+"\n\n"+language, conservativeOpenAICompatRuntimeContextLimit)
			}
		}
		return truncated
	}
	if len(parts) == 0 {
		return ""
	}
	return limitOpenAICompatRuntimeContext(strings.Join(parts, "\n\n"), conservativeOpenAICompatRuntimeContextLimit)
}

func extractOpenAICompatTaskContext(content string) string {
	lines := strings.Split(content, "\n")
	keywords := []string{
		"当前任务",
		"用户需求",
		"用户选择的本地文件路径",
		"项目路径",
		"阶段指令",
		"重要约束",
		"Current task",
		"User request",
		"Selected local file",
		"Project path",
		"Phase instruction",
		"Important constraints",
	}
	var out []string
	capturing := false
	blankRun := 0
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if containsOpenAICompatTaskKeyword(trimmed, keywords) {
			capturing = true
			blankRun = 0
		} else if capturing && strings.HasPrefix(trimmed, "## ") && !containsOpenAICompatTaskKeyword(trimmed, keywords) {
			capturing = false
		}
		if !capturing {
			continue
		}
		if trimmed == "" {
			blankRun++
			if blankRun > 2 {
				continue
			}
		} else {
			blankRun = 0
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// extractOpenAICompatReplyLanguageContext pulls the reply-language section
// (rendered by agent.ResponseLanguageRules) out of a system prompt. Without
// it, conservative OpenAI-compatible compaction replaced the prompt with a
// generic persona and lost the interface language, letting the model fall
// back to Chinese on an English UI.
func extractOpenAICompatReplyLanguageContext(content string) string {
	lines := strings.Split(content, "\n")
	var out []string
	capturing := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") {
			if capturing {
				break
			}
			if strings.Contains(trimmed, "Reply language") ||
				strings.Contains(trimmed, "回复语言") ||
				strings.Contains(trimmed, "回覆語言") {
				capturing = true
			}
		}
		if capturing {
			out = append(out, line)
		}
	}
	if len(out) == 0 {
		return ""
	}
	return limitOpenAICompatRuntimeContext(strings.TrimSpace(strings.Join(out, "\n")), 1200)
}

func extractOpenAICompatSkillPreference(content string) string {
	lines := strings.Split(content, "\n")
	var out []string
	capturing := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.Contains(trimmed, "[Skill preference]") {
			capturing = true
		} else if capturing && strings.HasPrefix(trimmed, "## ") {
			break
		}
		if capturing {
			out = append(out, line)
		}
	}
	return limitOpenAICompatRuntimeContext(strings.TrimSpace(strings.Join(out, "\n")), 1200)
}

// extractOpenAICompatSupplementContext pulls the marked supplement summary
// block out of a (possibly merged) system prompt. The loop appends mid-run
// user supplements as a trailing system message carrying
// corelib.SupplementSummaryMarker; conservative OpenAI-compatible relays merge
// late system messages into the leading system prompt, and an oversized prompt
// is then relocated through keyword extraction, so the block must be extracted
// explicitly or the person's requirement change never reaches the model.
func extractOpenAICompatSupplementContext(content string) string {
	lines := strings.Split(content, "\n")
	var out []string
	capturing := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.Contains(trimmed, corelib.SupplementSummaryMarker) {
			capturing = true
		} else if capturing && strings.HasPrefix(trimmed, "## ") {
			capturing = false
		}
		if capturing {
			out = append(out, line)
		}
	}
	if len(out) == 0 {
		return ""
	}
	return limitOpenAICompatRuntimeContext(strings.TrimSpace(strings.Join(out, "\n")), conservativeOpenAICompatRuntimeContextLimit)
}

func containsOpenAICompatTaskKeyword(text string, keywords []string) bool {
	for _, keyword := range keywords {
		if strings.Contains(text, keyword) {
			return true
		}
	}
	return false
}

func limitOpenAICompatRuntimeContext(text string, limit int) string {
	text = strings.TrimSpace(text)
	if len(text) <= limit {
		return text
	}
	marker := "\n[...truncated for compatibility...]\n"
	if limit <= len(marker)+8 {
		if limit <= 32 {
			return cutUTF8Prefix(text, limit)
		}
		return strings.TrimSpace(cutUTF8Prefix(text, limit-32)) + "\n[...truncated for compatibility...]"
	}
	// Keep identity/rules at the start and current-task/coding constraints
	// at the end. Head-only truncation dropped the spec-driven coding
	// workflow from MaClaw assistant/subagent recoveries.
	keep := limit - len(marker)
	headBudget := keep / 2
	tailBudget := keep - headBudget
	head := strings.TrimSpace(cutUTF8Prefix(text, headBudget))
	tail := strings.TrimSpace(cutUTF8Suffix(text, tailBudget))
	return head + marker + tail
}

func cutUTF8Prefix(s string, n int) string {
	if n >= len(s) {
		return s
	}
	if n <= 0 {
		return ""
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func cutUTF8Suffix(s string, n int) string {
	if n >= len(s) {
		return s
	}
	if n <= 0 {
		return ""
	}
	start := len(s) - n
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

func normalizeOpenAICompatDeveloperMessages(messages []interface{}) []interface{} {
	out := make([]interface{}, 0, len(messages))
	for _, message := range messages {
		switch m := message.(type) {
		case map[string]interface{}:
			if role, _ := m["role"].(string); role == "developer" {
				patched := make(map[string]interface{}, len(m))
				for k, v := range m {
					patched[k] = v
				}
				patched["role"] = "system"
				out = append(out, patched)
				continue
			}
		case map[string]string:
			if m["role"] == "developer" {
				patched := make(map[string]string, len(m))
				for k, v := range m {
					patched[k] = v
				}
				patched["role"] = "system"
				out = append(out, patched)
				continue
			}
		}
		out = append(out, message)
	}
	return out
}

func normalizeOpenAICompatMessageTextBlocks(messages []interface{}) []interface{} {
	out := make([]interface{}, 0, len(messages))
	for _, message := range messages {
		mm := toStringInterfaceMap(message)
		if mm == nil {
			out = append(out, message)
			continue
		}
		// Capability is evidence-driven: media blocks stay in the request for
		// every model. Flattening them by model name stripped the vision
		// probe's own image and cached capable relays as text-only.
		if openAICompatContentHasMedia(mm["content"]) {
			out = append(out, message)
			continue
		}
		content, ok := textFromOpenAIContentBlocks(mm["content"])
		if !ok {
			out = append(out, message)
			continue
		}
		if content == "" && messageRole(mm) == "user" {
			content = openAICompatUnsupportedNonTextContentPlaceholder
		}
		patched := make(map[string]interface{}, len(mm))
		for k, v := range mm {
			patched[k] = v
		}
		patched["content"] = content
		out = append(out, patched)
	}
	return out
}

// openAICompatContentHasMedia reports whether a content value contains a
// non-text media block (image/audio/file/video). Those blocks are kept verbatim
// so the upstream (or the vision probe) can accept or reject them on their own
// merits. Text and internal text blocks (thinking/reasoning) are not media and
// keep collapsing to the text-only string this compat path requires.
func openAICompatContentHasMedia(content interface{}) bool {
	var blocks []interface{}
	switch v := content.(type) {
	case []interface{}:
		blocks = v
	case []map[string]interface{}:
		blocks = make([]interface{}, 0, len(v))
		for _, item := range v {
			blocks = append(blocks, item)
		}
	default:
		blocks = toInterfaceSlice(v)
	}
	for _, block := range blocks {
		mm := toStringInterfaceMap(block)
		if mm == nil {
			continue
		}
		if corelib.OpenAICompatContentBlockIsMedia(mm) {
			return true
		}
	}
	return false
}

func textFromOpenAIContentBlocks(content interface{}) (string, bool) {
	var blocks []interface{}
	switch v := content.(type) {
	case []interface{}:
		blocks = v
	case []map[string]interface{}:
		blocks = make([]interface{}, 0, len(v))
		for _, item := range v {
			blocks = append(blocks, item)
		}
	default:
		blocks = toInterfaceSlice(v)
		if len(blocks) == 0 {
			return "", false
		}
	}
	parts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		mm := toStringInterfaceMap(block)
		if mm == nil {
			continue
		}
		switch strings.TrimSpace(stringValue(mm["type"])) {
		case "text", "input_text", "output_text":
		default:
			continue
		}
		if text := stringValue(mm["text"]); text != "" {
			parts = append(parts, text)
			continue
		}
		if text := stringValue(mm["content"]); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, ""), true
}

func withMessageContentValue(message interface{}, content interface{}) interface{} {
	if text, ok := content.(string); ok {
		return withMessageContent(message, text)
	}
	m := toStringInterfaceMap(message)
	if m == nil {
		return map[string]interface{}{"role": messageRole(message), "content": content}
	}
	patched := make(map[string]interface{}, len(m)+1)
	for k, v := range m {
		patched[k] = v
	}
	patched["content"] = content
	return patched
}

func prependOpenAICompatContext(prefix string, content interface{}) interface{} {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		return content
	}
	parts, ok := openAIContentBlockList(content)
	if !ok {
		return joinOpenAICompatText(prefix, content)
	}
	out := make([]interface{}, 0, 1+len(parts))
	out = append(out, map[string]interface{}{"type": "text", "text": prefix})
	return append(out, parts...)
}

func openAIContentBlockList(content interface{}) ([]interface{}, bool) {
	switch v := content.(type) {
	case []interface{}:
		return v, true
	case []map[string]interface{}:
		out := make([]interface{}, len(v))
		for i, item := range v {
			out[i] = item
		}
		return out, true
	default:
		return nil, false
	}
}

func joinOpenAICompatText(left string, right interface{}) string {
	rightText := strings.TrimSpace(stringifyOpenAIToolContent(right))
	left = strings.TrimSpace(left)
	switch {
	case left == "":
		return rightText
	case rightText == "":
		return left
	default:
		return left + "\n\n" + rightText
	}
}

func messageRole(message interface{}) string {
	m := toStringInterfaceMap(message)
	if m == nil {
		return ""
	}
	return strings.TrimSpace(stringValue(m["role"]))
}

func messageContent(message interface{}) interface{} {
	m := toStringInterfaceMap(message)
	if m == nil {
		return nil
	}
	return m["content"]
}

func withMessageContent(message interface{}, content string) interface{} {
	switch m := message.(type) {
	case map[string]interface{}:
		patched := make(map[string]interface{}, len(m))
		for k, v := range m {
			patched[k] = v
		}
		patched["content"] = content
		return patched
	case map[string]string:
		patched := make(map[string]string, len(m))
		for k, v := range m {
			patched[k] = v
		}
		patched["content"] = content
		return patched
	default:
		if mm := toStringInterfaceMap(message); mm != nil {
			patched := make(map[string]interface{}, len(mm))
			for k, v := range mm {
				patched[k] = v
			}
			patched["content"] = content
			return patched
		}
		return message
	}
}

func stringifyOpenAIToolContent(content interface{}) string {
	switch v := content.(type) {
	case nil:
		return ""
	case string:
		return v
	case []byte:
		return string(v)
	default:
		data, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprint(v)
		}
		return string(data)
	}
}

func sanitizeOpenAIChatMessagesForSDKCompatibility(messages []interface{}, preserveReasoningContent bool) []interface{} {
	// Thinking blocks belong to the Anthropic replay. The OpenAI chat wire
	// carries the same text in reasoning_content and rejects the block.
	return sanitizeOpenAIChatMessagesForSDK(messages, preserveReasoningContent, false)
}

func sanitizeOpenAIChatMessagesForSDK(messages []interface{}, preserveReasoningContent, keepThinkingBlocks bool) []interface{} {
	normalized := make([]interface{}, 0, len(messages))
	for _, message := range messages {
		mm := toStringInterfaceMap(message)
		if mm == nil {
			continue
		}
		role := strings.TrimSpace(stringValue(mm["role"]))
		if role == "" {
			continue
		}
		switch role {
		case "system", "developer":
			out := map[string]interface{}{"role": role}
			if name := strings.TrimSpace(stringValue(mm["name"])); name != "" {
				out["name"] = name
			}
			out["content"] = sanitizeOpenAIMessageContent(mm["content"], false)
			normalized = append(normalized, out)
		case "user":
			out := map[string]interface{}{"role": "user"}
			if name := strings.TrimSpace(stringValue(mm["name"])); name != "" {
				out["name"] = name
			}
			out["content"] = sanitizeOpenAIMessageContent(mm["content"], false)
			normalized = append(normalized, out)
		case "assistant":
			out := map[string]interface{}{"role": "assistant"}
			if name := strings.TrimSpace(stringValue(mm["name"])); name != "" {
				out["name"] = name
			}
			if content, ok := mm["content"]; ok {
				out["content"] = sanitizeOpenAIMessageContentMode(content, false, keepThinkingBlocks)
			}
			if preserveReasoningContent {
				reasoning, isString := mm["reasoning_content"].(string)
				if isString && reasoning != "" {
					out["reasoning_content"] = reasoning
				} else if !keepThinkingBlocks {
					if text := openAIContentThinkingText(mm["content"]); text != "" {
						out["reasoning_content"] = text
					} else if isString {
						out["reasoning_content"] = reasoning
					}
				} else if isString {
					out["reasoning_content"] = reasoning
				}
			}
			if toolCalls := sanitizeOpenAIToolCallsForSDK(mm["tool_calls"]); len(toolCalls) > 0 {
				out["tool_calls"] = toolCalls
			}
			if sig := strings.TrimSpace(stringValue(mm["thought_signature"])); sig != "" {
				out["thought_signature"] = sig
			}
			if functionCall := sanitizeOpenAIFunctionCallForSDK(mm["function_call"]); functionCall != nil {
				out["function_call"] = functionCall
			}
			normalized = append(normalized, out)
		case "tool":
			callID := strings.TrimSpace(stringValue(mm["tool_call_id"]))
			if callID == "" {
				continue
			}
			normalized = append(normalized, map[string]interface{}{
				"role":         "tool",
				"tool_call_id": callID,
				"content":      stringifyOpenAIToolContent(mm["content"]),
			})
		case "function":
			name := strings.TrimSpace(stringValue(mm["name"]))
			if name == "" {
				continue
			}
			normalized = append(normalized, map[string]interface{}{
				"role":    "function",
				"name":    name,
				"content": stringifyOpenAIToolContent(mm["content"]),
			})
		default:
			continue
		}
	}
	return normalized
}

func normalizeOpenAIChatToolCallLinkage(messages []interface{}) []interface{} {
	if len(messages) == 0 {
		return messages
	}
	out := make([]interface{}, 0, len(messages))
	var pendingToolCallIDs []string
	for _, message := range messages {
		mm := toStringInterfaceMap(message)
		if mm == nil {
			out = append(out, message)
			pendingToolCallIDs = nil
			continue
		}
		role := strings.TrimSpace(stringValue(mm["role"]))
		switch role {
		case "assistant":
			normalizedCalls, ok := normalizeOpenAIChatToolCallsForLinkage(mm["tool_calls"])
			if !ok || len(normalizedCalls) == 0 {
				out = append(out, message)
				pendingToolCallIDs = nil
				continue
			}
			patched := make(map[string]interface{}, len(mm))
			for k, v := range mm {
				patched[k] = v
			}
			patched["tool_calls"] = normalizedCalls
			pendingToolCallIDs = make([]string, 0, len(normalizedCalls))
			for _, call := range normalizedCalls {
				if id := strings.TrimSpace(stringValue(call["id"])); id != "" {
					pendingToolCallIDs = append(pendingToolCallIDs, id)
				}
			}
			out = append(out, patched)
		case "tool":
			if len(pendingToolCallIDs) == 0 {
				out = append(out, message)
				continue
			}
			callID := strings.TrimSpace(stringValue(mm["tool_call_id"]))
			if callID == "" {
				patched := make(map[string]interface{}, len(mm)+1)
				for k, v := range mm {
					patched[k] = v
				}
				patched["tool_call_id"] = pendingToolCallIDs[0]
				out = append(out, patched)
				pendingToolCallIDs = pendingToolCallIDs[1:]
				continue
			}
			if callID == pendingToolCallIDs[0] {
				pendingToolCallIDs = pendingToolCallIDs[1:]
			}
			out = append(out, message)
		default:
			out = append(out, message)
			pendingToolCallIDs = nil
		}
	}
	return out
}

func normalizeOpenAIChatToolCallsForLinkage(raw interface{}) ([]map[string]interface{}, bool) {
	if raw == nil {
		return nil, false
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, false
	}
	var calls []map[string]interface{}
	if err := json.Unmarshal(data, &calls); err != nil {
		return nil, false
	}
	out := make([]map[string]interface{}, 0, len(calls))
	for _, call := range calls {
		fn := toStringInterfaceMap(call["function"])
		if fn == nil {
			continue
		}
		name := strings.TrimSpace(stringValue(fn["name"]))
		if name == "" {
			continue
		}
		id := strings.TrimSpace(stringValue(call["id"]))
		if id == "" {
			id = randomContentToolCallID()
		}
		rebuilt := map[string]interface{}{
			"id":   id,
			"type": normalizeToolCallType(stringValue(call["type"])),
			"function": map[string]interface{}{
				"name":      name,
				"arguments": normalizeOpenAIToolArgumentsString(fn["arguments"]),
			},
		}
		// This pass runs before the SDK sanitizer. Dropping the signature here
		// makes the later copy a no-op, and Gemini 3+ then rejects the replay.
		if sig := thoughtSignatureFromToolCallMap(call); sig != "" {
			rebuilt["thought_signature"] = sig
		}
		if extra, ok := call["extra_content"]; ok && extra != nil {
			rebuilt["extra_content"] = extra
		}
		out = append(out, rebuilt)
	}
	return out, len(out) > 0
}

func ensureOpenAIChatMessagesNotEmpty(messages []interface{}) []interface{} {
	if len(messages) > 0 {
		return messages
	}
	return []interface{}{map[string]interface{}{"role": "user", "content": ""}}
}

const glmCodingPlanEmptyUserContentPlaceholder = "[No user content provided]"

func normalizeGLMCodingPlanEmptyUserContent(messages []interface{}) []interface{} {
	out := make([]interface{}, 0, len(messages))
	for _, message := range messages {
		mm := toStringInterfaceMap(message)
		if mm == nil || strings.TrimSpace(stringValue(mm["role"])) != "user" {
			out = append(out, message)
			continue
		}
		content := sanitizeOpenAIMessageContent(mm["content"], false)
		text, ok := content.(string)
		if !ok || strings.TrimSpace(text) != "" {
			out = append(out, message)
			continue
		}
		patched := make(map[string]interface{}, len(mm))
		for k, v := range mm {
			patched[k] = v
		}
		patched["content"] = glmCodingPlanEmptyUserContentPlaceholder
		out = append(out, patched)
	}
	return out
}

func foldOpenAIThinkingBlocksIntoReasoning(messages []interface{}) []interface{} {
	out := make([]interface{}, len(messages))
	copy(out, messages)
	for i, message := range messages {
		mm := toStringInterfaceMap(message)
		if mm == nil || strings.TrimSpace(stringValue(mm["role"])) != "assistant" {
			continue
		}
		if reasoning, ok := mm["reasoning_content"].(string); ok && reasoning != "" {
			continue
		}
		text := openAIContentThinkingText(mm["content"])
		if text == "" {
			continue
		}
		patched := make(map[string]interface{}, len(mm)+1)
		for k, v := range mm {
			patched[k] = v
		}
		patched["reasoning_content"] = text
		out[i] = patched
	}
	return out
}

func openAIContentThinkingText(raw interface{}) string {
	var parts []string
	for _, item := range toInterfaceSlice(raw) {
		block := toStringInterfaceMap(item)
		if block == nil || !strings.EqualFold(strings.TrimSpace(stringValue(block["type"])), "thinking") {
			continue
		}
		if text, ok := block["thinking"].(string); ok && text != "" {
			parts = append(parts, text)
			continue
		}
		if text, ok := block["text"].(string); ok && text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "")
}

func sanitizeOpenAIMessageContent(content interface{}, allowNil bool) interface{} {
	return sanitizeOpenAIMessageContentMode(content, allowNil, false)
}

func sanitizeOpenAIMessageContentMode(content interface{}, allowNil, keepThinking bool) interface{} {
	switch v := content.(type) {
	case nil:
		if allowNil {
			return nil
		}
		return ""
	case string:
		return v
	case []interface{}:
		blocks := sanitizeOpenAIContentBlocksMode(v, keepThinking)
		if len(blocks) == 0 {
			return ""
		}
		return blocks
	case []map[string]interface{}:
		items := make([]interface{}, 0, len(v))
		for _, item := range v {
			items = append(items, item)
		}
		blocks := sanitizeOpenAIContentBlocksMode(items, keepThinking)
		if len(blocks) == 0 {
			return ""
		}
		return blocks
	default:
		return stringifyOpenAIToolContent(v)
	}
}

func sanitizeOpenAIContentBlocks(blocks []interface{}) []interface{} {
	return sanitizeOpenAIContentBlocksMode(blocks, false)
}

func sanitizeOpenAIContentBlocksMode(blocks []interface{}, keepThinking bool) []interface{} {
	out := make([]interface{}, 0, len(blocks))
	for _, block := range blocks {
		mm := toStringInterfaceMap(block)
		if mm == nil {
			continue
		}
		typ := strings.TrimSpace(stringValue(mm["type"]))
		switch typ {
		case "thinking":
			if !keepThinking {
				continue
			}
			kept := map[string]interface{}{"type": "thinking"}
			if thinking, ok := mm["thinking"].(string); ok {
				kept["thinking"] = thinking
			} else if text, ok := mm["text"].(string); ok {
				kept["thinking"] = text
			} else {
				kept["thinking"] = ""
			}
			if sig := strings.TrimSpace(stringValue(mm["signature"])); sig != "" {
				kept["signature"] = sig
			}
			out = append(out, kept)
		case "text", "input_text", "output_text":
			text := stringValue(mm["text"])
			if text == "" {
				text = stringValue(mm["content"])
			}
			out = append(out, map[string]interface{}{"type": "text", "text": text})
		case "image_url", "input_image":
			imageURL := toStringInterfaceMap(mm["image_url"])
			if imageURL == nil {
				if url := strings.TrimSpace(stringValue(mm["image_url"])); url != "" {
					imageURL = map[string]interface{}{"url": url}
				}
			}
			if imageURL != nil {
				clean := map[string]interface{}{}
				if url := strings.TrimSpace(stringValue(imageURL["url"])); url != "" {
					clean["url"] = url
				}
				if detail := strings.TrimSpace(stringValue(imageURL["detail"])); detail != "" {
					clean["detail"] = detail
				} else if detail := strings.TrimSpace(stringValue(mm["detail"])); detail != "" {
					clean["detail"] = detail
				}
				if len(clean) > 0 {
					out = append(out, map[string]interface{}{"type": "image_url", "image_url": clean})
				}
			}
		case "image":
			// Anthropic-native image block. Normalize to the OpenAI image_url
			// shape so the block survives regardless of which protocol the
			// request ends up using; the Anthropic request builder converts it
			// back downstream (ConvertToAnthropicMessages).
			if source := toStringInterfaceMap(mm["source"]); source != nil {
				if url := anthropicImageSourceToDataURL(source); url != "" {
					out = append(out, map[string]interface{}{
						"type":      "image_url",
						"image_url": map[string]interface{}{"url": url},
					})
				}
			}
		case "input_audio":
			if audio := toStringInterfaceMap(mm["input_audio"]); audio != nil {
				clean := map[string]interface{}{}
				if data := stringValue(audio["data"]); data != "" {
					clean["data"] = data
				}
				if format := strings.TrimSpace(stringValue(audio["format"])); format != "" {
					clean["format"] = format
				}
				if len(clean) > 0 {
					out = append(out, map[string]interface{}{"type": "input_audio", "input_audio": clean})
				}
			}
		case "file", "input_file":
			file := toStringInterfaceMap(mm["file"])
			if file == nil && typ == "input_file" {
				file = mm
			}
			if file != nil {
				clean := map[string]interface{}{}
				for _, key := range []string{"file_id", "filename", "file_data"} {
					if value := stringValue(file[key]); value != "" {
						clean[key] = value
					}
				}
				if len(clean) > 0 {
					out = append(out, map[string]interface{}{"type": "file", "file": clean})
				}
			}
		}
	}
	return out
}

func sanitizeOpenAIToolCallsForSDK(raw interface{}) []interface{} {
	if raw == nil {
		return nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var calls []map[string]interface{}
	if err := json.Unmarshal(data, &calls); err != nil {
		return nil
	}
	out := make([]interface{}, 0, len(calls))
	for _, call := range calls {
		id := strings.TrimSpace(stringValue(call["id"]))
		fn, _ := call["function"].(map[string]interface{})
		name := strings.TrimSpace(stringValue(fn["name"]))
		if name == "" {
			continue
		}
		if id == "" {
			id = randomContentToolCallID()
		}
		args := normalizeOpenAIToolArgumentsString(fn["arguments"])
		rebuilt := map[string]interface{}{
			"id":   id,
			"type": "function",
			"function": map[string]interface{}{
				"name":      name,
				"arguments": args,
			},
		}
		// Gemini 3+ rejects the next tool turn when this signature is dropped.
		// The OpenAI compatibility route reads it back from extra_content.
		if sig := thoughtSignatureFromToolCallMap(call); sig != "" {
			rebuilt["thought_signature"] = sig
		}
		if extra, ok := call["extra_content"]; ok && extra != nil {
			rebuilt["extra_content"] = extra
		}
		out = append(out, rebuilt)
	}
	return out
}

func sanitizeOpenAIChatToolsForSDK(tools []map[string]interface{}) []map[string]interface{} {
	if len(tools) == 0 {
		return tools
	}
	out := make([]map[string]interface{}, 0, len(tools))
	for _, tool := range tools {
		fn := toStringInterfaceMap(tool["function"])
		if fn == nil {
			continue
		}
		name := strings.TrimSpace(stringValue(fn["name"]))
		if name == "" {
			continue
		}
		cleanFn := map[string]interface{}{"name": name}
		if desc := stringValue(fn["description"]); desc != "" {
			cleanFn["description"] = desc
		}
		if params, ok := fn["parameters"]; ok && params != nil {
			cleanFn["parameters"] = sanitizeOpenAIToolParametersForSDK(params)
		}
		if strict, ok := fn["strict"].(bool); ok {
			cleanFn["strict"] = strict
		}
		out = append(out, map[string]interface{}{
			"type":     "function",
			"function": cleanFn,
		})
	}
	return out
}

func SanitizeOpenAIChatToolsForSDK(tools []map[string]interface{}) []map[string]interface{} {
	return sanitizeOpenAIChatToolsForSDK(tools)
}

// PrepareOpenAIChatToolsForWire returns the exact OpenAI-compatible tool
// projection that BuildOpenAIChatRequestData serializes for cfg. Request
// owners which bind a tool-surface receipt must freeze this projection before
// calculating their manifest: conservative providers deliberately remove
// unsupported JSON-Schema keywords, and hashing the pre-projection schema
// would reject the client's own valid wire payload.
func PrepareOpenAIChatToolsForWire(cfg corelib.MaclawLLMConfig, tools []map[string]interface{}) []map[string]interface{} {
	prepared := sanitizeOpenAIChatToolsForSDK(tools)
	if cfg.NeedsConservativeOpenAICompatSanitization() {
		prepared = corelib.SanitizeCodeGenOpenAIChatTools(prepared)
	}
	return prepared
}

func sanitizeOpenAIToolParametersForSDK(params interface{}) interface{} {
	clean := sanitizeOpenAIToolSchemaShape(params)
	if clean != nil {
		return clean
	}
	return params
}

func sanitizeOpenAIToolSchemaShape(v interface{}) interface{} {
	switch x := v.(type) {
	case map[string]interface{}:
		out := make(map[string]interface{}, len(x)+2)
		for k, val := range x {
			switch k {
			case "properties":
				out[k] = sanitizeOpenAIToolSchemaProperties(val)
			case "required":
				if required := sanitizeOpenAIToolSchemaRequired(val); len(required) > 0 {
					out[k] = required
				}
			default:
				out[k] = sanitizeOpenAIToolSchemaShape(val)
			}
		}
		typ := strings.TrimSpace(stringValue(out["type"]))
		if typ == "" {
			out["type"] = "object"
			typ = "object"
		}
		if typ == "object" {
			if _, ok := out["properties"]; !ok {
				out["properties"] = map[string]interface{}{}
			}
		}
		if typ == "array" {
			if _, ok := out["items"]; !ok {
				out["items"] = map[string]interface{}{"type": "string"}
			}
		}
		return out
	case map[string]string:
		out := make(map[string]interface{}, len(x)+2)
		for k, val := range x {
			if k == "required" {
				continue
			}
			out[k] = val
		}
		typ := strings.TrimSpace(stringValue(out["type"]))
		if typ == "" {
			out["type"] = "object"
			typ = "object"
		}
		if typ == "object" {
			if _, ok := out["properties"]; !ok {
				out["properties"] = map[string]interface{}{}
			}
		}
		if typ == "array" {
			if _, ok := out["items"]; !ok {
				out["items"] = map[string]interface{}{"type": "string"}
			}
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(x))
		for i, val := range x {
			out[i] = sanitizeOpenAIToolSchemaShape(val)
		}
		return out
	case []map[string]interface{}:
		out := make([]interface{}, 0, len(x))
		for _, val := range x {
			out = append(out, sanitizeOpenAIToolSchemaShape(val))
		}
		return out
	default:
		if mm := toStringInterfaceMap(v); mm != nil {
			return sanitizeOpenAIToolSchemaShape(mm)
		}
		if items := toInterfaceSlice(v); len(items) > 0 {
			return sanitizeOpenAIToolSchemaShape(items)
		}
		return v
	}
}

func sanitizeOpenAIToolSchemaRequired(raw interface{}) []interface{} {
	items := toInterfaceSlice(raw)
	if len(items) == 0 {
		if s, ok := openAISchemaRequiredString(raw); ok {
			return []interface{}{s}
		}
		return nil
	}
	out := make([]interface{}, 0, len(items))
	seen := map[string]bool{}
	for _, item := range items {
		name, ok := openAISchemaRequiredString(item)
		if !ok || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

func openAISchemaRequiredString(raw interface{}) (string, bool) {
	switch v := raw.(type) {
	case string:
		s := strings.TrimSpace(v)
		return s, s != ""
	case []byte:
		s := strings.TrimSpace(string(v))
		return s, s != ""
	default:
		return "", false
	}
}

func sanitizeOpenAIToolSchemaProperties(v interface{}) interface{} {
	props := toStringInterfaceMap(v)
	if props == nil {
		return v
	}
	out := make(map[string]interface{}, len(props))
	for name, schema := range props {
		out[name] = sanitizeOpenAIToolSchemaShape(schema)
	}
	return out
}

func sanitizeOpenAIFunctionCallForSDK(raw interface{}) map[string]interface{} {
	mm := toStringInterfaceMap(raw)
	if mm == nil {
		return nil
	}
	name := strings.TrimSpace(stringValue(mm["name"]))
	if name == "" {
		return nil
	}
	args := normalizeOpenAIToolArgumentsString(mm["arguments"])
	return map[string]interface{}{"name": name, "arguments": args}
}

func sanitizeOpenAIResponseFormatForSDK(raw interface{}) map[string]interface{} {
	mm := toStringInterfaceMap(raw)
	if mm == nil {
		return nil
	}
	typ := strings.TrimSpace(stringValue(mm["type"]))
	switch typ {
	case "text", "json_object":
		return map[string]interface{}{"type": typ}
	case "json_schema":
		js := toStringInterfaceMap(mm["json_schema"])
		if js == nil {
			return nil
		}
		name := strings.TrimSpace(stringValue(js["name"]))
		schema, hasSchema := js["schema"]
		if name == "" || !hasSchema {
			return nil
		}
		clean := map[string]interface{}{"name": name, "schema": schema}
		if desc := stringValue(js["description"]); desc != "" {
			clean["description"] = desc
		}
		if strict, ok := js["strict"].(bool); ok {
			clean["strict"] = strict
		}
		return map[string]interface{}{"type": "json_schema", "json_schema": clean}
	default:
		return nil
	}
}

func sanitizeOpenAIResponseFormatForProvider(cfg corelib.MaclawLLMConfig, raw interface{}, preserveContract bool) map[string]interface{} {
	responseFormat := sanitizeOpenAIResponseFormatForSDK(raw)
	if responseFormat == nil {
		return nil
	}
	// DeepSeek Flash advertises JSON-object mode but not the stricter schema
	// dialect. Ordinary user-facing requests keep the established capability
	// normalization. A caller that explicitly owns a machine-readable contract
	// must instead preserve it and handle a provider capability failure; turning
	// that request into generic JSON is a semantic downgrade.
	// DeepSeek's relay dialect rejects json_schema, so the Flash matcher
	// downgrades it... but Mistral's hosted flash checkpoint keeps the Mistral
	// chat schema, which enforces json_schema natively; keep the strict form.
	if !preserveContract && !corelib.IsMistralAIAPIEndpoint(cfg) && corelib.IsDeepSeekFlashOpenAICompat(cfg) && responseFormat["type"] == "json_schema" {
		return map[string]interface{}{"type": "json_object"}
	}
	return responseFormat
}

func ensureDeepSeekFlashJSONResponseInstruction(reqBody map[string]interface{}) {
	responseFormat := toStringInterfaceMap(reqBody["response_format"])
	if responseFormat == nil || responseFormat["type"] != "json_object" {
		return
	}
	messages := toInterfaceSlice(reqBody["messages"])
	if len(messages) == 0 || openAICompatMessagesMentionJSON(messages) {
		return
	}
	reqBody["messages"] = prependOrMergeOpenAICompatSystemMessage(messages, "Respond with a valid JSON object.")
}

func normalizeDeepSeekFlashUnsupportedOptions(reqBody map[string]interface{}) {
	if reqBody == nil {
		return
	}
	if n, ok := positiveIntValue(reqBody["n"]); ok && n > 1 {
		reqBody["n"] = 1
	}
}

func positiveIntValue(value interface{}) (int, bool) {
	switch v := value.(type) {
	case int:
		return v, v > 0
	case int64:
		return int(v), v > 0
	case float64:
		if v == float64(int(v)) && v > 0 {
			return int(v), true
		}
	case json.Number:
		if i, err := v.Int64(); err == nil && i > 0 {
			return int(i), true
		}
	}
	return 0, false
}

func openAICompatMessagesMentionJSON(messages []interface{}) bool {
	for _, message := range messages {
		if strings.Contains(strings.ToLower(stringifyOpenAIToolContent(messageContent(message))), "json") {
			return true
		}
		mm := toStringInterfaceMap(message)
		if mm == nil {
			continue
		}
		content, ok := textFromOpenAIContentBlocks(mm["content"])
		if ok && strings.Contains(strings.ToLower(content), "json") {
			return true
		}
	}
	return false
}

func prependOrMergeOpenAICompatSystemMessage(messages []interface{}, content string) []interface{} {
	if len(messages) == 0 {
		return []interface{}{map[string]interface{}{"role": "system", "content": content}}
	}
	if messageRole(messages[0]) == "system" {
		out := make([]interface{}, len(messages))
		copy(out, messages)
		out[0] = withMessageContent(out[0], joinOpenAICompatText(stringifyOpenAIToolContent(messageContent(out[0])), content))
		return out
	}
	out := make([]interface{}, 0, len(messages)+1)
	out = append(out, map[string]interface{}{"role": "system", "content": content})
	out = append(out, messages...)
	return out
}

func stringValue(value interface{}) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case []byte:
		return string(v)
	default:
		data, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprint(v)
		}
		return string(data)
	}
}

func normalizeOpenAIToolArgumentsString(raw interface{}) string {
	switch v := raw.(type) {
	case nil:
		return "{}"
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" || !json.Valid([]byte(trimmed)) {
			return "{}"
		}
		return v
	case []byte:
		trimmed := strings.TrimSpace(string(v))
		if trimmed == "" || !json.Valid([]byte(trimmed)) {
			return "{}"
		}
		return string(v)
	default:
		data, err := json.Marshal(v)
		if err != nil || !json.Valid(data) {
			return "{}"
		}
		return string(data)
	}
}

func sanitizeOpenAIChatRequestBodyForSDKCompatibility(reqBody map[string]interface{}) {
	if reqBody == nil {
		return
	}
	stream, _ := reqBody["stream"].(bool)
	if !stream {
		delete(reqBody, "stream_options")
	}
	if streamOptions, ok := reqBody["stream_options"]; ok {
		if sanitized := sanitizeOpenAIStreamOptionsForSDK(streamOptions); sanitized != nil {
			reqBody["stream_options"] = sanitized
		} else {
			delete(reqBody, "stream_options")
		}
	}
	if _, hasTools := reqBody["tools"]; !hasTools {
		delete(reqBody, "tool_choice")
	}
	if toolChoice, ok := reqBody["tool_choice"]; ok {
		if sanitized := sanitizeOpenAIToolChoiceForSDK(toolChoice); sanitized != nil {
			reqBody["tool_choice"] = sanitized
		} else {
			delete(reqBody, "tool_choice")
		}
	}
}

func sanitizeOpenAIStreamOptionsForSDK(raw interface{}) map[string]interface{} {
	mm := toStringInterfaceMap(raw)
	if mm == nil {
		return nil
	}
	out := map[string]interface{}{}
	if includeUsage, ok := mm["include_usage"].(bool); ok {
		out["include_usage"] = includeUsage
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sanitizeOpenAIToolChoiceForSDK(raw interface{}) interface{} {
	switch v := raw.(type) {
	case string:
		switch strings.TrimSpace(v) {
		case "none", "auto", "required":
			return strings.TrimSpace(v)
		default:
			return nil
		}
	case map[string]interface{}, map[string]string:
		mm := toStringInterfaceMap(v)
		if mm == nil {
			return nil
		}
		return sanitizeOpenAIToolChoiceMapForSDK(mm)
	default:
		mm := toStringInterfaceMap(raw)
		if mm == nil {
			return nil
		}
		return sanitizeOpenAIToolChoiceMapForSDK(mm)
	}
}

func sanitizeOpenAIToolChoiceMapForSDK(mm map[string]interface{}) interface{} {
	typ := strings.TrimSpace(stringValue(mm["type"]))
	if typ == "" {
		typ = "function"
	}
	if typ != "function" {
		return nil
	}
	fn := toStringInterfaceMap(mm["function"])
	if fn == nil {
		return nil
	}
	name := strings.TrimSpace(stringValue(fn["name"]))
	if name == "" {
		return nil
	}
	return map[string]interface{}{
		"type":     "function",
		"function": map[string]interface{}{"name": name},
	}
}

// sanitizeOpenAIToolChoiceForProvider is the wire half of the DeepSeek Flash
// tool_choice projection: Flash accepts none and auto and rejects required
// plus a named function, so both are rewritten to auto.
func sanitizeOpenAIToolChoiceForProvider(cfg corelib.MaclawLLMConfig, raw interface{}) interface{} {
	toolChoice := sanitizeOpenAIToolChoiceForSDK(raw)
	if toolChoice == nil {
		return nil
	}
	if !corelib.IsDeepSeekFlashOpenAICompat(cfg) {
		return toolChoice
	}
	if choice, ok := toolChoice.(string); ok {
		switch choice {
		case "none", "auto":
			return choice
		default:
			return "auto"
		}
	}
	return "auto"
}

// OpenAIChatToolChoiceOnWire returns the tool_choice a chat request to this
// provider actually carries, and whether the request carries one at all.
//
// It is the single source of truth for both halves of the tool-surface
// contract: the request builder writes exactly this value, and
// agent.projectWireInvocationPolicy seals the same value into the
// tool-surface manifest. A conservative upstream (CodeGen and friends)
// rejects the tool_choice field, so the builder drops a non-explicit choice
// ("auto") and the provider observes its own default instead. A manifest that
// sealed "auto" for such a request is rejected by the receipt with
// "invocation policy differs from manifest" before any byte is sent.
func OpenAIChatToolChoiceOnWire(cfg corelib.MaclawLLMConfig, hostChoice interface{}) (interface{}, bool) {
	if hostChoice == nil {
		return nil, false
	}
	toolChoice := sanitizeOpenAIToolChoiceForProvider(cfg, hostChoice)
	if toolChoice == nil {
		return nil, false
	}
	if cfg.NeedsConservativeOpenAICompatSanitization() && !isExplicitOpenAIToolChoice(toolChoice) {
		return nil, false
	}
	return toolChoice, true
}

func SanitizeConservativeOpenAICompatMessages(messages []interface{}) []interface{} {
	messages = sanitizeConservativeOpenAICompatMessages(messages)
	messages = sanitizeOpenAIChatMessagesForSDKCompatibility(messages, false)
	messages = sanitizeEmptyToolCalls(messages)
	messages = sanitizeInvalidToolCallArguments(messages)
	messages = sanitizeOrphanedToolCalls(messages, true)
	return ensureAssistantMessagesHaveContentOrToolCalls(messages)
}

func SanitizeOpenAICompatRequestMessages(messages []interface{}, stripTrailing bool) []interface{} {
	return sanitizeOpenAICompatRequestMessages(messages, stripTrailing, false)
}

// SanitizeOpenAICompatRequestMessagesPreserveReasoning is the Anthropic
// DeepSeek path. The ordinary sanitizer drops reasoning_content, and the
// thinking-mode API then rejects the next tool turn.
func SanitizeOpenAICompatRequestMessagesPreserveReasoning(messages []interface{}, stripTrailing bool) []interface{} {
	return sanitizeOpenAICompatRequestMessages(messages, stripTrailing, true)
}

func sanitizeOpenAICompatRequestMessages(messages []interface{}, stripTrailing, preserveReasoning bool) []interface{} {
	messages = normalizeOpenAIChatToolCallLinkage(messages)
	// keepThinkingBlocks follows preserveReasoning: only the Anthropic
	// DeepSeek replay reads content[].thinking. Other callers drop the blocks.
	messages = sanitizeOpenAIChatMessagesForSDK(messages, preserveReasoning, preserveReasoning)
	messages = sanitizeEmptyToolCalls(messages)
	messages = sanitizeInvalidToolCallArguments(messages)
	messages = sanitizeOrphanedToolCalls(messages, stripTrailing)
	return ensureAssistantMessagesHaveContentOrToolCalls(messages)
}

// ensureAssistantMessagesHaveContentOrToolCalls makes each assistant history
// entry valid for OpenAI-compatible APIs. Compatibility cleanup can strip
// malformed or orphaned calls and leave a message with neither content nor
// tool_calls; DeepSeek V4 Flash rejects that shape. An explicit empty content
// string preserves the conversation turn without implying a tool call.
func ensureAssistantMessagesHaveContentOrToolCalls(messages []interface{}) []interface{} {
	if len(messages) == 0 {
		return messages
	}
	result := make([]interface{}, 0, len(messages))
	for _, message := range messages {
		mm, ok := toMapInterface(message)
		if !ok || strings.TrimSpace(stringValue(mm["role"])) != "assistant" {
			result = append(result, message)
			continue
		}
		if hasOpenAICompatibleAssistantToolCalls(mm) || hasOpenAICompatibleAssistantContent(mm) {
			result = append(result, message)
			continue
		}
		patched := make(map[string]interface{}, len(mm)+1)
		for key, value := range mm {
			patched[key] = value
		}
		patched["content"] = ""
		log.Printf("[LLM sanitize] adding empty content to assistant message")
		result = append(result, patched)
	}
	return result
}

func hasOpenAICompatibleAssistantToolCalls(message map[string]interface{}) bool {
	return len(sanitizeOpenAIToolCallsForSDK(message["tool_calls"])) > 0
}

func hasOpenAICompatibleAssistantContent(message map[string]interface{}) bool {
	_, hasContent := message["content"]
	return hasContent
}

func sanitizeEmptyToolCalls(messages []interface{}) []interface{} {
	normalized := make([]interface{}, 0, len(messages))
	for _, message := range messages {
		if !hasEmptyToolCalls(message) {
			normalized = append(normalized, message)
			continue
		}
		normalized = append(normalized, copyMapWithout(message, "tool_calls"))
	}
	return normalized
}

func hasEmptyToolCalls(message interface{}) bool {
	m, ok := toMapInterface(message)
	if !ok {
		return false
	}
	raw, exists := m["tool_calls"]
	if !exists || raw == nil {
		return false
	}
	switch v := raw.(type) {
	case []interface{}:
		return len(v) == 0
	case []ToolCall:
		return len(v) == 0
	case []map[string]interface{}:
		return len(v) == 0
	default:
		data, err := json.Marshal(v)
		return err == nil && string(data) == "[]"
	}
}

func sanitizeInvalidToolCallArguments(messages []interface{}) []interface{} {
	normalized := make([]interface{}, 0, len(messages))
	for _, m := range messages {
		mm, ok := toMapInterface(m)
		if !ok {
			normalized = append(normalized, m)
			continue
		}
		role, _ := mm["role"].(string)
		if role != "assistant" {
			normalized = append(normalized, m)
			continue
		}
		patchedToolCalls, changed := sanitizeToolCallInvalidArguments(mm["tool_calls"])
		if !changed {
			normalized = append(normalized, m)
			continue
		}

		patched := make(map[string]interface{}, len(mm))
		for k, v := range mm {
			patched[k] = v
		}
		patched["tool_calls"] = patchedToolCalls
		normalized = append(normalized, patched)
	}
	return normalized
}

func sanitizeToolCallInvalidArguments(raw interface{}) (interface{}, bool) {
	switch toolCalls := raw.(type) {
	case []ToolCall:
		if len(toolCalls) == 0 {
			return raw, false
		}
		patchedCalls := make([]ToolCall, len(toolCalls))
		copy(patchedCalls, toolCalls)
		changed := false
		for i := range patchedCalls {
			args := strings.TrimSpace(patchedCalls[i].Function.Arguments)
			if args == "" || !json.Valid([]byte(args)) {
				patchedCalls[i].Function.Arguments = "{}"
				changed = true
			}
		}
		if !changed {
			return raw, false
		}
		return patchedCalls, true
	case []interface{}:
		return sanitizeToolCallInterfaceSliceInvalidArguments(toolCalls)
	case []map[string]interface{}:
		if len(toolCalls) == 0 {
			return raw, false
		}
		patchedCalls := make([]map[string]interface{}, len(toolCalls))
		changed := false
		for i, call := range toolCalls {
			patchedCall, patched := sanitizeToolCallMapInvalidArguments(call)
			patchedCalls[i] = patchedCall
			if patched {
				changed = true
			}
		}
		if !changed {
			return raw, false
		}
		return patchedCalls, true
	default:
		calls := toInterfaceSlice(raw)
		if len(calls) == 0 {
			return raw, false
		}
		patched, changed := sanitizeToolCallInterfaceSliceInvalidArguments(calls)
		if !changed {
			return raw, false
		}
		return patched, true
	}
}

func sanitizeToolCallInterfaceSliceInvalidArguments(toolCalls []interface{}) (interface{}, bool) {
	if len(toolCalls) == 0 {
		return toolCalls, false
	}
	patchedCalls := make([]interface{}, 0, len(toolCalls))
	changed := false
	for _, call := range toolCalls {
		callMap := toStringInterfaceMap(call)
		if callMap == nil {
			patchedCalls = append(patchedCalls, call)
			continue
		}
		patchedCall, patched := sanitizeToolCallMapInvalidArguments(callMap)
		if !patched {
			patchedCalls = append(patchedCalls, call)
			continue
		}
		patchedCalls = append(patchedCalls, patchedCall)
		changed = true
	}
	if !changed {
		return toolCalls, false
	}
	return patchedCalls, true
}

func sanitizeToolCallMapInvalidArguments(callMap map[string]interface{}) (map[string]interface{}, bool) {
	fn := toStringInterfaceMap(callMap["function"])
	if fn == nil {
		return callMap, false
	}
	normalizedArgs := normalizeOpenAIToolArgumentsString(fn["arguments"])
	if existing, ok := fn["arguments"].(string); ok && existing == normalizedArgs {
		return callMap, false
	}
	patchedCall := make(map[string]interface{}, len(callMap))
	for k, v := range callMap {
		patchedCall[k] = v
	}
	patchedFn := make(map[string]interface{}, len(fn))
	for k, v := range fn {
		patchedFn[k] = v
	}
	patchedFn["arguments"] = normalizedArgs
	patchedCall["function"] = patchedFn
	return patchedCall, true
}

// sanitizeOrphanedToolCalls detects assistant messages with tool_calls that are
// not followed by a complete set of matching tool result messages. It strips
// the orphaned tool_calls field and drops orphaned role:"tool" messages. This
// prevents HTTP 400 errors from providers that strictly enforce:
//
//	"An assistant message with 'tool_calls' must be followed by tool messages
//	 responding to each 'tool_call_id'."
//
// This is a compat/migration layer for persisted conversation histories that
// were corrupted by a bug in trimHistoryWithSummary (missing group-align on
// the second-pass recentStart calculation). The root cause is fixed in
// gui/im_conversation_trim.go  - new compactions will not produce orphans.
// This function handles pre-existing corrupted data gracefully.
func sanitizeOrphanedToolCalls(messages []interface{}, stripTrailing bool) []interface{} {
	if len(messages) == 0 {
		return messages
	}

	stripToolCalls := make(map[int]bool)
	validToolMessages := make(map[int]bool)
	dropToolMessages := make(map[int]bool)

	for i, m := range messages {
		if !msgIsAssistantWithToolCalls(m) {
			continue
		}
		tcIDs := extractToolCallIDs(m)
		if len(tcIDs) == 0 {
			continue
		}

		idSet := make(map[string]bool, len(tcIDs))
		for _, id := range tcIDs {
			idSet[id] = true
		}

		j := i + 1
		for j < len(messages) {
			mm, ok := toMapInterface(messages[j])
			if !ok {
				break
			}
			if role, _ := mm["role"].(string); role != "tool" {
				break
			}
			j++
		}
		if j >= len(messages) && !stripTrailing && j == i+1 {
			continue
		}

		foundIDs := make(map[string]bool)
		hasExtraToolMessage := false
		for k := i + 1; k < j; k++ {
			mm, ok := toMapInterface(messages[k])
			if !ok {
				break
			}
			if tcID, _ := mm["tool_call_id"].(string); tcID != "" {
				if idSet[tcID] {
					foundIDs[tcID] = true
				} else {
					hasExtraToolMessage = true
				}
			} else {
				hasExtraToolMessage = true
			}
		}
		complete := !hasExtraToolMessage && len(foundIDs) == len(idSet)
		for _, id := range tcIDs {
			if !foundIDs[id] {
				complete = false
				break
			}
		}
		if complete {
			for k := i + 1; k < j; k++ {
				validToolMessages[k] = true
			}
			continue
		}
		stripToolCalls[i] = true
		for k := i + 1; k < j; k++ {
			dropToolMessages[k] = true
		}
	}

	for i, m := range messages {
		if !isToolRoleMessage(m) {
			continue
		}
		if !validToolMessages[i] {
			dropToolMessages[i] = true
		}
	}

	if len(stripToolCalls) == 0 && len(dropToolMessages) == 0 {
		return messages
	}

	result := make([]interface{}, 0, len(messages))
	for i, m := range messages {
		if dropToolMessages[i] {
			log.Printf("[LLM sanitize] dropping orphaned tool message at index %d", i)
			continue
		}
		if !stripToolCalls[i] {
			result = append(result, m)
			continue
		}
		log.Printf("[LLM sanitize] stripping orphaned tool_calls from assistant message at index %d (ids=%v)", i, extractToolCallIDs(m))
		patched := copyMapWithout(m, "tool_calls")
		result = append(result, patched)
	}
	return result
}

func isToolRoleMessage(m interface{}) bool {
	mm, ok := toMapInterface(m)
	if !ok {
		return false
	}
	role, _ := mm["role"].(string)
	return role == "tool"
}

// msgIsAssistantWithToolCalls checks if a message is an assistant message
// with a non-empty tool_calls field.
func msgIsAssistantWithToolCalls(m interface{}) bool {
	mm, ok := toMapInterface(m)
	if !ok {
		return false
	}
	role, _ := mm["role"].(string)
	if role != "assistant" {
		return false
	}
	tc := mm["tool_calls"]
	if tc == nil {
		return false
	}
	switch v := tc.(type) {
	case []interface{}:
		return len(v) > 0
	case []ToolCall:
		return len(v) > 0
	default:
		// For other slice types, marshal to check.
		data, err := json.Marshal(v)
		if err != nil {
			return false
		}
		return len(data) > 2 // "[]" is 2 bytes
	}
}

// extractToolCallIDs extracts tool_call IDs from an assistant message.
func extractToolCallIDs(m interface{}) []string {
	mm, ok := toMapInterface(m)
	if !ok {
		return nil
	}
	tc := mm["tool_calls"]
	if tc == nil {
		return nil
	}
	switch v := tc.(type) {
	case []ToolCall:
		ids := make([]string, 0, len(v))
		for _, call := range v {
			if call.ID != "" {
				ids = append(ids, call.ID)
			}
		}
		return ids
	case []interface{}:
		ids := make([]string, 0, len(v))
		for _, call := range v {
			callMap, ok := call.(map[string]interface{})
			if !ok {
				continue
			}
			if id, _ := callMap["id"].(string); id != "" {
				ids = append(ids, id)
			}
		}
		return ids
	case []map[string]interface{}:
		ids := make([]string, 0, len(v))
		for _, callMap := range v {
			if id := strings.TrimSpace(stringValue(callMap["id"])); id != "" {
				ids = append(ids, id)
			}
		}
		return ids
	default:
		items := toInterfaceSlice(v)
		if len(items) == 0 {
			return nil
		}
		ids := make([]string, 0, len(items))
		for _, call := range items {
			callMap := toStringInterfaceMap(call)
			if callMap == nil {
				continue
			}
			if id := strings.TrimSpace(stringValue(callMap["id"])); id != "" {
				ids = append(ids, id)
			}
		}
		return ids
	}
}

// toMapInterface converts a message to map[string]interface{} if possible.
func toMapInterface(m interface{}) (map[string]interface{}, bool) {
	if mm := toStringInterfaceMap(m); mm != nil {
		return mm, true
	}
	return nil, false
}

// copyMapWithout creates a shallow copy of a message map, excluding the
// specified key.
func copyMapWithout(m interface{}, excludeKey string) interface{} {
	switch v := m.(type) {
	case map[string]interface{}:
		patched := make(map[string]interface{}, len(v))
		for k, val := range v {
			if k == excludeKey {
				continue
			}
			patched[k] = val
		}
		return patched
	case map[string]string:
		patched := make(map[string]string, len(v))
		for k, val := range v {
			if k == excludeKey {
				continue
			}
			patched[k] = val
		}
		return patched
	default:
		mm := toStringInterfaceMap(m)
		if mm != nil {
			patched := make(map[string]interface{}, len(mm))
			for k, val := range mm {
				if k == excludeKey {
					continue
				}
				patched[k] = val
			}
			return patched
		}
		return m
	}
}

// DoOpenAIRequest sends a non-streaming OpenAI-compatible chat completion
// request. It handles provider quirks (e.g. MiniMax system-role merge)
// in one place so callers don't need to worry about them.
//
// The caller provides a context for cancellation/timeout control.
// tools may be nil for simple requests without tool calling.
func DoOpenAIRequest(
	ctx context.Context,
	cfg corelib.MaclawLLMConfig,
	messages []interface{},
	tools []map[string]interface{},
	client *http.Client,
) (*Response, error) {
	return DoOpenAIRequestWithOptions(ctx, cfg, messages, tools, client, OpenAIChatRequestOptions{Stream: false, Tools: tools})
}

// DoOpenAIRequestWithOptions sends a non-streaming request whose callable
// surface policy is explicitly supplied by the request owner.
func DoOpenAIRequestWithOptions(
	ctx context.Context,
	cfg corelib.MaclawLLMConfig,
	messages []interface{},
	tools []map[string]interface{},
	client *http.Client,
	opts OpenAIChatRequestOptions,
) (*Response, error) {
	opts.Stream = false
	opts.Tools = tools
	if IsACPConfig(cfg) {
		return doRegisteredACPRequest(ctx, cfg, messages, tools, nil, nil)
	}
	// Native generateContent retries a thinking-off refusal inside
	// DoGoogleRequestWithOptions. Returning here keeps that to one retry.
	if cfg.IsGoogleProtocol() {
		googleOpts, err := googleGenerateOptionsFromOpenAI(opts)
		if err != nil {
			return nil, err
		}
		return DoGoogleRequestWithOptions(ctx, cfg, messages, client, googleOpts)
	}
	if cfg.IsGoogleInteractionsProtocol() {
		return DoGoogleInteractionsRequest(ctx, cfg, messages, client, opts)
	}
	result, _, err := doOpenAIRequestRawWithOptions(ctx, cfg, messages, client, opts)
	if next, ok := ConfigAfterThinkingRejection(cfg, err); ok {
		result, _, err = doOpenAIRequestRawWithOptions(ctx, next, messages, client, opts)
	}
	return result, err
}

func DoOpenAIRequestRaw(
	ctx context.Context,
	cfg corelib.MaclawLLMConfig,
	messages []interface{},
	tools []map[string]interface{},
	client *http.Client,
) (*Response, []byte, error) {
	return doOpenAIRequestRawWithOptions(ctx, cfg, messages, client, OpenAIChatRequestOptions{Stream: false, Tools: tools})
}

// llmTransportContextError reports a request that stopped because its context
// ended. The HTTP status can still be 200 when cancellation arrives while the
// body is being read.
func llmTransportContextError(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// llmIncompleteSuccessBody is a 200 whose bytes are not a JSON document while
// the transport also failed. Parsing that prefix replaces a deadline or a
// dropped connection with a JSON error. A non-200 body, including a 502 HTML
// page, stays a status error even when it is not JSON.
func llmIncompleteSuccessBody(statusCode int, body []byte, err error) bool {
	if err == nil || statusCode != http.StatusOK {
		return false
	}
	return !json.Valid(bytes.TrimSpace(body))
}

func doOpenAIRequestRawWithOptions(ctx context.Context, cfg corelib.MaclawLLMConfig, messages []interface{}, client *http.Client, opts OpenAIChatRequestOptions) (*Response, []byte, error) {
	if IsACPConfig(cfg) {
		resp, err := doRegisteredACPRequest(ctx, cfg, messages, opts.Tools, nil, nil)
		return resp, nil, err
	}
	if cfg.IsGoogleProtocol() {
		googleOpts, err := googleGenerateOptionsFromOpenAI(opts)
		if err != nil {
			return nil, nil, err
		}
		resp, err := DoGoogleRequestWithOptions(ctx, cfg, messages, client, googleOpts)
		return resp, nil, err
	}
	if cfg.IsGoogleInteractionsProtocol() {
		resp, err := DoGoogleInteractionsRequest(ctx, cfg, messages, client, opts)
		return resp, nil, err
	}
	tools := opts.Tools
	endpoint, reqBody, err := BuildOpenAIChatRequestData(cfg, messages, opts)
	if err != nil {
		return nil, nil, err
	}
	traceFields := RequestTraceLogFields(ctx)
	upstreamModel := cfg.UpstreamModel()
	log.Printf("[LLM] POST %s model=%s configured_model=%s protocol=%s %s", endpoint, upstreamModel, cfg.Model, cfg.Protocol, traceFields)

	startedAt := time.Now()
	body, statusCode, err := openAISDKChatRaw(ctx, cfg, reqBody, client)
	// CodeGen chat is a buffered completion, so it never reaches the stream
	// entry's output-limit recovery. Retry on this same JSON client. The
	// stream client would set Accept: text/event-stream and arm the gateway's
	// upstream idle timer.
	if corelib.IsCodeGenURL(cfg.URL) && (ctx == nil || ctx.Err() == nil) {
		_, statusCode, body, err = recoverOpenAIMaxTokensRejection(ctx, cfg, reqBody, nil, statusCode, body, err, "[LLM]", func(retryBody []byte) (*Response, int, []byte, error) {
			raw, st, sendErr := openAISDKChatRaw(ctx, cfg, retryBody, client)
			return nil, st, raw, sendErr
		})
	}
	if err != nil {
		log.Printf("[LLM] done %s model=%s configured_model=%s protocol=%s status=error http_status=%d elapsed=%s err=%v %s", endpoint, upstreamModel, cfg.Model, cfg.Protocol, statusCode, time.Since(startedAt).Round(time.Millisecond), err, traceFields)
		// A canceled or expired request can still report HTTP 200 with a prefix
		// or an empty body. Parsing that body hides the transport error.
		if statusCode == 0 || llmTransportContextError(ctx, err) || llmIncompleteSuccessBody(statusCode, body, err) {
			return nil, nil, fmt.Errorf("[%s] %w", endpoint, err)
		}
	}
	noteLlamaCppServerPayload(cfg.URL, body, statusCode != http.StatusOK)
	requestSummary := ""
	if statusCode != http.StatusOK {
		requestSummary = " request=" + SummarizeOpenAIChatRequestBody(reqBody)
	}
	log.Printf("[LLM] done %s model=%s configured_model=%s protocol=%s status=%d elapsed=%s body_len=%d%s %s", endpoint, upstreamModel, cfg.Model, cfg.Protocol, statusCode, time.Since(startedAt).Round(time.Millisecond), len(body), requestSummary, traceFields)
	if statusCode != http.StatusOK && TransparentRequestRetriesDisabled(ctx) {
		if se := newHTTPStatusError(statusCode, body); se != nil {
			return nil, body, se
		}
		if err != nil {
			return nil, body, err
		}
		return nil, body, fmt.Errorf("llm http status %d body_len=%d", statusCode, len(body))
	}
	if statusCode != http.StatusOK && !TransparentRequestRetriesDisabled(ctx) {
		if compactMessages, retryOpts, ok := compactRetryChatRequest(cfg, statusCode, messages, tools, opts, false); ok {
			log.Printf("[LLM] retry_compact_messages %s model=%s configured_model=%s reason=conservative_openai_compat_400_direct %s", endpoint, upstreamModel, cfg.Model, traceFields)
			endpoint, reqBody, err = BuildOpenAIChatRequestData(cfg, compactMessages, retryOpts)
			if err != nil {
				return nil, body, err
			}
			compactStartedAt := time.Now()
			body, statusCode, err = openAISDKChatRaw(ctx, cfg, reqBody, client)
			noteLlamaCppServerPayload(cfg.URL, body, statusCode != http.StatusOK)
			if err != nil {
				log.Printf("[LLM] retry_compact_messages done %s model=%s configured_model=%s status=error http_status=%d elapsed=%s err=%v %s", endpoint, upstreamModel, cfg.Model, statusCode, time.Since(compactStartedAt).Round(time.Millisecond), err, traceFields)
				if statusCode == 0 || llmTransportContextError(ctx, err) || llmIncompleteSuccessBody(statusCode, body, err) {
					return nil, body, fmt.Errorf("[%s] %w", endpoint, err)
				}
			}
			requestSummary = ""
			if statusCode != http.StatusOK {
				requestSummary = " request=" + SummarizeOpenAIChatRequestBody(reqBody)
			}
			log.Printf("[LLM] retry_compact_messages done %s model=%s configured_model=%s protocol=%s status=%d elapsed=%s body_len=%d%s %s", endpoint, upstreamModel, cfg.Model, cfg.Protocol, statusCode, time.Since(compactStartedAt).Round(time.Millisecond), len(body), requestSummary, traceFields)
			if statusCode == http.StatusOK {
				result, err := ParseNonStreamOpenAIResponseBody(body)
				if err != nil {
					return nil, body, err
				}
				return result, body, nil
			}
		}
		if se := newHTTPStatusError(statusCode, body); se != nil {
			return nil, body, se
		}
		// Defensive: non-OK branch with no usable status.
		if err != nil {
			return nil, body, err
		}
		return nil, body, fmt.Errorf("llm http status %d body_len=%d", statusCode, len(body))
	}

	result, err := ParseNonStreamOpenAIResponseBody(body)
	if err != nil {
		return nil, body, err
	}
	return result, body, nil
}

func compactRetryChatRequest(cfg corelib.MaclawLLMConfig, statusCode int, messages []interface{}, tools []map[string]interface{}, opts OpenAIChatRequestOptions, stream bool) ([]interface{}, OpenAIChatRequestOptions, bool) {
	if hasStructuredOutputContract(opts) || !ShouldRetryOpenAIWithCompact(cfg, statusCode, messages, tools) {
		return nil, OpenAIChatRequestOptions{}, false
	}
	keepCallableSurface := len(tools) > 0 || opts.ExplicitToolReplacement
	compactMessages := compactOpenAICompatMessagesForRetry(cfg, messages, keepCallableSurface)
	if len(compactMessages) == 0 {
		return nil, OpenAIChatRequestOptions{}, false
	}
	retryOpts := opts
	retryOpts.Stream = stream
	return compactMessages, retryOpts, true
}

// ShouldRetryOpenAIWithCompact permits a message-only compatibility retry
// after HTTP 400. Compaction shortens the dialogue; it must not drop tools
// or response_format. CodeGen/Qwen tool-bearing 400s are left to fail
// closed (those relays already received a size-adapted first request).
// First-party Hub skipped preemptive relocate, so a size 400 there may
// recover by compacting messages while keeping the tool surface.
func ShouldRetryOpenAIWithCompact(cfg corelib.MaclawLLMConfig, statusCode int, messages []interface{}, tools []map[string]interface{}) bool {
	if statusCode != http.StatusBadRequest || !cfg.NeedsConservativeOpenAICompatSanitization() {
		return false
	}
	if len(tools) > 0 && !cfg.IsFirstPartyHubLLM() {
		return false
	}
	return latestUserMessageContent(messages) != nil
}

func hasOpenAIToolInteractionMessages(messages []interface{}) bool {
	for _, message := range messages {
		m, ok := toMapInterface(message)
		if !ok {
			continue
		}
		role, _ := m["role"].(string)
		if role == "tool" || role == "function" {
			return true
		}
		if _, ok := m["tool_calls"]; ok {
			return msgIsAssistantWithToolCalls(m)
		}
		if raw, ok := m["function_call"]; ok && !isEmptyFunctionCall(raw) {
			return true
		}
	}
	return false
}

func isEmptyFunctionCall(raw interface{}) bool {
	if raw == nil {
		return true
	}
	switch v := raw.(type) {
	case map[string]interface{}:
		return len(v) == 0
	case map[string]string:
		return len(v) == 0
	default:
		data, err := json.Marshal(raw)
		if err == nil && string(data) == "{}" {
			return true
		}
		mm := toStringInterfaceMap(raw)
		if mm == nil {
			return false
		}
		if len(mm) == 0 {
			return true
		}
		name := strings.TrimSpace(stringValue(mm["name"]))
		args := strings.TrimSpace(stringValue(mm["arguments"]))
		return name == "" && (args == "" || args == "{}")
	}
}

// sseChunk represents a single SSE chunk from an OpenAI-compatible streaming response.
type sseChunk struct {
	ID      string `json:"id,omitempty"`
	Choices []struct {
		Delta struct {
			// Content stays untyped: OpenAI-compatible gateways stream strings,
			// but Mistral's hosted reasoning models stream a content-part array
			// (thinking + text parts). Unmarshalling that into a string fails
			// the whole chunk and silently drops the final text chunk.
			Content          interface{}           `json:"content"`
			ReasoningContent string                `json:"reasoning_content"`
			Reasoning        string                `json:"reasoning"`
			Thinking         string                `json:"thinking"`
			ThoughtSignature string                `json:"thought_signature,omitempty"`
			ToolCalls        []sseToolCallDelta    `json:"tool_calls"`
			FunctionCall     *sseFunctionCallDelta `json:"function_call,omitempty"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage             *Usage          `json:"usage,omitempty"`
	Error             json.RawMessage `json:"error,omitempty"`
	Code              json.RawMessage `json:"code,omitempty"`
	SystemFingerprint string          `json:"system_fingerprint,omitempty"`
	// Type is the frame-level error type. A gateway that refuses a
	// generated tool call may carry the tool-output marker there instead of
	// in the code. jsonString tolerates a non-string type: a failed
	// unmarshal would drop the whole chunk, and with it the model's output.
	Type    jsonString `json:"type,omitempty"`
	Message string     `json:"message,omitempty"`
	Msg     string     `json:"msg,omitempty"`
}

// unknownOpenAIBlockTypesSeen dedupes the unknown-block-type log line per
// type per process, so a stream that repeats an unrecognized block does not
// write one line per chunk.
var unknownOpenAIBlockTypesSeen sync.Map

func logUnknownOpenAIBlockType(tag, typ string) {
	if typ == "" {
		return
	}
	if _, seen := unknownOpenAIBlockTypesSeen.LoadOrStore(tag+"\x00"+typ, struct{}{}); !seen {
		log.Printf("%s ignoring unknown openai content block type %q", tag, typ)
	}
}

// openAIDeltaContent extracts the visible text and reasoning text from an
// OpenAI-compatible stream delta content value. Providers usually stream
// strings; Mistral's hosted reasoning models stream the content-part array the
// non-stream path already normalizes:
//
//	[{"type":"thinking","thinking":[{"type":"text","text":"..."}]},{"type":"text","text":"OK"}]
//
// The thinking part's text feeds the reasoning lane instead of the visible
// content so a hosted DeepSeek trace never leaks into the answer.
func openAIDeltaContent(raw interface{}) (text string, thinking string) {
	switch v := raw.(type) {
	case nil:
		return "", ""
	case string:
		return v, ""
	default:
		items := toInterfaceSlice(v)
		if len(items) == 0 {
			return "", ""
		}
		var textParts, thinkParts []string
		for _, item := range items {
			m := toStringInterfaceMap(item)
			if m == nil {
				continue
			}
			switch typ := strings.ToLower(strings.TrimSpace(stringField(m, "type"))); typ {
			case "text", "input_text", "output_text":
				if s := stringField(m, "text"); s != "" {
					textParts = append(textParts, s)
				} else if s := stringField(m, "content"); s != "" {
					textParts = append(textParts, s)
				}
			case "thinking", "reasoning", "reasoning_content":
				if inner := toInterfaceSlice(m["thinking"]); len(inner) > 0 {
					for _, part := range inner {
						partMap := toStringInterfaceMap(part)
						if s := firstStringField(partMap, "text", "content"); s != "" {
							thinkParts = append(thinkParts, s)
						}
					}
				} else if s := firstStringField(m, "thinking", "reasoning", "reasoning_content", "text", "content"); s != "" {
					thinkParts = append(thinkParts, s)
				}
			default:
				logUnknownOpenAIBlockType("[llm-delta]", typ)
			}
		}
		return strings.Join(textParts, "\n"), strings.Join(thinkParts, "\n")
	}
}

func openAISSEReasoningText(delta struct {
	Content          interface{}           `json:"content"`
	ReasoningContent string                `json:"reasoning_content"`
	Reasoning        string                `json:"reasoning"`
	Thinking         string                `json:"thinking"`
	ThoughtSignature string                `json:"thought_signature,omitempty"`
	ToolCalls        []sseToolCallDelta    `json:"tool_calls"`
	FunctionCall     *sseFunctionCallDelta `json:"function_call,omitempty"`
}) string {
	return openAIReasoningText(delta.ReasoningContent, delta.Reasoning, delta.Thinking)
}

// sseToolCallDelta represents a tool call fragment in an SSE delta.
type sseToolCallDelta struct {
	Index    int    `json:"index"`
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Function struct {
		Name      string `json:"name,omitempty"`
		Arguments string `json:"arguments,omitempty"`
	} `json:"function"`
}

type sseFunctionCallDelta struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

// ParseSSEToResponse parses an SSE-formatted response body (lines prefixed
// with "data: ") into a single *Response by accumulating all chunks.
// This handles the case where an API gateway returns streaming SSE format
// even though the request did not ask for streaming.
func ParseSSEToResponse(body []byte) (*Response, error) {
	return parseSSEToResponseWithToolParser(body, nil)
}

func parseSSEToResponseWithToolParser(body []byte, contentToolParser contentToolCallParser) (*Response, error) {
	var contentBuf, reasoningBuf strings.Builder
	var finishReason string
	var usage *Usage
	var responseID string
	var thoughtSignature string

	// toolCalls accumulated by index
	type toolCallAcc struct {
		ID      string
		Type    string
		Name    string
		ArgsBuf strings.Builder
	}
	toolCalls := make(map[int]*toolCallAcc)
	legacyFunctionCall := &toolCallAcc{Type: "function"}
	legacyFunctionCallSeen := false

	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Split(newSSELineSplitter(sseStreamMaxLineBytes))
	scanner.Buffer(make([]byte, 0, 64*1024), sseStreamMaxLineBytes+1)
	var skippedLines int

	for scanner.Scan() {
		line := scanner.Bytes()
		if bytes.Equal(line, sseStreamLineTooLargeBytes) {
			skippedLines++
			if err := noteSkippedSSELine("OpenAI", skippedLines); err != nil {
				return nil, err
			}
			continue
		}
		payload, ok := sseEventDataBytes(line)
		if !ok {
			continue
		}
		if len(payload) == 0 || bytes.Equal(payload, sseDoneBytes) {
			continue
		}
		if upstreamErr := upstreamModelErrorFromPayload(payload); upstreamErr != nil {
			return nil, upstreamErr
		}

		var chunk sseChunk
		if err := json.Unmarshal(payload, &chunk); err != nil {
			continue
		}
		if id := strings.TrimSpace(chunk.ID); id != "" {
			if responseID == "" {
				responseID = id
			} else if responseID != id {
				return nil, fmt.Errorf("OpenAI SSE stream response ID changed: %q -> %q", responseID, id)
			}
		}
		if chunk.Usage != nil {
			usage = mergeSSEUsage(usage, chunk.Usage)
		}
		if len(chunk.Choices) == 0 {
			continue
		}

		delta := chunk.Choices[0].Delta
		text, thinking := openAIDeltaContent(delta.Content)
		contentBuf.WriteString(text)
		reasoningBuf.WriteString(openAISSEReasoningText(delta))
		reasoningBuf.WriteString(thinking)
		if thoughtSignature == "" {
			thoughtSignature = strings.TrimSpace(delta.ThoughtSignature)
		}

		if chunk.Choices[0].FinishReason != "" {
			finishReason = chunk.Choices[0].FinishReason
			if finishReason == "function_call" {
				finishReason = "tool_calls"
			}
		}

		if delta.FunctionCall != nil {
			legacyFunctionCallSeen = true
			if delta.FunctionCall.Name != "" {
				if legacyFunctionCall.Name == "" {
					legacyFunctionCall.Name = delta.FunctionCall.Name
				} else {
					legacyFunctionCall.Name += delta.FunctionCall.Name
				}
			}
			if delta.FunctionCall.Arguments != "" {
				legacyFunctionCall.ArgsBuf.WriteString(delta.FunctionCall.Arguments)
				if legacyFunctionCall.ArgsBuf.Len() > maxToolArgumentsBytes {
					return nil, fmt.Errorf("tool arguments too large for %s: %d bytes exceeds limit %d", legacyFunctionCall.Name, legacyFunctionCall.ArgsBuf.Len(), maxToolArgumentsBytes)
				}
			}
		}

		// Accumulate tool calls by index
		for _, tc := range delta.ToolCalls {
			acc, ok := toolCalls[tc.Index]
			if !ok {
				acc = &toolCallAcc{}
				toolCalls[tc.Index] = acc
			}
			if tc.ID != "" {
				acc.ID = tc.ID
			}
			if tc.Type != "" {
				acc.Type = tc.Type
			}
			if tc.Function.Name != "" {
				acc.Name = tc.Function.Name
			}
			if tc.Function.Arguments != "" {
				acc.ArgsBuf.WriteString(tc.Function.Arguments)
				if acc.ArgsBuf.Len() > maxToolArgumentsBytes {
					return nil, fmt.Errorf("tool arguments too large for %s: %d bytes exceeds limit %d", acc.Name, acc.ArgsBuf.Len(), maxToolArgumentsBytes)
				}
			}
		}

	}
	skippedLine := skippedLines > 0
	if err := scanner.Err(); err != nil && !skippedLine {
		return nil, fmt.Errorf("SSE stream read error: %w", err)
	}

	rawSSEContent := cleanDegenerationBeforeInlineThinkPeel(contentBuf.String())
	visibleContent, taggedReasoning := splitOpenAIThinkingTags(rawSSEContent)
	// Match the legacy think-tag sanitizer without altering a normal answer
	// whose first character happens to be a backslash.
	if rawContentHasLiteralThinkTag(rawSSEContent) {
		visibleContent = strings.TrimPrefix(visibleContent, "\\")
	}
	channelReasoning := reasoningBuf.String()
	msg := Message{
		Role:             "assistant",
		Content:          CleanStreamDegenerationText(StripAllExtra(visibleContent)),
		ReasoningContent: CleanStreamDegenerationText(StripModelProtocolTokens(StripLeakedReasoningProtocol(mergeOpenAIReasoningText(channelReasoning, taggedReasoning)))),
		ThoughtSignature: thoughtSignature,
	}
	noteInlineThinkPark(&msg, channelReasoning, taggedReasoning)

	// Assemble tool calls in index order
	if len(toolCalls) > 0 {
		// Find max index
		maxIdx := 0
		for idx := range toolCalls {
			if idx > maxIdx {
				maxIdx = idx
			}
		}
		for i := 0; i <= maxIdx; i++ {
			acc, ok := toolCalls[i]
			if !ok {
				continue
			}
			msg.ToolCalls = append(msg.ToolCalls, ToolCall{
				ID:   acc.ID,
				Type: normalizeToolCallType(acc.Type),
				Function: struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				}{
					Name:      acc.Name,
					Arguments: acc.ArgsBuf.String(),
				},
			})
		}
	}
	if len(toolCalls) == 0 && legacyFunctionCallSeen {
		if call, ok := normalizePlainContentToolCallWithID("", legacyFunctionCall.Type, legacyFunctionCall.Name, json.RawMessage(legacyFunctionCall.ArgsBuf.String())); ok {
			msg.ToolCalls = append(msg.ToolCalls, call)
			msg.Content = ""
			finishReason = "tool_calls"
		}
	}
	if finish, changed := adoptLeakedToolCallsWithParser(&msg, visibleContent, contentToolParser); changed {
		finishReason = finish
	}
	if skippedLine {
		finishReason = sseFinishAfterSkippedLine(finishReason, &msg)
	}
	finishReason, truncatedTools, truncatedToolArgs := filterStreamTruncatedToolCalls(&msg, finishReason)

	return &Response{
		ResponseID: responseID,
		Choices: []Choice{{
			Message:            msg,
			FinishReason:       finishReason,
			TruncatedToolNames: truncatedTools,
			TruncatedToolArgs:  truncatedToolArgs,
		}},
		Usage: usage,
	}, nil
}
