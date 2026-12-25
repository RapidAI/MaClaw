package corelib

import (
	"net/url"
	"strings"
	"sync"
)

// ReasoningAPIKind identifies the request schema that receives a reasoning
// control. Providers use several incompatible spellings for the same user
// intent, so callers must select the schema rather than forwarding one generic
// field to every endpoint.
type ReasoningAPIKind string

const (
	ReasoningAPIChat      ReasoningAPIKind = "chat"
	ReasoningAPIResponses ReasoningAPIKind = "responses"
	ReasoningAPIAnthropic ReasoningAPIKind = "anthropic"
)

// ApplyReasoningControls translates an explicit global thinking setting into
// the native request shape of the selected provider. Auto leaves ordinary
// provider defaults intact, except always-on thinking models (GLM-5.3) and
// local Qwen4. GLM rejects disabled and only returns thinking blocks when
// the request states thinking.type=enabled. Qwen4 reasons unless the request
// says otherwise, and without a reasoning parser the trace is glued onto
// the answer inside content. Auto therefore sends thinking off. An explicit
// level still turns it on. A non-empty effort on auto is applied by the
// caller after the empty-mode return, so that return must not stamp the
// off switch while an effort is still waiting.
//
// An explicit user choice always wins over a caller-supplied reasoning field.
// This is important for forwarded OpenAI-compatible requests: otherwise a
// DeepSeek default or a stale pass-through field can silently undo “Off”.
func ApplyReasoningControls(cfg MaclawLLMConfig, body map[string]interface{}, api ReasoningAPIKind) {
	if body == nil {
		return
	}

	absorbConfiguredThinkingLevel(&cfg)
	mode := normalizeReasoningMode(cfg.ThinkingMode)
	if floor := rememberedThinkingFloor(cfg); floor != "" && (mode == "disabled" || thinkingTypeDisabled(body)) {
		// A previous response told us this checkpoint rejects thinking off.
		mode = "enabled"
		if !explicitThinkingEffort(cfg.ReasoningEffort) {
			cfg.ReasoningEffort = floor
		}
	}
	if IsAlwaysOnThinkingModel(cfg) {
		// GLM-5.3 and its flash checkpoints reject thinking.type=disabled,
		// including leftover pass-through bodies. A request that tried to
		// turn thinking off uses the cheapest legal effort. Auto enables the
		// thinking block only on wires that otherwise omit it. Groq,
		// OpenRouter, and Together encode "on" as an effort, and inventing
		// one would replace the provider default.
		fromOff := mode == "disabled" || thinkingTypeDisabled(body)
		if fromOff || (mode == "" && alwaysOnAutoEnablesThinking(cfg, api)) {
			if fromOff && !explicitThinkingEffort(cfg.ReasoningEffort) {
				cfg.ReasoningEffort = "low"
			}
			mode = "enabled"
		}
	}
	if mode == "" {
		// A caller that already named a switch (ExtraBody, a forwarded
		// request) keeps it. Auto only fills the hole. vLLM's Qwen template
		// ignores a top-level enable_thinking it does not know, so a lone
		// false still needs the kwargs field. An explicit kwargs value, or
		// a true, is left as the caller wrote it.
		if api == ReasoningAPIChat && localQwen4AutoAnswersWithoutThink(cfg) && !chatTemplateThinkingAlreadySet(body) {
			requested, _ := reasoningControlsRequestedInBody(body)
			switch requested {
			case "":
				// Nobody asked: auto answers without thinking.
				applyLocalQwen4AutoThinkingOff(body)
			case "disabled":
				// The caller asked for no thinking in a spelling the vLLM
				// template does not read — thinking.type, reasoning.effort,
				// reasoning_effort. The template only reads
				// chat_template_kwargs.enable_thinking, so the request has
				// to be translated; otherwise the trace comes back glued
				// to the answer. A missing enable_thinking means "not
				// expressed", not "not off".
				applyLocalQwen4AutoThinkingOff(body)
			}
		}
		return
	}

	// Clear all alternate spellings before writing the one supported by the
	// selected provider. Mixing them causes 400 responses on several compatible
	// gateways and can make the setting appear to be ignored.
	delete(body, "thinking")
	delete(body, "reasoning")
	delete(body, "reasoning_effort")
	delete(body, "enable_thinking")

	if api != ReasoningAPIAnthropic && usesOpenAIStyleReasoning(cfg) {
		effort, omit := openAIStyleReasoningEffort(cfg, mode)
		if api == ReasoningAPIResponses {
			// Responses streams expose the user-displayable reasoning through
			// response.reasoning_summary_text.delta only when a summary is
			// requested. The internal chain of thought is never requested.
			// omit means the provider's fieldless default already expresses
			// off, so writing minimal here would put back a level it rejects.
			if omit {
				return
			}
			reasoning := map[string]interface{}{"effort": effort}
			if mode == "enabled" {
				reasoning["summary"] = "auto"
			}
			body["reasoning"] = reasoning
		} else if !omit {
			body["reasoning_effort"] = effort
		}
		return
	}

	if api == ReasoningAPIChat && IsAMDRadeonPublicChatEndpoint(cfg) {
		// This host's chat schema wins over model-name rules. A Qwen model id
		// on AMD must not be sent enable_thinking: the gateway drops that
		// field and rejects thinking.
		body["reasoning_effort"] = amdRadeonChatEffort(cfg, mode)
		return
	}

	// Kimi, MiniMax, Gemini, Groq, OpenRouter, Together, and Doubao each reject
	// at least one of the generic spellings. A Qwen model id on those hosts
	// must not be sent enable_thinking. This also covers the Anthropic wire for
	// Kimi and MiniMax, which do not use Claude budget_tokens.
	if applyNativeVendorReasoning(cfg, body, mode, api) {
		return
	}

	if api == ReasoningAPIChat && usesQwenThinkingControl(cfg) {
		on := mode == "enabled"
		body["enable_thinking"] = on
		// vLLM's Qwen3 template reads chat_template_kwargs.enable_thinking
		// and ignores a top-level field it does not know. DashScope accepts
		// the top-level field and must not be sent the kwargs map.
		if !qwenOfficialThinkingHost(cfg) && !IsOpenCodeURL(cfg.URL) {
			setChatTemplateEnableThinking(body, on)
		}
		return
	}

	if api == ReasoningAPIAnthropic {
		// Anthropic Claude disables extended thinking by omitting the thinking
		// block; it rejects type=disabled. GLM effort models use reasoning_effort
		// instead of budget_tokens: a budget on a short probe is spent inside
		// the trace before the answer, and GLM-5.3-Flash rejects disabled.
		if GLMSupportsReasoningEffort(cfg) {
			if mode == "disabled" {
				body["thinking"] = map[string]interface{}{"type": "disabled"}
				return
			}
			body["thinking"] = map[string]interface{}{"type": "enabled"}
			stampGLMReasoningEffort(cfg, body)
			return
		}
		if mode == "enabled" {
			body["thinking"] = map[string]interface{}{
				"type":          "enabled",
				"budget_tokens": anthropicThinkingBudget(cfg.ReasoningEffort),
			}
		}
		// Claude rejects thinking.type=disabled. Off is the omitted block.
		return
	}

	// DeepSeek V4, GLM, Ark-hosted GLM, TokenHub, and most current
	// OpenAI-compatible reasoning gateways use this object. In particular,
	// this preserves an explicit disabled state for DeepSeek instead of later
	// re-enabling it. Providers without an effort vocabulary treat low, high,
	// and max as thinking on, and none as thinking off.
	body["thinking"] = map[string]interface{}{"type": mode}
	// DeepSeek keeps thinking.type as the switch and also needs
	// reasoning_effort. Doing it here covers retarget, which would otherwise
	// delete a caller-supplied low/max and leave a later stamp to invent high.
	StampDeepSeekReasoningEffort(cfg, body)
	stampGLMReasoningEffort(cfg, body)
}

