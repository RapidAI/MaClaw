package main

// loop_command.go implements the /loop command for the TUI.
// Uses the same corelib/agent.RunLoopCommand engine as the GUI,
// with TUI-specific callbacks that stream progress to the chat view.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/config"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/tooldef"
	"github.com/RapidAI/CodeClaw/tui/views"
)

// handleLoopCommand parses and executes a /loop command in the TUI.
func (m *tuiModel) handleLoopCommand(text string) tea.Cmd {
	prog := m.program
	app := m.app
	lang := m.uiLang()

	cb := &tuiLoopCommandCallbacks{
		app:      app,
		prog:     prog,
		llmCfg:   app.llmConfig,
		workDir:  "",
		cancelCh: make(chan struct{}),
	}
	m.activeCb = cb // enable Esc cancellation

	return func() tea.Msg {
		cfg, err := parseLoopCommandTUI(text)
		if err != nil {
			return views.ChatResponseMsg{Error: err.Error()}
		}

		if cfg.WorkDir == "" {
			cfg.WorkDir, _ = os.Getwd()
		}
		cb.workDir = cfg.WorkDir

		llmCfg := app.llmConfig
		if strings.TrimSpace(llmCfg.URL) == "" || strings.TrimSpace(llmCfg.Model) == "" {
			return views.ChatResponseMsg{Error: tuiText(lang, "llmNotConfiguredChat")}
		}
		cb.llmCfg = llmCfg

		log.Printf("[tui-loop] starting: verify=%q goal=%q max=%d dir=%q",
			cfg.VerifyCmd, cfg.Goal, cfg.MaxIterations, cfg.WorkDir)

		state := agent.RunLoopCommand(context.Background(), cfg, cb)

		return views.ChatResponseMsg{Text: buildLoopResponseTUI(state)}
	}
}

// parseLoopCommandTUI parses a /loop command string for the TUI.
func parseLoopCommandTUI(text string) (agent.LoopCommandConfig, error) {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "/loop") {
		text = strings.TrimSpace(text[5:])
	}

	if text == "" {
		return agent.LoopCommandConfig{}, fmt.Errorf(
			"Usage: /loop [--max N] [--timeout N] <verify_cmd> <goal>\n\n" +
				"Examples:\n" +
				"  /loop \"go test ./...\" make all tests pass\n" +
				"  /loop \"npm test\" --max 5 fix failing tests\n" +
				"  /loop \"make build\" fix compilation errors")
	}

	cfg := agent.LoopCommandConfig{}
	args := strings.Fields(text)
	var positional []string

	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--max" && i+1 < len(args):
			i++
			n := 0
			fmt.Sscanf(args[i], "%d", &n)
			if n > 0 {
				cfg.MaxIterations = n
			}
		case args[i] == "--timeout" && i+1 < len(args):
			i++
			n := 0
			fmt.Sscanf(args[i], "%d", &n)
			if n > 0 {
				cfg.VerifyTimeout = time.Duration(n) * time.Second
			}
		case args[i] == "--dir" && i+1 < len(args):
			i++
			cfg.WorkDir = args[i]
		default:
			positional = append(positional, args[i])
		}
	}

	if len(positional) == 0 {
		return cfg, fmt.Errorf("missing verification command")
	}

	cfg.VerifyCmd = positional[0]
	if len(positional) > 1 {
		cfg.Goal = strings.Join(positional[1:], " ")
	} else {
		cfg.Goal = fmt.Sprintf("Make the following command pass (exit 0): %s", cfg.VerifyCmd)
	}

	return cfg, nil
}

