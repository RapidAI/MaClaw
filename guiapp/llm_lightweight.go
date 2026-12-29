package guiapp

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// ---------------------------------------------------------------------------
// Lightweight LLM helper — minimal-context, no-tool, single-shot LLM calls
// for classification, intent detection, and other auxiliary tasks.
//
// Usage:
//
//	result, err := h.LLMClassify(ctx, LLMClassifyRequest{
//	    SystemPrompt: "Classify intent. Reply: confirm, modify, or other.",
//	    UserMessage:  "开工",
//	    TimeoutSec:   30,
//	})
//
// Token budget: ~100-300 input + ~10-20 output
// vs full agent loop: ~55000 input + ~500-4000 output
// ---------------------------------------------------------------------------

// LLMClassifyRequest holds the parameters for a lightweight LLM call.
type LLMClassifyRequest struct {
	// SystemPrompt is the system-level instruction for the LLM.
	// Keep it short and focused on the classification task.
	SystemPrompt string

	// UserMessage is the user input to classify.
	UserMessage string

	// TimeoutSec is the request timeout in seconds. Default: 30.
	TimeoutSec int

	// Tag is a short label for logging (e.g. "workflow-confirm", "intent-detect").
	Tag string

	// PreferLightweight indicates this call should use a lightweight (non-reasoning)
	// model if available. Classification tasks (task-context, workflow-confirm, etc.)
	// don't need chain-of-thought reasoning and complete much faster on chat models.
	// When true, getLightweightLLMConfig() is tried first; falls back to main model.
	PreferLightweight bool

	// NoThinking asks for the message body itself. The chat profile's thinking
	// setting is not copied onto this call. DeepSeek V4 left on auto is stamped
	// thinking.type=enabled, and that stamp puts the answer in reasoning_content
	// while content stays empty. Always-on models keep their own trace.
	NoThinking bool

	// MaxOutputTokens caps this call when positive. Zero keeps the profile cap.
	// Used with NoThinking so a reading can finish its object without reserving
	// a chat-sized completion.
	MaxOutputTokens int

	// Role, when set, resolves that Maclaw model role (foreground, background,
	// computer_use) instead of the assistant profile. An unresolved role keeps
	// the assistant config.
	Role string

	// HubOnly calls the Hub's shared model for Role (foreground when Role is
	// empty), ignoring the person's own settings. Use it only as a last
	// attempt after their own model failed.
	HubOnly bool

	// Override, when set, is the exact model config to call. Role and HubOnly
	// are then ignored. The first-reply race uses it for the fastest model it
	// picked (desktopBotFastAckConfig), so a slow chosen model cannot hold the
	// bot's first line.
	Override *corelib.MaclawLLMConfig

	// OwnerModelRoute opts this helper call into Hub's owner-model route: when
	// every role the owner configured runs on their own model, Hub answers
	// with that model instead of the official service. Only product features
	// that are not the Agent turn set it (desktop-bot readings and acks).
	OwnerModelRoute bool
}

// LLMClassifyResult holds the response from a lightweight LLM call.
type LLMClassifyResult struct {
	// Text is the message body, trimmed. Classifiers keep reading this field.
	// Reasoning is the provider reasoning channel, also trimmed. It is not
	// copied into Text: a chain-of-thought fallback would false-match a
	// one-word classifier. Document callers use structuredClassifyTexts,
	// which tries the body and then the reasoning channel.
	Text      string
	Reasoning string

	// InputTokens and OutputTokens track usage for cost monitoring.
	InputTokens  int
	OutputTokens int

	// Latency is the wall-clock time of the LLM call.
	Latency time.Duration
}

