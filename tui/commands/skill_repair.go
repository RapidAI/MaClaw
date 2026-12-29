package commands

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/skill"
)

// tuiRepairHTTPClient is a shared HTTP client for skill repair LLM calls.
var tuiRepairHTTPClient = &http.Client{Timeout: 60 * time.Second}

// tuiSkillRepairer adapts the TUI's LLM calling to skill.LLMRepairer.
type tuiSkillRepairer struct {
	cfg corelib.MaclawLLMConfig
}

// NewTUISkillRepairer builds an LLMRepairer from a resolved MaclawLLMConfig.
func NewTUISkillRepairer(cfg corelib.MaclawLLMConfig) skill.LLMRepairer {
	return &tuiSkillRepairer{cfg: cfg}
}

// NewTUISkillRepairerFromAppConfig resolves provider credentials then builds a repairer.
func NewTUISkillRepairerFromAppConfig(cfg corelib.AppConfig) skill.LLMRepairer {
	return NewTUISkillRepairer(repairLLMConfigFromAppConfig(cfg))
}

var _ skill.ContextualLLMRepairer = (*tuiSkillRepairer)(nil)

func (r *tuiSkillRepairer) ChatCall(messages []map[string]string) (string, error) {
	return r.ChatCallContext(context.Background(), messages)
}

