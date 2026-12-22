package commands

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"math"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/clientsecurity"
	cskill "github.com/RapidAI/CodeClaw/corelib/skill"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

// RunNLSkill 执行 nlskill 子命令（NL 技能管理）。
func RunNLSkill(args []string) error {
	if len(args) == 0 {
		return NewUsageError("usage: maclaw-tui nlskill <list|add|remove|enable|disable|execute|evolution>; evolution: status|enable|disable [--persist]")
	}
	switch args[0] {
	case "list":
		return nlskillList(args[1:])
	case "add":
		return nlskillAdd(args[1:])
	case "remove":
		return nlskillRemove(args[1:])
	case "enable":
		return nlskillToggle(args[1:], "active")
	case "disable":
		return nlskillToggle(args[1:], "disabled")
	case "execute":
		return nlskillExecute(args[1:])
	case "evolution":
		return nlskillEvolution(args[1:])
	default:
		return NewUsageError("unknown nlskill action: %s", args[0])
	}
}

// nlskillEvolution controls/diagnoses background skill self-repair & optimize.
//
//	nlskill evolution status
//	nlskill evolution disable           # session-only (this process)
//	nlskill evolution disable --persist # session + config skill_evolution_enabled=false
//	nlskill evolution enable
//	nlskill evolution enable --persist  # session + config skill_evolution_enabled=true
func nlskillEvolution(args []string) error {
	if len(args) == 0 {
		return NewUsageError("usage: nlskill evolution <status|enable|disable> [--persist]")
	}
	action := strings.ToLower(strings.TrimSpace(args[0]))
	persist := false
	for _, a := range args[1:] {
		switch strings.ToLower(strings.TrimSpace(a)) {
		case "--persist", "-p":
			persist = true
		case "":
			// skip
		default:
			return NewUsageError("unknown flag %q (supported: --persist)", a)
		}
	}
	switch action {
	case "status":
		st := SharedEvolutionStatus()
		return PrintJSON(st)
	case "disable":
		SetSkillEvolutionSessionDisabled(true)
		if persist {
			if err := PersistSkillEvolutionEnabled(false); err != nil {
				return fmt.Errorf("persist skill_evolution_enabled=false: %w", err)
			}
			Println("Skill evolution disabled (session + config skill_evolution_enabled=false).")
			Println("Manual manage_skill trigger_repair/trigger_optimize still work.")
			return nil
		}
		Println("Skill evolution disabled for this process session.")
		Println("Tip: use --persist to also write skill_evolution_enabled=false to config.")
		Println("(Also respects MACLAW_DISABLE_SKILL_EVOLUTION env.)")
		return nil
	case "enable":
		SetSkillEvolutionSessionDisabled(false)
		if persist {
			if err := PersistSkillEvolutionEnabled(true); err != nil {
				return fmt.Errorf("persist skill_evolution_enabled=true: %w", err)
			}
			Println("Skill evolution enabled (session + config skill_evolution_enabled=true).")
		} else {
			Println("Skill evolution session flag cleared.")
			Println("Tip: use --persist to also write skill_evolution_enabled=true to config.")
		}
		if SkillEvolutionEnvDisabled() {
			Println("Note: MACLAW_DISABLE_SKILL_EVOLUTION still disables automatic evolution.")
		}
		// Reflect remaining config disable without --persist
		if !persist {
			store := NewFileConfigStore(ResolveDataDir())
			if cfg, err := store.LoadConfig(); err == nil && !cfg.IsSkillEvolutionEnabled() {
				Println("Note: config skill_evolution_enabled=false still disables automatic evolution (use --persist to re-enable).")
			}
		}
		return nil
	default:
		return NewUsageError("usage: nlskill evolution <status|enable|disable> [--persist]")
	}
}

func nlskillList(args []string) error {
	fs := flag.NewFlagSet("nlskill list", flag.ContinueOnError)
	fs.SetOutput(Stderr())
	jsonOut := fs.Bool("json", false, "JSON 格式输出")
	if err := fs.Parse(args); err != nil {
		return err
	}

	store := NewFileConfigStore(ResolveDataDir())
	cfg, err := store.LoadConfig()
	if err != nil {
		return fmt.Errorf("加载配置失败: %w", err)
	}

	if *jsonOut {
		return PrintJSON(cfg.NLSkills)
	}

	if len(cfg.NLSkills) == 0 {
		Println("无 NL 技能。")
		return nil
	}

	Printf("%-20s %-8s %-8s %-6s %-30s %s\n", "NAME", "STATUS", "SOURCE", "USES", "TRIGGERS", "DESCRIPTION")
	Println(strings.Repeat("-", 100))
	for _, s := range cfg.NLSkills {
		triggers := strings.Join(s.Triggers, ", ")
		Printf("%-20s %-8s %-8s %-6d %-30s %s\n",
			TruncateDisplay(s.Name, 20),
			s.Status,
			s.Source,
			s.UsageCount,
			TruncateDisplay(triggers, 30),
			TruncateDisplay(s.Description, 30))
	}
	return nil
}

