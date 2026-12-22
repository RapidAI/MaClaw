package main

// tool_manage_skill.go provides the TUI implementation of the manage_skill
// tool handler. It is injected into CoreToolDeps.ExtraHandlers["manage_skill"]
// at startup, so the shared RegisterCoreTools picks it up automatically.
//
// The handler reuses existing TUI infrastructure:
//   - corelib/skill.ScanAllSkillDirs() for listing
//   - corelib/skill.ImportMarkdownSkillDir() for step resolution
//   - tui/commands.FileConfigStore for config persistence
//   - corelib/skill.HubClient for search/install (shared with GUI)

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/bm25"
	"github.com/RapidAI/CodeClaw/corelib/fileutil"
	"github.com/RapidAI/CodeClaw/corelib/remote"
	"github.com/RapidAI/CodeClaw/corelib/skill"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/tui/commands"
	"gopkg.in/yaml.v3"
)

// tuiSkillMutationMu serializes legacy TUI definition/patch writes.  TUI does
// not share the desktop App's installMutex, but concurrent tool calls in one
// process must still compare-and-swap the YAML pre-image and patch history so
// one writer cannot silently overwrite another or report an unaudited write.
var tuiSkillMutationMu sync.Mutex

// newManageSkillHandler creates the manage_skill handler bound to the TUI app.
func newManageSkillHandler(app *TUIApp) func(args map[string]interface{}) string {
	return func(args map[string]interface{}) string {
		action, _ := args["action"].(string)
		action = skill.NormalizeManageSkillAction(action)
		switch action {
		case "list":
			return skillList(app)
		case "info":
			return skillInfo(app, args)
		case "search":
			return skillSearch(app, args)
		case "install":
			return skillInstall(app, args)
		case "uninstall":
			return skillUninstall(app, args)
		case "enable":
			return skillSetStatus(app, args, "active")
		case "disable":
			return skillSetStatus(app, args, "disabled")
		case "run":
			return skillRun(app, args)
		case "status":
			return skillStatus(args)
		case "upload":
			return skillUpload(app, args)
		case "upload_suite":
			return "upload_suite 当前仅支持 Maclaw GUI；请在 GUI 中指定 names 数组上传 Suite"
		case "validate":
			return skillValidate(app, args)
		case "patch":
			return skillPatch(app, args)
		case "history":
			return skillPatchHistory(app, args)
		case "maintenance_plan":
			return skillMaintenancePlan(app, args)
		case "maintenance_drafts":
			return skillMaintenanceDrafts(app)
		case "execute_maintenance_plan":
			return skillExecuteMaintenancePlan(app, args)
		case "evolution_status":
			return skillEvolutionStatus(app)
		case "evolution_compensations":
			return skillEvolutionCompensations()
		case "evolution_audit":
			return skillEvolutionAudit(args)
		case "set_evolution_enabled":
			return skillSetEvolutionEnabled(app, args)
		case "trigger_repair":
			return skillTriggerRepair(app, args)
		case "trigger_optimize":
			return skillTriggerOptimize(app, args)
		default:
			return skill.ManageSkillUnknownActionError(action)
		}
	}
}

// skillInstallLocalDir registers an external skill scan root from the TUI —
// the same validate + builtin-root reject + dedupe + config append the GUI
// AddExternalSkillDir binding performs. The directory is scanned in place,
// never copied.
func skillInstallLocalDir(app *TUIApp, dirPath string) string {
	if app == nil {
		return "TUI app 未初始化"
	}
	dir := filepath.Clean(strings.TrimSpace(dirPath))
	for _, builtin := range skill.SkillScanRoots() {
		if filepath.Clean(builtin) == dir {
			return "该目录是内置 Skill 目录，无需注册。"
		}
	}
	count, err := skill.ValidateExternalSkillDir(dir)
	if err != nil {
		return fmt.Sprintf("注册本地 Skill 目录失败: %v", err)
	}
	store := commands.NewFileConfigStore(commands.ResolveDataDir())
	tuiSkillMutationMu.Lock()
	defer tuiSkillMutationMu.Unlock()
	cfg, err := store.LoadConfig()
	if err != nil {
		return fmt.Sprintf("加载配置失败: %v", err)
	}
	for _, d := range cfg.ExternalSkillDirs {
		if filepath.Clean(d) == dir {
			return "该目录已在注册列表中。"
		}
	}
	cfg.ExternalSkillDirs = append(append([]string(nil), cfg.ExternalSkillDirs...), dir)
	if err := store.SaveConfig(cfg); err != nil {
		return fmt.Sprintf("保存配置失败: %v", err)
	}
	app.appConfig = cfg
	return fmt.Sprintf("已注册外部 Skill 目录 %s（含 %d 个 Skill）。扫描后可用 action=\"list\" 查看。", dir, count)
}

// skillSetStatus flips a skill's lifecycle status in the TUI config store —
// the same config-only flip nlskill enable|disable performs. File-backed
// status overlays are the GUI's richer governance path; TUI keeps the legacy
// registry semantics of its own store.
func skillSetStatus(app *TUIApp, args map[string]interface{}, status string) string {
	name := sval(args, "name")
	if name == "" {
		return "缺少 name 参数（要启用/禁用的 Skill 名称，可先 action=\"list\" 查看）"
	}
	if app == nil {
		return "TUI app 未初始化"
	}
	store := commands.NewFileConfigStore(commands.ResolveDataDir())
	tuiSkillMutationMu.Lock()
	defer tuiSkillMutationMu.Unlock()
	cfg, err := store.LoadConfig()
	if err != nil {
		return fmt.Sprintf("加载配置失败: %v", err)
	}
	found := false
	for i, s := range cfg.NLSkills {
		if s.MatchesName(name) {
			cfg.NLSkills[i].Status = status
			found = true
			break
		}
	}
	if !found {
		return fmt.Sprintf("Skill '%s' 不存在", name)
	}
	if err := store.SaveConfig(cfg); err != nil {
		return fmt.Sprintf("保存配置失败: %v", err)
	}
	app.appConfig = cfg
	return fmt.Sprintf("Skill '%s' 状态已设为 %s。", name, status)
}

// skillEvolutionCompensations returns safe metadata only. TUI has no live
// desktop pipeline owner, so it never attempts recovery from a model call.
func skillEvolutionCompensations() string {
	items, err := skill.ListEvolutionCompensationSummaries()
	if err != nil {
		data, _ := json.MarshalIndent(map[string]interface{}{"ok": false, "error": err.Error(), "fail_closed": true}, "", "  ")
		return string(data)
	}
	data, _ := json.MarshalIndent(map[string]interface{}{"ok": true, "non_executing": true, "items": items, "count": len(items)}, "", "  ")
	return string(data)
}

// skillEvolutionAudit returns durable skill evolution audit JSON (TUI/CLI).
func skillEvolutionAudit(args map[string]interface{}) string {
	limit := 50
	if args != nil {
		switch v := args["limit"].(type) {
		case float64:
			limit = int(v)
		case int:
			limit = v
		case string:
			fmt.Sscanf(strings.TrimSpace(v), "%d", &limit)
		}
	}
	name := sval(args, "name")
	if name == "" {
		name = sval(args, "skill")
	}
	payload := skill.EvolutionAuditToolPayload("", limit, name)
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Sprintf("Skill evolution audit marshal failed: %v", err)
	}
	return string(data)
}

// skillSetEvolutionEnabled persists skill_evolution_enabled for TUI/CLI.
func skillSetEvolutionEnabled(app *TUIApp, args map[string]interface{}) string {
	enabled, ok := parseBoolArg(args, "enabled")
	if !ok {
		if v, present := parseBoolArg(args, "enable"); present {
			enabled, ok = v, true
		} else if v, present := parseBoolArg(args, "value"); present {
			enabled, ok = v, true
		}
	}
	if !ok {
		return `{"ok":false,"error":"enabled is required for set_evolution_enabled (true or false)"}`
	}
	if err := commands.PersistSkillEvolutionEnabled(enabled); err != nil {
		data, _ := json.MarshalIndent(map[string]interface{}{
			"ok": false, "error": err.Error(),
		}, "", "  ")
		return string(data)
	}
	if enabled {
		// Clear session opt-out so enable actually takes effect this process.
		commands.SetSkillEvolutionSessionDisabled(false)
	}
	if app != nil {
		if refreshed, err := commands.NewFileConfigStore(commands.ResolveDataDir()).LoadConfig(); err == nil {
			app.appConfig = refreshed
		}
	}
	payload := map[string]interface{}{
		"ok":               true,
		"enabled":          enabled,
		"config_enabled":   enabled,
		"config_disabled":  !enabled,
		"session_disabled": commands.SkillEvolutionSessionDisabled(),
		"env_disabled":     commands.SkillEvolutionEnvDisabled(),
		"disabled":         commands.SkillEvolutionDisabled() || !enabled,
		"message":          "skill_evolution_enabled updated",
	}
	if commands.SkillEvolutionEnvDisabled() {
		payload["note"] = "MACLAW_DISABLE_SKILL_EVOLUTION still suppresses automatic evolution"
	}
	data, _ := json.MarshalIndent(payload, "", "  ")
	return string(data)
}

func parseBoolArg(args map[string]interface{}, key string) (bool, bool) {
	if args == nil {
		return false, false
	}
	v, exists := args[key]
	if !exists || v == nil {
		return false, false
	}
	switch t := v.(type) {
	case bool:
		return t, true
	case string:
		s := strings.TrimSpace(strings.ToLower(t))
		if s == "1" || s == "true" || s == "yes" || s == "on" {
			return true, true
		}
		if s == "0" || s == "false" || s == "no" || s == "off" {
			return false, true
		}
		return false, false
	case float64:
		return t != 0, true
	case int:
		return t != 0, true
	default:
		return false, false
	}
}

