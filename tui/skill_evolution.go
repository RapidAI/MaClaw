package main

import (
	"context"
	"fmt"
	"log"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/skill"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/tui/commands"
)

// tuiAppConfigMu is a leaf mutex protecting in-memory reads/writes to
// app.appConfig across TUI evolution worker goroutines and the main loop.
// Kept separate from tuiSkillMutationMu (which EvolutionPipeline holds as
// MutationMutex across SkillLoader/SkillSaver) to avoid re-entrant deadlock.
var tuiAppConfigMu sync.Mutex

func (app *TUIApp) snapshotAppConfig() corelib.AppConfig {
	tuiAppConfigMu.Lock()
	defer tuiAppConfigMu.Unlock()
	if app == nil {
		return corelib.AppConfig{}
	}
	return app.appConfig
}

func (app *TUIApp) updateAppConfigSnapshot(cfg corelib.AppConfig) {
	if app == nil {
		return
	}
	tuiAppConfigMu.Lock()
	app.appConfig = cfg
	tuiAppConfigMu.Unlock()
}

// ensureEvolutionPipeline lazily starts a shared EvolutionPipeline for TUI
// skill self-repair and optimization. Safe for concurrent callers.
func (app *TUIApp) ensureEvolutionPipeline() {
	if app == nil {
		return
	}
	app.evolutionOnce.Do(func() {
		pipeline := skill.NewEvolutionPipeline()
		cfgSnap := app.snapshotAppConfig()
		pipeline.EnableOptimizer = true
		// NudgePromoter currently writes generated YAML directly to SkillsDir
		// before registrar persistence, bypassing the staged SkillCommitter
		// transaction (compensation, checked index, final audit, cleanup).
		// Keep it disabled here to match GUI safety guarantees.
		pipeline.EnablePromoter = false
		pipeline.EnableRepair = true
		pipeline.RepairCooldown = skill.RepairCooldownFromHours(cfgSnap.SkillEvolutionRepairCooldownHours)
		pipeline.Versioner = &skill.Versioner{}
		pipeline.MutationMutex = &tuiSkillMutationMu

		if trackerPath := coretool.DefaultUsageTrackerPath(); trackerPath != "" {
			if tracker, err := coretool.NewUsageTracker(trackerPath); err == nil {
				pipeline.UsageTracker = tracker
			} else {
				log.Printf("[tui-evolution] usage tracker unavailable: %v", err)
			}
		}

		store := commands.NewFileConfigStore(commands.ResolveDataDir())
		pipeline.SkillLoader = func() []corelib.NLSkillEntry {
			if fresh, err := store.LoadConfig(); err == nil {
				app.updateAppConfigSnapshot(fresh)
				return append([]corelib.NLSkillEntry(nil), fresh.NLSkills...)
			}
			snap := app.snapshotAppConfig()
			return append([]corelib.NLSkillEntry(nil), snap.NLSkills...)
		}
		pipeline.SkillSaver = func(skills []corelib.NLSkillEntry) error {
			fresh, err := store.LoadConfig()
			if err != nil {
				fresh = app.snapshotAppConfig()
			}
			fresh.NLSkills = skills
			if err := store.SaveConfig(fresh); err != nil {
				return err
			}
			app.updateAppConfigSnapshot(fresh)
			return nil
		}
		llmAdapter := &tuiEvolutionLLMAdapter{loadCfg: func() corelib.AppConfig {
			if fresh, err := store.LoadConfig(); err == nil {
				return fresh
			}
			return app.snapshotAppConfig()
		}}
		pipeline.LLM = llmAdapter
		pipeline.Gate = skill.NewRepairGate(skill.RepairGateConfig{}, skill.NewDefaultSandboxExecutor())
		pipeline.Optimizer = skill.NewSkillOptimizer(pipeline.LLM, pipeline.Gate, pipeline.Versioner)
		pipeline.FinalAuditor = func(event string, data map[string]string) error {
			return skill.RecordEvolutionEventStrict(event, data, "tui")
		}
		pipeline.EventEmitter = func(event string, data map[string]string) {
			if err := skill.RecordEvolutionEventStrict(event, data, "tui"); err != nil {
				log.Printf("[tui-evolution] audit write failed event=%s: %v", event, err)
				switch event {
				case skill.EventSkillRepaired, skill.EventSkillOptimized, skill.EventSkillAutoDiscovered:
					return
				}
			}
			log.Printf("[tui-evolution] event=%s data=%v", event, data)
		}

		// Leave RepairHook / RepairHookWithContext unset so EvolutionPipeline's
		// built-in tryRepair runs the full safety chain: AttemptRepairWithGoContext,
		// RepairGate sandbox replay, SkillCommitter under MutationMutex,
		// FinalAuditor, and RecordRepairAttemptFailure.

		pipeline.Start()
		app.evolutionPipeline = pipeline
		log.Printf("[tui-evolution] pipeline started repair_cooldown=%s optimizer=%v promoter=%v",
			pipeline.RepairCooldown, pipeline.EnableOptimizer, pipeline.EnablePromoter && pipeline.Promoter != nil)
	})
}