func nlskillAdd(args []string) error {
	fs := flag.NewFlagSet("nlskill add", flag.ContinueOnError)
	fs.SetOutput(Stderr())
	name := fs.String("name", "", "技能名称（必填）")
	desc := fs.String("desc", "", "技能描述")
	triggers := fs.String("triggers", "", "触发词（逗号分隔）")
	if err := fs.Parse(args); err != nil {
		return err
	}

	skillName := strings.TrimSpace(*name)
	if skillName == "" {
		return NewUsageError("usage: nlskill add --name <name> [--desc <desc>] [--triggers <t1,t2>]")
	}

	store := NewFileConfigStore(ResolveDataDir())
	cfg, err := store.LoadConfig()
	if err != nil {
		return fmt.Errorf("加载配置失败: %w", err)
	}

	// 检查重名
	for _, s := range cfg.NLSkills {
		if s.MatchesName(skillName) {
			return fmt.Errorf("NL 技能 '%s' 已存在", skillName)
		}
	}

	entry := corelib.NLSkillEntry{
		Name:        skillName,
		Description: strings.TrimSpace(*desc),
		Status:      "active",
		CreatedAt:   time.Now().Format(time.RFC3339),
		Source:      "manual",
	}
	if *triggers != "" {
		for _, raw := range strings.Split(*triggers, ",") {
			if t := strings.TrimSpace(raw); t != "" {
				entry.Triggers = append(entry.Triggers, t)
			}
		}
	}

	cfg.NLSkills = append(cfg.NLSkills, entry)
	if err := store.SaveConfig(cfg); err != nil {
		return err
	}
	Printf("NL 技能 '%s' 已添加\n", skillName)
	return nil
}