// skillTriggerOptimize runs a one-shot optimization for a named skill (TUI).
func skillTriggerOptimize(app *TUIApp, args map[string]interface{}) string {
	name := sval(args, "name")
	if name == "" {
		return `{"ok":false,"error":"name is required for trigger_optimize"}`
	}
	force := false
	if v, ok := args["force"]; ok {
		switch t := v.(type) {
		case bool:
			force = t
		case string:
			force = strings.EqualFold(strings.TrimSpace(t), "true") || strings.TrimSpace(t) == "1"
		}
	}
	if app == nil {
		return `{"ok":false,"error":"app not initialized"}`
	}
	entry := findSkillEntry(app, name)
	if entry == nil {
		return fmt.Sprintf(`{"ok":false,"error":"skill %q not found"}`, name)
	}
	cp := skill.CloneNLSkillEntry(entry)
	app.ensureEvolutionPipeline()
	if app.evolutionPipeline == nil || app.evolutionPipeline.Optimizer == nil {
		return `{"ok":false,"error":"skill optimizer not available"}`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	res := app.evolutionPipeline.TriggerOptimize(ctx, cp, force)
	if refreshed, err := commands.NewFileConfigStore(commands.ResolveDataDir()).LoadConfig(); err == nil {
		app.appConfig = refreshed
	}
	payload := map[string]interface{}{
		"ok":          res.Optimized || res.Attempted,
		"skill":       cp.Name,
		"forced":      force,
		"attempted":   res.Attempted,
		"optimized":   res.Optimized,
		"skipped":     res.Skipped,
		"skip_reason": res.SkipReason,
		"explanation": res.Explanation,
	}
	if res.Skipped && !res.Attempted {
		payload["ok"] = false
		payload["error"] = res.SkipReason
	}
	if res.Optimized {
		payload["message"] = "optimization applied"
		payload["optimization_count"] = cp.OptimizationCount
		payload["last_optimized_at"] = cp.LastOptimizedAt
	}
	data, _ := json.MarshalIndent(payload, "", "  ")
	return string(data)
}

// skillTriggerRepair starts an immediate self-repair for a named skill (TUI).
func skillTriggerRepair(app *TUIApp, args map[string]interface{}) string {
	name := sval(args, "name")
	if name == "" {
		return `{"ok":false,"error":"name is required for trigger_repair"}`
	}
	force := false
	wait := false
	if v, ok := args["force"]; ok {
		switch t := v.(type) {
		case bool:
			force = t
		case string:
			force = strings.EqualFold(strings.TrimSpace(t), "true") || strings.TrimSpace(t) == "1"
		}
	}
	if v, ok := args["wait"]; ok {
		switch t := v.(type) {
		case bool:
			wait = t
		case string:
			wait = strings.EqualFold(strings.TrimSpace(t), "true") || strings.TrimSpace(t) == "1"
		}
	}

	entry := findSkillEntry(app, name)
	if entry == nil {
		return fmt.Sprintf(`{"ok":false,"error":"skill %q not found"}`, name)
	}
	// Deep-copy so concurrent list views and Step.Params maps stay race-free.
	cp := skill.CloneNLSkillEntry(entry)
	if cp == nil {
		return fmt.Sprintf(`{"ok":false,"error":"skill %q unavailable"}`, name)
	}

	eligible := skill.ShouldAttemptRepair(cp)
	forced := false
	if !eligible && force && skill.CanForceAttemptRepair(cp) {
		eligible = true
		forced = true
	}
	if !eligible {
		reason := "not eligible for self-repair"
		switch {
		case cp.LastError == "":
			reason = "no LastError recorded; run the skill first"
		case skill.IsAgentGuidedWorkflowSkill(cp):
			reason = "agent-guided workflows require interactive orchestration and cannot be auto-repaired"
		case skill.IsFileBackedSkill(*cp):
			reason = "file-backed skills require a reviewed patch flow"
		case cp.RepairAttemptCount >= skill.SelfRepairMaxAttempts:
			reason = fmt.Sprintf("repair attempt limit reached (%d)", skill.SelfRepairMaxAttempts)
		case !skill.IsRepairableError(skill.ExtractErrorClass(cp.LastError)):
			reason = fmt.Sprintf("error class %q is not auto-repairable", skill.ExtractErrorClass(cp.LastError))
		case !force:
			reason = "usage statistics do not meet auto-repair threshold; pass force=true to try anyway"
		}
		data, _ := json.MarshalIndent(map[string]interface{}{
			"ok": false, "skill": cp.Name, "error": reason, "last_error": cp.LastError,
		}, "", "  ")
		return string(data)
	}

	cfg := app.snapshotAppConfig()
	store := commands.NewFileConfigStore(commands.ResolveDataDir())
	if !commands.CanStartTUISkillRepair(cp, cfg) && !forced {
		// CanStart also requires LLM; re-check LLM only.
		if !commands.NewTUISkillRepairerFromAppConfig(cfg).IsConfigured() {
			data, _ := json.MarshalIndent(map[string]interface{}{
				"ok": false, "skill": cp.Name, "error": "LLM not configured for skill repair",
			}, "", "  ")
			return string(data)
		}
	}
	if !commands.NewTUISkillRepairerFromAppConfig(cfg).IsConfigured() {
		data, _ := json.MarshalIndent(map[string]interface{}{
			"ok": false, "skill": cp.Name, "error": "LLM not configured for skill repair",
		}, "", "  ")
		return string(data)
	}

	if wait {
		repairCtx, repairCancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer repairCancel()
		commands.PerformTUISkillRepairWithContext(repairCtx, cp, nil, cfg, store, forced)
		if refreshed, err := store.LoadConfig(); err == nil {
			app.updateAppConfigSnapshot(refreshed)
		}
		payload := map[string]interface{}{
			"ok": true, "skill": cp.Name, "forced": forced, "waited": true,
			"message":              "self-repair attempt finished",
			"repair_attempt_count": cp.RepairAttemptCount,
			"last_repair_at":       cp.LastRepairAt,
			"last_error":           cp.LastError,
			"status":               cp.Status,
		}
		data, _ := json.MarshalIndent(payload, "", "  ")
		return string(data)
	}

	if forced {
		go func() {
			repairCtx, repairCancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer repairCancel()
			commands.PerformTUISkillRepairWithContext(repairCtx, cp, nil, cfg, store, true)
		}()
	} else if !commands.MaybeRepairSkillTUI(cp, cfg, store) {
		data, _ := json.MarshalIndent(map[string]interface{}{
			"ok": false, "skill": cp.Name, "error": "could not start self-repair",
		}, "", "  ")
		return string(data)
	}
	data, _ := json.MarshalIndent(map[string]interface{}{
		"ok": true, "skill": cp.Name, "forced": forced, "waited": false,
		"message": "self-repair started in background",
	}, "", "  ")
	return string(data)
}

// skillEvolutionStatus returns JSON diagnostics for the TUI EvolutionPipeline.
func skillEvolutionStatus(app *TUIApp) string {
	cfgSnap := app.snapshotAppConfig()
	payload := map[string]interface{}{
		"ok":               true,
		"non_executing":    true,
		"boundary":         "read-only skill evolution pipeline status",
		"session_disabled": commands.SkillEvolutionSessionDisabled(),
		"env_disabled":     commands.SkillEvolutionEnvDisabled(),
		"config_enabled":   app != nil && cfgSnap.IsSkillEvolutionEnabled(),
		"config_disabled":  app != nil && !cfgSnap.IsSkillEvolutionEnabled(),
		"disabled":         commands.SkillEvolutionDisabled() || (app != nil && !cfgSnap.IsSkillEvolutionEnabled()),
		"pipeline_started": false,
	}
	if app != nil {
		// Prefer freshest config for config_enabled / cooldown.
		if refreshed, err := commands.NewFileConfigStore(commands.ResolveDataDir()).LoadConfig(); err == nil {
			cfgSnap = refreshed
			app.updateAppConfigSnapshot(refreshed)
			payload["config_enabled"] = refreshed.IsSkillEvolutionEnabled()
			payload["config_disabled"] = !refreshed.IsSkillEvolutionEnabled()
			payload["disabled"] = commands.SkillEvolutionDisabled() || !refreshed.IsSkillEvolutionEnabled()
		}
		disabled, _ := payload["disabled"].(bool)
		// Ensure pipeline is wired so status reflects live capabilities.
		app.ensureEvolutionPipeline()
		if app.evolutionPipeline != nil {
			st := app.evolutionPipeline.Status()
			payload["pipeline_started"] = true
			payload["pending_skills"] = st.PendingSkills
			payload["coalesced_notifications"] = st.CoalescedNotifications
			payload["dropped_notifications"] = st.DroppedNotifications
			payload["processed_requests"] = st.ProcessedRequests
			payload["enable_repair"] = st.EnableRepair && !disabled
			payload["enable_optimizer"] = st.EnableOptimizer && !disabled
			payload["enable_promoter"] = st.EnablePromoter && !disabled
			payload["repair_cooldown"] = st.RepairCooldown.String()
			payload["has_repair_hook"] = st.HasRepairHook
			payload["has_optimizer"] = st.HasOptimizer
			payload["has_promoter"] = st.HasPromoter
		}
		if hours := cfgSnap.SkillEvolutionRepairCooldownHours; hours > 0 {
			payload["repair_cooldown_hours"] = hours
		} else {
			payload["repair_cooldown_hours"] = 1
		}
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Sprintf("Skill evolution status marshal failed: %v", err)
	}
	return string(data)
}

func sval(args map[string]interface{}, key string) string {
	v, _ := args[key].(string)
	return v
}

// --- list ---

func skillList(app *TUIApp) string {
	known := make(map[string]bool)
	var skills []corelib.NLSkillEntry
	for _, s := range app.appConfig.NLSkills {
		skills = append(skills, s)
		known[s.Name] = true
	}
	for _, s := range skill.ScanAllSkillDirs() {
		if !known[s.Name] {
			skills = append(skills, s)
			known[s.Name] = true
		}
	}
	if len(skills) == 0 {
		return "本地没有已注册的 Skill。\n提示：使用 manage_skill(action=\"search\", query=\"关键词\") 搜索并安装。"
	}
	var b strings.Builder
	b.WriteString("=== 本地已注册 Skill ===\n")
	for _, s := range skills {
		line := fmt.Sprintf("- %s", s.Name)
		if s.Publisher != "" {
			line = fmt.Sprintf("- %s:%s", s.Publisher, s.Name)
		}
		line += fmt.Sprintf(" [%s]: %s", s.Status, s.Description)
		if s.UsageCount > 0 {
			rate := float64(s.SuccessCount) / float64(s.UsageCount) * 100
			line += fmt.Sprintf(" (用过%d次, 成功率%.0f%%)", s.UsageCount, rate)
		}
		if labels := tuiSkillHealthLabels(s); len(labels) > 0 {
			line += " " + strings.Join(labels, " ")
		}
		if tags := skill.FormatCompactParamTags(skill.CompleteParamsForRunner(s.Params, s.Steps, s.RequiredArgs)); tags != "" {
			line += " (" + tags + ")"
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

func skillInfo(app *TUIApp, args map[string]interface{}) string {
	name := sval(args, "name")
	if name == "" {
		name = sval(args, "skill_name")
	}
	if name == "" {
		name = sval(args, "skill_id")
	}
	if name == "" {
		return "缺少 name 参数（manage_skill action=info 需要 Skill 名称）"
	}
	entry := findSkillEntry(app, name)
	if entry == nil {
		if similar, score := skill.FindSimilarSkill(name, 0.3); similar != nil {
			return fmt.Sprintf("Skill '%s' 不存在。你是否指的是 %q？(%.0f%% 匹配)", name, similar.Name, score*100)
		}
		return fmt.Sprintf("Skill '%s' 不存在", name)
	}
	if entry.SkillDir != "" {
		if err := skill.HydrateRunMetadataFromDir(entry); err != nil {
			log.Printf("[skill-info-tui] hydrate skill metadata from %q failed: %v", entry.SkillDir, err)
		}
	}
	return skill.FormatSkillInspectReport(entry)
}

func tuiSkillHealthLabels(s corelib.NLSkillEntry) []string {
	labels := make([]string, 0, 3)
	if s.UsageCount >= 3 && s.SuccessCount == 0 {
		labels = append(labels, "[needs_review]")
	} else if s.UsageCount >= 5 && float64(s.SuccessCount)/float64(s.UsageCount) >= 0.8 && strings.TrimSpace(s.LastError) == "" {
		labels = append(labels, "[healthy]")
	}
	if tuiSkillHasIncompleteContract(s) {
		labels = append(labels, "[missing_contract]")
	}
	return labels
}

func tuiSkillHasIncompleteContract(s corelib.NLSkillEntry) bool {
	return skill.HasIncompleteSkillContract(s.Type, s.Steps, s.Params, s.RequiredArgs)
}

func skillMaintenanceDrafts(app *TUIApp) string {
	skills := tuiCollectMaintenanceSkills(app)
	drafts := skill.CollectMaintenanceReviewDrafts(skills, skill.SkillMaintenancePlanOptions{
		Now:        time.Now(),
		MaxActions: 40,
	})
	payload := map[string]interface{}{
		"ok":            true,
		"non_executing": true,
		"boundary":      "read-only maintenance review drafts; no skill was modified",
		"drafts":        drafts,
		"patch_count":   len(drafts.PatchDrafts),
		"merge_count":   len(drafts.MergeDrafts),
		"queued_repair": len(drafts.QueuedRepair),
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Sprintf("收集维护草案失败: %v", err)
	}
	return string(data)
}

func skillMaintenancePlan(app *TUIApp, args map[string]interface{}) string {
	skills := tuiCollectMaintenanceSkills(app)
	plan := skill.BuildSkillMaintenancePlan(skills, skill.SkillMaintenancePlanOptions{
		Now:                 time.Now(),
		StaleAfterDays:      tuiIntArg(args, "stale_after_days"),
		MinFailureRuns:      tuiIntArg(args, "min_failure_runs"),
		MaxActions:          tuiIntArg(args, "max_actions"),
		DuplicateSimilarity: tuiFloatArg(args, "duplicate_similarity"),
	})
	payload := map[string]interface{}{
		"ok":                      true,
		"non_executing":           true,
		"boundary":                "read-only skill maintenance plan; no skill was modified, archived, merged, deleted, installed, or executed",
		"maintenance_plan_status": "local_skill_maintenance_plan_no_llm",
		"plan":                    plan,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Sprintf("生成 Skill 维护计划失败: %v", err)
	}
	return string(data)
}

func skillExecuteMaintenancePlan(app *TUIApp, args map[string]interface{}) string {
	dryRun := tuiBoolArg(args, "dry_run", true)
	if !dryRun && !tuiBoolArg(args, "confirm", false) {
		return `{"ok":false,"dry_run":true,"error":"confirm=true is required when dry_run=false"}`
	}
	approvedActions := tuiStringListArg(args, "approved_actions")
	if !dryRun && len(approvedActions) == 0 {
		return `{"ok":false,"dry_run":true,"error":"approved_actions is required when dry_run=false"}`
	}
	skills := tuiCollectMaintenanceSkills(app)
	plan := skill.BuildSkillMaintenancePlan(skills, skill.SkillMaintenancePlanOptions{
		Now:                 time.Now(),
		StaleAfterDays:      tuiIntArg(args, "stale_after_days"),
		MinFailureRuns:      tuiIntArg(args, "min_failure_runs"),
		MaxActions:          tuiIntArg(args, "max_actions"),
		DuplicateSimilarity: tuiFloatArg(args, "duplicate_similarity"),
	})
	updated, result := skill.ExecuteSkillMaintenancePlan(skills, plan, skill.SkillMaintenanceExecutionOptions{
		Now:                  time.Now(),
		DryRun:               dryRun,
		ApprovedActions:      approvedActions,
		AllowDuplicateRetire: tuiBoolArg(args, "allow_duplicate_retire", false),
	})
	repairTargets := tuiMaintenanceRepairTargets(updated, result)
	triggeredRepairs := 0
	if !dryRun && result.OK {
		app.appConfig.NLSkills = tuiPersistableMaintenanceSkills(updated)
		store := commands.NewFileConfigStore(commands.ResolveDataDir())
		if err := store.SaveConfig(app.appConfig); err != nil {
			return fmt.Sprintf("Skill maintenance execution failed: %v", err)
		}
		for _, target := range repairTargets {
			cp := target
			if commands.MaybeRepairSkillTUI(&cp, app.appConfig, store) {
				triggeredRepairs++
			}
		}
	}
	payload := map[string]interface{}{
		"ok":                           result.OK,
		"dry_run":                      result.DryRun,
		"boundary":                     result.Boundary,
		"error":                        result.Error,
		"plan_summary":                 plan.Summary,
		"self_repair_triggers_started": triggeredRepairs,
		"result":                       result,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Sprintf("Skill maintenance execution failed: %v", err)
	}
	return string(data)
}

func tuiMaintenanceRepairTargets(skills []corelib.NLSkillEntry, result skill.SkillMaintenanceExecutionResult) []corelib.NLSkillEntry {
	wanted := make(map[string]bool)
	for _, action := range result.Actions {
		if action.Action == skill.MaintenanceActionAttemptRepair && action.Status == skill.MaintenanceExecutionStatusQueued {
			wanted[action.Skill] = true
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	targets := make([]corelib.NLSkillEntry, 0, len(wanted))
	for _, entry := range skills {
		for name := range wanted {
			if entry.MatchesName(name) || entry.Name == name {
				targets = append(targets, entry)
				delete(wanted, name)
				break
			}
		}
	}
	return targets
}

func tuiCollectMaintenanceSkills(app *TUIApp) []corelib.NLSkillEntry {
	known := make(map[string]bool)
	fileOverlays := make(map[string]corelib.NLSkillEntry)
	var skills []corelib.NLSkillEntry
	for _, s := range app.appConfig.NLSkills {
		key := tuiMaintenanceSkillKey(s)
		if strings.EqualFold(strings.TrimSpace(s.Source), "file") {
			fileOverlays[key] = s
			continue
		}
		skills = append(skills, s)
		known[key] = true
	}
	for _, s := range skill.ScanAllSkillDirsWithExternal(app.appConfig.ExternalSkillDirs) {
		key := tuiMaintenanceSkillKey(s)
		if overlay, ok := fileOverlays[key]; ok {
			s = tuiApplyFileSkillRuntimeOverlay(s, overlay)
			delete(fileOverlays, key)
		}
		if !known[key] {
			skills = append(skills, s)
			known[key] = true
		}
	}
	for key, overlay := range fileOverlays {
		if !known[key] {
			skills = append(skills, overlay)
		}
	}
	return skills
}

func tuiApplyFileSkillRuntimeOverlay(base, overlay corelib.NLSkillEntry) corelib.NLSkillEntry {
	base.Status = overlay.Status
	base.UsageCount = overlay.UsageCount
	base.SuccessCount = overlay.SuccessCount
	base.FailureCount = overlay.FailureCount
	base.WorkaroundCount = overlay.WorkaroundCount
	base.LastUsedAt = overlay.LastUsedAt
	base.LastError = overlay.LastError
	base.RepairAttemptCount = overlay.RepairAttemptCount
	base.LastRepairAt = overlay.LastRepairAt
	base.RepairHistory = append([]corelib.SkillRepairRecord(nil), overlay.RepairHistory...)
	return base
}

func tuiMaintenanceSkillKey(s corelib.NLSkillEntry) string {
	if strings.TrimSpace(s.SkillDir) != "" {
		return "dir:" + tuiMaintenanceSkillDirKey(s.SkillDir)
	}
	if strings.TrimSpace(s.Name) != "" {
		return "name:" + tuiMaintenanceSkillNameKey(s.Name)
	}
	return "dir_name:" + tuiMaintenanceSkillNameKey(s.DirName)
}

func tuiMaintenanceSkillDirKey(dir string) string {
	key := filepath.Clean(strings.TrimSpace(dir))
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	return key
}

func tuiMaintenanceSkillNameKey(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

func tuiPersistableMaintenanceSkills(skills []corelib.NLSkillEntry) []corelib.NLSkillEntry {
	filtered := make([]corelib.NLSkillEntry, 0, len(skills))
	for _, s := range skills {
		if strings.EqualFold(strings.TrimSpace(s.Source), "file") {
			if tuiFileSkillHasRuntimeOverlay(s) {
				filtered = append(filtered, corelib.NLSkillEntry{
					Name:               s.Name,
					Source:             "file",
					SkillDir:           s.SkillDir,
					Status:             tuiFileSkillOverlayStatus(s.Status),
					UsageCount:         s.UsageCount,
					SuccessCount:       s.SuccessCount,
					FailureCount:       s.FailureCount,
					WorkaroundCount:    s.WorkaroundCount,
					LastUsedAt:         s.LastUsedAt,
					LastError:          s.LastError,
					RepairAttemptCount: s.RepairAttemptCount,
					LastRepairAt:       s.LastRepairAt,
					RepairHistory:      append([]corelib.SkillRepairRecord(nil), s.RepairHistory...),
				})
			}
			continue
		}
		filtered = append(filtered, s)
	}
	return filtered
}

func tuiFileSkillOverlayStatus(status string) string {
	status = strings.TrimSpace(status)
	if status == "" || strings.EqualFold(status, "active") {
		return ""
	}
	return status
}

func tuiFileSkillHasRuntimeOverlay(s corelib.NLSkillEntry) bool {
	return s.UsageCount > 0 ||
		s.SuccessCount > 0 ||
		s.FailureCount > 0 ||
		s.WorkaroundCount > 0 ||
		strings.TrimSpace(s.LastUsedAt) != "" ||
		strings.TrimSpace(s.LastError) != "" ||
		tuiFileSkillOverlayStatus(s.Status) != "" ||
		s.RepairAttemptCount > 0 ||
		strings.TrimSpace(s.LastRepairAt) != "" ||
		len(s.RepairHistory) > 0
}

func tuiIntArg(args map[string]interface{}, key string) int {
	switch v := args[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return int(n)
		}
	}
	return 0
}

func tuiFloatArg(args map[string]interface{}, key string) float64 {
	switch v := args[key].(type) {
	case float64:
		return v
	case float32:
		return float64(v)
	case int:
		return float64(v)
	case json.Number:
		if n, err := v.Float64(); err == nil {
			return n
		}
	}
	return 0
}

func tuiBoolArg(args map[string]interface{}, key string, fallback bool) bool {
	switch v := args[key].(type) {
	case bool:
		return v
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true", "1", "yes":
			return true
		case "false", "0", "no":
			return false
		}
	}
	return fallback
}

func tuiStringListArg(args map[string]interface{}, key string) []string {
	switch v := args[key].(type) {
	case []string:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if item = strings.TrimSpace(item); item != "" {
				out = append(out, item)
			}
		}
		return out
	case []interface{}:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				s = strings.TrimSpace(s)
				if s != "" {
					out = append(out, s)
				}
			}
		}
		return out
	case string:
		if strings.TrimSpace(v) == "" {
			return nil
		}
		return []string{strings.TrimSpace(v)}
	}
	return nil
}

// --- search ---

func skillSearch(app *TUIApp, args map[string]interface{}) string {
	query := sval(args, "query")
	if query == "" {
		return "缺少 query 参数"
	}
	hubURL := app.appConfig.SkillHubBaseURL(remote.DefaultRemoteHubCenterURL)
	allowedSources, policyErr := tuiAllowedSkillSearchSourcesForPolicy(app.appConfig, query)
	if policyErr != nil {
		return policyErr.Error()
	}

	// Multi-node failover using shared infrastructure from tui/commands.
	// This is the single source of truth for failover logic.
	hubURL = commands.ResolveHubCenterWithFailover(app.appConfig, hubURL, nil, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	client := skill.DefaultHubClient()
	report := client.SearchAllFilteredReport(ctx, hubURL, query, allowedSources)
	results := report.Results

	// Rerank by local execution history: demote skills with poor local
	// success rates or disabled status (P2 #A signal feedback).
	localSkills := skill.ScanAllSkillDirs()
	localSkills = append(localSkills, app.appConfig.NLSkills...)
	results = skill.RerankByLocalHistory(results, localSkills)

	degraded := report.FormatDegradedNote()
	if len(results) == 0 {
		return tuiNoSkillSearchResultsMessage(query, degraded)
	}

	return formatTUISkillSearchResults(query, results, degraded)
}

func tuiNoSkillSearchResultsMessage(query, degraded string) string {
	if degraded != "" {
		return fmt.Sprintf("未找到匹配 \"%s\" 的 Skill。\n⚠️ %s\n（源失败时空结果不等于「没有 skill」）", query, degraded)
	}
	if skill.LooksLikeDownloadSearchQuery(query) {
		return fmt.Sprintf("未找到匹配 \"%s\" 的 Skill。\n优先建议：通用 HTTP/PDF 下载请使用内置 download_file 或 web_fetch(save_path=...)，无需安装下载 Skill。", query)
	}
	return fmt.Sprintf("未找到匹配 \"%s\" 的 Skill。", query)
}

// formatTUISkillSearchResults keeps the search result and its install locator
// together. In particular, GitHub installs require InstallRef and ClawHub
// installs must select the ClawHub downloader; a generic skill_id-only hint
// loses both pieces of information and makes a search result non-installable.
func formatTUISkillSearchResults(query string, results []skill.HubSearchResult, degraded string) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("搜索 \"%s\" — %d 个结果（SkillHub + ClawHub + GitHub）\n", query, len(results)))
	if degraded != "" {
		b.WriteString("⚠️ " + degraded + "\n（部分源失败，列表可能不完整）\n")
	}
	if skill.LooksLikeDownloadSearchQuery(query) {
		b.WriteString("优先建议：通用 HTTP/PDF 下载使用内置 download_file 或 web_fetch(save_path=...)，无需安装下载 Skill。\n")
	}
	b.WriteString("\n")
	for _, s := range results {
		source := normalizeTUISkillPolicySource(s.Source)
		sourceLabel := "SkillHub"
		switch source {
		case "clawhub":
			sourceLabel = "ClawHub"
		case "github":
			sourceLabel = "GitHub"
		}
		b.WriteString(fmt.Sprintf("- [%s] %s (v%s): %s (source:%s, trust:%s, downloads:%d)\n",
			s.ID, s.Name, s.Version, s.Description, sourceLabel, s.TrustLevel, s.Downloads))
		if skill.LooksLikeGenericDownloadSkill(s.Name, s.Description) {
			b.WriteString("  提示：这是通用下载 Skill；简单 HTTP/PDF 下载优先使用内置 download_file。\n")
		}

		switch source {
		case "clawhub":
			b.WriteString(fmt.Sprintf("  安装: manage_skill(action=\"install\", skill_id=%q, source=\"clawhub\")\n", s.ID))
		case "github":
			if strings.TrimSpace(s.InstallRef) == "" {
				b.WriteString("  安装信息不完整：GitHub 结果缺少 install_ref，无法安全下载。\n")
				continue
			}
			b.WriteString(fmt.Sprintf("  安装: manage_skill(action=\"install\", skill_id=%q, source=\"github\", install_ref=%q)\n", s.ID, s.InstallRef))
		default:
			b.WriteString(fmt.Sprintf("  安装: manage_skill(action=\"install\", skill_id=%q, source=\"skillhub\")\n", s.ID))
		}
	}
	return b.String()
}

// --- install ---

// installTUISkillTransactional performs the network download outside the
// mutation lock, then publishes the package directory and registry entry as
// one compensating transaction.  TUI has no desktop App/SkillCommitter
// instance, so this adapter supplies the same durable coordinator callbacks
// against FileConfigStore and the process-wide TUI mutation mutex.
func installTUISkillTransactional(app *TUIApp, effectiveSource, skillID, installRef, hubURL string) (entry *corelib.NLSkillEntry, already *corelib.NLSkillEntry, err error) {
	if app == nil {
		return nil, nil, fmt.Errorf("TUI app 未初始化")
	}
	if strings.TrimSpace(skillID) == "" {
		return nil, nil, fmt.Errorf("缺少 skill_id 参数")
	}
	if err := ensureTUISkillCompensationAdmission(skillID); err != nil {
		return nil, nil, fmt.Errorf("Skill 安装被阻止：%w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client := skill.DefaultHubClient()
	var stagingDir, finalDir string
	staged := false
	cleanupStage := func() {
		if stagingDir != "" {
			_ = os.RemoveAll(stagingDir)
		}
	}
	defer cleanupStage()

	// SkillHub and ClawHub payloads are folders. Materialise them under an
	// isolated sibling directory and publish with one rename only after the
	// registry pre-image has been durably captured by SkillCommitter.
	if effectiveSource == "skillhub" || effectiveSource == "clawhub" {
		root, rootErr := skill.PrimarySkillsDir()
		if rootErr != nil {
			return nil, nil, fmt.Errorf("解析 Skill 目录失败: %w", rootErr)
		}
		if err := os.MkdirAll(root, 0o755); err != nil {
			return nil, nil, fmt.Errorf("创建 Skill 目录失败: %w", err)
		}
		stagingDir, err = os.MkdirTemp(root, ".tui-skill-stage-*")
		if err != nil {
			return nil, nil, fmt.Errorf("创建 Skill staging 目录失败: %w", err)
		}
	}
	switch effectiveSource {
	case "skillhub":
		entry, err = client.DownloadSkillHubWithOptions(ctx, hubURL, skillID, skill.HubDownloadOptions{
			HubURL: hubURL, SkillID: skillID, Source: "hub", TargetDir: stagingDir,
		})
	case "clawhub":
		entry, err = client.DownloadClawHubWithOptions(ctx, skillID, skill.ClawHubDownloadOptions{
			Source: "clawhub", TargetDir: stagingDir,
		})
	case "github":
		if strings.TrimSpace(installRef) == "" {
			return nil, nil, fmt.Errorf("GitHub Skill 缺少 install_ref 参数")
		}
		entry, err = client.DownloadGitHub(ctx, installRef)
	default:
		return nil, nil, fmt.Errorf("不支持的 Skill 来源 %q", effectiveSource)
	}
	if err != nil {
		return nil, nil, err
	}
	if entry == nil || strings.TrimSpace(entry.Name) == "" {
		return nil, nil, fmt.Errorf("下载结果缺少 Skill 名称")
	}

	store := commands.NewFileConfigStore(commands.ResolveDataDir())
	tuiSkillMutationMu.Lock()
	defer tuiSkillMutationMu.Unlock()
	cfg, err := store.LoadConfig()
	if err != nil {
		return nil, nil, fmt.Errorf("加载配置失败: %w", err)
	}
	if existing, installed := tuiInstalledSkillEntryForInstallRequest(effectiveSource, skillID, installRef, cfg.NLSkills); installed {
		app.appConfig = cfg
		return nil, &existing, nil
	}
	// A source-aware lookup can legitimately miss an entry whose name collides
	// with this package.  Never replace that entry implicitly: the caller must
	// use an explicit update path instead.
	for _, existing := range cfg.NLSkills {
		if strings.EqualFold(strings.TrimSpace(existing.Name), strings.TrimSpace(entry.Name)) {
			app.appConfig = cfg
			return nil, &existing, nil
		}
	}

	if stagingDir != "" {
		// DownloadSkillHubWithOptions sets SkillDir to staging even for a
		// metadata-only package.  Publish a directory only when files were
		// actually materialised; executable step-only entries remain config-only.
		if items, readErr := os.ReadDir(stagingDir); readErr != nil {
			return nil, nil, fmt.Errorf("检查 Skill staging 目录失败: %w", readErr)
		} else if len(items) > 0 {
			safeName := skill.SanitizeSkillName(entry.Name)
			if safeName == "" || safeName != entry.Name {
				return nil, nil, fmt.Errorf("Skill 名称包含不安全路径字符: %q", entry.Name)
			}
			root, rootErr := skill.PrimarySkillsDir()
			if rootErr != nil {
				return nil, nil, fmt.Errorf("解析 Skill 目录失败: %w", rootErr)
			}
			rootAbs, rootErr := filepath.Abs(root)
			if rootErr != nil {
				return nil, nil, rootErr
			}
			finalDir = filepath.Join(rootAbs, safeName)
			if !pathWithinTUIDir(rootAbs, finalDir) {
				return nil, nil, fmt.Errorf("Skill 目标目录越界: %q", finalDir)
			}
			if info, statErr := os.Lstat(finalDir); statErr == nil {
				if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
					return nil, nil, fmt.Errorf("Skill 目标不是安全目录: %q", finalDir)
				}
				return nil, nil, fmt.Errorf("Skill 目录已存在: %q", entry.Name)
			} else if !os.IsNotExist(statErr) {
				return nil, nil, fmt.Errorf("检查 Skill 目标目录失败: %w", statErr)
			}
			entry.SkillDir = finalDir
			staged = true
		} else {
			entry.SkillDir = ""
		}
	}

	requestID := fmt.Sprintf("evo_tui_install_%d", time.Now().UnixNano())
	commitCtx := skill.WithEvolutionRequestMetadata(context.Background(), requestID, 1)
	configRevision := "tui"
	published := false
	committer := &skill.SkillCommitter{
		SkillLoader: func() []corelib.NLSkillEntry {
			latest, loadErr := store.LoadConfig()
			if loadErr != nil {
				return nil
			}
			if latest.NLSkills == nil {
				return []corelib.NLSkillEntry{}
			}
			return latest.NLSkills
		},
		SkillSaver: func(entries []corelib.NLSkillEntry) error {
			latest, loadErr := store.LoadConfig()
			if loadErr != nil {
				return loadErr
			}
			latest.NLSkills = entries
			if saveErr := store.SaveConfig(latest); saveErr != nil {
				return saveErr
			}
			app.appConfig = latest
			return nil
		},
		RollbackSkillSaver: func(entries []corelib.NLSkillEntry) error {
			latest, loadErr := store.LoadConfig()
			if loadErr != nil {
				return loadErr
			}
			latest.NLSkills = entries
			if saveErr := store.SaveConfig(latest); saveErr != nil {
				return saveErr
			}
			app.appConfig = latest
			return nil
		},
		ExternalCommitWithCompensation: func(record *skill.EvolutionCompensationRecord) error {
			if !staged {
				return nil
			}
			if err := os.Rename(stagingDir, finalDir); err != nil {
				return fmt.Errorf("发布 Skill 目录失败: %w", err)
			}
			published = true
			if record != nil {
				record.SetDirectoryPublished(true)
			}
			return nil
		},
		ExternalRollback: func() error {
			if !published || finalDir == "" {
				return nil
			}
			if err := os.RemoveAll(finalDir); err != nil && !os.IsNotExist(err) {
				return err
			}
			published = false
			return nil
		},
		FinalAuditor: func(event string, data map[string]string) error {
			return skill.RecordEvolutionEventStrict(event, data, "tui")
		},
		CompensationMutator: func(record *skill.EvolutionCompensationRecord) {
			record.SetRecoveryScope(commands.ResolveDataDir())
			// TUI currently has no desktop-level checked routing index publisher;
			// recovery restores the authoritative config/directory only.
			record.SetSkipIndexRefresh(true)
			if staged {
				record.SetCreatedDirectories([]string{finalDir})
				record.SetRollbackCleanupPaths([]string{stagingDir})
			}
		},
		ConfigRevision:       configRevision,
		AllowCreate:          true,
		SkipIfUnchanged:      !staged,
		SkipDefinitionBackup: true,
	}
	result := committer.Commit(commitCtx, entry.Name, entry, "skill:tui_skill_installed", map[string]string{
		"skill": entry.Name, "action": "tui_install", "source": effectiveSource, "via": "tui",
		"request_id": requestID, "attempt": "1", "config_revision": configRevision,
		"schema_version": "2", "evidence_mode": "none",
	})
	if result.State != "committed" || result.CleanupStatus != "clear" {
		return nil, nil, fmt.Errorf("Skill 安装未提交: %s (%s)", result.State, result.FailureReason)
	}
	return entry, nil, nil
}

func skillInstall(app *TUIApp, args map[string]interface{}) string {
	// The full local-zip chain (extract → security scan → compensating
	// commit) lives in the GUI tool surface. The TUI CLI `skill import` is the
	// human path here; pointing at it keeps the catalog promise honest.
	if zp := strings.TrimSpace(sval(args, "zip_path")); zp != "" {
		return "manage_skill 的本地 zip 安装仅在 GUI 工具面提供（解压→安全扫描→事务提交链）。TUI 请改用 CLI：maclaw-tui skill import <zip>。"
	}
	if dp := strings.TrimSpace(sval(args, "dir_path")); dp != "" {
		return skillInstallLocalDir(app, dp)
	}
	skillID := sval(args, "skill_id")
	if skillID == "" {
		return "缺少 skill_id 参数"
	}
	source := sval(args, "source") // explicit: "clawhub", "github", or empty
	hubURL := sval(args, "hub_url")

	// Infer source from hub_url when source is not explicitly set.
	// This aligns with the GUI install path and the install instructions
	// generated by toolSearchSkillHub (which uses hub_url, not source).
	if source == "" && hubURL != "" {
		switch {
		case strings.EqualFold(hubURL, "github"):
			source = "github"
		case strings.Contains(hubURL, "clawhub") || strings.Contains(hubURL, "clawhub-mirror"):
			source = "clawhub"
		}
	}
	source = normalizeTUISkillPolicySource(source)
	if hubURL == "" {
		hubURL = commands.ResolveHubCenterWithFailover(app.appConfig, app.appConfig.SkillHubBaseURL(remote.DefaultRemoteHubCenterURL), nil, nil)
	}

	// Determine effective source for permission check.
	effectiveSource := source
	if effectiveSource == "" {
		effectiveSource = "skillhub"
	}
	installRef := sval(args, "install_ref")
	guardArgs := map[string]interface{}{"action": "install", "skill_id": skillID, "source": effectiveSource, "hub_url": hubURL, "install_ref": installRef}
	if ok, reason := enforceClientSecurityPolicy(app.appConfig, "manage_skill", guardArgs); !ok {
		return reason
	}

	// Enterprise-only install policy: when enabled, only enterprise Hub source is allowed.
	if reason, blocked := app.appConfig.CapabilityMarketPolicy.RejectNonEnterpriseInstall(effectiveSource, app.appConfig.RemoteHubURL); blocked {
		return reason
	}

	// Check if source is allowed by policy/config.
	if !tuiSkillSourceAllowedByPolicy(app.appConfig, effectiveSource) {
		return fmt.Sprintf("来源 '%s' 已被管理策略禁止。当前允许的来源: %v", effectiveSource, app.appConfig.SkillSourcesAllowed)
	}

	recordTUIDeveloperSkillRisk(app.appConfig, effectiveSource, "install", guardArgs)

	if name, installed := tuiInstalledSkillForInstallRequest(effectiveSource, skillID, installRef, app.appConfig.NLSkills); installed {
		return fmt.Sprintf("Skill '%s' 已安装", name)
	}

	entry, existing, err := installTUISkillTransactional(app, effectiveSource, skillID, installRef, hubURL)
	if err != nil {
		return fmt.Sprintf("安装失败: %v", err)
	}
	if existing != nil {
		return fmt.Sprintf("Skill '%s' 已安装", existing.Name)
	}

	sourceLabel := "SkillHub"
	switch effectiveSource {
	case "clawhub":
		sourceLabel = "ClawHub"
	case "github":
		sourceLabel = "GitHub"
	}
	return fmt.Sprintf("Skill '%s' 已安装 (来源: %s)", entry.Name, sourceLabel)
}

// --- uninstall ---

func skillUninstall(app *TUIApp, args map[string]interface{}) string {
	name := sval(args, "name")
	if name == "" {
		return "缺少 name 参数（要卸载的 Skill 名称）"
	}
	if app == nil {
		return "TUI app 未初始化"
	}
	if err := ensureTUISkillCompensationAdmission(name); err != nil {
		return fmt.Sprintf("卸载被阻止：%v", err)
	}

	store := commands.NewFileConfigStore(commands.ResolveDataDir())
	tuiSkillMutationMu.Lock()
	defer tuiSkillMutationMu.Unlock()
	cfg, err := store.LoadConfig()
	if err != nil {
		return fmt.Sprintf("加载配置失败: %v", err)
	}
	originalSkills := append([]corelib.NLSkillEntry(nil), cfg.NLSkills...)

	// Resolve every matching on-disk directory before mutating config.  Only
	// real directories below a configured scan root are eligible; symlinks and
	// out-of-root paths fail closed instead of allowing an attacker-controlled
	// delete target.
	type pendingMove struct {
		original   string
		quarantine string
		moved      bool
	}
	moves := make([]pendingMove, 0)
	seenDirs := make(map[string]struct{})
	for _, root := range skill.SkillScanRootsWithExternal(cfg.ExternalSkillDirs) {
		rootAbs, absErr := filepath.Abs(root)
		if absErr != nil {
			return fmt.Sprintf("解析 Skill 根目录失败: %v", absErr)
		}
		for _, scanned := range skill.ScanSkillDirAll(root) {
			if !scanned.MatchesName(name) || strings.TrimSpace(scanned.SkillDir) == "" {
				continue
			}
			dirAbs, absErr := filepath.Abs(scanned.SkillDir)
			if absErr != nil || !pathWithinTUIDir(rootAbs, dirAbs) {
				return fmt.Sprintf("拒绝删除越界 Skill 目录: %q", scanned.SkillDir)
			}
			info, statErr := os.Lstat(dirAbs)
			if statErr != nil {
				if os.IsNotExist(statErr) {
					continue
				}
				return fmt.Sprintf("检查 Skill 目录失败: %v", statErr)
			}
			if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
				return fmt.Sprintf("拒绝删除非普通 Skill 目录: %q", dirAbs)
			}
			key := strings.ToLower(filepath.Clean(dirAbs))
			if _, seen := seenDirs[key]; seen {
				continue
			}
			seenDirs[key] = struct{}{}
			moves = append(moves, pendingMove{original: dirAbs, quarantine: fmt.Sprintf("%s.tui-delete-pending-%d-%d", dirAbs, time.Now().UnixNano(), len(moves))})
		}
	}

	updatedSkills := make([]corelib.NLSkillEntry, 0, len(cfg.NLSkills))
	configFound := false
	for _, existing := range cfg.NLSkills {
		if existing.MatchesName(name) || strings.EqualFold(strings.TrimSpace(existing.Name), strings.TrimSpace(name)) {
			configFound = true
			continue
		}
		updatedSkills = append(updatedSkills, existing)
	}
	if !configFound && len(moves) == 0 {
		return fmt.Sprintf("Skill '%s' 未找到（不在配置中，也不在磁盘上）", name)
	}

	requestID := fmt.Sprintf("evo_tui_uninstall_%d", time.Now().UnixNano())
	record := skill.NewEvolutionCompensationRecord(requestID, name, "tui_uninstall", "", nil, false, originalSkills, "tui_skill_uninstall_pending")
	record.ConfigBackupCaptured = true
	record.SetRecoveryScope(commands.ResolveDataDir())
	record.SetSkipIndexRefresh(true)
	record.SetAffectedSkills([]string{name})
	durableMoves := make([]skill.EvolutionDirectoryMove, 0, len(moves))
	for _, move := range moves {
		durableMoves = append(durableMoves, skill.EvolutionDirectoryMove{OriginalPath: move.original, BackupPath: move.quarantine, HadPrevious: true})
	}
	record.SetDirectoryMoves(durableMoves)
	cleanupPaths := make([]string, 0, len(moves))
	for _, move := range moves {
		cleanupPaths = append(cleanupPaths, move.quarantine)
	}
	record.SetPostCommitCleanupPaths(cleanupPaths)
	record.FinalAuditKind = skill.KindFromEventName("skill:tui_skill_uninstalled")
	if err := skill.PersistEvolutionCompensation(record); err != nil {
		return fmt.Sprintf("保存卸载补偿记录失败: %v", err)
	}
	persistRecord := func() error { return skill.ReplaceEvolutionCompensation(record) }
	rollback := func(cause error) string {
		rollbackErr := skill.RestoreEvolutionCompensation(record, func(skills []corelib.NLSkillEntry) error {
			cfgRollback, loadErr := store.LoadConfig()
			if loadErr != nil {
				return loadErr
			}
			cfgRollback.NLSkills = skills
			if saveErr := store.SaveConfig(cfgRollback); saveErr != nil {
				return saveErr
			}
			app.appConfig = cfgRollback
			return nil
		}, nil)
		if rollbackErr != nil {
			record.LastError = rollbackErr.Error()
			record.TransactionState = "audit_pending"
			record.CleanupStatus = "pending"
			_ = skill.MarkEvolutionCompensationRollbackFailure(&record, rollbackErr)
			return fmt.Sprintf("%v；回滚失败，已进入人工复核队列: %v", cause, rollbackErr)
		}
		if clearErr := skill.ClearEvolutionCompensation(record.RequestID, record.Skill, record.Action); clearErr != nil {
			_ = skill.MarkEvolutionCompensationRollbackFailure(&record, clearErr)
			return fmt.Sprintf("%v；清理补偿记录失败: %v", cause, clearErr)
		}
		return fmt.Sprintf("%v；卸载已回滚", cause)
	}

	for i := range moves {
		if err := os.Rename(moves[i].original, moves[i].quarantine); err != nil {
			return rollback(fmt.Errorf("隔离 Skill 目录失败: %w", err))
		}
		moves[i].moved = true
		durableMoves[i].Moved = true
		durableMoves[i].Published = true
		record.SetDirectoryMoves(durableMoves)
		if err := persistRecord(); err != nil {
			return rollback(fmt.Errorf("保存目录隔离状态失败: %w", err))
		}
	}
	cfg.NLSkills = updatedSkills
	if err := store.SaveConfig(cfg); err != nil {
		return rollback(fmt.Errorf("保存配置失败: %w", err))
	}
	app.appConfig = cfg
	if err := skill.RecordEvolutionEventStrict("skill:tui_skill_uninstalled", map[string]string{
		"skill": name, "action": "tui_uninstall", "decision": "applied", "via": "tui",
		"request_id": requestID, "attempt": "1", "config_revision": "tui",
		"schema_version": "2", "evidence_mode": "none",
	}, "tui"); err != nil {
		return rollback(fmt.Errorf("卸载最终审计失败: %w", err))
	}
	record.TransactionState = "committed"
	record.CleanupStatus = "pending"
	if err := skill.ReplaceEvolutionCompensation(record); err != nil {
		return fmt.Sprintf("卸载已提交但提交状态无法持久化: %v", err)
	}
	if err := skill.CleanupCommittedEvolutionCompensation(record); err != nil {
		_ = skill.MarkEvolutionCompensationCleanupFailure(&record, err)
		return fmt.Sprintf("Skill 已卸载，但隔离目录清理待重试: %v", err)
	}
	if err := skill.ClearEvolutionCompensation(record.RequestID, record.Skill, record.Action); err != nil {
		_ = skill.MarkEvolutionCompensationCleanupFailure(&record, err)
		return fmt.Sprintf("Skill 已卸载，但补偿记录清理待重试: %v", err)
	}
	return fmt.Sprintf("Skill '%s' 已卸载（配置和目录已清理）", name)
}

// --- run ---

func skillRun(app *TUIApp, args map[string]interface{}) string {
	return skillRunDetailed(app, args).Output
}

type tuiSkillRunResult struct {
	Output   string
	OK       bool
	Captured map[string]string
}

func skillRunDetailed(app *TUIApp, args map[string]interface{}) tuiSkillRunResult {
	internalPipelineCall := skill.IsInternalPipelineRunArgs(args)
	name := sval(args, "name")
	if name == "" {
		return tuiSkillRunResult{Output: "缺少 name 参数"}
	}
	entry := findSkillEntry(app, name)
	if entry == nil {
		// Fuzzy match fallback.
		if similar, score := skill.FindSimilarSkill(name, 0.3); similar != nil {
			return tuiSkillRunResult{Output: fmt.Sprintf("Skill '%s' 不存在。你是否指的是 %q？(%.0f%% 匹配)", name, similar.Name, score*100)}
		}
		return tuiSkillRunResult{Output: fmt.Sprintf("Skill '%s' 不存在", name)}
	}
	// Status checks (aligned with GUI StartRun).
	if entry.Status == "needs_setup" {
		return tuiSkillRunResult{Output: fmt.Sprintf("Skill '%s' 需要设置。安装未完成（缺少依赖或文件）。请检查 Skill 目录并完成配置", name)}
	}
	if entry.Status == "disabled" {
		return tuiSkillRunResult{Output: fmt.Sprintf("Skill '%s' 已禁用", name)}
	}
	if entry.SkillDir != "" {
		if err := skill.HydrateRunMetadataFromDir(entry); err != nil {
			log.Printf("[skill-run-tui] hydrate skill metadata from %q failed: %v", entry.SkillDir, err)
		}
	}
	if skill.IsKnowledgeSkillType(entry.Type) || skill.IsInstructionOnlySkillType(entry.Type) {
		return tuiSkillRunResult{Output: skill.FormatNoExecutableStepsMessage(name, entry, skill.RunnerBackendTUI)}
	}
	skill.NormalizeSkillForRunner(entry)
	templateVars := normalizeTUIRunSkillVars(args)

	// Mechanism: For contractless skills (no declared params, no required_args,
	// no {{placeholders}}), fold LLM-provided args into the "input" carrier key.
	if skill.IsContractlessSkill(entry) {
		skill.FoldUnconsumedArgsToInput(templateVars, entry.Params)
	}

	if skill.IsPipelineSkill(entry) {
		// Pipeline path re-extracts args and injects workdir itself.
		result := skillRunPipelineDetailed(app, entry, args, templateVars)
		if !internalPipelineCall {
			updateTUISkillRunStatsForApp(app, name, entry, result.OK, result.Output, templateVars)
		}
		return result
	}

	extraEnv := extractTUIRunExtraEnv(args)
	// Bind third-party skill temp/downloads to the configured workbench dir
	// (same mechanism as GUI Skill Runner; no per-skill patches required).
	extraEnv = skill.InjectSkillWorkDirEnv(corelib.EffectiveWorkspaceDir(), extraEnv)
	if len(entry.Steps) == 0 {
		return tuiSkillRunResult{Output: skill.FormatNoExecutableStepsMessage(name, entry, skill.RunnerBackendTUI)}
	}

	if len(entry.RequiredCredentialFiles) > 0 {
		missing := remote.ValidateCredentialFiles(entry.RequiredCredentialFiles)
		if len(missing) > 0 {
			log.Printf("[skill-run-tui] credential pre-check: %d missing credential file(s)", len(missing))
			return tuiSkillRunResult{Output: fmt.Sprintf("Skill '%s' needs setup: missing credential file(s): %s. Please create the required credential files before running this skill",
				name, strings.Join(missing, ", "))}
		}
	}

	// Windows 8.3 short path normalization — must happen before requirement
	// checks so that NpmChecker/NpmFixer get the resolved long path.
	if runtime.GOOS == "windows" && entry.SkillDir != "" {
		if resolved, err := filepath.EvalSymlinks(entry.SkillDir); err == nil {
			entry.SkillDir = resolved
		}
	}
	inferenceArgs := args
	if input := strings.TrimSpace(templateVars["input"]); input != "" {
		inferenceArgs = cloneTUIRunArgs(args)
		if strings.TrimSpace(fmt.Sprintf("%v", inferenceArgs["user_prompt"])) == "" {
			inferenceArgs["user_prompt"] = input
		}
		inferenceArgs["_skill_infer_natural_prompt"] = true
	}
	applyTUIRunInputInference(entry, templateVars, inferenceArgs)

	prep, prepErr := skill.PrepareRunnerExecution(entry, templateVars, args, extraEnv, skill.RunnerBackendTUI)
	if prepErr != nil {
		return tuiSkillRunResult{Output: prepErr.Error()}
	}
	selectedSteps := prep.SelectedSteps
	skillParams := prep.Params
	warnings := prep.Warnings
	fileWarnings := prep.FileWarnings
	for _, v := range prep.RequirementWarnings {
		log.Printf("[skill-run-tui] requirement warning for %q: %s", name, v.Message)
	}
	for _, warning := range fileWarnings {
		log.Printf("[skill-run-tui] file warning for %q: %s", name, warning)
	}

	// ── Step execution with variable capture ──
	vars := make(map[string]string)
	for k, v := range templateVars {
		vars[k] = v
	}

	var results []string
	if warningOutput := skill.PrefixOutputWithWarnings("", warnings); warningOutput != "" {
		results = append(results, warningOutput)
	}
	ok := true
	// Extract caller-provided context from args (allows agent handler to pass
	// a cancellable context). Defaults to context.Background() for CLI/test callers.
	baseCtx := context.Background()
	if ctxVal, hasCtx := args["_ctx"]; hasCtx {
		if typed, ok := ctxVal.(context.Context); ok && typed != nil {
			baseCtx = typed
		}
	}
	execCtx := baseCtx
	execCancel := func() {}
	if entry.GlobalTimeout > 0 {
		execCtx, execCancel = context.WithTimeout(baseCtx, time.Duration(entry.GlobalTimeout)*time.Second)
	}
	defer execCancel()
	// Compute the shared Python runtime extra env once — it doesn't change between
	// steps (same entry.RequiresPython, same dataDir, same system PATH).
	runtimeExtraEnv := skill.SharedPythonRuntimeExtraEnvWithDataDir(commands.ResolveDataDir(), entry, os.Environ())
	for i, step := range entry.Steps {
		// Early exit if context was cancelled between steps.
		if execCtx.Err() != nil {
			results = append(results, fmt.Sprintf("[Step %d/%d] cancelled", i+1, len(entry.Steps)))
			ok = false
			break
		}
		if len(selectedSteps) > 0 {
			if step.Label == "" || !skill.StepLabelSelected(step.Label, selectedSteps) {
				results = append(results, fmt.Sprintf("[Step %d/%d] skipped (not selected)", i+1, len(entry.Steps)))
				continue
			}
		}
		// Conditional execution (when field).
		if step.When != "" {
			if !skill.EvaluateStepWhen(step.When, vars) {
				results = append(results, fmt.Sprintf("[Step %d/%d] skipped (when=%q)", i+1, len(entry.Steps), step.When))
				continue
			}
		}

		// Resolve step: parameter binding + template substitution + CLI args + working_dir.
		// Uses the shared corelib/skill.ResolveStep for full parameter contract support.
		step = withTUISkillPreferredShell(step, entry.PreferredShell)
		resolveResult, resolveErr := skill.ResolveStep(step, vars, entry.SkillDir, skillParams, quoteTUIRunValueForStep(step))
		if resolveErr != nil {
			results = append(results, fmt.Sprintf("[Step %d/%d] ERR %s", i+1, len(entry.Steps), resolveErr.Error()))
			ok = false
			if step.OnError != "continue" {
				break
			}
			continue
		}
		step = resolveResult.Step
		stepExtraEnv := skill.MergeRuntimeExtraEnv(extraEnv, runtimeExtraEnv)
		step = skill.PrepareResolvedStepEnv(step, entry.RequiredEnv, stepExtraEnv)

		out, err := execStepWithContext(execCtx, step, entry.SkillDir)
		if len(step.Capture) > 0 && out != "" {
			captured := skill.CaptureOutputVariables(out, step.Capture)
			for k, v := range captured {
				vars[k] = v
				log.Printf("[skill-run-tui] captured %s=%q from step %d", k, v, i+1)
			}
		}

		if err != nil {
			// Classify the error for actionable feedback.
			exitCode := 0
			if exitErr, ok := err.(*exec.ExitError); ok {
				exitCode = exitErr.ExitCode()
			}
			ce := skill.ClassifyStepError(exitCode, out, err.Error(), sval(step.Params, "command"))
			errMsg := fmt.Sprintf("[Step %d/%d] ERR %s", i+1, len(entry.Steps), ce.UserMessage)
			if ce.ActionHint != "" {
				errMsg += "\n  " + ce.ActionHint
			}
			results = append(results, errMsg+"\n"+out)
			ok = false
			if step.OnError != "continue" {
				break
			}
		} else {
			if len(out) > 500 {
				out = out[:500] + "..."
			}
			results = append(results, fmt.Sprintf("[Step %d/%d] OK\n%s", i+1, len(entry.Steps), out))
		}
	}

	if !internalPipelineCall {
		lastError := ""
		if len(results) > 0 {
			lastError = results[len(results)-1]
		}
		updateTUISkillRunStatsForApp(app, name, entry, ok, lastError, vars)
	}

	var b strings.Builder
	for _, r := range results {
		b.WriteString(r + "\n")
	}
	if ok {
		b.WriteString("执行完成")
	} else {
		b.WriteString("执行失败")
	}
	return tuiSkillRunResult{Output: b.String(), OK: ok, Captured: cloneTUIStringMap(vars)}
}

func cloneTUIStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func updateTUISkillRunStats(name string, entry *corelib.NLSkillEntry, ok bool, lastError string) {
	updateTUISkillRunStatsForApp(nil, name, entry, ok, lastError, nil)
}

func updateTUISkillRunStatsForApp(app *TUIApp, name string, entry *corelib.NLSkillEntry, ok bool, lastError string, runArgs map[string]string) {
	if entry == nil {
		return
	}
	entry.UsageCount++
	entry.LastUsedAt = time.Now().Format(time.RFC3339)
	if ok {
		entry.SuccessCount++
		entry.LastError = ""
	} else {
		entry.FailureCount++
		entry.LastError = formatTUISkillRunLastError(lastError)
	}
	// persistStats also records usage experience.
	persistStats(name, entry)
	// Prefer EvolutionPipeline for self-repair scheduling when TUIApp is available.
	if app != nil {
		app.notifySkillEvolution(entry, ok, runArgs)
	}
}

func formatTUISkillRunLastError(lastError string) string {
	lastError = strings.TrimSpace(lastError)
	if lastError == "" {
		return ""
	}
	if strings.Contains(lastError, "[class:") {
		return skill.TruncateFormattedErrorForStorage(lastError, 500)
	}
	ce := skill.ClassifyStepError(0, "", lastError, "")
	formatted := skill.FormatErrorForLLM(ce)
	return skill.TruncateFormattedErrorForStorage(formatted, 500)
}

func skillStatus(args map[string]interface{}) string {
	runID := sval(args, "run_id")
	if runID == "" {
		return "缺少 run_id 参数"
	}
	return fmt.Sprintf("TUI 模式下 Skill 同步执行，run_id '%s' 的结果已在 run 返回值中。", runID)
}

func skillRunPipeline(app *TUIApp, entry *corelib.NLSkillEntry, args map[string]interface{}, vars map[string]string) string {
	return skillRunPipelineDetailed(app, entry, args, vars).Output
}

func skillRunPipelineDetailed(app *TUIApp, entry *corelib.NLSkillEntry, args map[string]interface{}, vars map[string]string) tuiSkillRunResult {
	if entry == nil {
		return tuiSkillRunResult{Output: "skill entry is nil"}
	}
	if vars == nil {
		vars = map[string]string{}
	}
	extraEnv := extractTUIRunExtraEnv(args)
	extraEnv = skill.InjectSkillWorkDirEnv(corelib.EffectiveWorkspaceDir(), extraEnv)
	prep, err := skill.PreparePipelineRunnerExecution(entry, vars, args, extraEnv, skill.RunnerBackendTUI)
	if err != nil {
		return tuiSkillRunResult{Output: err.Error()}
	}
	for _, warning := range prep.RequirementWarnings {
		log.Printf("[skill-run-tui] pipeline requirement warning for %q: %s", entry.Name, warning.Message)
	}
	pipelineArgs := skill.WithPipelineRunStack(args, entry.Name)
	runCtx := context.Background()
	cancel := func() {}
	if entry.GlobalTimeout > 0 {
		runCtx, cancel = context.WithTimeout(runCtx, time.Duration(entry.GlobalTimeout)*time.Second)
	}
	defer cancel()
	runner := &skill.PipelineRunner{Executor: tuiSkillPipelineExecutor{app: app, baseArgs: pipelineArgs}}
	result, err := runner.Run(runCtx, entry.Pipeline, vars)
	output := skill.PrefixOutputWithWarnings(skill.FormatPipelineResult(result), prep.Warnings)
	if err != nil {
		if strings.TrimSpace(output) == "" || output == "Pipeline status: unknown\n" {
			output = err.Error()
		} else if !strings.Contains(output, err.Error()) {
			output = strings.TrimRight(output, "\n") + "\n" + err.Error()
		}
		return tuiSkillRunResult{Output: output, Captured: pipelineCapturedVars(result)}
	}
	return tuiSkillRunResult{Output: output, OK: result != nil && result.Status == "completed", Captured: pipelineCapturedVars(result)}
}

func pipelineCapturedVars(result *skill.PipelineResult) map[string]string {
	if result == nil || len(result.Vars) == 0 {
		return nil
	}
	return cloneTUIStringMap(result.Vars)
}

type tuiSkillPipelineExecutor struct {
	app      *TUIApp
	baseArgs map[string]interface{}
}

func (e tuiSkillPipelineExecutor) RunSubSkill(ctx context.Context, skillName string, params map[string]string) (map[string]string, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	args := skill.BuildPipelineSubSkillRunArgs(e.baseArgs, params)
	args["name"] = skillName
	args["_ctx"] = ctx // Propagate parent context for cancellation support.
	result := skillRunDetailed(e.app, args)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, result.Output, ctxErr
	}
	captured := cloneTUIStringMap(result.Captured)
	if captured == nil {
		captured = map[string]string{}
	}
	if strings.TrimSpace(result.Output) != "" {
		captured["output"] = result.Output
	}
	if !result.OK {
		return captured, result.Output, fmt.Errorf("%s", result.Output)
	}
	return captured, result.Output, nil
}