// LLMClassify makes a minimal-context LLM call with no tools, no conversation
// history, and no streaming. Designed for classification and intent detection
// tasks where the full agent loop would waste tokens.
//
// The call uses the same LLM provider as the main agent loop but with:
//   - Only 2 messages (system + user), typically ~100-300 tokens input
//   - No tool definitions (saves ~2000-5000 tokens)
//   - No conversation history (saves ~10000-50000 tokens)
//   - No streaming (simpler, lower overhead for short responses)
//   - Dedicated timeout (default 30s)
//
// Reusable for any classification task: workflow confirm/modify detection,
// intent classification, content categorization, etc.
func (h *IMMessageHandler) LLMClassify(ctx context.Context, req LLMClassifyRequest) (*LLMClassifyResult, error) {
	if h == nil {
		return nil, fmt.Errorf("handler not initialized")
	}

	// Defaults.
	if req.TimeoutSec <= 0 {
		req.TimeoutSec = 30
	}
	if req.Tag == "" {
		req.Tag = "llm-classify"
	}
	ctx = llm.WithRequestTraceIfMissing(ctx, req.Tag)

	// The role (or the assistant profile) is the base; the lightweight
	// sibling is taken from that base, so a fallback stays on the same
	// provider the person chose for this role.
	cfg := h.getMaclawLLMConfig()
	if role := strings.TrimSpace(req.Role); role != "" && h.app != nil && !req.HubOnly && req.Override == nil {
		if resolved, err := h.app.ResolveMaclawLLMRole(role); err == nil && strings.TrimSpace(resolved.Model) != "" {
			cfg = resolved
		} else if err != nil {
			log.Printf("[%s] role %s resolve failed, using assistant: %v", req.Tag, role, err)
		}
	}
	if req.HubOnly && h.app != nil && req.Override == nil {
		role := strings.TrimSpace(req.Role)
		if role == "" {
			role = maclawLLMRoleForeground
		}
		resolved, err := h.app.ResolveHubLLMRole(role)
		if err != nil {
			return nil, fmt.Errorf("%s hub model unavailable: %w", req.Tag, err)
		}
		cfg = resolved
	}
	if req.Override != nil {
		cfg = *req.Override
	}
	// When PreferLightweight is set, try to use a non-reasoning model for
	// classification tasks. Reasoning models (deepseek-reasoner, o1, etc.)
	// generate chain-of-thought before answering, adding 1-2s latency for
	// simple classification tasks that only need "continue" or "new".
	if req.PreferLightweight && req.Override == nil {
		if lightCfg := h.getLightweightLLMConfigFromBase(cfg); lightCfg.URL != "" && lightCfg.Model != "" {
			cfg = lightCfg
		}
	}
	if req.NoThinking {
		cfg = readingLLMConfig(cfg, req.MaxOutputTokens)
	}
	cfg = attachLightweightHubHint(cfg, llm.TaskIntent)
	if req.OwnerModelRoute {
		cfg = cfg.WithOwnerModelRoute()
	}
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return nil, fmt.Errorf("LLM not configured")
	}
	if isACPLLMConfig(cfg) {
		return nil, fmt.Errorf("%s skipped for local ACP/CLI provider", req.Tag)
	}
	if h.app != nil {
		if reason, skip := h.app.shouldSkipLightweightLLM(cfg, llmEndpointCategoryLightweightClassify); skip {
			err := fmt.Errorf("%s LLM endpoint temporarily unavailable after recent network failure: %s", req.Tag, reason)
			log.Printf("[%s] skipped due to recent endpoint network failure: %v", req.Tag, err)
			return nil, err
		}
	}

	// Build minimal message list: system + user only.
	messages := []interface{}{
		map[string]string{"role": "system", "content": req.SystemPrompt},
		map[string]string{"role": "user", "content": req.UserMessage},
	}

	// No tools.
	var tools []map[string]interface{}

	// Create a dedicated short-lived HTTP client with tight timeout.
	// Don't reuse h.client which has a longer timeout for streaming.
	// NOTE: this is the doLLMRequestStream path (pending-reply-fast), not the
	// doSimpleLLMRequest detachable path — P0-3 detached reads do not apply
	// here, so a client-level Timeout is correct and intentionally retained.
	client := llm.NewSharedHTTPClient()
	client.Timeout = time.Duration(req.TimeoutSec) * time.Second

	startedAt := time.Now()
	metrics := &llmStreamMetrics{}
	resp, err := h.doLLMRequestStream(ctx, cfg, llmEndpointCategoryLightweightClassify, messages, tools, client, nil, metrics)
	latency := time.Since(startedAt)

	if err != nil {
		log.Printf("[%s] LLM call failed (%.1fs): %v", req.Tag, latency.Seconds(), err)
		return nil, fmt.Errorf("%s LLM call failed: %w", req.Tag, err)
	}

	text := ""
	reasoning := ""
	inputTokens := 0
	outputTokens := 0
	if resp != nil && len(resp.Choices) > 0 {
		text = strings.TrimSpace(resp.Choices[0].Message.Content)
		reasoning = strings.TrimSpace(resp.Choices[0].Message.ReasoningContent)
	}
	if resp != nil && resp.Usage != nil {
		inputTokens = resp.Usage.PromptTokens
		outputTokens = resp.Usage.CompletionTokens
	}

	log.Printf("[%s] result_len=%d reasoning_len=%d input=%d output=%d latency=%.1fs",
		req.Tag, len([]rune(text)), len([]rune(reasoning)), inputTokens, outputTokens, latency.Seconds())

	return &LLMClassifyResult{
		Text:         text,
		Reasoning:    reasoning,
		InputTokens:  inputTokens,
		OutputTokens: outputTokens,
		Latency:      latency,
	}, nil
}

// readingLLMConfig is the copy used when the answer has to be the message
// body. Auto DeepSeek V4 otherwise gains thinking.type=enabled, and the
// object then arrives only as reasoning, or not at all. Models that reject
// thinking.type=disabled keep the caller's trace and output cap.
func readingLLMConfig(cfg corelib.MaclawLLMConfig, maxOut int) corelib.MaclawLLMConfig {
	if corelib.IsAlwaysOnThinkingModel(cfg) {
		return cfg
	}
	cfg.ThinkingMode = "disabled"
	cfg.ReasoningEffort = "none"
	if maxOut > 0 {
		cfg.MaxOutputTokens = maxOut
	}
	return cfg
}

// structuredClassifyTexts lists the strings a document parser should try.
// The body comes first. A thinking model often leaves it empty and puts the
// object in the reasoning channel, sometimes only inside a think block.
// One-word classifiers must keep reading Text so a thought that mentions
// their label cannot pass.
func structuredClassifyTexts(result *LLMClassifyResult) []string {
	if result == nil {
		return nil
	}
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		for _, existing := range out {
			if existing == s {
				return
			}
		}
		out = append(out, s)
	}
	add(result.Text)
	add(result.Reasoning)
	add(llm.AnswerFromReasoningOnly(result.Text))
	add(llm.AnswerFromReasoningOnly(result.Reasoning))
	return out
}

// truncateForLogGUI truncates a string for log output (GUI package version).
func truncateForLogGUI(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "..."
}