// DeepSeekReasoningEffort maps a configured effort onto the values DeepSeek
// V4 accepts while thinking is enabled: low, high, or max. Empty and the
// OpenAI medium/xhigh aliases become high, which is DeepSeek's default.
// WorkBuddy ignores thinking.type by itself and returns an empty
// reasoning_content unless this field is present.
func DeepSeekReasoningEffort(configured string) string {
	switch strings.ToLower(strings.TrimSpace(configured)) {
	case "minimal", "low", "none", "off", "false", "0":
		return "low"
	case "max", "ultra":
		return "max"
	default:
		return "high"
	}
}

// StampDeepSeekReasoningEffort finishes a DeepSeek chat body so gateways that
// only honor reasoning_effort still return reasoning_content. thinking.type
// stays the on/off switch. budget_tokens is Anthropic-only and is removed.
// A disabled thinking block must not also carry reasoning_effort.
func StampDeepSeekReasoningEffort(cfg MaclawLLMConfig, body map[string]interface{}) {
	if body == nil || !IsDeepSeekThinkingModeModel(cfg) {
		return
	}
	thinking, _ := body["thinking"].(map[string]interface{})
	if thinking == nil {
		return
	}
	delete(thinking, "budget_tokens")
	typ, _ := thinking["type"].(string)
	if !strings.EqualFold(strings.TrimSpace(typ), "enabled") {
		delete(body, "reasoning_effort")
		return
	}
	configured := cfg.ReasoningEffort
	if strings.TrimSpace(configured) == "" {
		if existing, _ := body["reasoning_effort"].(string); strings.TrimSpace(existing) != "" {
			configured = existing
		}
	}
	body["reasoning_effort"] = DeepSeekReasoningEffort(configured)
}

func thinkingTypeDisabled(body map[string]interface{}) bool {
	thinking, _ := body["thinking"].(map[string]interface{})
	if thinking == nil {
		return false
	}
	typ, _ := thinking["type"].(string)
	return strings.EqualFold(strings.TrimSpace(typ), "disabled")
}

// CoerceAlwaysOnThinkingMode upgrades an off request to the cheapest legal
// effort when the selected model rejects thinking.type=disabled.
func CoerceAlwaysOnThinkingMode(cfg MaclawLLMConfig) MaclawLLMConfig {
	absorbConfiguredThinkingLevel(&cfg)
	if floor := rememberedThinkingFloor(cfg); floor != "" && normalizeReasoningMode(cfg.ThinkingMode) == "disabled" {
		cfg.ThinkingMode = "enabled"
		if !explicitThinkingEffort(cfg.ReasoningEffort) {
			cfg.ReasoningEffort = floor
		}
	}
	if IsAlwaysOnThinkingModel(cfg) && normalizeReasoningMode(cfg.ThinkingMode) == "disabled" {
		cfg.ThinkingMode = "enabled"
		if !explicitThinkingEffort(cfg.ReasoningEffort) {
			cfg.ReasoningEffort = "low"
		}
	}
	return cfg
}

// ParseGlobalThinkingMode normalizes the persisted application-level setting
// shared by GUI, MaClawSrv and other hosts. The bool distinguishes a known
// level from an unknown value so reviewed config surfaces can reject typos
// while request builders can safely fall back to auto.
//
// Canonical levels are auto, low, high, max, and none. Legacy enabled/on
// maps to high. Legacy disabled/off maps to none.
func ParseGlobalThinkingMode(raw string) (mode string, ok bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto":
		return "auto", true
	case "low", "high", "max":
		return strings.ToLower(strings.TrimSpace(raw)), true
	case "none", "disabled", "disable", "off", "0", "false":
		return "none", true
	case "enabled", "enable", "on", "1", "true":
		return "high", true
	default:
		return "", false
	}
}

// GlobalThinkingModeOptions is the closed set of canonical thinking levels the
// config capability advertises in its invocation schema. Legacy truthy/falsy
// aliases are accepted by ParseGlobalThinkingMode but never advertised.
func GlobalThinkingModeOptions() []string {
	return []string{"auto", "low", "high", "max", "none"}
}

// GlobalThinkingModeHint renders the canonical vocabulary for a rejection
// message, so a model that ignored the enum still learns the valid names from
// its first failure and can retry inside the turn.
func GlobalThinkingModeHint() string {
	return "allowed: " + strings.Join(GlobalThinkingModeOptions(), ", ")
}

// NormalizeGlobalThinkingMode returns the canonical persisted spelling.
// Auto and unknown input persist as unset so the JSON field stays omitted.
func NormalizeGlobalThinkingMode(raw string) string {
	mode, ok := ParseGlobalThinkingMode(raw)
	if !ok || mode == "auto" {
		return ""
	}
	return mode
}

// CanonicalThinkingLevel is the value the settings UI shows: auto, low, high,
// max, or none. Unset and unknown input are auto.
func CanonicalThinkingLevel(raw string) string {
	mode, ok := ParseGlobalThinkingMode(raw)
	if !ok || mode == "" {
		return "auto"
	}
	return mode
}

// EffectiveGlobalThinkingMode is the level applied when a host reads the
// persisted setting. Unset and unknown values are auto: the system leaves
// ordinary providers alone and only rewrites models that reject thinking off.
func EffectiveGlobalThinkingMode(raw string) string {
	return CanonicalThinkingLevel(raw)
}

// ApplyGlobalThinkingLevel copies a persisted level onto a request config.
// The wire switch stays enabled/disabled; the depth is ReasoningEffort.
func ApplyGlobalThinkingLevel(cfg MaclawLLMConfig, raw string) MaclawLLMConfig {
	switch CanonicalThinkingLevel(raw) {
	case "low", "high", "max":
		cfg.ThinkingMode = "enabled"
		cfg.ReasoningEffort = CanonicalThinkingLevel(raw)
	case "none":
		cfg.ThinkingMode = "disabled"
		cfg.ReasoningEffort = ""
	default:
		cfg.ThinkingMode = ""
		cfg.ReasoningEffort = ""
	}
	return CoerceAlwaysOnThinkingMode(cfg)
}

func normalizeReasoningMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "enabled", "enable", "on", "1", "true", "low", "high", "max":
		return "enabled"
	case "disabled", "disable", "off", "0", "false", "none":
		return "disabled"
	default:
		return ""
	}
}

// absorbConfiguredThinkingLevel turns a level stored in ThinkingMode into the
// enabled/disabled switch plus ReasoningEffort. Request builders that copy
// the persisted setting straight onto ThinkingMode still send a legal body.
func absorbConfiguredThinkingLevel(cfg *MaclawLLMConfig) {
	if cfg == nil {
		return
	}
	switch strings.ToLower(strings.TrimSpace(cfg.ThinkingMode)) {
	case "low", "high", "max":
		if strings.TrimSpace(cfg.ReasoningEffort) == "" {
			cfg.ReasoningEffort = strings.ToLower(strings.TrimSpace(cfg.ThinkingMode))
		}
		cfg.ThinkingMode = "enabled"
	case "none":
		cfg.ThinkingMode = "disabled"
	}
}

func explicitThinkingEffort(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "low", "medium", "high", "xhigh", "max":
		return true
	default:
		return false
	}
}

// IsAutoThinkingMode reports whether a configuration leaves the provider's
// default reasoning behavior untouched. Keep this beside the normalizer so all
// request paths agree that whitespace and unknown legacy values mean auto.
func IsAutoThinkingMode(raw string) bool {
	return normalizeReasoningMode(raw) == ""
}

func reasoningEffortForMode(mode, configured string) string {
	if mode == "disabled" {
		// No universal literal “off” exists for OpenAI/xAI reasoning models;
		// minimal is their documented lowest-cost, lowest-reasoning setting.
		return "minimal"
	}
	switch strings.ToLower(strings.TrimSpace(configured)) {
	case "minimal", "low", "medium", "high", "xhigh":
		return strings.ToLower(strings.TrimSpace(configured))
	case "max", "ultra":
		// OpenAI and xAI have no max literal. xhigh is their deepest effort.
		return "xhigh"
	default:
		return "medium"
	}
}