func nlskillRemove(args []string) error {
	fs := flag.NewFlagSet("nlskill remove", flag.ContinueOnError)
	fs.SetOutput(Stderr())
	if err := fs.Parse(args); err != nil {
		return err
	}

	if fs.NArg() == 0 {
		return NewUsageError("usage: nlskill remove <name>")
	}
	name := strings.TrimSpace(fs.Arg(0))

	store := NewFileConfigStore(ResolveDataDir())
	cfg, err := store.LoadConfig()
	if err != nil {
		return fmt.Errorf("加载配置失败: %w", err)
	}

	found := false
	for i, s := range cfg.NLSkills {
		if s.MatchesName(name) {
			cfg.NLSkills = append(cfg.NLSkills[:i], cfg.NLSkills[i+1:]...)
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("NL 技能 '%s' 不存在", name)
	}

	if err := store.SaveConfig(cfg); err != nil {
		return err
	}
	Printf("NL 技能 '%s' 已移除。\n", name)
	return nil
}

func nlskillToggle(args []string, status string) error {
	fs := flag.NewFlagSet("nlskill toggle", flag.ContinueOnError)
	fs.SetOutput(Stderr())
	if err := fs.Parse(args); err != nil {
		return err
	}

	if fs.NArg() == 0 {
		return NewUsageError("usage: nlskill enable|disable <name>")
	}
	name := strings.TrimSpace(fs.Arg(0))

	store := NewFileConfigStore(ResolveDataDir())
	cfg, err := store.LoadConfig()
	if err != nil {
		return fmt.Errorf("加载配置失败: %w", err)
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
		return fmt.Errorf("NL 技能 '%s' 不存在", name)
	}

	if err := store.SaveConfig(cfg); err != nil {
		return err
	}
	Printf("NL 技能 '%s' 状态已设为 %s。\n", name, status)
	return nil
}

func nlskillExecute(args []string) error {
	fs := flag.NewFlagSet("nlskill execute", flag.ContinueOnError)
	fs.SetOutput(Stderr())
	jsonOut := fs.Bool("json", false, "JSON 格式输出")
	noEvolution := fs.Bool("no-evolution", false, "skip background self-repair/optimize after this run")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if fs.NArg() == 0 {
		return NewUsageError("usage: nlskill execute [--json] [--no-evolution] <skill-name>")
	}
	name := strings.TrimSpace(fs.Arg(0))

	store := NewFileConfigStore(ResolveDataDir())
	cfg, err := store.LoadConfig()
	if err != nil {
		return fmt.Errorf("加载配置失败: %w", err)
	}

	// Find the skill (exact match first, then flexible MatchesName fallback).
	skillIdx := -1
	for i := range cfg.NLSkills {
		if cfg.NLSkills[i].Name == name {
			skillIdx = i
			break
		}
	}
	if skillIdx < 0 {
		for i := range cfg.NLSkills {
			if cfg.NLSkills[i].MatchesName(name) {
				skillIdx = i
				break
			}
		}
	}
	if skillIdx < 0 {
		return fmt.Errorf("NL 技能 '%s' 不存在", name)
	}
	skill := &cfg.NLSkills[skillIdx]
	if skill.Status == "disabled" {
		return fmt.Errorf("NL 技能 '%s' 已禁用", name)
	}
	if len(skill.Steps) == 0 {
		return fmt.Errorf("NL 技能 '%s' 没有定义步骤", name)
	}

	// ── Unified requirement pre-check ──
	reqs := cskill.ExtractRequirements(skill, cskill.DefaultCheckContext())
	if len(reqs) > 0 {
		registry := cskill.DefaultRegistry()
		violations := registry.CheckAll(reqs)
		remaining := registry.FixAll(violations)
		errors := cskill.FilterErrors(remaining)
		if len(errors) > 0 {
			return fmt.Errorf("skill %q 前置条件未满足: %s", name, cskill.FormatViolations(errors))
		}
	}

	type stepResult struct {
		Step   int    `json:"step"`
		Action string `json:"action"`
		Status string `json:"status"`
		Output string `json:"output,omitempty"`
		Error  string `json:"error,omitempty"`
	}
	var results []stepResult
	success := true
	hasFailure := false

	for i, step := range skill.Steps {
		if !*jsonOut {
			Printf("[Step %d] %s ...\n", i+1, step.Action)
		}

		output, execErr := tui_executeStep(step, skill.SkillDir)
		r := stepResult{Step: i + 1, Action: step.Action}

		if execErr != nil {
			r.Status = "failed"
			r.Error = execErr.Error()
			r.Output = output
			results = append(results, r)
			hasFailure = true
			if !*jsonOut {
				Printf("  ERR %s\n", execErr.Error())
			}
			if step.OnError != "continue" {
				success = false
				break
			}
		} else {
			r.Status = "success"
			r.Output = output
			results = append(results, r)
			if !*jsonOut {
				if output != "" {
					// 只显示前 200 个字符（按 rune 截断，避免破坏 UTF-8）
					display := output
					if runes := []rune(display); len(runes) > 200 {
						display = string(runes[:200]) + "..."
					}
					Printf("  OK %s\n", display)
				} else {
					Printf("  OK done\n")
				}
			}
		}
	}

	// Update usage stats
	if hasFailure {
		success = false
	}
	skill.UsageCount++
	skill.LastUsedAt = time.Now().Format(time.RFC3339)
	if success {
		skill.SuccessCount++
		skill.LastError = ""
	} else {
		for _, r := range results {
			if r.Error != "" {
				// Classify for self-repair eligibility ([class: ...] tags).
				ce := cskill.ClassifyStepError(r.Step, r.Action, r.Error, r.Output)
				skill.LastError = cskill.TruncateFormattedErrorForStorage(cskill.FormatErrorForLLM(ce), 500)
				break
			}
		}
	}
	// Write stats back into the exact matched cfg slice entry.
	cfg.NLSkills[skillIdx] = *skill
	_ = store.SaveConfig(cfg)

	// Shared EvolutionPipeline: self-repair + optimize (throttled/coalesced).
	// Skip with --no-evolution or MACLAW_DISABLE_SKILL_EVOLUTION=1.
	if !*noEvolution {
		NotifySharedSkillEvolution(cfg, store, skill, success, nil)
	}

	if *jsonOut {
		return PrintJSON(map[string]interface{}{
			"skill":   name,
			"steps":   results,
			"success": success,
		})
	}
	if success {
		Printf("技能 '%s' 执行完成 (%d 步)\n", name, len(results))
	} else {
		Printf("技能 '%s' 执行失败\n", name)
	}
	return nil
}

// tui_executeStep 在 TUI 模式下执行单个 skill step。
// TUI 模式只支持 bash 类型的 step，其他类型需要 GUI 环境。
func tui_executeStep(step corelib.NLSkillStep, skillDir string) (string, error) {
	switch step.Action {
	case "bash":
		command, _ := step.Params["command"].(string)
		if command == "" {
			return "", fmt.Errorf("missing command parameter")
		}
		return tui_executeBashStep(command, step.Params, skillDir)

	case "create_session", "send_and_observe", "control_session":
		return "", fmt.Errorf("external coding-session action %q is disabled", step.Action)

	case "send_input", "call_mcp_tool":
		return "", fmt.Errorf("action %q 仅在 GUI 模式下可用", step.Action)

	default:
		return "", fmt.Errorf("unknown action: %s", step.Action)
	}
}

// tui_executeBashStep 在 TUI 模式下执行 bash 命令。
func tui_executeBashStep(command string, params map[string]interface{}, skillDir string) (string, error) {
	cfg, err := NewFileConfigStore(ResolveDataDir()).LoadConfig()
	if err == nil {
		if ok, reason := clientsecurity.EnforceConfig(cfg, "bash", map[string]interface{}{"command": command}); !ok {
			return "", fmt.Errorf("%s", reason)
		}
	}
	timeout := corelib.DefaultAgentTimeoutSec
	switch t := params["timeout"].(type) {
	case float64:
		if !math.IsNaN(t) && !math.IsInf(t, 0) && t > 0 {
			timeout = corelib.NormalizeAgentTimeoutSec(int(t))
		}
	case int:
		if t > 0 {
			timeout = corelib.NormalizeAgentTimeoutSec(t)
		}
	case int64:
		if t > 0 {
			timeout = corelib.NormalizeAgentTimeoutSec(int(t))
		}
	}

	workDir, _ := params["working_dir"].(string)
	if workDir == "" && skillDir != "" {
		workDir = skillDir
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeout)*time.Second)
	defer cancel()

	var shellName string
	var shellArgs []string
	if runtime.GOOS == "windows" {
		psPath, psErr := coretool.ResolveWindowsPowerShell()
		if psErr != nil {
			return "", fmt.Errorf("PowerShell not found: %w", psErr)
		}
		shellName = psPath
		shellArgs = []string{"-NoProfile", "-NonInteractive", "-Command", command}
	} else {
		shellName = "bash"
		shellArgs = []string{"-c", command}
	}

	cmd := exec.CommandContext(ctx, shellName, shellArgs...)
	if workDir != "" {
		cmd.Dir = workDir
	}

	stdout := newLimitedBytesBuffer(8192)
	stderr := newLimitedBytesBuffer(4096)
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	runErr := cmd.Run()

	var b strings.Builder
	if out := stdout.String(); out != "" {
		b.WriteString(out)
		if stdout.truncated {
			b.WriteString("\n... (truncated)")
		}
	}
	if errOut := stderr.String(); errOut != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("[stderr] ")
		b.WriteString(errOut)
		if stderr.truncated {
			b.WriteString("\n... (truncated)")
		}
	}
	if runErr != nil {
		if ctx.Err() == context.DeadlineExceeded {
			b.WriteString(fmt.Sprintf("\n[error] timeout after %ds", timeout))
		} else {
			b.WriteString(fmt.Sprintf("\n[error] %v", runErr))
		}
		return b.String(), runErr
	}
	if b.Len() == 0 {
		return "(completed, no output)", nil
	}
	return b.String(), nil
}

type limitedBytesBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func newLimitedBytesBuffer(limit int) *limitedBytesBuffer {
	return &limitedBytesBuffer{limit: limit}
}

func (l *limitedBytesBuffer) Write(p []byte) (int, error) {
	origLen := len(p)
	if l.limit <= 0 {
		if origLen > 0 {
			l.truncated = true
		}
		return origLen, nil
	}
	rem := l.limit - l.buf.Len()
	if rem <= 0 {
		if origLen > 0 {
			l.truncated = true
		}
		return origLen, nil
	}
	if len(p) > rem {
		l.buf.Write(p[:rem])
		l.truncated = true
		return origLen, nil
	}
	l.buf.Write(p)
	return origLen, nil
}

func (l *limitedBytesBuffer) String() string {
	data := l.buf.Bytes()
	if l.truncated {
		for trimmed := 0; trimmed < utf8.UTFMax-1 && len(data) > 0; trimmed++ {
			r, size := utf8.DecodeLastRune(data)
			if r != utf8.RuneError || size != 1 {
				break
			}
			data = data[:len(data)-1]
		}
	}
	return string(data)
}