// buildLoopResponseTUI formats the loop result for TUI display.
func buildLoopResponseTUI(state *agent.LoopCommandState) string {
	var sb strings.Builder

	switch state.Status {
	case agent.LoopStatusSucceeded:
		sb.WriteString(fmt.Sprintf("[OK] Loop succeeded - verification passed on iteration %d\n", len(state.Iterations)))
		sb.WriteString(fmt.Sprintf("  Goal: %s\n", state.Config.Goal))
		sb.WriteString(fmt.Sprintf("  Verify: %s\n", state.Config.VerifyCmd))
		sb.WriteString(fmt.Sprintf("  Duration: %v\n", state.EndedAt.Sub(state.StartedAt).Round(time.Second)))

	case agent.LoopStatusFailed:
		sb.WriteString(fmt.Sprintf("[FAIL] Loop failed - %d iterations exhausted\n", len(state.Iterations)))
		sb.WriteString(fmt.Sprintf("  Goal: %s\n", state.Config.Goal))
		sb.WriteString(fmt.Sprintf("  Verify: %s\n", state.Config.VerifyCmd))
		if len(state.Iterations) > 0 {
			last := state.Iterations[len(state.Iterations)-1]
			output := last.VerifyResult.CombinedOutput()
			if output != "" {
				if len(output) > 500 {
					output = output[len(output)-500:]
				}
				sb.WriteString(fmt.Sprintf("\n  Last error:\n%s\n", output))
			}
		}

	case agent.LoopStatusCancelled:
		sb.WriteString(fmt.Sprintf("[STOP] Loop cancelled at iteration %d\n", len(state.Iterations)))

	default:
		sb.WriteString("Loop finished.\n")
	}

	return sb.String()
}

// ---------------------------------------------------------------------------
// tuiLoopCommandCallbacks implements agent.LoopCommandCallbacks for the TUI.
// ---------------------------------------------------------------------------

type tuiLoopCommandCallbacks struct {
	app       *TUIApp
	prog      *tea.Program
	llmCfg    corelib.MaclawLLMConfig
	workDir   string
	cancelCh  chan struct{}
	closeOnce sync.Once
	cancelled bool // fallback for nil cancelCh (test-only zero-value structs)
}

func (c *tuiLoopCommandCallbacks) Cancel() {
	c.cancelled = true
	if c.cancelCh != nil {
		c.closeOnce.Do(func() { close(c.cancelCh) })
	}
}

func (c *tuiLoopCommandCallbacks) RunModifyCycle(ctx context.Context, prompt string, iteration int) agent.LoopResult {
	cb := &tuiLoopCycleCallbacks{
		parent:  c,
		workDir: c.workDir,
	}
	return agent.RunLoop(cb, prompt, nil, nil)
}

func (c *tuiLoopCommandCallbacks) OnIterationStart(iteration, maxIterations int) {
	msg := fmt.Sprintf("Loop %d/%d", iteration+1, maxIterations)
	if c.prog != nil {
		c.prog.Send(views.ChatStreamMsg{Type: "text_delta", Content: "\n" + msg + "\n"})
	}
}

func (c *tuiLoopCommandCallbacks) OnVerifyStart(cmd string, iteration int) {
	if c.prog != nil {
		c.prog.Send(views.ChatStreamMsg{Type: "text_delta", Content: fmt.Sprintf("Running: %s\n", cmd)})
	}
}

func (c *tuiLoopCommandCallbacks) OnVerifyDone(result agent.VerifyCommandResult, iteration int) {
	var msg string
	if result.Passed() {
		msg = "Verification passed!\n"
	} else if result.TimedOut {
		msg = "Verification timed out\n"
	} else {
		msg = fmt.Sprintf("Verification failed (exit %d)\n", result.ExitCode)
	}
	if c.prog != nil {
		c.prog.Send(views.ChatStreamMsg{Type: "text_delta", Content: msg})
	}
}

func (c *tuiLoopCommandCallbacks) OnSuccess(_ *agent.LoopCommandState) {}
func (c *tuiLoopCommandCallbacks) OnFailure(_ *agent.LoopCommandState) {}
func (c *tuiLoopCommandCallbacks) IsCancelled() bool {
	if c.cancelCh != nil {
		select {
		case <-c.cancelCh:
			return true
		default:
			return false
		}
	}
	return c.cancelled
}