// openAIStyleReasoningEffort resolves the wire effort for an OpenAI-style
// reasoning endpoint, adjusting for providers whose accepted vocabulary is
// narrower than OpenAI's. omit reports that no control should be sent at all:
// Agnes rejects reasoning_effort=minimal with HTTP 400 and Mistral answers 422
// for it on the hosted reasoning models; both fieldless defaults already serve
// the no-reasoning behavior, so “off” maps to omission.
func openAIStyleReasoningEffort(cfg MaclawLLMConfig, mode string) (effort string, omit bool) {
	effort = reasoningEffortForMode(mode, cfg.ReasoningEffort)
	if isXAIReasoningEndpoint(cfg) {
		// grok-4.5 and later cannot turn reasoning off, and they do not
		// accept minimal. The cheapest legal effort is low. max is already
		// xhigh, which older Grok models treat as high.
		switch effort {
		case "minimal", "none":
			return "low", false
		}
	}
	if isNarrowOpenAIEffortEndpoint(cfg) {
		switch effort {
		case "minimal":
			// Agnes rejects reasoning_effort=minimal with HTTP 400, and
			// Mistral answers 422 for it on the hosted reasoning models.
			// “Off” maps to omission (the fieldless default already skips
			// reasoning); an explicit minimal effort clamps up to the
			// accepted floor.
			if mode == "disabled" {
				return "", true
			}
			return "low", false
		case "medium":
			if IsMistralAIAPIEndpoint(cfg) {
				// Hosted reasoning models on Mistral validate the effort
				// against {low, high}; medium is rejected. Down-map to the
				// cheapest legal level instead of failing the request.
				return "low", false
			}
		case "xhigh":
			return "high", false
		}
	}
	return effort, false
}

// RetargetReasoningControlsForUpstream rewrites caller-supplied reasoning
// controls into the upstream provider's native spelling. Forwarding proxies
// (for example the hub LLM proxy) receive any of the client-side spellings;
// upstreams accept only their own. Agnes only honors reasoning_effort, so a
// DeepSeek-style thinking object would otherwise be silently ignored. Bodies
// without any reasoning control keep the provider default (auto) untouched.
func RetargetReasoningControlsForUpstream(cfg MaclawLLMConfig, body map[string]interface{}, api ReasoningAPIKind) {
	if body == nil {
		return
	}
	mode, effort := reasoningControlsRequestedInBody(body)
	if mode == "" {
		return
	}
	next := cfg
	next.ThinkingMode = mode
	if effort != "" {
		next.ReasoningEffort = effort
	}
	ApplyReasoningControls(next, body, api)
}

// reasoningControlsRequestedInBody detects an explicit reasoning request in
// any of the client-side spellings. It returns the normalized mode and, when
// the caller stated an effort level, that level.
func reasoningControlsRequestedInBody(body map[string]interface{}) (mode, effort string) {
	normalizeMode := func(raw string) string {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "enabled", "on", "1", "true":
			return "enabled"
		case "disabled", "off", "0", "false", "none":
			return "disabled"
		default:
			return ""
		}
	}
	if thinking, _ := body["thinking"].(map[string]interface{}); thinking != nil {
		if typ, _ := thinking["type"].(string); typ != "" {
			mode = normalizeMode(typ)
		}
	}
	if v, ok := body["enable_thinking"].(bool); ok {
		if v {
			mode = "enabled"
		} else {
			mode = "disabled"
		}
	}
	if s, _ := body["reasoning_effort"].(string); strings.TrimSpace(s) != "" {
		if m := normalizeMode(s); m != "" {
			mode = m
		} else {
			mode = "enabled"
			effort = strings.TrimSpace(s)
		}
	}
	if reasoning, _ := body["reasoning"].(map[string]interface{}); reasoning != nil {
		if s, _ := reasoning["effort"].(string); strings.TrimSpace(s) != "" {
			if m := normalizeMode(s); m != "" {
				if mode == "" {
					mode = m
				}
			} else {
				if mode == "" {
					mode = "enabled"
				}
				if effort == "" {
					effort = strings.TrimSpace(s)
				}
			}
		}
	}
	return mode, effort
}

func anthropicThinkingBudget(configured string) int {
	switch strings.ToLower(strings.TrimSpace(configured)) {
	case "minimal", "low":
		return 1024
	case "high", "xhigh":
		return 8192
	case "max", "ultra":
		return 16384
	default:
		return 4096
	}
}

// stampGLMReasoningEffort writes reasoning_effort for GLM-5.2 and newer.
// Empty effort keeps the provider default (max on GLM-5.3). Disabled GLM-5.2
// keeps thinking.type=disabled and does not also send an effort. Always-on
// checkpoints never reach this function with type=disabled.
func stampGLMReasoningEffort(cfg MaclawLLMConfig, body map[string]interface{}) {
	if body == nil || !GLMSupportsReasoningEffort(cfg) {
		return
	}
	thinking, _ := body["thinking"].(map[string]interface{})
	if thinking == nil {
		return
	}
	delete(thinking, "budget_tokens")
	typ, _ := thinking["type"].(string)
	if !strings.EqualFold(strings.TrimSpace(typ), "enabled") {
		delete(body, "reasoning_effort")
		return
	}
	effort, ok := glmReasoningEffortValue(cfg.ReasoningEffort)
	if !ok {
		delete(body, "reasoning_effort")
		return
	}
	body["reasoning_effort"] = effort
}

func glmReasoningEffortValue(configured string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(configured)) {
	case "low", "minimal":
		return "low", true
	case "high", "medium":
		return "high", true
	case "max", "xhigh", "ultra":
		return "max", true
	default:
		return "", false
	}
}

const thinkingFloorsMaxEntries = 256

var thinkingFloors sync.Map

func thinkingFloorKey(cfg MaclawLLMConfig) string {
	return requestHost(cfg) + "|" + glmModelID(cfg)
}

// RememberThinkingFloor records that this checkpoint rejected thinking off
// and named a legal effort. Later requests that still ask for off use it.
func RememberThinkingFloor(cfg MaclawLLMConfig, effort string) {
	effort = strings.ToLower(strings.TrimSpace(effort))
	switch effort {
	case "low", "high", "max":
	default:
		return
	}
	key := thinkingFloorKey(cfg)
	if _, exists := thinkingFloors.Load(key); !exists {
		live := 0
		var evictable []any
		thinkingFloors.Range(func(k, _ any) bool {
			live++
			if k != key {
				evictable = append(evictable, k)
			}
			return true
		})
		for _, k := range evictable {
			if live < thinkingFloorsMaxEntries {
				break
			}
			thinkingFloors.Delete(k)
			live--
		}
	}
	thinkingFloors.Store(key, effort)
}

func rememberedThinkingFloor(cfg MaclawLLMConfig) string {
	value, ok := thinkingFloors.Load(thinkingFloorKey(cfg))
	if !ok {
		return ""
	}
	effort, _ := value.(string)
	return effort
}

// ThinkingOffRejectedEffort reads a provider error that refuses to turn
// thinking off. The returned effort is the cheapest level the message allows,
// which is low when it says to use low, high, or max.
func ThinkingOffRejectedEffort(text string) (string, bool) {
	if strings.TrimSpace(text) == "" {
		return "", false
	}
	lower := strings.ToLower(text)
	rejected := strings.Contains(text, "不支持关闭思考") ||
		strings.Contains(text, "始终思考") ||
		strings.Contains(lower, "does not support disabling thinking") ||
		strings.Contains(lower, "cannot disable thinking") ||
		strings.Contains(lower, "thinking cannot be disabled") ||
		strings.Contains(lower, "does not support turning off thinking") ||
		// MiniMax Code's forced-on checkpoints answer HTTP 400 [2013]:
		// "requires adaptive thinking; thinking.type=\"disabled\" (including
		// reasoning.effort=none) is not allowed".
		strings.Contains(lower, "requires adaptive thinking")
	if !rejected && strings.Contains(lower, "1210") && hasEffortWord(lower, "low") && hasEffortWord(lower, "max") {
		rejected = true
	}
	if !rejected {
		return "", false
	}
	switch {
	case hasEffortWord(lower, "low"):
		return "low", true
	case hasEffortWord(lower, "high"):
		return "high", true
	case hasEffortWord(lower, "max"):
		return "max", true
	default:
		return "low", true
	}
}