// --- helpers ---

func normalizeTUIRunSkillVars(args map[string]interface{}) map[string]string {
	return skill.NormalizeRunVars(args)
}

func cloneTUIRunArgs(args map[string]interface{}) map[string]interface{} {
	if args == nil {
		return map[string]interface{}{}
	}
	clone := make(map[string]interface{}, len(args)+2)
	for key, value := range args {
		clone[key] = value
	}
	return clone
}

func extractTUIRunExtraEnv(args map[string]interface{}) map[string]string {
	return skill.ExtractRunExtraEnvFromArgs(args)
}

func mergeTUIExtraEnvParam(params map[string]interface{}, extraEnv map[string]string) {
	skill.MergeExtraEnvParam(params, extraEnv)
}

func collectTUISkillProvidedEnv(entry *corelib.NLSkillEntry) map[string]string {
	return skill.CollectSkillProvidedEnv(entry)
}

func applyTUIRunInputInference(entry *corelib.NLSkillEntry, vars map[string]string, args map[string]interface{}) {
	skill.ApplyRunInputInference(entry, vars, args)
}

func substVars(cmd string, sa map[string]interface{}, in, out string) string {
	for _, pair := range [][2]string{{"input", in}, {"output", out}} {
		if pair[1] != "" {
			cmd = strings.ReplaceAll(cmd, "{{"+pair[0]+"}}", pair[1])
			cmd = strings.ReplaceAll(cmd, "${"+pair[0]+"}", pair[1])
		}
	}
	for k, v := range sa {
		s := fmt.Sprintf("%v", v)
		cmd = strings.ReplaceAll(cmd, "{{"+k+"}}", s)
		cmd = strings.ReplaceAll(cmd, "${"+k+"}", s)
	}
	return cmd
}

