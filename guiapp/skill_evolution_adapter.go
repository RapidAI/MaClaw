package guiapp

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	cskill "github.com/RapidAI/CodeClaw/corelib/skill"
)

// SkillEvolutionLLMAdapter adapts the GUI's LLM calling to cskill.LLMRepairer
// for use by the EvolutionPipeline's optimizer and promoter.
//
// Unlike a snapshot-based adapter, this reads LLM config lazily via cfgFn
// on each call, so mid-session LLM provider changes are picked up automatically.
type SkillEvolutionLLMAdapter struct {
	cfgFn   func() corelib.MaclawLLMConfig
	client  *http.Client
	timeout time.Duration
}

// NewSkillEvolutionLLMAdapter creates an adapter that reads config lazily.
func NewSkillEvolutionLLMAdapter(cfgFn func() corelib.MaclawLLMConfig) *SkillEvolutionLLMAdapter {
	return &SkillEvolutionLLMAdapter{
		cfgFn:   cfgFn,
		client:  &http.Client{Timeout: 90 * time.Second},
		timeout: 90 * time.Second,
	}
}

// WithTimeout returns a copy of the adapter using a shorter request timeout,
// for auxiliary calls (e.g. skill-recording metadata) where a long stall
// hurts UX and a fast heuristic fallback exists.
func (a *SkillEvolutionLLMAdapter) WithTimeout(d time.Duration) *SkillEvolutionLLMAdapter {
	if a == nil {
		return nil
	}
	if d <= 0 {
		d = a.timeout
		if d <= 0 {
			d = 90 * time.Second
		}
	}
	return &SkillEvolutionLLMAdapter{
		cfgFn:   a.cfgFn,
		client:  &http.Client{Timeout: d},
		timeout: d,
	}
}

func (a *SkillEvolutionLLMAdapter) ChatCall(messages []map[string]string) (string, error) {
	return a.ChatCallContext(context.Background(), messages)
}

func (a *SkillEvolutionLLMAdapter) ChatCallContext(ctx context.Context, messages []map[string]string) (string, error) {
	if a == nil || a.cfgFn == nil {
		return "", fmt.Errorf("skill evolution LLM adapter is not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	cfg := a.cfgFn()
	ifaces := make([]interface{}, len(messages))
	for i, m := range messages {
		ifaces[i] = m
	}
	ctx = llm.WithRequestTrace(ctx, llm.RequestTrace{Caller: "skill-evolution"})
	resp, err := doSimpleLLMRequest(ctx, cfg, ifaces, a.client, a.timeout)
	if err != nil {
		return "", err
	}
	if resp == nil {
		return "", nil
	}
	return resp.Content, nil
}

func (a *SkillEvolutionLLMAdapter) IsConfigured() bool {
	if a == nil || a.cfgFn == nil {
		return false
	}
	cfg := a.cfgFn()
	return strings.TrimSpace(cfg.URL) != "" && (strings.TrimSpace(cfg.Key) != "" || strings.TrimSpace(cfg.Model) != "")
}

// Compile-time interface checks.
var (
	_ cskill.LLMRepairer           = (*SkillEvolutionLLMAdapter)(nil)
	_ cskill.ContextualLLMRepairer = (*SkillEvolutionLLMAdapter)(nil)
)