// hasEffortWord reports an effort token, not a piece of a longer token.
// "slower" and "highlight" are not levels. Underscore and hyphen stay inside
// the token, so max_tokens and max-tokens are not the level max. Spaces,
// slashes, and punctuation remain boundaries, so "low/high/max" still matches.
func hasEffortWord(lower, word string) bool {
	for from := 0; from < len(lower); {
		i := strings.Index(lower[from:], word)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(word)
		beforeOK := i == 0 || !isEffortTokenByte(lower[i-1])
		afterOK := end == len(lower) || !isEffortTokenByte(lower[end])
		if beforeOK && afterOK {
			return true
		}
		from = i + 1
	}
	return false
}

func isEffortTokenByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func usesOpenAIStyleReasoning(cfg MaclawLLMConfig) bool {
	// Provider names and model IDs are user-editable and gateway URLs often
	// contain upstream vendor names in their path. Only a real endpoint host is
	// safe evidence that the OpenAI/xAI wire-specific fields are accepted.
	switch requestHost(cfg) {
	case "api.openai.com", "chatgpt.com", "api.x.ai", "x.ai":
		return true
	case "api.agnes-ai.cn", "agnes-ai.cn":
		// Agnes accepts reasoning_effort (low/medium/high) but silently ignores
		// the DeepSeek-style thinking object and Qwen-style enable_thinking.
		return true
	case "api.mistral.ai":
		// Mistral hosts DeepSeek-family models by id, but its chat schema is
		// strict: the DeepSeek thinking object is an unknown field and the
		// endpoint answers HTTP 422. reasoning_effort is the accepted spelling.
		return true
	default:
		return false
	}
}

// isNarrowOpenAIEffortEndpoint reports hosts whose OpenAI-style effort
// vocabulary is narrower than OpenAI's own set. Both Agnes and Mistral reject
// reasoning_effort=minimal; hosted reasoning models on Mistral also reject
// medium, so the accepted levels there are low and high.
func isNarrowOpenAIEffortEndpoint(cfg MaclawLLMConfig) bool {
	switch requestHost(cfg) {
	case "api.agnes-ai.cn", "agnes-ai.cn", "api.mistral.ai":
		return true
	default:
		return false
	}
}

func isXAIReasoningEndpoint(cfg MaclawLLMConfig) bool {
	switch requestHost(cfg) {
	case "api.x.ai", "x.ai":
		return true
	default:
		return false
	}
}

func requestHost(cfg MaclawLLMConfig) string {
	// Same parser as the AMD check. url.Parse treats a scheme-less value as a
	// path, which would hide api.kimi.com and api.x.ai and let the generic
	// thinking object through.
	return llmEndpointHostname(cfg.URL)
}

func hostIs(host string, names ...string) bool {
	for _, name := range names {
		if host == name || strings.HasSuffix(host, "."+name) {
			return true
		}
	}
	return false
}

// nativeVendorReasoningKind names the host whose wire is not the generic
// thinking.type object. Anthropic Claude stays empty so budget_tokens still
// applies; Kimi and MiniMax keep their own object on that wire too. Volcengine
// GLM and DeepSeek stay empty so their effort stamps are not replaced by the
// Doubao vocabulary.
func nativeVendorReasoningKind(cfg MaclawLLMConfig, api ReasoningAPIKind) string {
	host := requestHost(cfg)
	switch {
	case hostIs(host, "kimi.com", "kimi.ai", "moonshot.cn", "moonshot.ai"):
		return "kimi"
	case hostIs(host, "minimaxi.com", "minimax.io", "minimax.cn", "minimax.chat"):
		return "minimax"
	}
	if api == ReasoningAPIAnthropic {
		return ""
	}
	switch {
	case hostIs(host, "generativelanguage.googleapis.com"):
		if _, ok := GoogleAIStudioOpenAIBase(cfg.URL); ok {
			return "gemini"
		}
		return ""
	case hostIs(host, "groq.com"):
		return "groq"
	case hostIs(host, "openrouter.ai"):
		return "openrouter"
	case hostIs(host, "together.xyz", "together.ai"):
		return "together"
	case hostIs(host, "volces.com", "volcengine.com") && !GLMSupportsReasoningEffort(cfg) && !IsDeepSeekThinkingModeModel(cfg):
		return "doubao"
	default:
		return ""
	}
}

// alwaysOnAutoEnablesThinking reports whether an unset thinking level must
// still send the on-block. Wires that encode "on" as an effort keep the
// provider default when the user left the level on auto.
func alwaysOnAutoEnablesThinking(cfg MaclawLLMConfig, api ReasoningAPIKind) bool {
	if api == ReasoningAPIAnthropic {
		return true
	}
	if usesOpenAIStyleReasoning(cfg) || IsAMDRadeonPublicChatEndpoint(cfg) {
		return false
	}
	if api == ReasoningAPIChat && usesQwenThinkingControl(cfg) {
		return false
	}
	return nativeVendorReasoningKind(cfg, api) == ""
}

func applyNativeVendorReasoning(cfg MaclawLLMConfig, body map[string]interface{}, mode string, api ReasoningAPIKind) bool {
	switch nativeVendorReasoningKind(cfg, api) {
	case "kimi":
		applyKimiReasoning(cfg, body, mode)
	case "minimax":
		applyMiniMaxReasoning(cfg, body, mode)
	case "gemini":
		applyGeminiReasoning(cfg, body, mode)
	case "groq":
		body["reasoning_effort"] = groqReasoningEffort(cfg, mode)
	case "openrouter":
		body["reasoning"] = map[string]interface{}{"effort": openRouterReasoningEffort(cfg, mode)}
	case "together":
		applyTogetherReasoning(cfg, body, mode)
	case "doubao":
		applyDoubaoReasoning(cfg, body, mode)
	default:
		return false
	}
	return true
}

func applyKimiReasoning(cfg MaclawLLMConfig, body map[string]interface{}, mode string) {
	switch kimiReasoningFamily(cfg.Model) {
	case "k3":
		// K3 rejects the K2 thinking object. It always reasons, and the only
		// depth control is reasoning_effort low, high, or max. An empty effort
		// stays omitted so the documented default (max) is not replaced.
		if effort := kimiK3Effort(cfg, mode); effort != "" {
			body["reasoning_effort"] = effort
		}
	case "k27code":
		// k2.7-code rejects every explicit thinking value except enabled
		// with keep=all. Omitting keep is accepted; sending disabled is not.
		body["thinking"] = map[string]interface{}{"type": "enabled", "keep": "all"}
	default:
		typ := "enabled"
		if mode == "disabled" {
			typ = "disabled"
		}
		body["thinking"] = map[string]interface{}{"type": typ}
	}
}

func kimiReasoningFamily(model string) string {
	id := strings.ToLower(strings.TrimSpace(model))
	id = strings.ReplaceAll(id, "_", "-")
	if i := strings.LastIndex(id, "/"); i >= 0 {
		id = id[i+1:]
	}
	if i := strings.IndexByte(id, '['); i > 0 {
		id = strings.TrimSpace(id[:i])
	}
	if strings.Contains(id, "k2.7-code") || strings.Contains(id, "k2-7-code") {
		return "k27code"
	}
	if kimiFamilyToken(id, "kimi-k3") || kimiFamilyToken(id, "k3") {
		return "k3"
	}
	return "k2"
}

func kimiFamilyToken(id, family string) bool {
	for from := 0; from < len(id); {
		i := strings.Index(id[from:], family)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(family)
		if end == len(id) || id[end] == '.' || id[end] == '-' {
			if i == 0 || id[i-1] == '/' || id[i-1] == '-' || id[i-1] == ':' {
				return true
			}
		}
		from = i + 1
	}
	return false
}

func kimiK3Effort(cfg MaclawLLMConfig, mode string) string {
	if mode == "disabled" {
		return "low"
	}
	switch strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort)) {
	case "low", "minimal", "none":
		return "low"
	case "high", "medium":
		return "high"
	case "max", "ultra", "xhigh":
		return "max"
	default:
		return ""
	}
}