func quoteTUIRunValueForShell(input string) string {
	return quoteTUIRunValueForPreferredShell(input, defaultTUIShellPreference())
}

func quoteTUIRunValueForStep(step corelib.NLSkillStep) func(string) string {
	preferred, _ := step.Params["preferred_shell"].(string)
	command, _ := step.Params["command"].(string)
	// Quote for the interpreter that will actually run the step. An empty
	// preferred_shell used to imply PowerShell here while exec used cmd.
	shell, _ := skill.ResolveStepShell(command, preferred, runtime.GOOS)
	return func(input string) string {
		return skill.QuoteForShellPreference(input, shell)
	}
}

func quoteTUIRunValueForPreferredShell(input, preferredShell string) string {
	preferredShell = normalizeTUIShellPreference(preferredShell)
	return skill.QuoteForShellPreference(input, preferredShell)
}

func normalizeTUIShellPreference(preferredShell string) string {
	preferredShell = strings.ToLower(strings.TrimSpace(preferredShell))
	switch preferredShell {
	case "cmd", "cmd.exe", "windows", "win_cmd":
		return "cmd"
	case "powershell", "pwsh", "ps", "ps1":
		return "powershell"
	case "bash", "sh", "zsh":
		return "bash"
	default:
		return defaultTUIShellPreference()
	}
}