// notifySkillEvolution feeds a completed TUI skill run into the evolution pipeline.
func (app *TUIApp) notifySkillEvolution(entry *corelib.NLSkillEntry, success bool, runArgs map[string]string) {
	if app == nil || entry == nil {
		return
	}
	if commands.SkillEvolutionDisabled() {
		return
	}
	cfg := app.snapshotAppConfig()
	if store := commands.NewFileConfigStore(commands.ResolveDataDir()); store != nil {
		if fresh, err := store.LoadConfig(); err == nil {
			cfg = fresh
			app.updateAppConfigSnapshot(fresh)
		}
	}
	if !cfg.IsSkillEvolutionEnabled() {
		return
	}
	app.ensureEvolutionPipeline()
	if app.evolutionPipeline == nil {
		return
	}
	app.evolutionPipeline.SetRepairCooldown(skill.RepairCooldownFromHours(cfg.SkillEvolutionRepairCooldownHours))
	app.evolutionPipeline.NotifySkillExecution(entry.Name, entry, &skill.SkillExecutionResultCompat{
		Success:       success,
		OutputQuality: "basic",
		Error: func() string {
			if !success {
				return entry.LastError
			}
			return ""
		}(),
		ErrorClass: func() string {
			if !success {
				return skill.ExtractErrorClass(entry.LastError)
			}
			return ""
		}(),
	}, runArgs)
}

// tuiEvolutionLLMAdapter implements skill.ContextualLLMRepairer for the evolution pipeline.
type tuiEvolutionLLMAdapter struct {
	loadCfg func() corelib.AppConfig
}

var _ skill.ContextualLLMRepairer = (*tuiEvolutionLLMAdapter)(nil)

func (a *tuiEvolutionLLMAdapter) ChatCall(messages []map[string]string) (string, error) {
	return a.ChatCallContext(context.Background(), messages)
}

func (a *tuiEvolutionLLMAdapter) ChatCallContext(ctx context.Context, messages []map[string]string) (string, error) {
	cfg := corelib.AppConfig{}
	if a != nil && a.loadCfg != nil {
		cfg = a.loadCfg()
	}
	repairer := commands.NewTUISkillRepairerFromAppConfig(cfg)
	if contextual, ok := repairer.(skill.ContextualLLMRepairer); ok {
		return contextual.ChatCallContext(ctx, messages)
	}
	return repairer.ChatCall(messages)
}

func (a *tuiEvolutionLLMAdapter) IsConfigured() bool {
	cfg := corelib.AppConfig{}
	if a != nil && a.loadCfg != nil {
		cfg = a.loadCfg()
	}
	return commands.NewTUISkillRepairerFromAppConfig(cfg).IsConfigured()
}

// tuiSkillRegistrar registers auto-promoted skills into the TUI NLSkills config.
type tuiSkillRegistrar struct {
	app   *TUIApp
	store commands.ConfigStore
}

func (r *tuiSkillRegistrar) RegisterSkill(entry *corelib.NLSkillEntry) error {
	if r == nil || entry == nil || r.store == nil {
		return fmt.Errorf("skill registrar not available")
	}
	tuiSkillMutationMu.Lock()
	defer tuiSkillMutationMu.Unlock()
	cfg, err := r.store.LoadConfig()
	if err != nil {
		return err
	}
	for _, s := range cfg.NLSkills {
		if s.MatchesName(entry.Name) {
			return fmt.Errorf("skill %q already registered", entry.Name)
		}
	}
	cfg.NLSkills = append(cfg.NLSkills, *entry)
	if err := r.store.SaveConfig(cfg); err != nil {
		return err
	}
	if r.app != nil {
		r.app.updateAppConfigSnapshot(cfg)
	}
	return nil
}