// miniMaxAdaptiveOnlyModel reports a MiniMax Code roster checkpoint whose
// thinking cannot be switched off. The service answers HTTP 400 [2013] for
// those: `model "MiniMax-M3.1-Flash" requires adaptive thinking; thinking.type=
// "disabled" (including reasoning.effort=none) is not allowed`. Adaptive is
// the only value they accept, and an omitted thinking block is how they are
// asked for no trace.
//
// The service catalog states the rule per checkpoint (thinking_config.mode):
// M3.1 and the later M3 minor versions, the M4 line, and the roster's
// DeepSeek-Flash are forced_on. Plain M3 is switchable and still accepts
// disabled.
func miniMaxAdaptiveOnlyModel(id string) bool {
	switch {
	case strings.HasPrefix(id, "minimax-m3."):
		return true
	case strings.HasPrefix(id, "minimax-m4"):
		return true
	case id == "deepseek-flash" || strings.HasPrefix(id, "deepseek-flash-"):
		return true
	default:
		return false
	}
}

func applyMiniMaxReasoning(cfg MaclawLLMConfig, body map[string]interface{}, mode string) {
	id := glmModelID(cfg)
	if miniMaxAdaptiveOnlyModel(id) {
		// These checkpoints cannot be switched off: the service rejects
		// thinking.type=disabled with HTTP 400 [2013] ("requires adaptive
		// thinking"), so writing it fails the whole request. Adaptive is the
		// only value they take, and an omitted block is how they are asked
		// for no trace. Every mode other than "disabled" asks for thinking.
		if mode != "disabled" {
			body["thinking"] = map[string]interface{}{"type": "adaptive"}
		}
		return
	}
	if strings.Contains(id, "minimax-m3") {
		// M3 thinks adaptively unless the request disables it. type=enabled
		// is not one of its accepted values.
		typ := "adaptive"
		if mode == "disabled" {
			typ = "disabled"
		}
		body["thinking"] = map[string]interface{}{"type": typ}
		return
	}
	// M2 always thinks. It has no effort enum, and type=disabled does not
	// turn thinking off. Leave the body without a thinking field.
}

// GoogleAIStudioOpenAIBase is the OpenAI-compatible root for an AI Studio
// API key, https://generativelanguage.googleapis.com/v1beta/openai.
// The native generateContent host without an /openai segment is not this API.
func GoogleAIStudioOpenAIBase(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || !hostIs(llmEndpointHostname(raw), "generativelanguage.googleapis.com") {
		return "", false
	}
	normalized := raw
	switch {
	case strings.HasPrefix(normalized, "//"):
		normalized = "https:" + normalized
	case !strings.Contains(normalized, "://"):
		normalized = "https://" + normalized
	}
	parsed, err := url.Parse(normalized)
	if err != nil || parsed.Hostname() == "" {
		return "", false
	}
	parts := strings.Split(strings.Trim(parsed.EscapedPath(), "/"), "/")
	openaiAt := -1
	for i, part := range parts {
		if strings.EqualFold(part, "openai") {
			openaiAt = i
			break
		}
	}
	if openaiAt < 0 {
		return "", false
	}
	parsed.Path = "/" + strings.Join(parts[:openaiAt+1], "/")
	parsed.RawPath = ""
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return strings.TrimRight(parsed.String(), "/"), true
}

func applyGeminiReasoning(cfg MaclawLLMConfig, body map[string]interface{}, mode string) {
	// The OpenAI compatibility layer accepts reasoning_effort and rejects the
	// generic thinking object. none is legal only on older Flash checkpoints.
	body["reasoning_effort"] = geminiReasoningEffort(cfg, mode)
}

func geminiReasoningEffort(cfg MaclawLLMConfig, mode string) string {
	if mode == "disabled" {
		if geminiThinkingCanDisable(cfg) {
			return "none"
		}
		return "low"
	}
	switch strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort)) {
	case "none", "off", "false", "0":
		if geminiThinkingCanDisable(cfg) {
			return "none"
		}
		return "low"
	case "minimal", "low", "medium", "high":
		return strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort))
	case "max", "xhigh", "ultra":
		return "high"
	default:
		return "medium"
	}
}

// geminiThinkingCanDisable reports checkpoints whose OpenAI compatibility
// layer accepts reasoning_effort=none. Gemini 2.5 Pro, Gemini 3, and Gemini 4
// keep thinking on; none becomes the cheapest legal level instead.
func geminiThinkingCanDisable(cfg MaclawLLMConfig) bool {
	id := geminiModelID(cfg)
	if strings.Contains(id, "gemini-2.5-pro") {
		return false
	}
	return strings.HasPrefix(id, "gemini-2.5") ||
		strings.HasPrefix(id, "gemini-2.0") ||
		strings.HasPrefix(id, "gemini-1.5") ||
		strings.HasPrefix(id, "gemini-1.0")
}

func geminiModelID(cfg MaclawLLMConfig) string {
	id := strings.ToLower(strings.TrimSpace(cfg.Model))
	id = strings.ReplaceAll(id, "_", "-")
	if i := strings.LastIndex(id, "/"); i >= 0 {
		id = id[i+1:]
	}
	if i := strings.IndexByte(id, '['); i > 0 {
		id = strings.TrimSpace(id[:i])
	}
	return id
}

// ApplyGeminiGenerateContentThinking writes generationConfig.thinkingConfig
// for the native generateContent API. It does not write reasoning_effort or
// thinking.type. Auto asks for the thought trace without naming a level.
// Gemini 2.0 and earlier have no thinkingConfig and are left alone.
func ApplyGeminiGenerateContentThinking(cfg MaclawLLMConfig, generationConfig map[string]interface{}) {
	if generationConfig == nil {
		return
	}
	absorbConfiguredThinkingLevel(&cfg)
	mode := normalizeReasoningMode(cfg.ThinkingMode)
	if floor := rememberedThinkingFloor(cfg); floor != "" && mode == "disabled" {
		mode = "enabled"
		if !explicitThinkingEffort(cfg.ReasoningEffort) {
			cfg.ReasoningEffort = floor
		}
	}
	switch geminiNativeThinkingWire(geminiModelID(cfg)) {
	case "budget":
		applyGeminiThinkingBudget(cfg, generationConfig, mode)
	case "level":
		applyGeminiThinkingLevel(cfg, generationConfig, mode)
	}
}

// GoogleInteractionsThinkingLevel returns the generation_config.thinking_level
// for the Google Interactions API (Gemini Ultra). The Ultra plan models cannot
// turn thinking off, so "off" maps to the cheapest supported level and the
// requested level is clamped to the model's catalog levels, the same way pi's
// clampThinkingLevel does for the fixed Ultra model list.
func GoogleInteractionsThinkingLevel(cfg MaclawLLMConfig) string {
	absorbConfiguredThinkingLevel(&cfg)
	mode := normalizeReasoningMode(cfg.ThinkingMode)
	if floor := rememberedThinkingFloor(cfg); floor != "" && mode == "disabled" {
		mode = "enabled"
		if !explicitThinkingEffort(cfg.ReasoningEffort) {
			cfg.ReasoningEffort = floor
		}
	}
	requested := "off"
	switch strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort)) {
	case "none", "off", "false", "0":
		// stays off (cheapest legal level)
	case "minimal":
		requested = "minimal"
	case "low":
		requested = "low"
	case "medium":
		requested = "medium"
	case "high":
		requested = "high"
	case "xhigh":
		requested = "xhigh"
	case "max", "ultra":
		requested = "max"
	case "":
		if mode == "enabled" {
			requested = "medium"
		}
	default:
		// An unknown effort is not a request for the cheapest level: keep
		// Gemini's default depth, matching geminiReasoningEffort.
		requested = "medium"
	}
	if mode == "disabled" {
		requested = "off"
	}
	return clampGoogleInteractionsLevel(cfg.UpstreamModel(), requested)
}

var googleInteractionsThinkingLevels = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

func googleInteractionsSupportedLevels(model string) []string {
	id := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.Contains(id, "helium"):
		return []string{"minimal", "low", "medium", "high", "xhigh"}
	case strings.Contains(id, "flash-lite"):
		return []string{"minimal", "low", "medium", "high"}
	case strings.Contains(id, "carbon"):
		return []string{"low", "medium", "high"}
	case strings.Contains(id, "hydrogen"), strings.Contains(id, "neon"):
		return []string{"low", "medium", "high", "xhigh"}
	default:
		return []string{"low", "medium", "high", "xhigh"}
	}
}

