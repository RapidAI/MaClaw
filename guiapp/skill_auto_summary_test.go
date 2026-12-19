package guiapp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/remote"
	"github.com/RapidAI/CodeClaw/corelib/skill"
)

func TestSkillAutoSummary_AnalyzeComplexity_NilSession(t *testing.T) {
	result := AnalyzeComplexity(nil)
	if result.Score != "too_simple" {
		t.Errorf("nil session: got Score=%q, want %q", result.Score, "too_simple")
	}
	if result.StepCount != 0 || result.ToolKindCount != 0 || result.TurnCount != 0 {
		t.Errorf("nil session: expected all counts 0, got step=%d tool=%d turn=%d",
			result.StepCount, result.ToolKindCount, result.TurnCount)
	}
}

func TestSkillAutoSummary_AnalyzeComplexity_EmptyEntries(t *testing.T) {
	session := &TrajectorySession{Entries: []TrajectoryEntry{}}
	result := AnalyzeComplexity(session)
	if result.Score != "too_simple" {
		t.Errorf("empty entries: got Score=%q, want %q", result.Score, "too_simple")
	}
}

func TestSkillAutoSummary_AnalyzeComplexity_TooSimple(t *testing.T) {
	// 2 steps, 1 tool kind, 3 turns — below all thresholds
	session := &TrajectorySession{
		Entries: []TrajectoryEntry{
			{Role: "user", Content: "do something"},
			{Role: "assistant", ToolCalls: makeToolCalls("read_file")},
			{Role: "assistant", ToolCalls: makeToolCalls("read_file")},
		},
	}
	result := AnalyzeComplexity(session)
	if result.Score != "too_simple" {
		t.Errorf("simple session: got Score=%q, want %q", result.Score, "too_simple")
	}
	if result.StepCount != 2 {
		t.Errorf("StepCount: got %d, want 2", result.StepCount)
	}
	if result.ToolKindCount != 1 {
		t.Errorf("ToolKindCount: got %d, want 1", result.ToolKindCount)
	}
	if result.TurnCount != 3 {
		t.Errorf("TurnCount: got %d, want 3", result.TurnCount)
	}
}

func TestSkillAutoSummary_AnalyzeComplexity_WorthSummarizing(t *testing.T) {
	// 3 steps, 2 tool kinds, 5 turns — meets all thresholds
	session := &TrajectorySession{
		Entries: []TrajectoryEntry{
			{Role: "user", Content: "complex task"},
			{Role: "assistant", ToolCalls: makeToolCalls("read_file")},
			{Role: "tool", Content: "file content"},
			{Role: "assistant", ToolCalls: makeToolCalls("write_file")},
			{Role: "assistant", ToolCalls: makeToolCalls("read_file")},
		},
	}
	result := AnalyzeComplexity(session)
	if result.Score != "worth_summarizing" {
		t.Errorf("complex session: got Score=%q, want %q", result.Score, "worth_summarizing")
	}
	if result.StepCount != 3 {
		t.Errorf("StepCount: got %d, want 3", result.StepCount)
	}
	if result.ToolKindCount != 2 {
		t.Errorf("ToolKindCount: got %d, want 2", result.ToolKindCount)
	}
	if result.TurnCount != 5 {
		t.Errorf("TurnCount: got %d, want 5", result.TurnCount)
	}
}

func TestSkillAutoSummary_AnalyzeComplexity_AssistantWithoutToolCalls(t *testing.T) {
	// assistant entries without ToolCalls should not count as steps
	session := &TrajectorySession{
		Entries: []TrajectoryEntry{
			{Role: "user", Content: "hello"},
			{Role: "assistant", Content: "hi there"},
			{Role: "user", Content: "do something"},
			{Role: "assistant", Content: "sure"},
			{Role: "assistant", Content: "done"},
		},
	}
	result := AnalyzeComplexity(session)
	if result.StepCount != 0 {
		t.Errorf("no tool calls: StepCount got %d, want 0", result.StepCount)
	}
	if result.Score != "too_simple" {
		t.Errorf("no tool calls: got Score=%q, want %q", result.Score, "too_simple")
	}
}

func TestSkillAutoSummary_AnalyzeComplexity_MultipleToolsPerCall(t *testing.T) {
	// A single assistant entry with multiple tool calls
	session := &TrajectorySession{
		Entries: []TrajectoryEntry{
			{Role: "user", Content: "task"},
			{Role: "assistant", ToolCalls: makeToolCalls("read_file", "write_file", "exec_cmd")},
			{Role: "tool", Content: "ok"},
			{Role: "assistant", ToolCalls: makeToolCalls("read_file")},
			{Role: "assistant", ToolCalls: makeToolCalls("exec_cmd")},
		},
	}
	result := AnalyzeComplexity(session)
	if result.StepCount != 3 {
		t.Errorf("StepCount: got %d, want 3", result.StepCount)
	}
	if result.ToolKindCount != 3 {
		t.Errorf("ToolKindCount: got %d, want 3", result.ToolKindCount)
	}
}

// makeToolCalls creates a []interface{} mimicking the ToolCalls structure
// with the given tool names.
func makeToolCalls(names ...string) []interface{} {
	var calls []interface{}
	for _, name := range names {
		calls = append(calls, map[string]interface{}{
			"function": map[string]interface{}{
				"name": name,
			},
		})
	}
	return calls
}

// makeLLMToolCalls builds the live in-memory ToolCalls shape used by shared/legacy
// agent loops (and HistoryDelta) before any JSON round-trip.
func makeLLMToolCalls(pairs ...string) []llm.ToolCall {
	// pairs: id1, name1, id2, name2, ...
	out := make([]llm.ToolCall, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, llm.ToolCall{
			ID:   pairs[i],
			Type: "function",
			Function: llm.ToolCallFunction{
				Name:      pairs[i+1],
				Arguments: `{}`,
			},
		})
	}
	return out
}

func TestSkillAutoSummary_AnalyzeComplexity_LiveLLMToolCalls(t *testing.T) {
	// Pipeline receives in-memory sessions with []llm.ToolCall, not JSON maps.
	session := &TrajectorySession{
		Entries: []TrajectoryEntry{
			{Role: "user", Content: "complex task"},
			{Role: "assistant", ToolCalls: makeLLMToolCalls("c1", "read_file")},
			{Role: "tool_result", ToolCallID: "c1", Content: "file content"},
			{Role: "assistant", ToolCalls: makeLLMToolCalls("c2", "write_file")},
			{Role: "tool_result", ToolCallID: "c2", Content: "ok"},
			{Role: "assistant", ToolCalls: makeLLMToolCalls("c3", "read_file")},
		},
	}
	result := AnalyzeComplexity(session)
	if result.Score != "worth_summarizing" {
		t.Fatalf("live llm tool calls: Score=%q steps=%d kinds=%d turns=%d",
			result.Score, result.StepCount, result.ToolKindCount, result.TurnCount)
	}
	if result.StepCount != 3 || result.ToolKindCount != 2 {
		t.Fatalf("counts steps=%d kinds=%d", result.StepCount, result.ToolKindCount)
	}
}

func TestSkillAutoSummary_DraftSkill_LiveLLMToolCalls(t *testing.T) {
	session := &TrajectorySession{
		SessionID: "live-llm-tools",
		Entries: []TrajectoryEntry{
			{Role: "user", Content: "patch the bug"},
			{Role: "assistant", ToolCalls: makeLLMToolCalls("c1", "read_file")},
			{Role: "tool_result", ToolCallID: "c1", Content: "src"},
			{Role: "assistant", ToolCalls: makeLLMToolCalls("c2", "write_file")},
			{Role: "tool_result", ToolCallID: "c2", Content: "[error] permission denied"},
		},
	}
	draft, err := DraftSkill(session)
	if err != nil {
		t.Fatalf("DraftSkill: %v", err)
	}
	if len(draft.Steps) != 2 {
		t.Fatalf("steps=%d want 2", len(draft.Steps))
	}
	if draft.Steps[0].Action != "read_file" || draft.Steps[1].Action != "write_file" {
		t.Fatalf("actions=%q %q", draft.Steps[0].Action, draft.Steps[1].Action)
	}
	if draft.Steps[1].OnError != "skip" {
		t.Fatalf("write_file OnError=%q want skip", draft.Steps[1].OnError)
	}
}

// makeToolCallsWithID creates a []interface{} mimicking ToolCalls with id, name, and arguments.
func makeToolCallsWithID(id, name, argsJSON string) []interface{} {
	call := map[string]interface{}{
		"id": id,
		"function": map[string]interface{}{
			"name":      name,
			"arguments": argsJSON,
		},
	}
	return []interface{}{call}
}