// CancelCh implements agent.CancelChanneler for zero-CPU cancel propagation.
func (c *tuiLoopCommandCallbacks) CancelCh() <-chan struct{} { return c.cancelCh }

// ---------------------------------------------------------------------------
// tuiLoopCycleCallbacks implements agent.LoopCallbacks for a single cycle.
// ---------------------------------------------------------------------------

type tuiLoopCycleCallbacks struct {
	usageTrackerFeed

	parent    *tuiLoopCommandCallbacks
	workDir   string
	activeLLM tuiActiveLLM
}

func (c *tuiLoopCycleCallbacks) GetLLMConfig() corelib.MaclawLLMConfig {
	fb := c.parent.llmCfg
	if c.parent != nil && c.parent.app != nil && strings.TrimSpace(fb.Model) == "" {
		fb = c.parent.app.llmConfig
	}
	return c.activeLLM.get(fb)
}

func (c *tuiLoopCycleCallbacks) RouteTurn(userText string) (corelib.MaclawLLMConfig, agent.RouteDecision, bool) {
	if c == nil || c.parent == nil || c.parent.app == nil {
		return corelib.MaclawLLMConfig{}, agent.RouteDecision{}, false
	}
	cfg, d, ok := c.parent.app.routeTurn(userText, llm.ClassifyHints{ToolHeavy: true})
	if ok {
		c.activeLLM.setRoute(cfg, d)
	}
	return cfg, d, ok
}

func (c *tuiLoopCycleCallbacks) GetMaxIterations() int {
	return config.EffectiveMaxIterations(30)
}

func (c *tuiLoopCycleCallbacks) BuildSystemPrompt(userText string, isFirstTurn bool) string {
	var sb strings.Builder
	sb.WriteString("You are a coding assistant executing a goal-driven verification loop.\n\n")
	sb.WriteString("## Your Role\n\n")
	sb.WriteString("- Read files, understand the codebase, and make targeted changes\n")
	sb.WriteString("- After you finish making changes, stop calling tools and return a brief summary\n")
	sb.WriteString("- The verification command will be run AUTOMATICALLY after you finish - do NOT run it yourself\n")
	sb.WriteString("- Focus on making the minimum changes needed to pass the verification\n\n")
	if c.workDir != "" {
		sb.WriteString(fmt.Sprintf("## Working Directory\n\n`%s`\n\n", c.workDir))
	}
	sb.WriteString("## Rules\n\n")
	sb.WriteString("- Do NOT run the verification command yourself\n")
	sb.WriteString("- Make focused, minimal changes\n")
	sb.WriteString("- When done, return a brief summary of what you changed\n")
	lang := ""
	if c != nil && c.parent != nil && c.parent.app != nil {
		lang = tuiConfigLang(c.parent.app.appConfig)
	}
	return agent.AppendResponseLanguageRules(sb.String(), lang)
}

// loopCycleToolNames is the historical /loop modify-cycle surface. Phase 0
// baseline (docs/design/tool-routing-phase0-baseline-zh.md §2.3) flagged the
// previously hardcoded 5-tool list as an island that bypassed CoreToolRegistry;
// this set now filters the registry's definitions so the surface and the
// execution path share one source of truth.
//
// Schema note (deliberate bug fix): the old hardcoded edit_file definition
// advertised old_content/new_content, but ToolEditFile only accepts
// old_string/new_string — every /loop edit_file call therefore always failed.
// The registry definition (already served by the main tuiCallbacks surface) is
// now used here too. For the other four names the registry adds only OPTIONAL
// properties — read_file: lines/start_line/offset; write_file: phase_id/
// doc_type; bash: working_dir/timeout — and the required-field sets are
// unchanged ([path] / [path,content] / [command]); list_directory is
// byte-identical. Unlike tuiCallbacks, this surface keeps its historical
// shape: no light-profile filter and no read-only-child filter.
var loopCycleToolNames = []string{"read_file", "write_file", "edit_file", "bash", "list_directory"}