func clampGoogleInteractionsLevel(model, requested string) string {
	supported := googleInteractionsSupportedLevels(model)
	contains := func(level string) bool {
		for _, item := range supported {
			if item == level {
				return true
			}
		}
		return false
	}
	if contains(requested) {
		return requested
	}
	requestedIndex := -1
	for i, level := range googleInteractionsThinkingLevels {
		if level == requested {
			requestedIndex = i
			break
		}
	}
	if requestedIndex == -1 {
		return supported[0]
	}
	for i := requestedIndex; i < len(googleInteractionsThinkingLevels); i++ {
		if contains(googleInteractionsThinkingLevels[i]) {
			return googleInteractionsThinkingLevels[i]
		}
	}
	for i := requestedIndex - 1; i >= 0; i-- {
		if contains(googleInteractionsThinkingLevels[i]) {
			return googleInteractionsThinkingLevels[i]
		}
	}
	return supported[0]
}

func geminiNativeThinkingWire(id string) string {
	switch {
	case strings.Contains(id, "gemini-2.5"):
		return "budget"
	case strings.Contains(id, "gemini-3"), strings.Contains(id, "gemini-4"):
		return "level"
	default:
		return ""
	}
}

func applyGeminiThinkingBudget(cfg MaclawLLMConfig, generationConfig map[string]interface{}, mode string) {
	if mode == "" {
		generationConfig["thinkingConfig"] = map[string]interface{}{"includeThoughts": true}
		return
	}
	budget, ok := geminiNativeThinkingBudget(cfg, mode)
	if !ok {
		generationConfig["thinkingConfig"] = map[string]interface{}{"includeThoughts": true}
		return
	}
	thinking := map[string]interface{}{"thinkingBudget": budget}
	if budget != 0 {
		thinking["includeThoughts"] = true
	}
	generationConfig["thinkingConfig"] = thinking
}

func geminiNativeThinkingBudget(cfg MaclawLLMConfig, mode string) (int, bool) {
	effort := strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort))
	if mode == "disabled" || effort == "none" || effort == "off" || effort == "false" || effort == "0" {
		if geminiThinkingCanDisable(cfg) {
			return 0, true
		}
		// Gemini 2.5 Pro rejects a zero budget. 128 is its minimum.
		return 128, true
	}
	switch effort {
	case "minimal":
		return 512, true
	case "low":
		return 1024, true
	case "medium":
		return 8192, true
	case "high", "max", "xhigh", "ultra":
		return 24576, true
	default:
		if mode == "enabled" {
			return 8192, true
		}
		return 0, false
	}
}

func applyGeminiThinkingLevel(cfg MaclawLLMConfig, generationConfig map[string]interface{}, mode string) {
	if mode == "" {
		generationConfig["thinkingConfig"] = map[string]interface{}{"includeThoughts": true}
		return
	}
	level := geminiReasoningEffort(cfg, mode)
	if level == "none" || level == "" {
		level = "low"
	}
	generationConfig["thinkingConfig"] = map[string]interface{}{
		"thinkingLevel":   level,
		"includeThoughts": true,
	}
}

func groqReasoningEffort(cfg MaclawLLMConfig, mode string) string {
	if mode == "disabled" {
		return "none"
	}
	switch strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort)) {
	case "none":
		return "none"
	case "low", "medium", "high", "xhigh":
		return strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort))
	case "minimal":
		return "low"
	case "max", "ultra":
		return "xhigh"
	default:
		return "medium"
	}
}

func openRouterReasoningEffort(cfg MaclawLLMConfig, mode string) string {
	if mode == "disabled" {
		return "none"
	}
	switch strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort)) {
	case "none", "minimal", "low", "medium", "high", "xhigh", "max":
		return strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort))
	case "ultra":
		return "max"
	default:
		return "medium"
	}
}

func applyTogetherReasoning(cfg MaclawLLMConfig, body map[string]interface{}, mode string) {
	if mode == "disabled" {
		body["reasoning"] = map[string]interface{}{"enabled": false}
		return
	}
	// reasoning.enabled and reasoning_effort are alternative schemas. A named
	// level is the effort field alone. An empty effort is the on-switch alone.
	// Sending both is rejected by some checkpoints.
	switch strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort)) {
	case "low", "medium", "high":
		body["reasoning_effort"] = strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort))
	case "max", "xhigh", "ultra":
		body["reasoning_effort"] = "high"
	default:
		body["reasoning"] = map[string]interface{}{"enabled": true}
	}
}

func applyDoubaoReasoning(cfg MaclawLLMConfig, body map[string]interface{}, mode string) {
	typ := "enabled"
	if mode == "disabled" {
		typ = "disabled"
	}
	body["thinking"] = map[string]interface{}{"type": typ}
	if mode != "enabled" {
		return
	}
	switch strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort)) {
	case "low", "medium", "high", "minimal":
		body["reasoning_effort"] = strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort))
	case "max", "xhigh", "ultra":
		// Current Seed checkpoints map max and xhigh onto high.
		body["reasoning_effort"] = "high"
	}
}

func usesQwenThinkingControl(cfg MaclawLLMConfig) bool {
	return IsQwenOpenAICompat(cfg)
}

// QwenChatTemplatePrefillsThink reports that this chat completion starts
// inside a thought the template already opened. vLLM's Qwen3 template writes
// <think> at the end of the prompt when enable_thinking is omitted or true,
// so the model emits only the closer. The stream must not publish those
// bytes as the answer before that closer, an earlier open tag, or a
// reasoning channel shows which lane they belong to. Qwen4 does not open
// that tag: holding its stream waits for a closer that never arrives and
// then publishes the whole trace as the answer. Official DashScope returns
// the thought on reasoning_content unless thinking was explicitly turned on,
// and Qwen2 does not use this template.
func QwenChatTemplatePrefillsThink(cfg MaclawLLMConfig) bool {
	if IsOpenCodeURL(cfg.URL) || IsAMDRadeonPublicChatEndpoint(cfg) {
		return false
	}
	if !qwenThinkPrefillFamily(cfg.Model) {
		return false
	}
	mode := normalizeReasoningMode(cfg.ThinkingMode)
	if mode == "disabled" {
		return false
	}
	if qwenOfficialThinkingHost(cfg) {
		return mode == "enabled"
	}
	return true
}

func qwenThinkPrefillFamily(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	if model == "" {
		return false
	}
	// Qwen2 templates do not open <think>. "qwen2" is not a prefix of "qwen3".
	// Qwen4 does not prefill either. Check it before "qwen-max": a
	// qwen4-max id contains that token and would otherwise be held.
	if strings.Contains(model, "qwen2") || strings.Contains(model, "qwen-2") || qwen4ChatModel(model) {
		return false
	}
	for _, token := range []string{
		"qwen3", "qwen-3", "qwq",
		"qwen-plus", "qwen-flash", "qwen-turbo", "qwen-max",
	} {
		if strings.Contains(model, token) {
			return true
		}
	}
	return false
}

func qwenOfficialThinkingHost(cfg MaclawLLMConfig) bool {
	text := strings.ToLower(cfg.URL + " " + cfg.ProviderName)
	for _, token := range []string{"dashscope", "aliyuncs.com", "bailian", "百炼"} {
		if strings.Contains(text, token) {
			return true
		}
	}
	return false
}

// localQwen4AutoAnswersWithoutThink reports a local Qwen4 chat whose auto
// level must send thinking off. Official DashScope, OpenCode, AMD, and hosts
// with their own reasoning wire are left on their existing auto contract.
// A configured effort is also left alone so the caller can still turn
// thinking on.
func localQwen4AutoAnswersWithoutThink(cfg MaclawLLMConfig) bool {
	if strings.TrimSpace(cfg.ReasoningEffort) != "" {
		return false
	}
	if !qwen4AutoModel(cfg) {
		return false
	}
	if qwenOfficialThinkingHost(cfg) || IsOpenCodeURL(cfg.URL) || IsAMDRadeonPublicChatEndpoint(cfg) {
		return false
	}
	if usesOpenAIStyleReasoning(cfg) || nativeVendorReasoningKind(cfg, ReasoningAPIChat) != "" {
		return false
	}
	return usesQwenThinkingControl(cfg)
}