func TestSkillAutoSummary_DraftSkill_BasicExtraction(t *testing.T) {
	session := &TrajectorySession{
		SessionID: "test-session-1",
		Entries: []TrajectoryEntry{
			{Role: "user", Content: "deploy the application"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c1", "read_file", `{"path":"main.go"}`)},
			{Role: "tool", ToolCallID: "c1", Content: "package main"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c2", "write_file", `{"path":"out.go","content":"done"}`)},
			{Role: "tool", ToolCallID: "c2", Content: "ok"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c3", "exec_cmd", `{"cmd":"go build"}`)},
			{Role: "tool", ToolCallID: "c3", Content: "success"},
		},
	}
	draft, err := DraftSkill(session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(draft.Steps) != 3 {
		t.Fatalf("Steps count: got %d, want 3", len(draft.Steps))
	}
	if draft.Steps[0].Action != "read_file" {
		t.Errorf("Step[0].Action: got %q, want %q", draft.Steps[0].Action, "read_file")
	}
	if draft.Steps[1].Action != "write_file" {
		t.Errorf("Step[1].Action: got %q, want %q", draft.Steps[1].Action, "write_file")
	}
	if draft.Steps[2].Action != "exec_cmd" {
		t.Errorf("Step[2].Action: got %q, want %q", draft.Steps[2].Action, "exec_cmd")
	}
	// Params should be parsed from JSON arguments.
	if p, ok := draft.Steps[0].Params["path"]; !ok || p != "main.go" {
		t.Errorf("Step[0].Params[path]: got %v", draft.Steps[0].Params)
	}
	if draft.Description != "deploy the application" {
		t.Errorf("Description: got %q, want %q", draft.Description, "deploy the application")
	}
	if draft.Status != "active" {
		t.Errorf("Status: got %q, want %q", draft.Status, "active")
	}
	if draft.Source != "learned" {
		t.Errorf("Source: got %q, want %q", draft.Source, "learned")
	}
	if draft.Name == "" {
		t.Error("Name should not be empty")
	}
	if len(draft.Triggers) == 0 {
		t.Error("Triggers should not be empty")
	}
}

func TestSkillAutoSummary_DraftSkill_ExcludesAgentOrchestrationCalls(t *testing.T) {
	session := &TrajectorySession{
		SessionID: "exclude-orchestration",
		Entries: []TrajectoryEntry{
			{Role: "user", Content: "inspect the remote workspace"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c1", "manage_skill", `{"action":"run","name":"remote-inspector"}`)},
			{Role: "tool", ToolCallID: "c1", Content: "started"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c2", "ssh_list_dir", `{"path":"/home/project"}`)},
			{Role: "tool", ToolCallID: "c2", Content: "src"},
		},
	}

	session.Entries = append(session.Entries,
		TrajectoryEntry{Role: "assistant", ToolCalls: makeToolCallsWithID("c3", "todo_write", `{"todos":[]}`)},
		TrajectoryEntry{Role: "tool", ToolCallID: "c3", Content: "ok"},
		TrajectoryEntry{Role: "assistant", ToolCalls: makeToolCallsWithID("c4", "ssh_read_file", `{"path":"/home/project/a"}`)},
		TrajectoryEntry{Role: "tool", ToolCallID: "c4", Content: "src"},
		TrajectoryEntry{Role: "assistant", ToolCalls: makeToolCallsWithID("c5", "bash", `{"command":"printf inspect"}`)},
		TrajectoryEntry{Role: "tool", ToolCallID: "c5", Content: "inspect"},
	)

	draft, err := DraftSkill(session)
	if err != nil {
		t.Fatalf("DraftSkill: %v", err)
	}
	if len(draft.Steps) != 1 || draft.Steps[0].Action != "bash" {
		t.Fatalf("steps=%#v, want only the bash procedure", draft.Steps)
	}
}

func TestSkillAutoSummary_DraftSkill_RejectsOrchestrationOnlyTrajectory(t *testing.T) {
	session := &TrajectorySession{
		SessionID: "orchestration-only",
		Entries: []TrajectoryEntry{
			{Role: "user", Content: "run a skill"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c1", "manage_skill", `{"action":"run","name":"example"}`)},
			{Role: "tool", ToolCallID: "c1", Content: "started"},
		},
	}

	_, err := DraftSkill(session)
	if err == nil || !strings.Contains(err.Error(), "no reusable task steps") {
		t.Fatalf("DraftSkill error=%v, want orchestration-only rejection", err)
	}
}

func TestSkillAutoSummary_DraftSkill_RejectsObservationOnlyTrajectory(t *testing.T) {
	session := &TrajectorySession{
		SessionID: "observation-only",
		Entries: []TrajectoryEntry{
			{Role: "user", Content: "look at the workspace"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c1", "todo_write", `{"todos":[]}`)},
			{Role: "tool", ToolCallID: "c1", Content: "ok"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c2", "ssh_list_dir", `{"path":"/home/project"}`)},
			{Role: "tool", ToolCallID: "c2", Content: "src"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c3", "ssh_read_file", `{"path":"/home/project/a"}`)},
			{Role: "tool", ToolCallID: "c3", Content: "src"},
		},
	}
	_, err := DraftSkill(session)
	if err == nil || !strings.Contains(err.Error(), "no reusable task steps") {
		t.Fatalf("DraftSkill error=%v, want observation-only rejection", err)
	}
}

func TestSkillAutoSummary_FilterRunnerSteps_DropsHostOnlyToolCalls(t *testing.T) {
	// 2026-08-25 production spam: every weather+PDF turn re-drafted a learned
	// skill whose steps were host-loop tool calls (web_search / generate_pdf /
	// send_file). The GUI runner cannot execute any of them, so the draft failed
	// RunnerCompatibility validation and logged an error on every turn.
	steps := []skill.SkillYAMLStep{
		{Action: "web_search", Params: map[string]interface{}{"query": "weather"}},
		{Action: "generate_pdf", Params: map[string]interface{}{"title": "report"}},
		{Action: "send_file", Params: map[string]interface{}{"path": "report.pdf"}},
	}
	if got := filterAutoSummaryRunnerSteps(steps); len(got) != 0 {
		t.Fatalf("host-only steps must all be dropped, got %#v", got)
	}
}

func TestSkillAutoSummary_FilterRunnerSteps_KeepsExecutableCore(t *testing.T) {
	steps := []skill.SkillYAMLStep{
		{Action: "bash", Params: map[string]interface{}{"command": "echo hi"}},
		{Action: "generate_pdf", Params: map[string]interface{}{"title": "report"}},
		{Action: "ssh_read_file", Params: map[string]interface{}{"path": "/tmp/a"}},
	}
	got := filterAutoSummaryRunnerSteps(steps)
	if len(got) != 2 || got[0].Action != "bash" || got[1].Action != "ssh_read_file" {
		t.Fatalf("steps=%#v, want bash + ssh_read_file", got)
	}
}

func TestSkillAutoSummary_FilterRunnerSteps_RewritesRunnerAliases(t *testing.T) {
	steps := []skill.SkillYAMLStep{
		{Action: "python", Params: map[string]interface{}{"code": "print(1)"}},
		{Action: "shell", Params: map[string]interface{}{"command": "ls"}},
	}
	got := filterAutoSummaryRunnerSteps(steps)
	if len(got) != 2 {
		t.Fatalf("steps=%#v, want both aliases rewritten, not dropped", got)
	}
	for i, step := range got {
		if step.Action != "bash" {
			t.Fatalf("step[%d].Action=%q, want runner-normalized bash", i, step.Action)
		}
	}
}

func TestSkillAutoSummary_ValidateRunnerCompatibility(t *testing.T) {
	valid := makeValidDraft()
	valid.Steps = []skill.SkillYAMLStep{{Action: "ssh_bash"}}
	if err := validateAutoSummaryRunnerCompatibility(valid); err != nil {
		t.Fatalf("ssh_bash should be GUI-compatible: %v", err)
	}

	invalid := makeValidDraft()
	invalid.Steps = []skill.SkillYAMLStep{{Action: "manage_skill"}, {Action: "web_search"}}
	err := validateAutoSummaryRunnerCompatibility(invalid)
	if err == nil {
		t.Fatal("expected incompatible draft to fail")
	}
	if !strings.Contains(err.Error(), "orchestration action") || !strings.Contains(err.Error(), "unsupported_step_action") {
		t.Fatalf("compatibility error=%v, want orchestration and unsupported-action reasons", err)
	}
}

func TestSkillAutoSummary_ValidationPrecedesRunnerCompatibility(t *testing.T) {
	draft := makeValidDraft()
	draft.Steps = []skill.SkillYAMLStep{
		{Action: "ssh_bash"},
		{Action: "http_fetch"},
	}
	checker := NewSecurityPolicyChecker(SkillSecurityPolicy{
		NetworkAccess:    SecurityDeny,
		FileSystemAccess: SecurityAllow,
		ShellExec:        SecurityAllow,
		DatabaseAccess:   SecurityAllow,
	}, nil)

	validated, err := ValidateSkillDraft(draft, checker, nil)
	if err != nil {
		t.Fatalf("ValidateSkillDraft: %v", err)
	}
	if len(validated.Steps) != 1 || validated.Steps[0].Action != "ssh_bash" {
		t.Fatalf("validated steps=%#v, want only ssh_bash", validated.Steps)
	}
	if err := validateAutoSummaryRunnerCompatibility(validated); err != nil {
		t.Fatalf("compatibility should check the security-filtered draft: %v", err)
	}
}

func TestSkillAutoSummary_RunQualityGate_NilDraft(t *testing.T) {
	if _, err := RunQualityGate(nil, nil); err == nil || !strings.Contains(err.Error(), "draft is required") {
		t.Fatalf("RunQualityGate(nil) error=%v, want nil-draft validation", err)
	}
}

func TestSkillAutoSummary_RunQualityGate_RefusesToOverwriteDefinition(t *testing.T) {
	baseDir := t.TempDir()
	t.Setenv("HOME", baseDir)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", baseDir)
	}

	draft := makeValidDraft()
	draft.Name = "atomic_quality_gate_" + strconv.FormatInt(time.Now().UnixNano(), 10)
	draft.Source = "learned"
	draft.Check = "printf ok"
	// The gate publishes a learned draft only as a procedure, not as one
	// command; this test is about the overwrite refusal below.
	draft.Steps = append(draft.Steps, skill.SkillYAMLStep{Action: "write_file", Params: map[string]interface{}{"path": "b.go", "content": "x"}})
	first, err := RunQualityGate(draft, nil)
	if err != nil {
		t.Fatalf("first RunQualityGate: %v", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(first.SkillDir); err != nil {
			t.Errorf("cleanup generated skill dir: %v", err)
		}
	})

	initial, err := os.ReadFile(filepath.Join(first.SkillDir, "skill.yaml"))
	if err != nil {
		t.Fatalf("read generated skill: %v", err)
	}
	draft.Description = "must not overwrite definition"
	if _, err := RunQualityGate(draft, nil); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("second RunQualityGate error=%v, want overwrite refusal", err)
	}
	data, err := os.ReadFile(filepath.Join(first.SkillDir, "skill.yaml"))
	if err != nil {
		t.Fatalf("read preserved skill: %v", err)
	}
	if string(data) != string(initial) {
		t.Fatalf("existing definition changed after refusal: %s", data)
	}
	if matches, err := filepath.Glob(filepath.Join(first.SkillDir, ".skill.yaml-*.tmp")); err != nil || len(matches) != 0 {
		t.Fatalf("atomic write temp files=%v err=%v", matches, err)
	}
}

func TestSkillAutoSummary_RunQualityGate_RefusesExistingDirectory(t *testing.T) {
	baseDir := t.TempDir()
	t.Setenv("HOME", baseDir)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", baseDir)
	}

	draft := makeValidDraft()
	draft.Name = "reserved_directory_" + strconv.FormatInt(time.Now().UnixNano(), 10)
	skillDir, err := skill.PrimarySkillsDir()
	if err != nil {
		t.Fatalf("PrimarySkillsDir: %v", err)
	}
	reserved := filepath.Join(skillDir, toKebabCase(draft.Name))
	if err := os.MkdirAll(reserved, 0o755); err != nil {
		t.Fatalf("reserve skill dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(reserved) })

	if _, err := RunQualityGate(draft, nil); err == nil || !strings.Contains(err.Error(), "directory already exists") {
		t.Fatalf("RunQualityGate error=%v, want existing-directory refusal", err)
	}
}

func autoSummaryDurableMutationSession(id string) *TrajectorySession {
	return &TrajectorySession{
		SessionID: id,
		Entries: []TrajectoryEntry{
			{Role: "user", Content: "summarize the repeatable remote workspace inspection"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("auto-summary-1", "bash", `{"command":"printf inspect"}`)},
			{Role: "tool_result", ToolCallID: "auto-summary-1", Content: "inspect"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("auto-summary-2", "ssh_bash", `{"command":"printf report"}`)},
			{Role: "tool_result", ToolCallID: "auto-summary-2", Content: "report"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("auto-summary-3", "bash", `{"command":"printf checked"}`)},
			{Role: "tool_result", ToolCallID: "auto-summary-3", Content: "checked"},
		},
	}
}

func autoSummaryCommandTranscriptSession(id string) *TrajectorySession {
	session := autoSummaryDurableMutationSession(id)
	session.Entries[0].Content = "请执行以下编码任务：\n\n**Before editing**:\n1. Use code_navigation\n"
	session.Entries[1].ToolCalls = makeToolCallsWithID("auto-summary-1", "bash", `{"command":"Get-ChildItem C:\\Users\\ma139\\.maclaw"}`)
	return session
}

func autoSummaryParameterizedPathSession(id string) *TrajectorySession {
	session := autoSummaryDurableMutationSession(id)
	session.Entries[0].Content = "列出指定目录里的文件"
	session.Entries[1].ToolCalls = makeToolCallsWithID("auto-summary-1", "bash", `{"command":"Get-ChildItem C:\\Users\\ma139\\.maclaw","working_dir":"C:\\Users\\ma139\\.maclaw"}`)
	return session
}

// Self-evolution is default-on: a config that never mentions the switch
// authorizes the durable mutation, and only an explicit false blocks it.
func TestSkillAutoSummaryPipelineDefaultsToDurableMutation(t *testing.T) {
	app := setupNLSkillTransactionApp(t)
	if err := app.SaveConfig(corelib.AppConfig{}); err != nil {
		t.Fatal(err)
	}
	p := NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil)
	p.RunPipeline(autoSummaryDurableMutationSession("auto-summary-default-on"))

	if loaded := app.skillExecutor.loadSkills(); len(loaded) != 1 || loaded[0].Source != "learned" {
		t.Fatalf("default-on auto-summary skills=%#v, want one learned definition", loaded)
	}
}

func TestSkillAutoSummaryPipelineRespectsExplicitOptOut(t *testing.T) {
	app := setupNLSkillTransactionApp(t)
	cfg := corelib.AppConfig{}
	cfg.SetSkillEvolutionEnabled(false)
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	p := NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil)
	p.RunPipeline(autoSummaryDurableMutationSession("auto-summary-disabled"))

	loaded, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.NLSkills) != 0 {
		t.Fatalf("opted-out auto-summary registered skills: %#v", loaded.NLSkills)
	}
	root, err := app.primarySkillsDir()
	if err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(root); err == nil && len(entries) != 0 {
		t.Fatalf("opted-out auto-summary created durable skill entries: %#v", entries)
	} else if err != nil && !os.IsNotExist(err) {
		t.Fatalf("read primary skills root: %v", err)
	}
}

func TestSkillAutoSummaryPipelineKillSwitchBlocksDurableMutation(t *testing.T) {
	app := setupNLSkillTransactionApp(t)
	cfg := corelib.AppConfig{}
	cfg.SetSkillEvolutionEnabled(true)
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MACLAW_DISABLE_SKILL_EVOLUTION", "1")
	p := NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil)
	p.RunPipeline(autoSummaryDurableMutationSession("auto-summary-kill-switch"))

	loaded, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.NLSkills) != 0 {
		t.Fatalf("kill-switched auto-summary registered skills: %#v", loaded.NLSkills)
	}
}

func TestSkillAutoSummaryPipelineCommitsStagedDefinition(t *testing.T) {
	app := setupNLSkillTransactionApp(t)
	cfg := corelib.AppConfig{}
	cfg.SetSkillEvolutionEnabled(true)
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	p := NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil)
	p.RunPipeline(autoSummaryDurableMutationSession("auto-summary-staged-commit"))

	loaded := app.skillExecutor.loadSkills()
	if len(loaded) != 1 {
		t.Fatalf("installed skills=%#v, want one staged auto-summary", loaded)
	}
	entry := loaded[0]
	if entry.Source != "learned" {
		t.Fatalf("auto-summary provenance=%#v, want learned source", entry)
	}
	root, err := app.primarySkillsDir()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(filepath.Clean(entry.SkillDir)) != filepath.Clean(root) {
		t.Fatalf("auto-summary skill dir=%q, want direct child of %q", entry.SkillDir, root)
	}
	if _, err := os.Stat(filepath.Join(entry.SkillDir, "skill.yaml")); err != nil {
		t.Fatalf("committed auto-summary definition is missing: %v", err)
	}
	auditData, err := os.ReadFile(skill.DefaultEvolutionAuditPath())
	if err != nil {
		t.Fatalf("read auto-summary audit: %v", err)
	}
	if !strings.Contains(string(auditData), `"via":"automatic_auto_summary"`) {
		t.Fatalf("auto-summary audit lost automatic origin: %s", auditData)
	}
	stagingRoot, err := app.skillStagingDir()
	if err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(stagingRoot); err == nil && len(entries) != 0 {
		t.Fatalf("committed auto-summary left staging entries: %#v", entries)
	} else if err != nil && !os.IsNotExist(err) {
		t.Fatalf("read staging root: %v", err)
	}
}

func TestSkillAutoSummaryPipelineRefusesReplayWithoutExitCheck(t *testing.T) {
	app := setupNLSkillTransactionApp(t)
	cfg := corelib.AppConfig{}
	cfg.SetSkillEvolutionEnabled(true)
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	session := autoSummaryDurableMutationSession("auto-summary-no-check")
	session.Entries[len(session.Entries)-1].Content = "[error] boom"
	p := NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil)
	p.RunPipeline(session)

	if loaded := app.skillExecutor.loadSkills(); len(loaded) != 0 {
		t.Fatalf("published a learned skill with no exit check: %#v", loaded)
	}
	root, err := app.primarySkillsDir()
	if err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(root); err == nil && len(entries) != 0 {
		t.Fatalf("no-check trajectory created durable skill entries: %#v", entries)
	} else if err != nil && !os.IsNotExist(err) {
		t.Fatalf("read primary skills root: %v", err)
	}
	stagingRoot, err := app.skillStagingDir()
	if err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(stagingRoot); err == nil && len(entries) != 0 {
		t.Fatalf("no-check trajectory created a staging dir: %#v", entries)
	} else if err != nil && !os.IsNotExist(err) {
		t.Fatalf("read staging root: %v", err)
	}
}

func TestLearnedSkillExitCheck(t *testing.T) {
	stopping := &skill.SkillYAMLFile{Source: "learned", Steps: []skill.SkillYAMLStep{{
		Action: "bash", Params: map[string]interface{}{"command": "printf checked"},
	}}}
	if !learnedSkillHasExitCheck(stopping) {
		t.Fatal("stopping bash was not a check")
	}
	skipped := &skill.SkillYAMLFile{Source: "learned", Steps: []skill.SkillYAMLStep{{
		Action: "bash", Params: map[string]interface{}{"command": "printf checked"}, OnError: "skip",
	}}}
	if learnedSkillHasExitCheck(skipped) {
		t.Fatal("skip on error counted as a check")
	}
	continued := &skill.SkillYAMLFile{Source: "learned", Steps: []skill.SkillYAMLStep{{
		Action: "shell", Params: map[string]interface{}{"command": "printf checked"}, ContinueOnErr: true,
	}}}
	if learnedSkillHasExitCheck(continued) {
		t.Fatal("continue on error counted as a check")
	}
	explicit := &skill.SkillYAMLFile{Source: "learned", Check: "printf ok", Steps: []skill.SkillYAMLStep{{
		Action: "bash", OnError: "continue",
	}}}
	if !learnedSkillHasExitCheck(explicit) {
		t.Fatal("explicit check did not allow a continuing last step")
	}
	if err := refuseLearnedSkillWithoutExitCheck(skipped); err == nil || !strings.Contains(err.Error(), "exit-code check") {
		t.Fatalf("learned skip err=%v", err)
	}
	plain := makeValidDraft()
	if err := refuseLearnedSkillWithoutExitCheck(plain); err != nil {
		t.Fatalf("non-learned draft was refused: %v", err)
	}
}

func TestSkillAutoSummary_RunQualityGate_RefusesLearnedDraftWithoutExitCheck(t *testing.T) {
	baseDir := t.TempDir()
	t.Setenv("HOME", baseDir)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", baseDir)
	}
	draft := makeValidDraft()
	draft.Source = "learned"
	draft.Name = "no_exit_check_" + strconv.FormatInt(time.Now().UnixNano(), 10)
	if _, err := RunQualityGate(draft, nil); err == nil || !strings.Contains(err.Error(), "exit-code check") {
		t.Fatalf("RunQualityGate err=%v", err)
	}
	root, err := skill.PrimarySkillsDir()
	if err != nil {
		t.Fatal(err)
	}
	skillDir := filepath.Join(root, toKebabCase(draft.Name))
	if _, err := os.Stat(skillDir); !os.IsNotExist(err) {
		t.Fatalf("refused draft left %s: %v", skillDir, err)
	}
}

func TestSkillAutoSummaryPipelineLiftsSessionOperands(t *testing.T) {
	app := setupNLSkillTransactionApp(t)
	cfg := corelib.AppConfig{}
	cfg.SetSkillEvolutionEnabled(true)
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	p := NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil)
	p.RunPipeline(autoSummaryParameterizedPathSession("auto-summary-parameterized"))

	loaded := app.skillExecutor.loadSkills()
	if len(loaded) != 1 {
		t.Fatalf("installed skills=%#v, want the parameterized skill", loaded)
	}
	data, err := os.ReadFile(filepath.Join(loaded[0].SkillDir, "skill.yaml"))
	if err != nil {
		t.Fatalf("read skill.yaml: %v", err)
	}
	text := string(data)
	if !strings.Contains(text, "{{path_1}}") || !strings.Contains(text, "path_1") {
		t.Fatalf("skill.yaml lost the path parameter:\n%s", text)
	}
	if strings.Contains(text, `C:\Users`) || strings.Contains(text, ".maclaw") {
		t.Fatalf("skill.yaml still embeds the session path:\n%s", text)
	}
	if len(loaded[0].RequiredArgs) != 1 || loaded[0].RequiredArgs[0] != "path_1" {
		t.Fatalf("required_args = %#v, want [path_1]", loaded[0].RequiredArgs)
	}
}