func (r *tuiSkillRepairer) ChatCallContext(ctx context.Context, messages []map[string]string) (string, error) {
	if r == nil {
		return "", fmt.Errorf("skill repairer is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ifaces := make([]interface{}, len(messages))
	for i, m := range messages {
		ifaces[i] = m
	}
	resp, err := agent.DoSimpleLLMRequestContext(ctx, r.cfg, ifaces, tuiRepairHTTPClient, 60*time.Second)
	if err != nil {
		return "", err
	}
	if resp == nil {
		return "", fmt.Errorf("empty LLM response")
	}
	return resp.Content, nil
}

func (r *tuiSkillRepairer) IsConfigured() bool {
	if r == nil {
		return false
	}
	return strings.TrimSpace(r.cfg.URL) != "" && (strings.TrimSpace(r.cfg.Key) != "" || strings.TrimSpace(r.cfg.Model) != "")
}

// ConfigStore abstracts config load/save for skill repair.
type ConfigStore interface {
	LoadConfig() (corelib.AppConfig, error)
	SaveConfig(cfg corelib.AppConfig) error
}

// maybeRepairSkillTUI checks if a skill is eligible for self-repair and
// attempts an LLM-driven repair. Runs in the background to avoid blocking.
func maybeRepairSkillTUI(entry *corelib.NLSkillEntry, cfg corelib.AppConfig, store ConfigStore) {
	MaybeRepairSkillTUI(entry, cfg, store)
}

// MaybeRepairSkillTUI checks if a skill is eligible for self-repair and
// attempts an LLM-driven repair in the background.
func cloneNLSkillEntry(entry *corelib.NLSkillEntry) *corelib.NLSkillEntry {
	if entry == nil {
		return nil
	}
	cp := *entry
	if entry.Triggers != nil {
		cp.Triggers = append([]string(nil), entry.Triggers...)
	}
	if entry.Steps != nil {
		cp.Steps = append([]corelib.NLSkillStep(nil), entry.Steps...)
	}
	if entry.Params != nil {
		cp.Params = append([]corelib.NLSkillParam(nil), entry.Params...)
	}
	if entry.RequiredArgs != nil {
		cp.RequiredArgs = append([]string(nil), entry.RequiredArgs...)
	}
	if entry.RepairHistory != nil {
		cp.RepairHistory = append([]corelib.SkillRepairRecord(nil), entry.RepairHistory...)
	}
	return &cp
}

func MaybeRepairSkillTUI(entry *corelib.NLSkillEntry, cfg corelib.AppConfig, store ConfigStore) bool {
	if !CanStartTUISkillRepair(entry, cfg) {
		return false
	}
	entryCopy := cloneNLSkillEntry(entry)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		PerformTUISkillRepairWithContext(ctx, entryCopy, nil, cfg, store, false)
	}()
	return true
}

// CanStartTUISkillRepair reports whether entry is eligible and LLM is configured.
func CanStartTUISkillRepair(entry *corelib.NLSkillEntry, cfg corelib.AppConfig) bool {
	if entry == nil {
		return false
	}
	if skill.IsFileBackedSkill(*entry) {
		log.Printf("[skill-repair-tui] skipped file-backed skill %q; repair requires reviewed patch flow", entry.Name)
		return false
	}
	if !skill.ShouldAttemptRepair(entry) {
		return false
	}
	repairer := &tuiSkillRepairer{cfg: repairLLMConfigFromAppConfig(cfg)}
	return repairer.IsConfigured()
}

// PerformTUISkillRepair runs LLM self-repair synchronously (caller may be an
// EvolutionPipeline worker or a background goroutine from MaybeRepairSkillTUI).
func PerformTUISkillRepair(entry *corelib.NLSkillEntry, cfg corelib.AppConfig, store ConfigStore) {
	PerformTUISkillRepairWithForce(entry, cfg, store, false)
}

// PerformTUISkillRepairWithForce is like PerformTUISkillRepair but force=true
// allows CanForceAttemptRepair when usage-rate thresholds are not met.
func PerformTUISkillRepairWithForce(entry *corelib.NLSkillEntry, cfg corelib.AppConfig, store ConfigStore, force bool) {
	PerformTUISkillRepairWithContext(context.Background(), entry, nil, cfg, store, force)
}

// PerformTUISkillRepairWithContext is the cancellation-aware variant of
// PerformTUISkillRepairWithForce used by EvolutionPipeline workers.
func PerformTUISkillRepairWithContext(ctx context.Context, entry *corelib.NLSkillEntry, runArgs map[string]string, cfg corelib.AppConfig, store ConfigStore, force bool) {
	if entry == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		log.Printf("[skill-repair-tui] repair skipped for %q: %v", entry.Name, err)
		return
	}
	if skill.IsFileBackedSkill(*entry) {
		return
	}
	ok := skill.ShouldAttemptRepair(entry)
	if !ok && force {
		ok = skill.CanForceAttemptRepair(entry)
	}
	if !ok {
		return
	}
	llmCfg := repairLLMConfigFromAppConfig(cfg)
	repairer := &tuiSkillRepairer{cfg: llmCfg}
	if !repairer.IsConfigured() {
		return
	}

	log.Printf("[skill-repair-tui] attempting repair for %q", entry.Name)
	// Param contract (DeclaredParams vs actual args) is filled by NewRepairContext.
	repairCtx := skill.NewRepairContext(entry, runArgs)
	result, err := skill.AttemptRepairWithGoContext(ctx, repairer, entry, repairCtx)
	if err != nil {
		if ctx.Err() == nil {
			skill.RecordRepairAttemptFailure(entry, skill.ExtractErrorClass(entry.LastError), err.Error())
			if pErr := persistTUISkillRepairResult(store, entry); pErr != nil {
				log.Printf("[skill-repair-tui] persist failed-attempt metadata for %q failed: %v", entry.Name, pErr)
			}
		}
		log.Printf("[skill-repair-tui] repair failed for %q: %v", entry.Name, err)
		return
	}
	if err := ctx.Err(); err != nil {
		log.Printf("[skill-repair-tui] repair aborted before persist for %q: %v", entry.Name, err)
		return
	}
	if result == nil {
		log.Printf("[skill-repair-tui] repair returned nil result for %q", entry.Name)
		return
	}
	applied := skill.ApplyRepair(entry, result)
	if !applied && !result.ShouldDisable {
		if ctx.Err() == nil {
			skill.RecordRepairAttemptFailure(entry, skill.ExtractErrorClass(entry.LastError), result.Explanation)
			if pErr := persistTUISkillRepairResult(store, entry); pErr != nil {
				log.Printf("[skill-repair-tui] persist failed-attempt metadata for %q failed: %v", entry.Name, pErr)
			}
		}
		return
	}
	if applied || result.ShouldDisable {
		if err := persistTUISkillRepairResult(store, entry); err != nil {
			log.Printf("[skill-repair-tui] persist repair result for %q failed: %v", entry.Name, err)
			return
		}
		if result.ShouldDisable {
			log.Printf("[skill-repair-tui] marked skill %q as needs_review", entry.Name)
		} else {
			log.Printf("[skill-repair-tui] repaired skill %q", entry.Name)
		}
	}
}