// qwen4Kind says what a model id says about Qwen4.
type qwen4Kind int

const (
	// qwen4Absent: the id names no Qwen4 token.
	qwen4Absent qwen4Kind = iota
	// qwen4Size: the id names a size ("qwen4b", "qwen-4b", "qwen40b").
	qwen4Size
	// qwen4Generation: the id names the Qwen4 generation.
	qwen4Generation
)

// classifyQwen4 reports what a model id says about Qwen4.
//
// A parameter count is not a generation: "qwen4b", "qwen-4b" and "qwen40b"
// name a size, and "qwen40…" is not qwen4. "qwen4", "qwen4-max", "qwen-4-max"
// and "qwen4-4b" are generations.
//
// The token is matched after "qwen", so every separator a registry uses
// between "qwen" and the generation lands on the same answer: "qwen4-35b",
// "qwen-4-max", "qwen_4-35b" and "qwen.4" are all generations, while
// "qwen4b" and "qwen-4b" are sizes.
func classifyQwen4(model string) qwen4Kind {
	id := strings.ToLower(strings.TrimSpace(model))
	if id == "" {
		return qwen4Absent
	}
	normalized := strings.NewReplacer("_", "-", ".", "-").Replace(id)
	for _, token := range []string{"qwen4", "qwen-4"} {
		for i := 0; i+len(token) <= len(normalized); i++ {
			if !strings.HasPrefix(normalized[i:], token) {
				continue
			}
			rest := normalized[i+len(token):]
			if rest == "" {
				return qwen4Generation
			}
			// A digit or a "b" size suffix names a size, not a generation.
			if (rest[0] >= '0' && rest[0] <= '9') || rest[0] == 'b' {
				return qwen4Size
			}
			return qwen4Generation
		}
	}
	return qwen4Absent
}

// qwen4ChatModel reports a Qwen4 chat id. A parameter count is not a
// generation: qwen-4b and qwen-40b name a size, and qwen40… is not qwen4.
// qwen4, qwen4-max, qwen-4-max, and qwen4-4b are.
func qwen4ChatModel(model string) bool {
	return classifyQwen4(model) == qwen4Generation
}

// qwen4AutoModel reports the model behind the auto level as a Qwen4.
//
// The model id decides. A provider registered as qwen4 stands in for the id
// only when the id names neither another generation nor a size: a provider
// named qwen4 must not change qwen2, and "qwen-4b" is the size spelling of
// a model id, not a generation.
func qwen4AutoModel(cfg MaclawLLMConfig) bool {
	switch classifyQwen4(cfg.Model) {
	case qwen4Generation:
		return true
	case qwen4Size:
		return false
	}
	if !providerNamesQwen4(cfg.ProviderName) {
		return false
	}
	return !qwenOtherGenerationName(cfg.Model)
}

// providerNamesQwen4 reports a provider registered under a Qwen4 name.
func providerNamesQwen4(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	return strings.Contains(name, "qwen4") || strings.Contains(name, "qwen-4")
}

// qwenOtherGenerationName reports a model id that names a generation other
// than Qwen4.
func qwenOtherGenerationName(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	for _, token := range []string{"qwen2", "qwen-2", "qwen3", "qwen-3", "qwq"} {
		if strings.Contains(model, token) {
			return true
		}
	}
	return false
}

func chatTemplateThinkingAlreadySet(body map[string]interface{}) bool {
	kwargs, ok := body["chat_template_kwargs"].(map[string]interface{})
	if !ok {
		return false
	}
	_, set := kwargs["enable_thinking"]
	return set
}

// applyLocalQwen4AutoThinkingOff writes the thinking-off switch for a local
// Qwen4 auto request.
//
// vLLM's Qwen template reads chat_template_kwargs.enable_thinking and
// ignores a top-level enable_thinking it does not know, so the kwargs field
// is the one that actually stops the trace. A kwargs value that is not a map
// cannot carry the switch, and the template rejects it, so it is replaced
// with a map that can: the request is broken either way, and this one at
// least answers.
func applyLocalQwen4AutoThinkingOff(body map[string]interface{}) {
	if body == nil {
		return
	}
	body["enable_thinking"] = false
	if kwargs, ok := body["chat_template_kwargs"].(map[string]interface{}); ok {
		kwargs["enable_thinking"] = false
		return
	}
	body["chat_template_kwargs"] = map[string]interface{}{"enable_thinking": false}
}

func setChatTemplateEnableThinking(body map[string]interface{}, on bool) {
	if body == nil {
		return
	}
	switch current := body["chat_template_kwargs"].(type) {
	case map[string]interface{}:
		current["enable_thinking"] = on
	case nil:
		body["chat_template_kwargs"] = map[string]interface{}{"enable_thinking": on}
	default:
		// Leave an unexpected shape alone. The top-level field still
		// carries the same switch for hosts that read it.
	}
}

// ProbeNeedsReasoningRoom reports a connectivity check or short JSON answer
// whose wire still spends the first tokens on a trace. A 256-token cap then
// comes back with an empty answer. The set is the wires that cannot express
// off: always-on GLM, xAI, Kimi K3 / k2.7-code, and MiniMax checkpoints other
// than M3. M3 accepts thinking.type=disabled; the forced-on roster
// checkpoints reject it, so their probe asks for no trace by omitting the
// block and still leaves room for one.
func ProbeNeedsReasoningRoom(cfg MaclawLLMConfig) bool {
	if IsAlwaysOnThinkingModel(cfg) || isXAIReasoningEndpoint(cfg) {
		return true
	}
	// Native generateContent has no /openai segment, so the OpenAI host
	// check below does not see it. Gemini 3, Gemini 4, and 2.5 Pro still
	// spend the first tokens on a trace when thinking cannot be disabled.
	if (cfg.IsGoogleProtocol() || cfg.IsGoogleInteractionsProtocol()) && !geminiThinkingCanDisable(cfg) {
		return true
	}
	switch nativeVendorReasoningKind(cfg, ReasoningAPIChat) {
	case "gemini":
		return !geminiThinkingCanDisable(cfg)
	case "kimi":
		switch kimiReasoningFamily(cfg.Model) {
		case "k3", "k27code":
			return true
		default:
			return false
		}
	case "minimax":
		id := glmModelID(cfg)
		if miniMaxAdaptiveOnlyModel(id) {
			return true
		}
		return !strings.Contains(id, "minimax-m3")
	default:
		return false
	}
}

// UseCheapLegalThinking selects the cheapest trace a short answer can keep.
// xAI stays disabled: that state still writes effort low and does not request
// a Responses summary. Other families need an explicit enabled block, or an
// auto request keeps the provider's deepest default.
func UseCheapLegalThinking(cfg MaclawLLMConfig) MaclawLLMConfig {
	cfg.ReasoningEffort = "low"
	if isXAIReasoningEndpoint(cfg) {
		cfg.ThinkingMode = "disabled"
		return cfg
	}
	cfg.ThinkingMode = "enabled"
	return cfg
}

// IsAMDRadeonPublicChatEndpoint reports AMD's public free-model gateway
// (https://developer.amd.com.cn/radeon/api/v1). That gateway returns HTTP 400
// when a chat completion carries `thinking`, and only honors reasoning_effort
// (or reasoning.effort). Dedicated instance hosts are a different gateway and
// are not matched here.
func IsAMDRadeonPublicChatEndpoint(cfg MaclawLLMConfig) bool {
	switch llmEndpointHostname(cfg.URL) {
	case "developer.amd.com.cn", "developer.amd.com":
		return true
	default:
		return false
	}
}