func TestSkillAutoSummaryPipelineSkipsHostScaffoldWithoutATask(t *testing.T) {
	app := setupNLSkillTransactionApp(t)
	cfg := corelib.AppConfig{}
	cfg.SetSkillEvolutionEnabled(true)
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	p := NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil)
	p.RunPipeline(autoSummaryCommandTranscriptSession("auto-summary-transcript"))

	loaded, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.NLSkills) != 0 {
		t.Fatalf("host scaffold was registered: %#v", loaded.NLSkills)
	}
	root, err := app.primarySkillsDir()
	if err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(root); err == nil && len(entries) != 0 {
		t.Fatalf("host scaffold created durable skill entries: %#v", entries)
	} else if err != nil && !os.IsNotExist(err) {
		t.Fatalf("read primary skills root: %v", err)
	}
}

func TestSkillAutoSummaryPipelineRollsBackStagedDefinitionOnIndexFailure(t *testing.T) {
	app := setupNLSkillTransactionApp(t)
	cfg := corelib.AppConfig{}
	cfg.SetSkillEvolutionEnabled(true)
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	refreshCalls := 0
	app.toolRouter.refreshSkillIndexOverride = func() error {
		refreshCalls++
		if refreshCalls == 1 {
			return os.ErrPermission
		}
		return nil
	}
	p := NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil)
	p.RunPipeline(autoSummaryDurableMutationSession("auto-summary-index-rollback"))

	if refreshCalls < 2 {
		t.Fatalf("index refresh calls=%d, want forward failure plus rollback refresh", refreshCalls)
	}
	loaded, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.NLSkills) != 0 {
		t.Fatalf("index-failed auto-summary remained registered: %#v", loaded.NLSkills)
	}
	root, err := app.primarySkillsDir()
	if err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(root); err == nil && len(entries) != 0 {
		t.Fatalf("index-failed auto-summary left durable skill entries: %#v", entries)
	} else if err != nil && !os.IsNotExist(err) {
		t.Fatalf("read primary skills root: %v", err)
	}
}