func defaultTUIShellPreference() string {
	if runtime.GOOS == "windows" {
		return "powershell"
	}
	return "bash"
}

func withTUISkillPreferredShell(step corelib.NLSkillStep, preferredShell string) corelib.NLSkillStep {
	preferredShell = strings.TrimSpace(preferredShell)
	if preferredShell == "" {
		return step
	}
	if step.Params == nil {
		step.Params = map[string]interface{}{}
	} else {
		cp := make(map[string]interface{}, len(step.Params)+1)
		for k, v := range step.Params {
			cp[k] = v
		}
		step.Params = cp
	}
	if _, exists := step.Params["preferred_shell"]; !exists {
		step.Params["preferred_shell"] = preferredShell
	}
	return step
}

func execStep(step corelib.NLSkillStep, dir string) (string, error) {
	return execStepWithContext(context.Background(), step, dir)
}

func execStepWithContext(parentCtx context.Context, step corelib.NLSkillStep, dir string) (string, error) {
	if err := skill.EnsureStepActionSupported(skill.RunnerBackendTUI, step.Action); err != nil {
		return "", err
	}
	step.Action = skill.NormalizeStepActionName(step.Action)
	cmd, _ := step.Params["command"].(string)
	if strings.TrimSpace(cmd) == "" {
		return "", fmt.Errorf("bash step missing command parameter")
	}
	// Map bare pip/pip3 commands to python -m pip when pip.exe is not on PATH.
	cmd = skill.MapBarePipToModule(cmd)
	timeout := skill.RunnerStepTimeoutSeconds(step.Params, corelib.DefaultAgentTimeoutSec, corelib.MaxAgentTimeoutSec)
	wd, _ := step.Params["working_dir"].(string)
	if wd == "" {
		wd = dir
	}
	ctx, cancel := context.WithTimeout(parentCtx, time.Duration(timeout)*time.Second)
	defer cancel()
	var sh string
	var sa []string
	if runtime.GOOS == "windows" {
		resolved, _ := skill.ResolveStepShell(cmd, sval(step.Params, "preferred_shell"), runtime.GOOS)
		switch resolved {
		case skill.StepShellBash:
			var err error
			sh, err = exec.LookPath("bash.exe")
			if err != nil {
				sh, err = exec.LookPath("sh.exe")
			}
			if err != nil {
				return "", fmt.Errorf("bash shell not found for TUI skill step; install Git for Windows or set preferred_shell: powershell")
			}
			sa = []string{"-lc", cmd}
		case skill.StepShellCmd:
			sh = os.Getenv("ComSpec")
			if sh == "" {
				sh = "cmd.exe"
			}
			sa = []string{"/d", "/s", "/c", cmd}
		default:
			psPath, psErr := coretool.ResolveWindowsPowerShell()
			if psErr != nil {
				return "", fmt.Errorf("PowerShell not found for TUI skill step: %w", psErr)
			}
			sh, sa = psPath, []string{"-NoProfile", "-NonInteractive", "-Command", cmd}
		}
	} else {
		sh, sa = "bash", []string{"-c", cmd}
	}
	c := exec.CommandContext(ctx, sh, sa...)
	if wd != "" {
		c.Dir = wd
	}
	c.Env = skill.BuildCommandEnv(tuiBaseCommandEnv(), step.Params)
	var so, se bytes.Buffer
	c.Stdout, c.Stderr = &so, &se
	err := c.Run()
	var b strings.Builder
	if so.Len() > 0 {
		out := so.String()
		if len(out) > 8192 {
			out = out[:8192] + "\n...(truncated)"
		}
		b.WriteString(out)
	}
	if se.Len() > 0 {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		errOut := se.String()
		if len(errOut) > 4096 {
			errOut = errOut[:4096] + "\n...(truncated)"
		}
		b.WriteString("[stderr] " + errOut)
	}
	return b.String(), err
}