func persistTUISkillRepairResult(store ConfigStore, entry *corelib.NLSkillEntry) error {
	if store == nil || entry == nil {
		return nil
	}
	sharedEvolutionMutationMu.Lock()
	defer sharedEvolutionMutationMu.Unlock()
	freshCfg, err := store.LoadConfig()
	if err != nil {
		return err
	}
	idx := -1
	for i := range freshCfg.NLSkills {
		if freshCfg.NLSkills[i].Name == entry.Name {
			idx = i
			break
		}
	}
	if idx < 0 {
		for i := range freshCfg.NLSkills {
			if freshCfg.NLSkills[i].MatchesName(entry.Name) {
				idx = i
				break
			}
		}
	}
	if idx < 0 {
		return nil
	}
	freshCfg.NLSkills[idx].Steps = append([]corelib.NLSkillStep(nil), entry.Steps...)
	freshCfg.NLSkills[idx].Status = entry.Status
	freshCfg.NLSkills[idx].LastError = entry.LastError
	freshCfg.NLSkills[idx].RepairAttemptCount = entry.RepairAttemptCount
	freshCfg.NLSkills[idx].LastRepairAt = entry.LastRepairAt
	freshCfg.NLSkills[idx].RepairHistory = append([]corelib.SkillRepairRecord(nil), entry.RepairHistory...)
	return store.SaveConfig(freshCfg)
}

func repairLLMConfigFromAppConfig(cfg corelib.AppConfig) corelib.MaclawLLMConfig {
	llmCfg := corelib.MaclawLLMConfig{
		URL:           strings.TrimSpace(cfg.MaclawLLMUrl),
		Key:           strings.TrimSpace(cfg.MaclawLLMKey),
		Model:         strings.TrimSpace(cfg.MaclawLLMModel),
		Protocol:      strings.TrimSpace(cfg.MaclawLLMProtocol),
		ContextLength: cfg.MaclawLLMContextLength,
		TimeoutSec:    cfg.MaclawLLMTimeoutSec,
		ProviderName:  strings.TrimSpace(cfg.MaclawLLMCurrentProvider),
		ThinkingMode:  cfg.MaclawLLMThinkingMode,
	}
	current := strings.TrimSpace(cfg.MaclawLLMCurrentProvider)
	matchedProvider := false
	var matched corelib.MaclawLLMProvider
	for _, p := range cfg.MaclawLLMProviders {
		if current != "" && p.Name != current {
			continue
		}
		applyRepairLLMProvider(&llmCfg, p)
		matched = p
		matchedProvider = true
		break
	}
	if !matchedProvider && len(cfg.MaclawLLMProviders) > 0 && llmCfg.URL == "" && llmCfg.Model == "" {
		applyRepairLLMProvider(&llmCfg, cfg.MaclawLLMProviders[0])
		matched = cfg.MaclawLLMProviders[0]
		matchedProvider = true
	}
	if llmCfg.Key == "" && strings.TrimSpace(cfg.RemoteViewerToken) != "" {
		llmCfg.Key = strings.TrimSpace(cfg.RemoteViewerToken)
	}
	llmCfg.Model = corelib.MigrateZhipuCodingModel(llmCfg.ProviderName, llmCfg.Model)
	if matchedProvider {
		llmCfg.SupportsVision = corelib.ProviderSupportsVisionForModel(matched, llmCfg.Model)
	}
	return llmCfg
}

func applyRepairLLMProvider(llmCfg *corelib.MaclawLLMConfig, p corelib.MaclawLLMProvider) {
	if llmCfg.URL == "" {
		llmCfg.URL = strings.TrimSpace(p.URL)
	}
	if token := p.CodexSubscriptionOAuthToken(); token != "" {
		llmCfg.Key = token
	} else if llmCfg.Key == "" {
		llmCfg.Key = strings.TrimSpace(p.Key)
	}
	if llmCfg.Model == "" {
		llmCfg.Model = strings.TrimSpace(p.Model)
	}
	if llmCfg.Protocol == "" {
		llmCfg.Protocol = strings.TrimSpace(p.Protocol)
	}
	if llmCfg.ContextLength == 0 {
		llmCfg.ContextLength = p.ContextLength
	}
	if llmCfg.TimeoutSec == 0 {
		llmCfg.TimeoutSec = p.TimeoutSec
	}
	llmCfg.AgentType = p.AgentType
	llmCfg.WireAPI = p.WireAPI
	llmCfg.ProviderName = strings.TrimSpace(p.Name)
}