func (c *tuiLoopCycleCallbacks) BuildTools(userText string) []map[string]interface{} {
	// Filter-policy note (phase0 baseline §1.2/§1.3 finding #2): the light
	// filter stays intentionally absent — this cycle's BuildSystemPrompt is a
	// fixed full-profile prompt, so a light surface could never match its own
	// prompt; adding the filter would create the inconsistency it fixes elsewhere.
	if c == nil || c.parent == nil || c.parent.app == nil || c.parent.app.toolRegistry == nil {
		return nil
	}
	keep := make(map[string]bool, len(loopCycleToolNames))
	for _, name := range loopCycleToolNames {
		keep[name] = true
	}
	var out []map[string]interface{}
	for _, def := range c.parent.app.toolRegistry.BuildDefinitions() {
		if keep[tooldef.Name(def)] {
			out = append(out, def)
		}
	}
	return out
}

func (c *tuiLoopCycleCallbacks) ExecuteTool(name, argsJSON string) string {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf("Error: failed to parse tool arguments: %v", err)
	}
	ctx, cancel := contextFromCancelCh(c.parent.cancelCh)
	defer cancel()
	args["_ctx"] = ctx
	return c.parent.app.toolRegistry.ExecuteCtx(ctx, name, args)
}

func (c *tuiLoopCycleCallbacks) ProjectToolResult(name string, result agent.ToolExecutionResult) string {
	return projectTUIToolResult(name, result, c.GetLLMConfig())
}

func (c *tuiLoopCycleCallbacks) IsToolAllowed(name string) bool {
	if c == nil || c.parent == nil || c.parent.app == nil {
		return true
	}
	return c.parent.app.isWorkflowToolAllowedTUI(name)
}

func (c *tuiLoopCycleCallbacks) IsToolCallAllowed(name, argsJSON string) (bool, string) {
	if c == nil || c.parent == nil || c.parent.app == nil {
		return true, ""
	}
	return c.parent.app.isWorkflowToolCallAllowedTUI(name, argsJSON)
}

func (c *tuiLoopCycleCallbacks) OnToken(delta string) {
	if c.parent.prog != nil {
		c.parent.prog.Send(views.ChatStreamMsg{Type: "text_delta", Content: delta})
	}
}

func (c *tuiLoopCycleCallbacks) OnProgress(text string) {}
func (c *tuiLoopCycleCallbacks) OnToolCall(name string) {
	if c.parent.prog != nil {
		c.parent.prog.Send(views.ChatStreamMsg{Type: "tool_call", Tool: name})
	}
}
func (c *tuiLoopCycleCallbacks) OnToolResult(name string) {
	if c.parent.prog != nil {
		c.parent.prog.Send(views.ChatStreamMsg{Type: "tool_result", Tool: name})
	}
}

func (c *tuiLoopCycleCallbacks) EscalateAfterToolExecution(name string) {
	_ = name
	if c != nil && c.parent != nil {
		escalateTUIActiveLLMAfterTool(c.parent.app, &c.activeLLM)
	}
}

func (c *tuiLoopCycleCallbacks) RefreshAfterToolExecution(name string) bool {
	_ = name
	return c != nil && c.activeLLM.consumeSurfaceRefresh()
}

func (c *tuiLoopCycleCallbacks) ShouldStop() bool { return c.parent.IsCancelled() }

func (c *tuiLoopCycleCallbacks) EarlyStop() (bool, string, string) {
	if c == nil || c.parent == nil || c.parent.app == nil {
		return false, "", ""
	}
	return c.parent.app.earlyStopBudget()
}

func (c *tuiLoopCycleCallbacks) OnLLMUsage(model string, inputTokens, outputTokens int) {
	if c == nil || c.parent == nil || c.parent.app == nil {
		return
	}
	c.parent.app.recordLLMCost(model, inputTokens, outputTokens)
}