func tuiBaseCommandEnv() []string {
	return tuiBaseCommandEnvFrom(os.Environ())
}

func tuiBaseCommandEnvFrom(base []string) []string {
	return coretool.AppendUTF8Env(base)
}

func persistStats(name string, e *corelib.NLSkillEntry) {
	if e == nil {
		return
	}
	// Runtime overlays are still registry writes. Serialize the read-modify-
	// write with install/uninstall/patch so a completed run cannot be lost when
	// an install commits a full NLSkills snapshot concurrently.
	tuiSkillMutationMu.Lock()
	defer tuiSkillMutationMu.Unlock()
	store := commands.NewFileConfigStore(commands.ResolveDataDir())
	cfg, err := store.LoadConfig()
	if err != nil {
		return
	}
	found := false
	for j := range cfg.NLSkills {
		if cfg.NLSkills[j].MatchesName(name) {
			cfg.NLSkills[j].UsageCount = e.UsageCount
			cfg.NLSkills[j].SuccessCount = e.SuccessCount
			cfg.NLSkills[j].FailureCount = e.FailureCount
			cfg.NLSkills[j].LastUsedAt = e.LastUsedAt
			cfg.NLSkills[j].LastError = e.LastError
			found = true
			break
		}
	}
	if !found && strings.EqualFold(strings.TrimSpace(e.Source), "file") && strings.TrimSpace(e.SkillDir) != "" {
		cfg.NLSkills = append(cfg.NLSkills, tuiPersistableMaintenanceSkills([]corelib.NLSkillEntry{*e})...)
	}
	_ = store.SaveConfig(cfg)
	recordTUISkillUsageExperience(e, okFromSkillLastError(e))
}

func okFromSkillLastError(e *corelib.NLSkillEntry) bool {
	return e != nil && strings.TrimSpace(e.LastError) == ""
}

func recordTUISkillUsageExperience(entry *corelib.NLSkillEntry, success bool) {
	if entry == nil {
		return
	}
	trackerPath := coretool.DefaultUsageTrackerPath()
	if trackerPath == "" {
		return
	}
	tracker, err := coretool.NewUsageTracker(trackerPath)
	if err != nil {
		log.Printf("[skill-run-tui] usage tracker unavailable: %v", err)
		return
	}
	tokens := bm25.Tokenize(strings.TrimSpace(entry.Name + " " + entry.Description + " " + strings.Join(entry.Triggers, " ")))
	if len(tokens) > 5 {
		tokens = tokens[:5]
	}
	finalOutcome := "completed"
	errorClass := ""
	if !success {
		finalOutcome = "failed"
		errorClass = skill.ExtractErrorClass(entry.LastError)
	}
	followUp := skill.SkillExecutionFollowUp(success, errorClass)
	tracker.RecordExperience(coretool.ToolExperience{
		ToolName:     "skill:" + entry.Name,
		QueryTokens:  tokens,
		Success:      success,
		FollowUp:     followUp,
		TaskType:     "skill_execution",
		ErrorClass:   errorClass,
		FinalOutcome: finalOutcome,
	})

	// Invalidate manage_skill outcome records when a qualifying error class
	// indicates the skill environment is broken (config, dependencies, setup).
	// This ensures the router does not continue recommending manage_skill based
	// on stale success data from before the breakage occurred.
	if skill.ShouldInvalidateManageSkillOutcomes(errorClass) {
		tracker.InvalidateOutcomes("manage_skill",
			fmt.Sprintf("%s: %s", errorClass, entry.Name))
	}
}

// --- upload ---

type tuiUploadStatusFile struct {
	SubmissionID string `json:"submission_id"`
	UploadedAt   string `json:"uploaded_at"`
}

// persistTUIUploadReceipt writes the local post-submit receipt atomically. A
// remote acceptance cannot be rolled back, so callers must surface any local
// persistence or audit failure explicitly instead of reporting a clean upload.
func persistTUIUploadReceipt(entry *corelib.NLSkillEntry, submissionID string) error {
	if entry == nil || strings.TrimSpace(entry.SkillDir) == "" {
		return fmt.Errorf("Skill 目录不存在")
	}
	status := tuiUploadStatusFile{SubmissionID: strings.TrimSpace(submissionID), UploadedAt: time.Now().UTC().Format(time.RFC3339)}
	data, err := json.MarshalIndent(status, "", "  ")
	if err != nil {
		return err
	}
	tuiSkillMutationMu.Lock()
	defer tuiSkillMutationMu.Unlock()
	if info, statErr := os.Lstat(entry.SkillDir); statErr != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		if statErr != nil {
			return fmt.Errorf("Skill 目录不可用: %w", statErr)
		}
		return fmt.Errorf("Skill 目录不是普通目录")
	}
	return fileutil.AtomicWriteFile(filepath.Join(entry.SkillDir, "upload_status.json"), append(data, '\n'), 0o644)
}