// IsMistralAIAPIEndpoint reports the official Mistral La Plateforme API host.
// Its OpenAI-compatible schema is strictly validated: a DeepSeek reasoning
// thinking object arrives as an unknown field and the endpoint answers
// HTTP 422 "Extra inputs are not permitted". Reasoning choices travel as
// reasoning_effort instead, and hosted reasoning models accept only the low
// and high efforts there.
func IsMistralAIAPIEndpoint(cfg MaclawLLMConfig) bool {
	switch requestHost(cfg) {
	case "api.mistral.ai":
		return true
	default:
		return false
	}
}

// llmEndpointHostname returns the lowercase host, accepting a URL that was
// saved without a scheme. url.Parse treats a scheme-less value as a path, which
// would hide developer.amd.com.cn and let a thinking object through.
func llmEndpointHostname(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	switch {
	case strings.HasPrefix(raw, "//"):
		raw = "https:" + raw
	case !strings.Contains(raw, "://"):
		raw = "https://" + raw
	}
	endpoint, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(endpoint.Hostname()))
}

func amdDeepSeekFamily(cfg MaclawLLMConfig) bool {
	return strings.Contains(strings.ToLower(strings.TrimSpace(cfg.Model)), "deepseek")
}

// amdRadeonChatEffort maps a thinking mode onto a tier this gateway accepts.
// DeepSeek models on AMD accept the OpenAI set plus none/max. Other models on
// the same host only share low and medium, so those are the portable values.
func amdRadeonChatEffort(cfg MaclawLLMConfig, mode string) string {
	if mode == "disabled" {
		if amdDeepSeekFamily(cfg) {
			return "none"
		}
		return "low"
	}
	switch strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort)) {
	case "low", "medium":
		return strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort))
	case "minimal":
		if amdDeepSeekFamily(cfg) {
			return "minimal"
		}
		return "low"
	case "high":
		if amdDeepSeekFamily(cfg) {
			return "high"
		}
		return "medium"
	case "xhigh":
		if amdDeepSeekFamily(cfg) {
			return "xhigh"
		}
		return "medium"
	case "max", "ultra":
		if amdDeepSeekFamily(cfg) {
			return "max"
		}
		return "medium"
	case "none", "off", "false", "0":
		// Enabled mode only. Disabled already returned "none" or "low" above.
		// DeepSeek's own stamp maps these aliases to low while thinking stays on.
		return "low"
	default:
		return "medium"
	}
}

// ShouldAutoStampDeepSeekThinking reports whether a chat body should gain a
// DeepSeek thinking object when the caller left thinking on auto. AMD's public
// gateway rejects that object for every DeepSeek model, so the stamp stays off
// that host. Mistral is equally strict: the object fails validation there
// regardless of the model behind it. An explicit thinking request is rewritten
// separately.
func ShouldAutoStampDeepSeekThinking(cfg MaclawLLMConfig) bool {
	return IsAutoThinkingMode(cfg.ThinkingMode) && IsDeepSeekThinkingModeModel(cfg) &&
		!IsAMDRadeonPublicChatEndpoint(cfg) && !IsMistralAIAPIEndpoint(cfg)
}

// AddAutoDeepSeekThinkingObject stamps thinking.type=enabled for hosts that
// still require the DeepSeek object. AMD is excluded by
// ShouldAutoStampDeepSeekThinking. A body that already has thinking is kept.
func AddAutoDeepSeekThinkingObject(cfg MaclawLLMConfig, body map[string]interface{}) {
	if body == nil || !ShouldAutoStampDeepSeekThinking(cfg) {
		return
	}
	if _, hasThinking := body["thinking"]; hasThinking {
		return
	}
	body["thinking"] = map[string]interface{}{"type": "enabled"}
}

// FinishOpenAIChatReasoningControls is the last reasoning edit on an OpenAI
// chat body. Official DeepSeek and WorkBuddy still get reasoning_effort beside
// thinking.type. AMD never gets that stamp: it would leave the thinking object
// in place, and AMD rejects the object on /v1/chat/completions.
func FinishOpenAIChatReasoningControls(cfg MaclawLLMConfig, body map[string]interface{}) {
	if body == nil {
		return
	}
	if IsAMDRadeonPublicChatEndpoint(cfg) {
		RewriteAMDRadeonChatReasoning(cfg, body)
		return
	}
	// TokenHub chat accepts thinking.type only. budget_tokens is the Anthropic
	// spelling and is added for tool calls on other OpenAI-compatible hosts.
	if IsTencentTokenHubEndpoint(cfg) {
		if thinking, _ := body["thinking"].(map[string]interface{}); thinking != nil {
			delete(thinking, "budget_tokens")
		}
	}
	StampDeepSeekReasoningEffort(cfg, body)
}

// IsTencentTokenHubEndpoint reports the Token Plan chat hosts. Guangzhou and
// Singapore, on both the mainland and international domains, share this schema.
func IsTencentTokenHubEndpoint(cfg MaclawLLMConfig) bool {
	switch requestHost(cfg) {
	case "tokenhub.tencentmaas.com", "tokenhub-intl.tencentmaas.com",
		"tokenhub.tencentcloudmaas.com", "tokenhub-intl.tencentcloudmaas.com":
		return true
	default:
		return false
	}
}

// OpenAIChatThinkingUsesBudget reports whether a chat-completions thinking
// object is the Claude-style block that may carry budget_tokens. Kimi,
// MiniMax, and Doubao objects are not that block. DeepSeek, GLM, and TokenHub
// reject the field as well.
func OpenAIChatThinkingUsesBudget(cfg MaclawLLMConfig) bool {
	if IsDeepSeekThinkingModeModel(cfg) || GLMSupportsReasoningEffort(cfg) || IsTencentTokenHubEndpoint(cfg) {
		return false
	}
	return nativeVendorReasoningKind(cfg, ReasoningAPIChat) == ""
}

// RewriteAMDRadeonChatReasoning removes thinking from an AMD public chat body.
// An explicit thinking request is kept as reasoning_effort. A body that stated
// no reasoning control does not gain one. Non-AMD hosts are ignored.
func RewriteAMDRadeonChatReasoning(cfg MaclawLLMConfig, body map[string]interface{}) {
	if body == nil || !IsAMDRadeonPublicChatEndpoint(cfg) {
		return
	}
	mode, effort := amdReasoningRequestedInBody(body)
	// thinking, enable_thinking, and reasoning are removed even when the
	// shape was not recognized. AMD returns HTTP 400 for thinking and for
	// reasoning.enabled; a plain body must not keep either key.
	delete(body, "thinking")
	delete(body, "enable_thinking")
	delete(body, "reasoning")
	if !amdReasoningEffortValueOK(body["reasoning_effort"]) {
		delete(body, "reasoning_effort")
	}
	if mode == "" {
		return
	}
	next := cfg
	next.ThinkingMode = mode
	if strings.TrimSpace(effort) != "" {
		next.ReasoningEffort = effort
	}
	body["reasoning_effort"] = amdRadeonChatEffort(next, mode)
}

// amdReasoningRequestedInBody reads the shared client spellings, then the
// bool and string forms of thinking that the shared parser ignores. Those
// forms still make AMD return HTTP 400.
func amdReasoningRequestedInBody(body map[string]interface{}) (mode, effort string) {
	mode, effort = reasoningControlsRequestedInBody(body)
	if mode != "" || body == nil {
		return mode, effort
	}
	// reasoning.enabled is rejected with HTTP 400 on this gateway. The shared
	// parser only reads reasoning.effort, so an enabled flag would otherwise
	// be deleted and the request would silently stop thinking.
	if reasoning, _ := body["reasoning"].(map[string]interface{}); reasoning != nil {
		if enabled, ok := reasoning["enabled"].(bool); ok {
			if enabled {
				return "enabled", ""
			}
			return "disabled", ""
		}
	}
	switch v := body["thinking"].(type) {
	case bool:
		if v {
			return "enabled", ""
		}
		return "disabled", ""
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "enabled", "on", "true", "1":
			return "enabled", ""
		case "disabled", "off", "false", "0", "none":
			return "disabled", ""
		}
	}
	return "", ""
}

func amdReasoningEffortValueOK(value interface{}) bool {
	text, ok := value.(string)
	return ok && strings.TrimSpace(text) != ""
}