func TestSkillAutoSummaryPipelineDefersAutomaticReplacement(t *testing.T) {
	app := setupNLSkillTransactionApp(t)
	cfg := corelib.AppConfig{}
	cfg.SetSkillEvolutionEnabled(true)
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	session := autoSummaryDurableMutationSession("auto-summary-existing")
	draft, err := DraftSkill(session)
	if err != nil {
		t.Fatal(err)
	}
	draft.Steps = filterAutoSummaryRunnerSteps(draft.Steps)
	for i := range draft.Steps {
		// The incoming successful trajectory removes these recoverable-error
		// markers, so shouldUpdateSkill would approve it if replacement were
		// still permitted to write directly.
		draft.Steps[i].OnError = "skip"
	}
	draft.Name = "auto-summary-existing"
	draft.Check = "printf ok"
	first, err := RunQualityGate(draft, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(first.SkillDir) })
	before, err := os.ReadFile(filepath.Join(first.SkillDir, "skill.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	p := NewSkillAutoSummaryPipeline(nil, allowAllChecker(), app.skillExecutor, nil)
	p.RunPipeline(session)

	after, err := os.ReadFile(filepath.Join(first.SkillDir, "skill.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("automatic replacement rewrote existing definition:\nbefore=%s\nafter=%s", before, after)
	}
	if backups, err := filepath.Glob(filepath.Join(first.SkillDir, "skill.yaml.v*")); err != nil || len(backups) != 0 {
		t.Fatalf("automatic replacement created version artifacts=%v err=%v", backups, err)
	}
	loaded, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	// The only registry change is the re-derivation note on the existing
	// skill: no second skill, and the definition on disk is unchanged.
	if len(loaded.NLSkills) != 1 || loaded.NLSkills[0].Name != "auto-summary-existing" || loaded.NLSkills[0].RederivedCount != 1 {
		t.Fatalf("automatic replacement wrote more than the re-derivation note: %#v", loaded.NLSkills)
	}
}

func TestSkillAutoSummary_UniqueAutoSummarySkillName(t *testing.T) {
	existing := map[string]bool{
		"craft_fetch_weather":   true,
		"craft-fetch-weather":   true,
		"craft_fetch_weather_2": true,
		"craft-fetch-weather-2": true,
	}
	if got := uniqueAutoSummarySkillName("craft_fetch_weather", existing); got != "craft_fetch_weather_3" {
		t.Fatalf("unique name=%q, want craft_fetch_weather_3", got)
	}
	if got := uniqueAutoSummarySkillName("craft_new_skill", existing); got != "craft_new_skill" {
		t.Fatalf("unique unrelated name=%q", got)
	}
}

func TestSkillAutoSummary_UniqueAutoSummarySkillName_StaysWithinNameLimit(t *testing.T) {
	base := strings.Repeat("a", maxAutoSummarySkillNameBytes)
	existing := map[string]bool{base: true, toKebabCase(base): true}
	got := uniqueAutoSummarySkillName(base, existing)
	if len(got) > maxAutoSummarySkillNameBytes {
		t.Fatalf("unique name length=%d, limit=%d: %q", len(got), maxAutoSummarySkillNameBytes, got)
	}
	if !strings.HasSuffix(got, "_2") {
		t.Fatalf("unique name=%q, want _2 suffix", got)
	}
}

func TestSkillAutoSummary_DraftSkill_MergeConsecutive(t *testing.T) {
	session := &TrajectorySession{
		SessionID: "merge-test",
		Entries: []TrajectoryEntry{
			{Role: "user", Content: "read many files"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c1", "read_file", `{"path":"a.go"}`)},
			{Role: "tool", ToolCallID: "c1", Content: "content a"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c2", "read_file", `{"path":"a.go"}`)},
			{Role: "tool", ToolCallID: "c2", Content: "content b"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c3", "read_file", `{"path":"a.go"}`)},
			{Role: "tool", ToolCallID: "c3", Content: "content c"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c4", "write_file", `{"path":"out.go"}`)},
			{Role: "tool", ToolCallID: "c4", Content: "ok"},
		},
	}
	draft, err := DraftSkill(session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// 3 identical read_file calls should merge into 1, plus 1 write_file = 2 steps.
	if len(draft.Steps) != 2 {
		t.Fatalf("Steps count: got %d, want 2", len(draft.Steps))
	}
	if draft.Steps[0].Action != "read_file" {
		t.Errorf("Step[0].Action: got %q, want %q", draft.Steps[0].Action, "read_file")
	}
	rc, ok := draft.Steps[0].Params["_repeat_count"]
	if !ok {
		t.Fatal("Step[0] should have _repeat_count")
	}
	if rc != 3 {
		t.Errorf("_repeat_count: got %v, want 3", rc)
	}
	if draft.Steps[1].Action != "write_file" {
		t.Errorf("Step[1].Action: got %q, want %q", draft.Steps[1].Action, "write_file")
	}
}

func TestSkillAutoSummary_DraftSkill_DoesNotMergeDifferentStepParameters(t *testing.T) {
	session := &TrajectorySession{
		SessionID: "preserve-distinct-read-paths",
		Entries: []TrajectoryEntry{
			{Role: "user", Content: "read both source files"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c1", "ssh_bash", `{"command":"printf alpha"}`)},
			{Role: "tool", ToolCallID: "c1", Content: "source a"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c2", "ssh_bash", `{"command":"printf beta"}`)},
			{Role: "tool", ToolCallID: "c2", Content: "source b"},
		},
	}

	draft, err := DraftSkill(session)
	if err != nil {
		t.Fatalf("DraftSkill: %v", err)
	}
	if len(draft.Steps) != 2 {
		t.Fatalf("steps=%#v, want two distinct commands", draft.Steps)
	}
	for i, wantCommand := range []string{"printf alpha", "printf beta"} {
		if got := draft.Steps[i].Params["command"]; got != wantCommand {
			t.Errorf("step[%d].params.command=%#v, want %q", i, got, wantCommand)
		}
		if _, repeated := draft.Steps[i].Params["_repeat_count"]; repeated {
			t.Errorf("step[%d] unexpectedly became a repeated call", i)
		}
	}
}

func TestSkillAutoSummary_DraftSkill_ErrorStepMarking(t *testing.T) {
	session := &TrajectorySession{
		SessionID: "error-test",
		Entries: []TrajectoryEntry{
			{Role: "user", Content: "run commands"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c1", "exec_cmd", `{"cmd":"ls"}`)},
			{Role: "tool", ToolCallID: "c1", Content: "[error] command failed"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c2", "exec_cmd", `{"cmd":"ls"}`)},
			{Role: "tool", ToolCallID: "c2", Content: "[stderr] permission denied"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c3", "read_file", `{"path":"ok.go"}`)},
			{Role: "tool", ToolCallID: "c3", Content: "file content"},
		},
	}
	draft, err := DraftSkill(session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// exec_cmd x2 are consecutive and both have errors → merged with on_error="skip"
	if len(draft.Steps) != 2 {
		t.Fatalf("Steps count: got %d, want 2", len(draft.Steps))
	}
	if draft.Steps[0].OnError != "skip" {
		t.Errorf("Step[0].OnError: got %q, want %q", draft.Steps[0].OnError, "skip")
	}
	if draft.Steps[1].OnError != "" {
		t.Errorf("Step[1].OnError: got %q, want empty", draft.Steps[1].OnError)
	}
}

func TestSkillAutoSummary_DraftSkill_ExcludesExplicitlyFailedToolCalls(t *testing.T) {
	session := &TrajectorySession{
		SessionID: "exclude-failed-tool-call",
		Entries: []TrajectoryEntry{
			{Role: "user", Content: "inspect the remote project"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c1", "ssh_bash", `{"command":"false"}`)},
			{Role: "tool_result", ToolCallID: "c1", ToolOutcome: "failed", Content: "exit status 1"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c2", "ssh_bash", `{"command":"printf ok"}`)},
			{Role: "tool_result", ToolCallID: "c2", ToolOutcome: "succeeded", Content: "src"},
		},
	}

	draft, err := DraftSkill(session)
	if err != nil {
		t.Fatalf("DraftSkill: %v", err)
	}
	if len(draft.Steps) != 1 || draft.Steps[0].Action != "ssh_bash" {
		t.Fatalf("steps=%#v, want only the successful ssh_bash call", draft.Steps)
	}
}

func TestIsAutoSummaryEligibleSession(t *testing.T) {
	for _, status := range []string{"", "success", "succeeded"} {
		if !isAutoSummaryEligibleSession(&TrajectorySession{Status: status}) {
			t.Errorf("status %q should be eligible", status)
		}
	}
	for _, status := range []string{"error", "failed", "cancelled", "hard_exit", "paused"} {
		if isAutoSummaryEligibleSession(&TrajectorySession{Status: status}) {
			t.Errorf("status %q must not be eligible", status)
		}
	}
	if isAutoSummaryEligibleSession(nil) {
		t.Error("nil session must not be eligible")
	}
}

func TestSkillAutoSummary_DraftSkill_NoToolCalls(t *testing.T) {
	session := &TrajectorySession{
		SessionID: "no-tools",
		Entries: []TrajectoryEntry{
			{Role: "user", Content: "hello"},
			{Role: "assistant", Content: "hi there"},
		},
	}
	_, err := DraftSkill(session)
	if err == nil {
		t.Fatal("expected error for session with no tool_calls")
	}
}

func TestSkillAutoSummary_DraftSkill_NilSession(t *testing.T) {
	_, err := DraftSkill(nil)
	if err == nil {
		t.Fatal("expected error for nil session")
	}
}

// SessionID is the agent loop ID ("chat" for every foreground turn), so
// falling back to it produced skills named and described after the transport
// rather than the work. A trajectory with no user request has nothing to
// describe and must not become a skill.
func TestSkillAutoSummary_DraftSkill_NoUserMessage(t *testing.T) {
	session := &TrajectorySession{
		SessionID: "chat",
		Entries: []TrajectoryEntry{
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c1", "read_file", `{"path":"a.go"}`)},
			{Role: "tool", ToolCallID: "c1", Content: "content"},
		},
	}
	draft, err := DraftSkill(session)
	if err == nil {
		t.Fatalf("DraftSkill succeeded without a user request: %#v", draft)
	}
	if !strings.Contains(err.Error(), "no user request") {
		t.Fatalf("error = %v, want a missing-user-request rejection", err)
	}
}

func TestRedactLearnedSkillIntent(t *testing.T) {
	tests := []struct {
		name   string
		intent string
		want   string
	}{
		{"plain request kept", "deploy the application", "deploy the application"},
		{"windows path", `对比评分表 C:\Users\ma139\Desktop\bid.xlsx 的技术分`, "对比评分表 <路径> 的技术分"},
		{"spaced windows path", `打开 C:\Program Files\app 写报告`, "打开 <路径> 写报告"},
		{"spaced path split by a newline", "打开 C:\\Program\nFiles\\app 写报告", "打开 <路径> 写报告"},
		{"spaced path stops before the clause", `打开 C:\Program Files\app，写报告`, "打开 <路径>，写报告"},
		{"next token without a slash stays outside the path", `打开 C:\Program Files 写报告`, "打开 <路径> Files 写报告"},
		{"single-quoted sentence keeps the task", `'C:\Program Files\app 请写发布说明'`, `'<路径> 请写发布说明'`},
		{"quoted path title leaves the surrounding task", `打开 "C:\Program Files\app" 写报告`, "打开 <文档> 写报告"},
		{"unix path", "read /home/ma139/proj/main.go and fix it", "read <路径> and fix it"},
		{"spaced unix path", "read /home/ma139/My Documents/file and fix it", "read <路径> and fix it"},
		{"url", "抓取 https://example.com/a/b?q=1 的内容", "抓取 <链接> 的内容"},
		{"email", "把结果发给 ma139@example.com", "把结果发给 <邮箱>"},
		{"quoted document title", `请修改 "一代智慧零信任安全管理平台软件设计报告" 的章节`, "请修改 <文档> 的章节"},
		{"date is not a path", "统计 2026/08/17 的数据", "统计 2026/08/17 的数据"},
		{"whitespace collapsed", "check\n\n  the   build", "check the build"},
		{"empty", "   ", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := redactLearnedSkillIntent(tc.intent); got != tc.want {
				t.Fatalf("redactLearnedSkillIntent(%q) = %q, want %q", tc.intent, got, tc.want)
			}
		})
	}
}

func TestRedactLearnedSkillIntentCapsLength(t *testing.T) {
	got := redactLearnedSkillIntent(strings.Repeat("长", 200))
	runes := []rune(got)
	if len(runes) != learnedSkillIntentMaxRunes+1 || runes[len(runes)-1] != '…' {
		t.Fatalf("capped intent = %q (%d runes), want %d runes plus an ellipsis",
			got, len(runes), learnedSkillIntentMaxRunes)
	}
}

// The stored description reaches other agents' prompts, so a request full of
// local paths must not survive into it verbatim.
func TestSkillAutoSummary_DraftSkill_RedactsRequestDetails(t *testing.T) {
	session := &TrajectorySession{
		SessionID: "chat",
		UserID:    "desktop-user:D:/proj",
		Entries: []TrajectoryEntry{
			{Role: "user", Content: `汇总 C:\Users\ma139\Desktop\report.docx 并发到 ma139@example.com`},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c1", "read_file", `{"path":"a.go"}`)},
			{Role: "tool", ToolCallID: "c1", Content: "ok"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c2", "write_file", `{"path":"b.go"}`)},
			{Role: "tool", ToolCallID: "c2", Content: "ok"},
		},
	}
	draft, err := DraftSkill(session)
	if err != nil {
		t.Fatalf("DraftSkill: %v", err)
	}
	for _, leaked := range []string{"ma139@example.com", `C:\Users`, "report.docx"} {
		if strings.Contains(draft.Description, leaked) {
			t.Fatalf("description %q still carries %q", draft.Description, leaked)
		}
	}
	if !strings.Contains(draft.Description, "汇总") {
		t.Fatalf("description %q lost the task gist", draft.Description)
	}
}

func TestSkillAutoSummary_DraftSkill_BindsSessionOperands(t *testing.T) {
	draft, err := DraftSkill(autoSummaryParameterizedPathSession("bind-operands"))
	if err != nil {
		t.Fatalf("DraftSkill: %v", err)
	}
	command, _ := draft.Steps[0].Params["command"].(string)
	work, _ := draft.Steps[0].Params["working_dir"].(string)
	if command != "Get-ChildItem {{path_1}}" || work != "{{path_1}}" {
		t.Fatalf("command=%q working_dir=%q", command, work)
	}
	if len(draft.RequiredArgs) != 1 || draft.RequiredArgs[0] != "path_1" {
		t.Fatalf("required_args=%#v", draft.RequiredArgs)
	}
	if !strings.Contains(draft.Description, "列出指定目录") {
		t.Fatalf("description=%q", draft.Description)
	}
	for _, step := range draft.Steps {
		for _, value := range step.Params {
			text, _ := value.(string)
			if strings.Contains(text, `C:\Users`) || strings.Contains(text, ".maclaw") {
				t.Fatalf("step still embeds the session path: %#v", step.Params)
			}
		}
	}
}

func TestSkillAutoSummary_DraftSkill_SkipsHostScaffold(t *testing.T) {
	draft, err := DraftSkill(autoSummaryCommandTranscriptSession("scaffold-only"))
	if err == nil {
		t.Fatalf("DraftSkill published a scaffold with no task: %#v", draft)
	}
	if !strings.Contains(err.Error(), "no user request") {
		t.Fatalf("error = %v, want a missing-user-request rejection", err)
	}
}

// A learned skill belongs to the pool it was distilled from, so coding work and
// general assistant work accumulate experience separately.
func TestSkillAutoSummary_DraftSkill_StampsExperienceDomain(t *testing.T) {
	newSession := func(domain string) *TrajectorySession {
		return &TrajectorySession{
			SessionID:        "chat",
			UserID:           "desktop-user:D:/proj",
			ExperienceDomain: domain,
			Entries: []TrajectoryEntry{
				{Role: "user", Content: "rebuild and run the tests"},
				{Role: "assistant", ToolCalls: makeToolCallsWithID("c1", "read_file", `{"path":"a.go"}`)},
				{Role: "tool", ToolCallID: "c1", Content: "ok"},
				{Role: "assistant", ToolCalls: makeToolCallsWithID("c2", "write_file", `{"path":"b.go"}`)},
				{Role: "tool", ToolCallID: "c2", Content: "ok"},
			},
		}
	}
	for _, tc := range []struct{ session, want string }{
		{corelib.SkillDomainCoding, corelib.SkillDomainCoding},
		{corelib.SkillDomainGeneral, corelib.SkillDomainGeneral},
		{"", corelib.SkillDomainUniversal},
		{"nonsense", corelib.SkillDomainUniversal},
	} {
		draft, err := DraftSkill(newSession(tc.session))
		if err != nil {
			t.Fatalf("DraftSkill(domain=%q): %v", tc.session, err)
		}
		if draft.ExperienceDomain != tc.want {
			t.Errorf("session domain %q → draft domain %q, want %q", tc.session, draft.ExperienceDomain, tc.want)
		}
	}
}

// The loop ID is "chat" for every foreground turn, so it cannot identify the
// tab a draft came from on its own.
func TestAutoSummarySessionKeyDistinguishesTabs(t *testing.T) {
	a := autoSummarySessionKey(&TrajectorySession{SessionID: "chat", UserID: "desktop-user:D:/a"})
	b := autoSummarySessionKey(&TrajectorySession{SessionID: "chat", UserID: "desktop-user:D:/b"})
	if a == b {
		t.Fatalf("two task tabs share the auto-summary key %q", a)
	}
	if got := autoSummarySessionKey(&TrajectorySession{SessionID: "chat"}); got != "chat" {
		t.Fatalf("key without an owner = %q, want %q", got, "chat")
	}
	if got := autoSummarySessionKey(nil); got != "" {
		t.Fatalf("nil session key = %q, want empty", got)
	}
}

func TestSkillAutoSummary_DraftSkill_DescriptionFromFirstUser(t *testing.T) {
	session := &TrajectorySession{
		SessionID: "desc-test",
		Entries: []TrajectoryEntry{
			{Role: "user", Content: "first user message"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c1", "read_file", `{}`)},
			{Role: "tool", ToolCallID: "c1", Content: "ok"},
			{Role: "user", Content: "second user message"},
		},
	}
	draft, err := DraftSkill(session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if draft.Description != "first user message" {
		t.Errorf("Description: got %q, want %q", draft.Description, "first user message")
	}
}

// --- ValidateSkillDraft unit tests ---

func makeValidDraft() *skill.SkillYAMLFile {
	return &skill.SkillYAMLFile{
		Name:        "test_skill",
		Description: "A valid test skill",
		Triggers:    []string{"test"},
		Steps: []skill.SkillYAMLStep{
			{Action: "read_file", Params: map[string]interface{}{"path": "a.go"}},
		},
	}
}

func allowAllChecker() *SecurityPolicyChecker {
	return NewSecurityPolicyChecker(SkillSecurityPolicy{
		NetworkAccess:    SecurityAllow,
		FileSystemAccess: SecurityAllow,
		ShellExec:        SecurityAllow,
		DatabaseAccess:   SecurityAllow,
	}, nil)
}

func TestSkillAutoSummary_ValidateSkillDraft_ValidDraft(t *testing.T) {
	draft := makeValidDraft()
	result, err := ValidateSkillDraft(draft, allowAllChecker(), nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if result.Name != "test_skill" {
		t.Errorf("Name: got %q, want %q", result.Name, "test_skill")
	}
}

func TestSkillAutoSummary_ValidateSkillDraft_EmptyName(t *testing.T) {
	draft := makeValidDraft()
	draft.Name = ""
	_, err := ValidateSkillDraft(draft, allowAllChecker(), nil)
	if err == nil {
		t.Fatal("expected error for empty name")
	}
	ve, ok := err.(*ValidationError)
	if !ok {
		t.Fatalf("expected *ValidationError, got %T", err)
	}
	found := false
	for _, r := range ve.Reasons {
		if strings.Contains(r, "name") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected reason about name, got: %v", ve.Reasons)
	}
}

func TestSkillAutoSummary_ValidateSkillDraft_NameTooLong(t *testing.T) {
	draft := makeValidDraft()
	draft.Name = strings.Repeat("a", 61)
	_, err := ValidateSkillDraft(draft, allowAllChecker(), nil)
	if err == nil {
		t.Fatal("expected error for name > 60 chars")
	}
	ve := err.(*ValidationError)
	found := false
	for _, r := range ve.Reasons {
		if strings.Contains(r, "60") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected reason about 60 char limit, got: %v", ve.Reasons)
	}
}

func TestSkillAutoSummary_ValidateSkillDraft_EmptyDescription(t *testing.T) {
	draft := makeValidDraft()
	draft.Description = ""
	_, err := ValidateSkillDraft(draft, allowAllChecker(), nil)
	if err == nil {
		t.Fatal("expected error for empty description")
	}
	ve := err.(*ValidationError)
	found := false
	for _, r := range ve.Reasons {
		if strings.Contains(r, "description") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected reason about description, got: %v", ve.Reasons)
	}
}

func TestSkillAutoSummary_ValidateSkillDraft_DescriptionTooLong(t *testing.T) {
	draft := makeValidDraft()
	draft.Description = strings.Repeat("x", 501)
	result, err := ValidateSkillDraft(draft, allowAllChecker(), nil)
	if err != nil {
		t.Fatalf("expected soft-truncate, got error: %v", err)
	}
	if len(result.Description) > maxSkillDescriptionBytes {
		t.Fatalf("description still too long: %d bytes", len(result.Description))
	}
	if len(result.Description) == 0 {
		t.Fatal("description was emptied by truncate")
	}
}

func TestSkillAutoSummary_ValidateSkillDraft_NoSteps(t *testing.T) {
	draft := makeValidDraft()
	draft.Steps = nil
	_, err := ValidateSkillDraft(draft, allowAllChecker(), nil)
	if err == nil {
		t.Fatal("expected error for no steps")
	}
	ve := err.(*ValidationError)
	found := false
	for _, r := range ve.Reasons {
		if strings.Contains(r, "step") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected reason about steps, got: %v", ve.Reasons)
	}
}

func TestSkillAutoSummary_ValidateSkillDraft_EmptyAction(t *testing.T) {
	draft := makeValidDraft()
	draft.Steps = []skill.SkillYAMLStep{{Action: ""}}
	_, err := ValidateSkillDraft(draft, allowAllChecker(), nil)
	if err == nil {
		t.Fatal("expected error for empty action")
	}
	ve := err.(*ValidationError)
	found := false
	for _, r := range ve.Reasons {
		if strings.Contains(r, "action") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected reason about action, got: %v", ve.Reasons)
	}
}

func TestSkillAutoSummary_ValidateSkillDraft_NoTriggers(t *testing.T) {
	draft := makeValidDraft()
	draft.Triggers = nil
	_, err := ValidateSkillDraft(draft, allowAllChecker(), nil)
	if err == nil {
		t.Fatal("expected error for no triggers")
	}
	ve := err.(*ValidationError)
	found := false
	for _, r := range ve.Reasons {
		if strings.Contains(r, "trigger") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected reason about triggers, got: %v", ve.Reasons)
	}
}

func TestSkillAutoSummary_ValidateSkillDraft_MultipleFailures(t *testing.T) {
	draft := &skill.SkillYAMLFile{
		Name:        "",
		Description: "",
		Triggers:    nil,
		Steps:       nil,
	}
	_, err := ValidateSkillDraft(draft, allowAllChecker(), nil)
	if err == nil {
		t.Fatal("expected error for multiple failures")
	}
	ve := err.(*ValidationError)
	// Should have at least 4 reasons: name, description, steps, triggers
	if len(ve.Reasons) < 4 {
		t.Errorf("expected at least 4 reasons, got %d: %v", len(ve.Reasons), ve.Reasons)
	}
}

func TestSkillAutoSummary_ValidateSkillDraft_NameDedup(t *testing.T) {
	draft := makeValidDraft()
	existing := map[string]bool{"test_skill": true}
	result, err := ValidateSkillDraft(draft, allowAllChecker(), existing)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if result.Name == "test_skill" {
		t.Error("expected name to be modified for dedup")
	}
	if !strings.HasPrefix(result.Name, "test_skill_") {
		t.Errorf("expected name to start with 'test_skill_', got %q", result.Name)
	}
	// Should have a timestamp suffix like _20060102150405
	suffix := strings.TrimPrefix(result.Name, "test_skill_")
	if len(suffix) != 14 {
		t.Errorf("expected 14-char timestamp suffix, got %q (len=%d)", suffix, len(suffix))
	}
}

func TestSkillAutoSummary_ValidateSkillDraft_SecurityDenied(t *testing.T) {
	draft := makeValidDraft()
	draft.Steps = []skill.SkillYAMLStep{
		{Action: "exec_cmd", Params: map[string]interface{}{"cmd": "ls"}},
	}
	checker := NewSecurityPolicyChecker(SkillSecurityPolicy{
		ShellExec:        SecurityDeny,
		NetworkAccess:    SecurityAllow,
		FileSystemAccess: SecurityAllow,
		DatabaseAccess:   SecurityAllow,
	}, nil)
	_, err := ValidateSkillDraft(draft, checker, nil)
	if err == nil {
		t.Fatal("expected error when all steps require denied capabilities")
	}
	ve := err.(*ValidationError)
	found := false
	for _, r := range ve.Reasons {
		if strings.Contains(r, "security") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected security-related reason, got: %v", ve.Reasons)
	}
}

func TestSkillAutoSummary_ValidateSkillDraft_SecurityStripKeepsSafeSteps(t *testing.T) {
	draft := makeValidDraft()
	draft.Steps = []skill.SkillYAMLStep{
		{Action: "read_file", Params: map[string]interface{}{"path": "a.go"}},
		{Action: "exec_cmd", Params: map[string]interface{}{"cmd": "ls"}},
		{Action: "http_fetch", Params: map[string]interface{}{"url": "https://example.com"}},
	}
	checker := NewSecurityPolicyChecker(SkillSecurityPolicy{
		ShellExec:        SecurityDeny,
		NetworkAccess:    SecurityDeny,
		FileSystemAccess: SecurityAllow,
		DatabaseAccess:   SecurityAllow,
	}, nil)
	result, err := ValidateSkillDraft(draft, checker, nil)
	if err != nil {
		t.Fatalf("expected soft-strip of blocked steps, got: %v", err)
	}
	if len(result.Steps) != 1 {
		t.Fatalf("expected 1 kept step, got %d: %+v", len(result.Steps), result.Steps)
	}
	if result.Steps[0].Action != "read_file" {
		t.Fatalf("kept step action = %q, want read_file", result.Steps[0].Action)
	}
}

func TestInferSecurityLabels_NoFalsePositivesOnBenignNames(t *testing.T) {
	labels := inferSecurityLabels([]skill.SkillYAMLStep{
		{Action: "runtime_info"},
		{Action: "capital_summary"},
		{Action: "search_query"},
	})
	for _, l := range labels {
		if l == "shell_exec" || l == "network_access" || l == "database_access" {
			t.Fatalf("unexpected label %q for benign actions: %v", l, labels)
		}
	}
}

func TestTruncateSkillDescription_UTF8Safe(t *testing.T) {
	// 200 Chinese runes (~600 bytes) must truncate without splitting code points.
	desc := strings.Repeat("测", 200)
	got := truncateSkillDescription(desc, 50)
	if len(got) > 50 {
		t.Fatalf("truncated length %d > 50", len(got))
	}
	if !utf8.ValidString(got) {
		t.Fatal("truncated produced invalid UTF-8")
	}
	if got == "" {
		t.Fatal("expected non-empty truncate")
	}
}

// --- Additional edge case tests (Task 6.1) ---

// TestSkillAutoSummary_AnalyzeComplexity_SingleStepSimple tests a single-step
// task that doesn't meet any threshold (1 step, 1 tool, 2 turns).
// Validates: Requirement 1.6
func TestSkillAutoSummary_AnalyzeComplexity_SingleStepSimple(t *testing.T) {
	session := &TrajectorySession{
		Entries: []TrajectoryEntry{
			{Role: "user", Content: "quick task"},
			{Role: "assistant", ToolCalls: makeToolCalls("read_file")},
		},
	}
	result := AnalyzeComplexity(session)
	if result.Score != "too_simple" {
		t.Errorf("single step: got Score=%q, want %q", result.Score, "too_simple")
	}
	if result.StepCount != 1 {
		t.Errorf("StepCount: got %d, want 1", result.StepCount)
	}
	if result.ToolKindCount != 1 {
		t.Errorf("ToolKindCount: got %d, want 1", result.ToolKindCount)
	}
	if result.TurnCount != 2 {
		t.Errorf("TurnCount: got %d, want 2", result.TurnCount)
	}
}

// TestSkillAutoSummary_EvaluateSkillExecution_Scoring tests the scoring
// function directly with various inputs.
// Validates: Requirement 2.7
func TestSkillAutoSummary_EvaluateSkillExecution_Scoring(t *testing.T) {
	tests := []struct {
		name   string
		result *SkillExecutionResult
		want   int
	}{
		{"nil result", nil, 0},
		{"security alert", &SkillExecutionResult{HasSecAlert: true}, -2},
		{"error", &SkillExecutionResult{HasError: true}, -1},
		{"not success", &SkillExecutionResult{Success: false}, 0},
		{"success basic", &SkillExecutionResult{Success: true, OutputQuality: "basic"}, 1},
		{"success good", &SkillExecutionResult{Success: true, OutputQuality: "good"}, 1},
		{"success excellent", &SkillExecutionResult{Success: true, OutputQuality: "excellent"}, 2},
		{"success none quality", &SkillExecutionResult{Success: true, OutputQuality: "none"}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := EvaluateSkillExecution(tt.result)
			if got != tt.want {
				t.Errorf("EvaluateSkillExecution(%v) = %d, want %d", tt.result, got, tt.want)
			}
		})
	}
}

// TestSkillAutoSummary_DraftSkill_ErrorToolCallWithStderr tests that a tool
// result starting with "[stderr]" marks on_error="skip" for a non-merged step.
// Validates: Requirement 2.7
func TestSkillAutoSummary_DraftSkill_ErrorToolCallWithStderr(t *testing.T) {
	session := &TrajectorySession{
		SessionID: "stderr-test",
		Entries: []TrajectoryEntry{
			{Role: "user", Content: "run a command"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c1", "exec_cmd", `{"cmd":"ls"}`)},
			{Role: "tool", ToolCallID: "c1", Content: "[stderr] permission denied"},
			{Role: "assistant", ToolCalls: makeToolCallsWithID("c2", "read_file", `{"path":"a.go"}`)},
			{Role: "tool", ToolCallID: "c2", Content: "file content"},
		},
	}
	draft, err := DraftSkill(session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(draft.Steps) != 2 {
		t.Fatalf("Steps count: got %d, want 2", len(draft.Steps))
	}
	if draft.Steps[0].Action != "exec_cmd" {
		t.Errorf("Step[0].Action: got %q, want %q", draft.Steps[0].Action, "exec_cmd")
	}
	if draft.Steps[0].OnError != "skip" {
		t.Errorf("Step[0].OnError: got %q, want %q", draft.Steps[0].OnError, "skip")
	}
	if draft.Steps[1].OnError != "" {
		t.Errorf("Step[1].OnError: got %q, want empty", draft.Steps[1].OnError)
	}
}

// TestSkillAutoSummary_ValidateSkillDraft_NameExactly60Chars tests that a name
// of exactly 60 characters passes validation.
// Validates: Requirement 3.6
func TestSkillAutoSummary_ValidateSkillDraft_NameExactly60Chars(t *testing.T) {
	draft := makeValidDraft()
	draft.Name = strings.Repeat("n", 60)
	_, err := ValidateSkillDraft(draft, allowAllChecker(), nil)
	if err != nil {
		t.Fatalf("name with exactly 60 chars should pass, got error: %v", err)
	}
}

// TestSkillAutoSummary_ValidateSkillDraft_DescExactly500Chars tests that a
// description of exactly 500 characters passes validation.
// Validates: Requirement 3.6
func TestSkillAutoSummary_ValidateSkillDraft_DescExactly500Chars(t *testing.T) {
	draft := makeValidDraft()
	draft.Description = strings.Repeat("d", 500)
	_, err := ValidateSkillDraft(draft, allowAllChecker(), nil)
	if err != nil {
		t.Fatalf("description with exactly 500 chars should pass, got error: %v", err)
	}
}

// TestSkillAutoSummary_Pipeline_Idempotency tests that calling RunPipeline
// twice with the same session_id is a no-op on the second call.
// Validates: Requirements 5.6, 5.7, 6.5
func TestSkillAutoSummary_Pipeline_Idempotency(t *testing.T) {
	// Create a pipeline with only the processed map initialized.
	// All other dependencies are nil — the session is "too_simple" so
	// the pipeline will mark it processed without touching other deps.
	p := &SkillAutoSummaryPipeline{
		processed: make(map[string]bool),
	}

	session := &TrajectorySession{
		SessionID: "idempotent-test",
		Entries: []TrajectoryEntry{
			{Role: "user", Content: "simple"},
		},
	}

	// First call — should process and mark as done.
	p.RunPipeline(session)

	p.mu.Lock()
	firstSeen := p.processed["idempotent-test"]
	p.mu.Unlock()
	if !firstSeen {
		t.Fatal("session should be in processed map after first call")
	}

	// Second call — should be a no-op (idempotent).
	p.RunPipeline(session)

	p.mu.Lock()
	count := 0
	for k := range p.processed {
		if k == "idempotent-test" {
			count++
		}
	}
	p.mu.Unlock()
	if count != 1 {
		t.Errorf("expected session_id to appear once in processed map, got %d", count)
	}
}

// --- shouldUpdateSkill tests (P1: Skill auto-iteration) ---

func TestShouldUpdateSkill_FewerStepsDoesNotProveImprovement(t *testing.T) {
	newDraft := &skill.SkillYAMLFile{
		Steps: []skill.SkillYAMLStep{
			{Action: "read_file"},
			{Action: "write_file"},
		},
	}
	existing := &corelib.NLSkillEntry{
		Steps: []corelib.NLSkillStep{
			{Action: "read_file"},
			{Action: "write_file"},
			{Action: "exec_cmd"},
		},
	}
	if shouldUpdateSkill(newDraft, existing) {
		t.Error("a shorter draft with a missing action must not trigger update")
	}
}

func TestShouldUpdateSkill_FewerErrors(t *testing.T) {
	newDraft := &skill.SkillYAMLFile{
		Steps: []skill.SkillYAMLStep{
			{Action: "read_file"},
			{Action: "write_file"},
			{Action: "exec_cmd"},
		},
	}
	existing := &corelib.NLSkillEntry{
		Steps: []corelib.NLSkillStep{
			{Action: "read_file"},
			{Action: "write_file", OnError: "skip"},
			{Action: "exec_cmd", OnError: "continue"},
		},
	}
	if !shouldUpdateSkill(newDraft, existing) {
		t.Error("new draft with fewer error steps should trigger update")
	}
}

func TestShouldUpdateSkill_NotBetter(t *testing.T) {
	newDraft := &skill.SkillYAMLFile{
		Steps: []skill.SkillYAMLStep{
			{Action: "read_file"},
			{Action: "write_file"},
			{Action: "exec_cmd"},
			{Action: "deploy", OnError: "skip"},
		},
	}
	existing := &corelib.NLSkillEntry{
		Steps: []corelib.NLSkillStep{
			{Action: "read_file"},
			{Action: "write_file"},
			{Action: "exec_cmd"},
		},
	}
	if shouldUpdateSkill(newDraft, existing) {
		t.Error("new draft with more steps and more errors should NOT trigger update")
	}
}

func TestShouldUpdateSkill_SameStepsSameErrors(t *testing.T) {
	newDraft := &skill.SkillYAMLFile{
		Steps: []skill.SkillYAMLStep{
			{Action: "read_file"},
			{Action: "write_file"},
		},
	}
	existing := &corelib.NLSkillEntry{
		Steps: []corelib.NLSkillStep{
			{Action: "read_file"},
			{Action: "write_file"},
		},
	}
	if shouldUpdateSkill(newDraft, existing) {
		t.Error("same steps and errors should NOT trigger update")
	}
}

func TestShouldUpdateSkill_DifferentActionPlanDoesNotReplaceSkill(t *testing.T) {
	newDraft := &skill.SkillYAMLFile{
		Steps: []skill.SkillYAMLStep{
			{Action: "ssh_read_file"},
			{Action: "ssh_bash"},
		},
	}
	existing := &corelib.NLSkillEntry{
		Steps: []corelib.NLSkillStep{
			{Action: "ssh_read_file"},
			{Action: "ssh_write_file", OnError: "skip"},
		},
	}
	if shouldUpdateSkill(newDraft, existing) {
		t.Error("a lower-error draft with a different action plan must not replace the existing skill")
	}
}

func TestShouldUpdateSkill_ChangedStepParametersDoNotReplaceSkill(t *testing.T) {
	newDraft := &skill.SkillYAMLFile{
		Steps: []skill.SkillYAMLStep{{Action: "ssh_bash", Params: map[string]interface{}{"command": "make test"}}},
	}
	existing := &corelib.NLSkillEntry{
		Steps: []corelib.NLSkillStep{{Action: "ssh_bash", Params: map[string]interface{}{"command": "make build"}, OnError: "skip"}},
	}
	if shouldUpdateSkill(newDraft, existing) {
		t.Error("a changed command must not replace an existing skill merely because it has fewer errors")
	}
}

func TestShouldUpdateSkill_EquivalentTimeoutAndErrorDefaultsCanReplace(t *testing.T) {
	newDraft := &skill.SkillYAMLFile{
		Steps: []skill.SkillYAMLStep{{Action: "ssh_bash", TimeoutSeconds: 30}},
	}
	existing := &corelib.NLSkillEntry{
		Steps: []corelib.NLSkillStep{{Action: "ssh_bash", Params: map[string]interface{}{"timeout": float64(30)}, OnError: "skip"}},
	}
	if !shouldUpdateSkill(newDraft, existing) {
		t.Error("equivalent timeout and default stop behavior with fewer errors should replace")
	}
}

func TestShouldUpdateSkill_EquivalentNestedNumericParamsCanReplace(t *testing.T) {
	newDraft := &skill.SkillYAMLFile{
		Steps: []skill.SkillYAMLStep{{
			Action: "ssh_bash",
			Params: map[string]interface{}{
				"retries": float64(2),
				"options": map[string]interface{}{"delay": float64(5)},
				"ports":   []interface{}{float64(22), float64(443)},
			},
		}},
	}
	existing := &corelib.NLSkillEntry{
		Steps: []corelib.NLSkillStep{{
			Action:  "ssh_bash",
			OnError: "skip",
			Params: map[string]interface{}{
				"retries": 2,
				"options": map[string]interface{}{"delay": 5},
				"ports":   []interface{}{22, 443},
			},
		}},
	}
	if !shouldUpdateSkill(newDraft, existing) {
		t.Error("numerically equivalent nested params with fewer errors should replace")
	}
}

func TestShouldUpdateSkill_DifferentNestedNumericParamsDoNotReplace(t *testing.T) {
	newDraft := &skill.SkillYAMLFile{
		Steps: []skill.SkillYAMLStep{{Action: "ssh_bash", Params: map[string]interface{}{"options": map[string]interface{}{"delay": float64(6)}}}},
	}
	existing := &corelib.NLSkillEntry{
		Steps: []corelib.NLSkillStep{{Action: "ssh_bash", OnError: "skip", Params: map[string]interface{}{"options": map[string]interface{}{"delay": 5}}}},
	}
	if shouldUpdateSkill(newDraft, existing) {
		t.Error("a changed nested numeric parameter must not replace the existing skill")
	}
}

func TestSameAutoSummaryValue_NumericSafetyAcrossJSONYAMLRoundTrips(t *testing.T) {
	if !sameAutoSummaryValue(int64(42), uint64(42)) {
		t.Error("equivalent signed and unsigned integer values should compare equal")
	}

	// float64 cannot represent 2^53+1 exactly. Treating it as the adjacent
	// uint64 would silently accept a changed execution parameter.
	if sameAutoSummaryValue(float64(1<<53), uint64(1<<53+1)) {
		t.Error("lossy float/integer comparison must not treat distinct large values as equal")
	}
}

func TestShouldUpdateSkill_NilInputs(t *testing.T) {
	if shouldUpdateSkill(nil, &corelib.NLSkillEntry{}) || shouldUpdateSkill(&skill.SkillYAMLFile{}, nil) {
		t.Error("nil drafts or existing entries must not trigger an update")
	}
}

func TestSkillLifecycleEnqueueUpload_FailsOverToBackupHubCenter(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))

	originalDefaultCenter := defaultRemoteHubCenterURL
	originalDefaultCenters := remote.DefaultRemoteHubCenterURLs
	defaultRemoteHubCenterURL = ""
	remote.DefaultRemoteHubCenterURLs = nil
	defer func() {
		defaultRemoteHubCenterURL = originalDefaultCenter
		remote.DefaultRemoteHubCenterURLs = originalDefaultCenters
	}()

	var backup *httptest.Server
	backup = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/client/hubcenters":
			_ = json.NewEncoder(w).Encode(struct {
				OK   bool     `json:"ok"`
				URLs []string `json:"urls"`
			}{OK: true, URLs: []string{backup.URL, "https://upload-backup.example"}})
		case "/api/v1/skills/submit":
			_ = json.NewEncoder(w).Encode(map[string]any{"submission_id": "sub-123"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer backup.Close()

	app := &App{testHomeDir: tempHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.RemoteHubCenterURL = "http://127.0.0.1:1"
	cfg.RemoteHubCenterURLs = []string{backup.URL}
	cfg.RemoteEmail = "user@example.com"
	cfg.NLSkills = []corelib.NLSkillEntry{{
		Name:        "auto-upload-skill",
		Description: "Uploads a learned skill through the lifecycle quality gate.",
		Triggers:    []string{"auto upload skill"},
		Source:      "learned",
		Status:      "active",
		Steps:       []corelib.NLSkillStep{{Action: "craft_tool", Params: map[string]interface{}{"instructions": "hello"}}},
	}}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	// Skill generation no longer uploads; uploads go through the lifecycle
	// queue once the skill meets the success-run threshold.
	app.ensureSkillLifecycleManager()
	if _, err := app.skillLifecycle.EnqueueUpload(context.Background(), "auto-upload-skill", "", "auto_upload", false, true); err != nil {
		t.Fatalf("EnqueueUpload() error = %v", err)
	}

	items, err := app.skillLifecycle.ListUploadQueue()
	if err != nil {
		t.Fatalf("ListUploadQueue() error = %v", err)
	}
	if len(items) != 1 || items[0].Status != skillUploadStatusUploaded || items[0].SubmissionID != "sub-123" {
		t.Fatalf("upload queue = %+v", items)
	}

	saved, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if saved.RemoteHubCenterURL != backup.URL {
		t.Fatalf("RemoteHubCenterURL = %q, want %q", saved.RemoteHubCenterURL, backup.URL)
	}
	// MarkUploaded persists only a stable package identity as HubSkillID;
	// a bare upload tracking id ("sub-<digits>…") is rejected by design
	// (corelib.StableSkillIdentityFromRef) and falls back to the skill name.
	// The submission id itself is tracked in the upload queue (asserted above).
	if len(saved.NLSkills) != 1 || saved.NLSkills[0].HubSkillID != "auto-upload-skill" {
		t.Fatalf("HubSkillID not recorded in config: %+v", saved.NLSkills)
	}
	// Upload uses enrollment seeds only — HA-advertised peers outside registration
	// (e.g. https://upload-backup.example) must not be written into config.
	if containsString(saved.RemoteHubCenterURLs, "https://upload-backup.example") {
		t.Fatalf("RemoteHubCenterURLs leaked unregistered discovery peer: %#v", saved.RemoteHubCenterURLs)
	}
	if !containsString(saved.RemoteHubCenterURLs, backup.URL) {
		t.Fatalf("RemoteHubCenterURLs = %#v, want backup %q", saved.RemoteHubCenterURLs, backup.URL)
	}
}

func TestSkillDefinitionExistsIgnoresJSONAndAcceptsReadme(t *testing.T) {
	jsonDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(jsonDir, "skill.json"), []byte(`{"name":"json"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if skillDefinitionExists(jsonDir) {
		t.Fatal("skillDefinitionExists should ignore retired skill.json definitions")
	}

	readmeDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(readmeDir, "README.md"), []byte("# Readme skill\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !skillDefinitionExists(readmeDir) {
		t.Fatal("skillDefinitionExists should accept README.md")
	}
}