// skillUpload packages a local skill and uploads it to SkillMarket.
// Reuses the same HTTP API as tui/commands/skillmarket.go smSubmit,
// but operates on a skill name (not a pre-built zip path).
func skillUpload(app *TUIApp, args map[string]interface{}) string {
	name := sval(args, "name")
	if name == "" {
		return "缺少 name 参数（要上传的 Skill 名称）"
	}

	// Resolve skill entry.
	entry := findSkillEntry(app, name)
	if entry == nil {
		return fmt.Sprintf("未找到 Skill「%s」", name)
	}
	if entry.SkillDir == "" {
		return fmt.Sprintf("Skill「%s」没有关联的目录，无法打包上传", name)
	}
	if err := ensureTUISkillCompensationAdmission(name); err != nil {
		return fmt.Sprintf("上传被阻止：%v", err)
	}

	// Pre-upload portability gate (shared with GUI): auto-fix safe absolute
	// paths in place, then block when machine-specific paths or missing
	// bundled files remain. Skipped when force=true.
	force := false
	if v, ok := args["force"]; ok {
		switch val := v.(type) {
		case bool:
			force = val
		case string:
			force = strings.EqualFold(val, "true")
		}
	}
	var uploadTx *tuiDirectoryTransaction
	uploadDir := entry.SkillDir
	remoteAccepted := false
	var rollbackPreflight func(string) string
	rollbackPreflight = func(message string) string {
		if uploadTx == nil {
			return message
		}
		if remoteAccepted {
			return message + "；远端已接受，保留本地事务待人工复核"
		}
		tuiSkillMutationMu.Lock()
		defer tuiSkillMutationMu.Unlock()
		if err := uploadTx.rollback(fmt.Errorf("%s", message)); err != nil {
			return err.Error()
		}
		uploadTx = nil
		return message + "；已回滚上传前预检写盘"
	}
	if !force {
		tuiSkillMutationMu.Lock()
		uploadTx, txErr := beginTUIDirectoryTransaction(name, entry.SkillDir, "tui_upload", skill.KindFromEventName("skill:tui_skill_uploaded"))
		if txErr != nil {
			if uploadTx != nil {
				txErr = uploadTx.rollback(txErr)
			}
			tuiSkillMutationMu.Unlock()
			return fmt.Sprintf("上传前 durable 事务准备失败: %s", txErr.Error())
		}
		uploadDir = uploadTx.skillDir
		result, prepErr := skill.PrepareSkillForUpload(uploadDir)
		if prepErr != nil {
			message := prepErr.Error()
			if rollbackErr := uploadTx.rollback(fmt.Errorf("%s", message)); rollbackErr != nil {
				message = rollbackErr.Error()
			}
			uploadTx = nil
			tuiSkillMutationMu.Unlock()
			return fmt.Sprintf("上传前可移植性检查失败: %s", message)
		}
		if !result.Portable() {
			message := skill.FormatUploadPreflight(result)
			if rollbackErr := uploadTx.rollback(fmt.Errorf("%s", message)); rollbackErr != nil {
				message = rollbackErr.Error()
			}
			uploadTx = nil
			tuiSkillMutationMu.Unlock()
			return message
		}

		// Quality gate: consistent with GUI's toolUploadSkill checks.
		// Require at least 2 uses and at least 1 success before allowing upload.
		if entry.UsageCount < 2 {
			message := fmt.Sprintf("Skill「%s」尚未经过充分测试（使用 %d 次）。建议先执行几次确认可用后再上传。如需强制上传，请传入 force=true", name, entry.UsageCount)
			if rollbackErr := uploadTx.rollback(fmt.Errorf("%s", message)); rollbackErr != nil {
				message = rollbackErr.Error()
			}
			uploadTx = nil
			tuiSkillMutationMu.Unlock()
			return message
		}
		if entry.SuccessCount == 0 {
			message := fmt.Sprintf("Skill「%s」从未成功执行过（使用 %d 次，成功 0 次）。建议先修复后再上传。如需强制上传，请传入 force=true", name, entry.UsageCount)
			if rollbackErr := uploadTx.rollback(fmt.Errorf("%s", message)); rollbackErr != nil {
				message = rollbackErr.Error()
			}
			uploadTx = nil
			tuiSkillMutationMu.Unlock()
			return message
		}
		// The local preflight is now a committed, independently recoverable
		// mutation. Keep its queue row pending while the remote request runs;
		// other TUI writers will fail closed on this Skill until the request has a
		// durable remote receipt and final audit.
		tuiSkillMutationMu.Unlock()
	}

	// Resolve email.
	email := strings.TrimSpace(app.appConfig.RemoteEmail)
	if email == "" {
		if rollbackPreflight != nil {
			return rollbackPreflight("未配置 remote_email，无法上传到 SkillMarket。请先在配置中设置邮箱。")
		}
		return "未配置 remote_email，无法上传到 SkillMarket。请先在配置中设置邮箱。"
	}

	// Resolve auth token from config.
	authToken := strings.TrimSpace(app.appConfig.SkillMarketSessionToken)

	// Package skill directory into a zip.
	entryForPackage := *entry
	entryForPackage.SkillDir = uploadDir
	zipPath, err := packageSkillDirToZip(&entryForPackage)
	if err != nil {
		if rollbackPreflight != nil {
			return rollbackPreflight(fmt.Sprintf("打包失败: %s", err.Error()))
		}
		return fmt.Sprintf("打包失败: %s", err.Error())
	}
	defer os.Remove(zipPath)

	// Upload via HTTP multipart POST (same API as smSubmit).
	hubURL := commands.ResolveHubCenterWithFailover(app.appConfig, app.appConfig.SkillMarketBaseURL(remote.DefaultRemoteHubCenterURL), nil, nil)
	if strings.TrimSpace(hubURL) == "" {
		message := "上传失败: 未找到可用的公网 HubCenter 地址。请先运行 remote activate 或 remote set-hubcenter 后重试。"
		if rollbackPreflight != nil {
			return rollbackPreflight(message)
		}
		return message
	}
	submissionID, err := submitSkillZip(hubURL, zipPath, email, authToken)
	if err != nil {
		// If 401 and no token, provide login guidance
		errMsg := err.Error()
		if strings.Contains(errMsg, "401") && authToken == "" {
			message := fmt.Sprintf("上传失败: SkillMarket 要求认证。请先登录:\n"+
				"  maclaw-tui skillmarket login --email %s --password <密码>\n"+
				"  或使用邮件验证: maclaw-tui skillmarket lookup --email %s\n\n原始错误: %s",
				email, email, errMsg)
			if rollbackPreflight != nil {
				return rollbackPreflight(message)
			}
			return message
		}
		message := fmt.Sprintf("上传失败: %s", errMsg)
		if rollbackPreflight != nil {
			return rollbackPreflight(message)
		}
		return message
	}
	if uploadTx != nil {
		// The remote response is an irreversible boundary. Persist its receipt in
		// the compensation record before touching local receipt/audit files so a
		// crash cannot make startup recovery roll back a package already accepted
		// by SkillMarket.
		remoteAccepted = true
		tuiSkillMutationMu.Lock()
		markerErr := uploadTx.markExternalSubmission(submissionID)
		tuiSkillMutationMu.Unlock()
		if markerErr != nil {
			return fmt.Sprintf("Skill「%s」已提交到 SkillMarket（提交 ID: %s），但远端提交标记未持久化，请立即人工复核: %v", name, submissionID, markerErr)
		}
	}
	if err := persistTUIUploadReceipt(&entryForPackage, submissionID); err != nil {
		return fmt.Sprintf("Skill「%s」已提交到 SkillMarket（提交 ID: %s），但本地上传回执未持久化，请人工复核: %v", name, submissionID, err)
	}
	auditData := map[string]string{
		"skill": name, "action": "upload", "decision": "applied", "via": "tui",
		"submission_id": strings.TrimSpace(submissionID), "schema_version": "2", "evidence_mode": "none",
	}
	if uploadTx != nil {
		auditData["request_id"] = uploadTx.record.RequestID
		auditData["attempt"] = "1"
	}
	if err := skill.RecordEvolutionEventStrict("skill:tui_skill_uploaded", auditData, "tui"); err != nil {
		return fmt.Sprintf("Skill「%s」已提交且本地回执已保存（提交 ID: %s），但上传审计不可用，请人工复核: %v", name, submissionID, err)
	}
	if uploadTx != nil {
		tuiSkillMutationMu.Lock()
		cleanupErr := uploadTx.commit()
		tuiSkillMutationMu.Unlock()
		if cleanupErr != nil {
			return fmt.Sprintf("Skill「%s」已上传且审计完成（提交 ID: %s），但本地事务清理待处理，请人工复核: %v", name, submissionID, cleanupErr)
		}
		uploadTx = nil
	}

	return fmt.Sprintf("Skill「%s」已上传到 SkillMarket，提交 ID: %s\n使用 CLI `maclaw-tui skillmarket status %s` 查看审核状态。",
		name, submissionID, submissionID)
}

// packageSkillDirToZip creates a temporary zip of the skill directory.
func packageSkillDirToZip(entry *corelib.NLSkillEntry) (string, error) {
	tmpFile, err := os.CreateTemp("", "skill-upload-*.zip")
	if err != nil {
		return "", err
	}
	zipPath := tmpFile.Name()
	if closeErr := tmpFile.Close(); closeErr != nil {
		_ = os.Remove(zipPath)
		return "", closeErr
	}

	if err := zipDirectoryTUI(entry.SkillDir, zipPath); err != nil {
		os.Remove(zipPath)
		return "", err
	}
	return zipPath, nil
}

// zipDirectoryTUI packages srcDir into a zip file at zipPath.
func zipDirectoryTUI(srcDir, zipPath string) error {
	if strings.TrimSpace(srcDir) == "" || strings.TrimSpace(zipPath) == "" {
		return fmt.Errorf("zip source and destination are required")
	}
	rootInfo, rootErr := os.Lstat(srcDir)
	if rootErr != nil {
		return rootErr
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return fmt.Errorf("refusing to package non-directory Skill root")
	}
	outFile, err := os.Create(zipPath)
	if err != nil {
		return err
	}

	w := zip.NewWriter(outFile)

	walkErr := filepath.Walk(srcDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		// Skip hidden dirs like .git; .patches.json is fine to include.
		if info.IsDir() && strings.HasPrefix(info.Name(), ".") && info.Name() != "." {
			return filepath.SkipDir
		}
		if info.IsDir() {
			_, err := w.Create(rel + "/")
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("拒绝打包符号链接: %s", rel)
		}
		fw, err := w.Create(filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(fw, f)
		closeErr := f.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})

	// Close zip writer first (writes central directory), then the file.
	closeErr := w.Close()
	fileCloseErr := outFile.Close()

	if walkErr != nil {
		return walkErr
	}
	if closeErr != nil {
		return closeErr
	}
	return fileCloseErr
}

// submitSkillZip uploads a zip file to the SkillMarket submit API.
func submitSkillZip(hubURL, zipPath, email, authToken string) (string, error) {
	f, err := os.Open(zipPath)
	if err != nil {
		return "", fmt.Errorf("open zip: %w", err)
	}
	defer f.Close()

	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fw, err := w.CreateFormFile("zip", filepath.Base(zipPath))
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(fw, f); err != nil {
		return "", err
	}
	_ = w.WriteField("email", email)
	w.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hubURL+"/api/v1/skills/submit", &buf)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	if authToken != "" {
		req.Header.Set("Authorization", "Bearer "+authToken)
	}

	resp, err := (&http.Client{Timeout: 60 * time.Second}).Do(req)
	if err != nil {
		return "", fmt.Errorf("submit: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("submit failed (HTTP %d): %s", resp.StatusCode, string(body))
	}

	var result struct {
		SubmissionID string `json:"submission_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}
	return result.SubmissionID, nil
}

// --- validate ---

func skillValidate(app *TUIApp, args map[string]interface{}) string {
	name := sval(args, "name")
	if name == "" {
		return "缺少 name 参数（要验证的 Skill 名称）"
	}

	autoFix, _ := args["auto_fix"].(bool)

	// Resolve skill directory.
	skillDir := ""
	entry := findSkillEntry(app, name)
	if entry != nil {
		skillDir = entry.SkillDir
	}
	// Fallback: check PrimarySkillsDir/<name>.
	if skillDir == "" {
		if primaryDir, err := skill.PrimarySkillsDir(); err == nil {
			candidate := filepath.Join(primaryDir, name)
			if info, statErr := os.Stat(candidate); statErr == nil && info.IsDir() {
				skillDir = candidate
			}
		}
	}
	if skillDir == "" {
		return fmt.Sprintf("未找到 Skill「%s」。使用 manage_skill(action=\"list\") 查看已安装的 Skill。", name)
	}

	report, err := skill.ValidateSkillPortability(skillDir)
	if err != nil {
		return fmt.Sprintf("验证失败: %s", err.Error())
	}

	if !autoFix {
		return skill.FormatPortabilityReport(report)
	}

	// Auto-fix → re-validate. AutoFixPortability writes in place and can fail
	// after updating one file; retain an exact pre-image so TUI validation never
	// leaves a partially repaired Skill behind.
	if err := ensureTUISkillCompensationAdmission(name); err != nil {
		return fmt.Sprintf("自动修复被阻止：%v", err)
	}
	tuiSkillMutationMu.Lock()
	defer tuiSkillMutationMu.Unlock()
	// Move the original directory to a durable sibling backup before copying a
	// working tree back into place.  Unlike the old process-local temp snapshot,
	// this survives a TUI crash and is replayed by startup recovery.
	tx, txErr := beginTUIValidationTransaction(name, skillDir)
	if txErr != nil {
		if tx != nil {
			return fmt.Sprintf("自动修复事务准备失败: %s", tx.rollback(txErr).Error())
		}
		return fmt.Sprintf("自动修复前快照失败: %s\n\n%s", txErr.Error(), skill.FormatPortabilityReport(report))
	}
	skillDir = tx.skillDir
	requestID := tx.record.RequestID
	if err := skill.RecordEvolutionEventStrict("skill:tui_skill_validate_started", map[string]string{
		"skill": name, "action": "validate_auto_fix", "decision": "pending", "via": "tui",
		"request_id": requestID, "schema_version": "2", "evidence_mode": "none",
	}, "tui"); err != nil {
		return fmt.Sprintf("自动修复审计不可用: %v", tx.rollback(err))
	}
	changes, fixErr := skill.AutoFixPortability(skillDir)
	if fixErr != nil {
		return fmt.Sprintf("自动修复失败: %s\n\n%s", tx.rollback(fixErr), skill.FormatPortabilityReport(report))
	}

	finalReport, revalidateErr := skill.ValidateSkillPortability(skillDir)
	if revalidateErr != nil {
		return fmt.Sprintf("修复后重新验证失败: %s\n\n%s", tx.rollback(revalidateErr), skill.FormatPortabilityChanges(changes))
	}
	if err := skill.RecordEvolutionEventStrict("skill:tui_skill_validated", map[string]string{
		"skill": name, "action": "validate_auto_fix", "decision": "applied", "via": "tui",
		"request_id": requestID, "schema_version": "2", "evidence_mode": "none",
	}, "tui"); err != nil {
		return fmt.Sprintf("自动修复审计失败: %s", tx.rollback(err))
	}
	if err := tx.commit(); err != nil {
		return fmt.Sprintf("自动修复已审计但清理待处理: %s", err)
	}

	var b strings.Builder
	b.WriteString(skill.FormatPortabilityChanges(changes))
	b.WriteByte('\n')
	b.WriteString(skill.FormatPortabilityReport(finalReport))
	return b.String()
}

// --- patch ---

// tuiPatchRecord mirrors gui/im_tools_misc.go patchRecord.
type tuiPatchRecord struct {
	Timestamp string `json:"timestamp"`
	Find      string `json:"find"`
	Replace   string `json:"replace"`
	Reason    string `json:"reason,omitempty"`
}

func skillPatch(app *TUIApp, args map[string]interface{}) string {
	skillName := sval(args, "skill_name")
	if skillName == "" {
		return "缺少 skill_name 参数"
	}
	if err := ensureTUISkillCompensationAdmission(skillName); err != nil {
		return fmt.Sprintf("patch 被阻止：%v", err)
	}

	// Dispatch by mode: "text" (default) or "step" (structured).
	mode := sval(args, "mode")
	if mode == "" {
		mode = "text"
	}

	switch mode {
	case "step":
		return skillPatchStructured(app, skillName, args)
	case "text":
		return skillPatchText(app, skillName, args)
	default:
		return fmt.Sprintf("未知 patch mode: %q（支持: text/step）", mode)
	}
}

// skillPatchStructured performs a structured modification of a specific step field.
func skillPatchStructured(app *TUIApp, skillName string, args map[string]interface{}) string {
	entry := findSkillEntry(app, skillName)
	if entry == nil {
		return fmt.Sprintf("未找到 Skill「%s」", skillName)
	}
	if entry.SkillDir == "" {
		return fmt.Sprintf("Skill「%s」没有关联的目录，无法执行 patch", skillName)
	}

	defPath, defFormat := findSkillDefFile(entry.SkillDir)
	if defPath == "" || defFormat != "yaml" {
		return fmt.Sprintf("结构化 patch 仅支持 skill.yaml 格式（当前: %s）", defFormat)
	}

	content, err := os.ReadFile(defPath)
	if err != nil {
		return fmt.Sprintf("读取 Skill 定义文件失败: %s", err.Error())
	}

	var doc map[string]interface{}
	if err := yaml.Unmarshal(content, &doc); err != nil {
		return fmt.Sprintf("解析 skill.yaml 失败: %s", err.Error())
	}

	stepIdxRaw, ok := args["step_index"]
	if !ok {
		return "结构化 patch 缺少 step_index 参数"
	}
	stepIdx := 0
	switch v := stepIdxRaw.(type) {
	case float64:
		stepIdx = int(v)
	case int:
		stepIdx = v
	case string:
		fmt.Sscanf(v, "%d", &stepIdx)
	}

	field := sval(args, "field")
	if field == "" {
		return "结构化 patch 缺少 field 参数"
	}
	value := sval(args, "value")
	reason := sval(args, "reason")

	stepsRaw, ok := doc["steps"]
	if !ok {
		return "skill.yaml 中没有 steps 字段"
	}
	steps, ok := stepsRaw.([]interface{})
	if !ok {
		return "skill.yaml 中 steps 字段格式无效"
	}
	if stepIdx < 0 || stepIdx >= len(steps) {
		return fmt.Sprintf("step_index %d 超出范围（共 %d 个步骤）", stepIdx, len(steps))
	}
	step, ok := steps[stepIdx].(map[string]interface{})
	if !ok {
		return fmt.Sprintf("步骤 %d 格式无效", stepIdx)
	}

	paramsFields := map[string]bool{"command": true, "working_dir": true, "timeout": true}
	if paramsFields[field] {
		params, ok := step["params"].(map[string]interface{})
		if !ok {
			params = make(map[string]interface{})
			step["params"] = params
		}
		params[field] = value
	} else {
		step[field] = value
	}

	modified, err := yaml.Marshal(doc)
	if err != nil {
		return fmt.Sprintf("序列化 YAML 失败: %s", err.Error())
	}

	if validationErr := validateSkillContent(modified, defFormat); validationErr != "" {
		return fmt.Sprintf("patch 后的 skill 定义无效，已拒绝保存: %s", validationErr)
	}

	if err := commitTUIPatch(defPath, entry.SkillDir, entry.Name, content, modified, tuiPatchRecord{
		Timestamp: time.Now().Format(time.RFC3339),
		Find:      fmt.Sprintf("step[%d].%s", stepIdx, field),
		Replace:   value,
		Reason:    reason,
	}); err != nil {
		return fmt.Sprintf("保存 Skill 定义或 patch 审计失败: %s", err.Error())
	}

	log.Printf("[skill-patch-step] patched %s step %d field %s in %s", skillName, stepIdx, field, defPath)

	return fmt.Sprintf("Skill「%s」步骤 %d 的 %s 已修改为 %q", skillName, stepIdx, field, value)
}

// skillPatchText performs the original text-level find-and-replace patch.
func skillPatchText(app *TUIApp, skillName string, args map[string]interface{}) string {
	find := sval(args, "find")
	if find == "" {
		return "缺少 find 参数"
	}
	replaceVal, hasReplace := args["replace"]
	if !hasReplace {
		return "缺少 replace 参数"
	}
	replaceStr, _ := replaceVal.(string)
	reason := sval(args, "reason")

	entry := findSkillEntry(app, skillName)
	if entry == nil {
		return fmt.Sprintf("未找到 Skill「%s」", skillName)
	}
	if entry.SkillDir == "" {
		return fmt.Sprintf("Skill「%s」没有关联的目录，无法执行 patch", skillName)
	}

	defPath, defFormat := findSkillDefFile(entry.SkillDir)
	if defPath == "" {
		return fmt.Sprintf("在 Skill 目录中未找到 skill.yaml/skill.yml: %s", entry.SkillDir)
	}

	content, err := os.ReadFile(defPath)
	if err != nil {
		return fmt.Sprintf("读取 Skill 定义文件失败: %s", err.Error())
	}

	count := strings.Count(string(content), find)
	if count == 0 {
		return fmt.Sprintf("no match found: 在 Skill 定义文件中未找到「%s」", find)
	}
	if count > 1 {
		return fmt.Sprintf("ambiguous match: 找到 %d 处匹配「%s」，请提供更多上下文以精确定位", count, find)
	}

	modified := strings.Replace(string(content), find, replaceStr, 1)

	if validationErr := validateSkillContent([]byte(modified), defFormat); validationErr != "" {
		return fmt.Sprintf("patch 后的文件格式无效，已拒绝保存: %s", validationErr)
	}

	if err := commitTUIPatch(defPath, entry.SkillDir, entry.Name, content, []byte(modified), tuiPatchRecord{
		Timestamp: time.Now().Format(time.RFC3339),
		Find:      find,
		Replace:   replaceStr,
		Reason:    reason,
	}); err != nil {
		return fmt.Sprintf("保存 Skill 定义或 patch 审计失败: %s", err.Error())
	}

	log.Printf("[skill-patch] patched %s in %s", skillName, defPath)

	return fmt.Sprintf("Skill「%s」已成功 patch（替换了 1 处匹配）", skillName)
}

// --- history ---

func skillPatchHistory(app *TUIApp, args map[string]interface{}) string {
	skillName := sval(args, "skill_name")
	if skillName == "" {
		return "缺少 skill_name 参数"
	}

	entry := findSkillEntry(app, skillName)
	if entry == nil {
		return fmt.Sprintf("未找到 Skill「%s」", skillName)
	}
	if entry.SkillDir == "" {
		return fmt.Sprintf("Skill「%s」没有关联的目录", skillName)
	}

	patchesPath := filepath.Join(entry.SkillDir, ".patches.json")
	data, err := os.ReadFile(patchesPath)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Sprintf("Skill「%s」没有 patch 历史记录", skillName)
		}
		return fmt.Sprintf("读取 patch 历史失败: %s", err.Error())
	}

	var records []tuiPatchRecord
	if err := json.Unmarshal(data, &records); err != nil {
		return fmt.Sprintf("解析 patch 历史失败: %s", err.Error())
	}
	if len(records) == 0 {
		return fmt.Sprintf("Skill「%s」没有 patch 历史记录", skillName)
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("=== Skill「%s」Patch 历史（共 %d 条）===\n", skillName, len(records)))
	for i := len(records) - 1; i >= 0; i-- {
		r := records[i]
		b.WriteString(fmt.Sprintf("\n[%s]\n", r.Timestamp))
		b.WriteString(fmt.Sprintf("  find:    %s\n", r.Find))
		b.WriteString(fmt.Sprintf("  replace: %s\n", r.Replace))
		if r.Reason != "" {
			b.WriteString(fmt.Sprintf("  reason:  %s\n", r.Reason))
		}
	}
	return b.String()
}

// --- shared helpers for new actions ---

// findSkillEntry resolves a skill by name from config + scanned dirs.
func findSkillEntry(app *TUIApp, name string) *corelib.NLSkillEntry {
	for i := range app.appConfig.NLSkills {
		if app.appConfig.NLSkills[i].MatchesName(name) {
			return &app.appConfig.NLSkills[i]
		}
	}
	for _, s := range skill.ScanAllSkillDirs() {
		if s.MatchesName(name) {
			cp := s
			return &cp
		}
	}
	return nil
}

// findSkillDefFile locates YAML skill definitions in a skill directory.
func findSkillDefFile(skillDir string) (string, string) {
	for _, name := range []string{"skill.yaml", "skill.yml"} {
		yamlPath := filepath.Join(skillDir, name)
		if _, err := os.Stat(yamlPath); err == nil {
			return yamlPath, "yaml"
		}
	}
	return "", ""
}

// validateSkillContent checks YAML validity.
func validateSkillContent(data []byte, format string) string {
	switch format {
	case "yaml":
		if _, err := skill.ParseSkillDefinitionFile(data, format); err != nil {
			return fmt.Sprintf("skill.yaml 验证失败: %s", err.Error())
		}
	default:
		return fmt.Sprintf("未知文件格式: %s", format)
	}
	return ""
}

// commitTUIPatch publishes the definition and its patch history as one
// compare-and-swap boundary.  If history persistence fails, the definition is
// restored before returning an error; callers therefore never report a patch
// as successful when its audit trail is missing or corrupt.
func commitTUIPatch(defPath, skillDir, expectedName string, original, modified []byte, record tuiPatchRecord) error {
	if strings.TrimSpace(defPath) == "" || !filepath.IsAbs(defPath) {
		return fmt.Errorf("skill definition path must be absolute")
	}
	if strings.TrimSpace(skillDir) == "" || !filepath.IsAbs(skillDir) {
		return fmt.Errorf("skill directory path must be absolute")
	}
	if info, err := os.Lstat(skillDir); err != nil {
		return fmt.Errorf("inspect skill directory: %w", err)
	} else if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("refusing to patch non-directory Skill root")
	}
	if info, err := os.Lstat(defPath); err != nil {
		return fmt.Errorf("inspect skill definition: %w", err)
	} else if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to patch symlink or non-regular definition")
	}
	parsed, err := skill.ParseSkillDefinitionFile(modified, "yaml")
	if err != nil {
		return fmt.Errorf("patch definition is invalid: %w", err)
	}
	if strings.TrimSpace(parsed.Name) == "" || !strings.EqualFold(strings.TrimSpace(parsed.Name), strings.TrimSpace(expectedName)) {
		return fmt.Errorf("patch changes skill identity from %q to %q", expectedName, parsed.Name)
	}
	tuiSkillMutationMu.Lock()
	defer tuiSkillMutationMu.Unlock()
	current, err := os.ReadFile(defPath)
	if err != nil {
		return fmt.Errorf("read current definition: %w", err)
	}
	if !bytes.Equal(current, original) {
		return fmt.Errorf("skill definition changed concurrently; patch was not applied")
	}
	patchesPath := filepath.Join(skillDir, ".patches.json")
	patchBefore, patchExists, err := readTUIPatchHistory(patchesPath)
	if err != nil {
		return err
	}
	if err := fileutil.AtomicWriteFile(defPath, modified, 0644); err != nil {
		return fmt.Errorf("保存 Skill 定义文件失败: %w", err)
	}
	if err := appendTUIPatchRecord(skillDir, record); err != nil {
		// Best effort restoration keeps the operation fail-closed.  Include both
		// errors so an operator can see when manual recovery is required.
		restoreErr := fileutil.AtomicWriteFile(defPath, original, 0644)
		if patchExists {
			if err2 := fileutil.AtomicWriteFile(patchesPath, patchBefore, 0644); restoreErr == nil {
				restoreErr = err2
			}
		} else if err2 := os.Remove(patchesPath); err2 != nil && !os.IsNotExist(err2) && restoreErr == nil {
			restoreErr = err2
		}
		if restoreErr != nil {
			return fmt.Errorf("patch audit failed: %w; rollback failed: %v", err, restoreErr)
		}
		return fmt.Errorf("patch audit failed; definition rolled back: %w", err)
	}
	return nil
}

func readTUIPatchHistory(path string) ([]byte, bool, error) {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, false, fmt.Errorf("拒绝读取 symlink 或非普通 patch history")
		}
	} else if !os.IsNotExist(err) {
		return nil, false, fmt.Errorf("读取 patch 历史失败: %w", err)
	}
	data, err := os.ReadFile(path)
	if err == nil {
		var records []tuiPatchRecord
		if jsonErr := json.Unmarshal(data, &records); jsonErr != nil {
			return nil, false, fmt.Errorf("解析 patch 历史失败: %w", jsonErr)
		}
		return data, true, nil
	}
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	return nil, false, fmt.Errorf("读取 patch 历史失败: %w", err)
}

// appendTUIPatchRecord appends a patch record to .patches.json audit trail.
func appendTUIPatchRecord(skillDir string, record tuiPatchRecord) error {
	patchesPath := filepath.Join(skillDir, ".patches.json")
	if info, err := os.Lstat(patchesPath); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("拒绝写入 symlink 或非普通 patch history")
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("读取 patch 历史失败: %w", err)
	}

	var records []tuiPatchRecord
	if data, err := os.ReadFile(patchesPath); err == nil {
		if jsonErr := json.Unmarshal(data, &records); jsonErr != nil {
			return fmt.Errorf("解析 patch 历史失败: %w", jsonErr)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("读取 patch 历史失败: %w", err)
	}

	records = append(records, record)

	data, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal patch records: %w", err)
	}

	return fileutil.AtomicWriteFile(patchesPath, data, 0644)
}
