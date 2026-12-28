package guiapp

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/maclawpath"
	"github.com/RapidAI/CodeClaw/corelib/toolresult"
)

func TestSubAgentCompactionIncludesReadFilesAndKeepsEarlierModified(t *testing.T) {
	t.Setenv("MACLAW_HANDOFF_MEMO", "")
	compactor := NewSubAgentCompactor(8000,
		func() []string { return []string{"new.go"} },
		func() []string { return nil },
		func() []string { return []string{"fresh_read.go"} },
		nil,
	)
	task := "实现功能\n\n## 已读取文件\n- earlier_read.go\n\n## 已修改文件\n- earlier.go\n"
	summary := compactor.buildCompactionSummary(nil, task)
	for _, want := range []string{"earlier_read.go", "fresh_read.go", "earlier.go", "new.go"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary missing %s:\n%s", want, summary)
		}
	}
}

func TestSubAgentCompactionPreservesOlderFailedCommandsAndWarnsZeroMutation(t *testing.T) {
	t.Setenv("MACLAW_HANDOFF_MEMO", "")
	cmds := []CodingSubAgentCommandResult{
		{Command: "wsl -l -v", Succeeded: false},
		{Command: "go test ./...", Succeeded: false},
		{Command: "docker version", Succeeded: false},
	}
	// Push 12 newer successful commands (including a later passing `go test ./...`)
	// so the failed probes age out of the last-10 window.
	for i := 0; i < 11; i++ {
		cmds = append(cmds, CodingSubAgentCommandResult{
			Command:   fmt.Sprintf("git status --step=%d", i),
			Succeeded: true,
		})
	}
	cmds = append(cmds, CodingSubAgentCommandResult{
		Command:   "go test ./...",
		Succeeded: true,
	})
	compactor := NewSubAgentCompactor(8000,
		func() []string { return nil },
		func() []string { return nil },
		func() []string { return []string{".github/workflows/ci.yml"} },
		func() []CodingSubAgentCommandResult { return cmds },
	)
	compactor.expectsMutationFn = func() bool { return true }
	summary := compactor.buildCompactionSummary(nil, "新增 CI 配置")
	if !strings.Contains(summary, "此前已失败命令") || !strings.Contains(summary, "wsl -l -v") || !strings.Contains(summary, "docker version") {
		t.Fatalf("expected older failed commands preserved across compaction:\n%s", summary)
	}
	// `go test ./...` later succeeded, so it must not appear in the older-failed block.
	if idx := strings.Index(summary, "此前已失败命令"); idx >= 0 && strings.Contains(summary[idx:], "go test ./...") {
		t.Fatalf("later-succeeded command must not be listed under older failed commands:\n%s", summary)
	}
	if !strings.Contains(summary, "当前尚未修改任何文件") {
		t.Fatalf("expected zero-mutation anti-reread warning:\n%s", summary)
	}
	// Read-only tasks (expectsMutationFn=false) should not get the zero-mutation edit nudge.
	compactor.expectsMutationFn = func() bool { return false }
	roSummary := compactor.buildCompactionSummary(nil, "只读审查")
	if strings.Contains(roSummary, "当前尚未修改任何文件") {
		t.Fatalf("read-only compaction should not emit edit warning:\n%s", roSummary)
	}
	if strings.Contains(roSummary, "文件系统反映了已完成的工作") {
		t.Fatalf("read-only compaction must not claim filesystem reflects completed work:\n%s", roSummary)
	}
}

func TestReadOnlyCompactionPreservesNotesAndFailedToolCalls(t *testing.T) {
	compactor := NewSubAgentCompactor(8000,
		func() []string { return nil },
		func() []string { return nil },
		func() []string { return []string{"sdk/CMakeLists.txt", "sdk/include/qmstamp/export.h"} },
		nil,
	)
	compactor.expectsMutationFn = func() bool { return false }

	middle1 := []interface{}{
		map[string]interface{}{"role": "assistant", "content": "已确认 sdk/CMakeLists.txt 未设置 macOS RPATH。"},
		map[string]interface{}{"role": "tool", "content": "file does not exist or cannot be accessed: GetFileAttributesEx E:\\repo\\sdk\\src\\engine\\qmrt_engine.cpp: The system cannot find the path specified."},
		// Large successful file read quoting an error string must not be treated as a failed tool call.
		map[string]interface{}{"role": "tool", "content": "package demo\n// handles: file does not exist\n" + strings.Repeat("func ok() {}\n", 80)},
	}
	first := compactor.buildCompactionSummary(middle1, "复核 SDK 导出/安装与跨平台缺口")
	if strings.Contains(first, "package demo") {
		t.Fatalf("successful file read quoting error text must not be listed as failed tool call:\n%s", first)
	}
	if !strings.Contains(first, "此前已记录的探查结论与笔记") || !strings.Contains(first, "未设置 macOS RPATH") {
		t.Fatalf("expected assistant note preserved:\n%s", first)
	}
	if !strings.Contains(first, "此前已失败的工具调用（勿重复探测）") || !strings.Contains(first, "qmrt_engine.cpp") {
		t.Fatalf("expected failed tool call preserved:\n%s", first)
	}
	if !strings.Contains(first, "不要因上下文被压缩就从头重复读取") {
		t.Fatalf("expected anti-reread guidance for read-only compaction:\n%s", first)
	}

	// Second compaction accumulates prior notes and failures and escalates synthesis guidance.
	compactor.compactionCount = 1
	merged := replaceSubAgentCompactionBlock("复核 SDK 导出/安装与跨平台缺口", first)
	middle2 := []interface{}{
		map[string]interface{}{"role": "assistant", "content": "已核实 Windows 导出宏 QMSTAMP_API 完整。"},
		map[string]interface{}{"role": "tool", "content": "search failed: 路径不存在或无法访问: GetFileAttributesEx E:\\repo\\include\\stamp_types.h"},
	}
	second := compactor.buildCompactionSummary(middle2, merged)
	if !strings.Contains(second, "未设置 macOS RPATH") || !strings.Contains(second, "QMSTAMP_API") {
		t.Fatalf("expected notes accumulated across compactions:\n%s", second)
	}
	if !strings.Contains(second, "qmrt_engine.cpp") || !strings.Contains(second, "stamp_types.h") {
		t.Fatalf("expected failed tool calls accumulated across compactions:\n%s", second)
	}
	if !strings.Contains(second, "已发生 2 次上下文压缩") || !strings.Contains(second, "不要继续大范围重复读取") {
		t.Fatalf("expected escalated synthesis directive on repeat compaction:\n%s", second)
	}
}

func TestReadOnlyCompactionThresholdsAndHandoffMemo(t *testing.T) {
	// 102.4K window (deepseek-v4-flash): read-only tasks get more headroom
	// before each compaction while keeping 26K+ output headroom.
	ro102k := NewSubAgentCompactor(102_400, nil, nil, nil, nil)
	ro102k.expectsMutationFn = func() bool { return false }

	t.Setenv("MACLAW_HANDOFF_MEMO", "")
	if got := ro102k.triggerThreshold(); got != subAgentReadOnlyMaxTriggerTokens {
		t.Fatalf("read-only 102K flag-off triggerThreshold = %d, want %d", got, subAgentReadOnlyMaxTriggerTokens)
	}
	if got := ro102k.keepTokenCap(); got != 30_720 {
		t.Fatalf("read-only 102K flag-off keepTokenCap = %d, want 30720", got)
	}

	ro640k := NewSubAgentCompactor(640_000, nil, nil, nil, nil)
	ro640k.expectsMutationFn = func() bool { return false }
	if got := ro640k.keepTokenCap(); got != subAgentReadOnlyMaxKeepTokens {
		t.Fatalf("read-only 640K flag-off keepTokenCap = %d, want %d", got, subAgentReadOnlyMaxKeepTokens)
	}
	t.Setenv("MACLAW_HANDOFF_MEMO", "all")
	if got := ro640k.triggerThreshold(); got != subAgentReadOnlyHandoffMaxTriggerTokens {
		t.Fatalf("read-only 640K handoff triggerThreshold = %d, want %d", got, subAgentReadOnlyHandoffMaxTriggerTokens)
	}
	if got := ro640k.keepTokenCap(); got != subAgentReadOnlyHandoffMaxKeepTokens {
		t.Fatalf("read-only 640K handoff keepTokenCap = %d, want %d", got, subAgentReadOnlyHandoffMaxKeepTokens)
	}

	// Read-only handoff memo preserves assistant findings in Progress and
	// failed read/search probes in DeadEnds.
	middle := []interface{}{
		map[string]interface{}{"role": "assistant", "content": "已确认 CMakeLists.txt 缺少 install(EXPORT) 目标。"},
		map[string]interface{}{"role": "tool", "content": "file does not exist or cannot be accessed: E:\\repo\\sdk\\src\\engine\\qmrt_engine.cpp"},
	}
	memo := ro102k.memoFromAnchors("复核 SDK 导出与安装", middle)
	rendered := memo.Render()
	if !strings.Contains(rendered, "install(EXPORT)") {
		t.Fatalf("expected read-only handoff memo progress to keep assistant note:\n%s", rendered)
	}
	if !strings.Contains(rendered, "qmrt_engine.cpp") {
		t.Fatalf("expected read-only handoff memo dead_ends to keep failed probe:\n%s", rendered)
	}
}

func TestSubAgentCompactionSplitsOversizedTurn(t *testing.T) {
	t.Setenv("MACLAW_HANDOFF_MEMO", "")
	compactor := NewSubAgentCompactor(8000, nil, nil, nil, nil)
	prefix := strings.Repeat("output ", 8000)
	suffix := strings.Repeat("kept ", 200)
	conversation := []interface{}{
		map[string]interface{}{"role": "system", "content": "sys"},
		map[string]interface{}{"role": "user", "content": "do the task"},
		map[string]interface{}{
			"role":    "assistant",
			"content": "working",
			"tool_calls": []llm.ToolCall{
				{ID: "1", Function: llm.ToolCallFunction{Name: "bash", Arguments: `{"command":"one"}`}},
				{ID: "2", Function: llm.ToolCallFunction{Name: "bash", Arguments: `{"command":"two"}`}},
			},
		},
		map[string]interface{}{"role": "tool", "tool_call_id": "1", "content": prefix},
		map[string]interface{}{"role": "tool", "tool_call_id": "2", "content": suffix},
	}
	if !compactor.ShouldCompact(conversation) {
		t.Fatal("expected oversized turn to trigger compaction")
	}
	compacted := compactor.Compact(conversation)
	if len(compacted) >= len(conversation) {
		t.Fatalf("expected a shorter conversation, got %d -> %d", len(conversation), len(compacted))
	}
	foundKept := false
	for _, msg := range compacted {
		m, ok := msg.(map[string]interface{})
		if !ok || m["role"] != "tool" {
			continue
		}
		if m["tool_call_id"] == "2" {
			foundKept = true
		}
		if m["tool_call_id"] == "1" {
			t.Fatal("prefix tool result should have been summarized, not kept")
		}
	}
	if !foundKept {
		t.Fatal("trailing tool result should stay in the kept suffix")
	}
}

func codingCompactionTurns(task string, n int) []interface{} {
	conv := []interface{}{
		map[string]interface{}{"role": "system", "content": "sys"},
		map[string]interface{}{"role": "user", "content": task},
	}
	for i := 0; i < n; i++ {
		id := strconv.Itoa(i)
		conv = append(conv,
			map[string]interface{}{
				"role":    "assistant",
				"content": "turn " + id,
				"tool_calls": []llm.ToolCall{{
					ID:       id,
					Function: llm.ToolCallFunction{Name: "bash", Arguments: `{"command":"echo"}`},
				}},
			},
			map[string]interface{}{"role": "tool", "tool_call_id": id, "content": "ok " + id},
		)
	}
	return conv
}

func insertCodingTurns(conv []interface{}, n int) []interface{} {
	out := []interface{}{conv[0], conv[1]}
	for i := 0; i < n; i++ {
		id := "old" + strconv.Itoa(i)
		out = append(out,
			map[string]interface{}{
				"role":    "assistant",
				"content": "old " + id,
				"tool_calls": []llm.ToolCall{{
					ID:       id,
					Function: llm.ToolCallFunction{Name: "bash", Arguments: `{"command":"echo"}`},
				}},
			},
			map[string]interface{}{"role": "tool", "tool_call_id": id, "content": "old ok " + id},
		)
	}
	return append(out, conv[2:]...)
}

func taskContentOf(conv []interface{}) string {
	msg, _ := conv[1].(map[string]interface{})
	content, _ := msg["content"].(string)
	return content
}

func TestSubAgentCompactionHandoffMemoReplacesOneBlock(t *testing.T) {
	t.Setenv("MACLAW_HANDOFF_MEMO", "coding")
	commands := []CodingSubAgentCommandResult{
		{Command: "go test ./bench", WorkingDir: "D:/b", Succeeded: false, Summary: "exit status 1\nCOMPILER_LOG_TOKEN line"},
		{Command: "go test ./bench -count=1", WorkingDir: "D:/b", Succeeded: false, Summary: "exit status 1\nCOMPILER_LOG_TOKEN again"},
		{Command: "go test ./corelib/agent", WorkingDir: "D:/ok", Succeeded: true, Summary: "error FAIL but this succeeded\nCOMPILER_LOG_TOKEN ok"},
	}
	compactor := NewSubAgentCompactor(8000,
		func() []string { return []string{"new.go"} },
		func() []string { return nil },
		func() []string { return []string{"fresh_read.go"} },
		func() []CodingSubAgentCommandResult { return commands },
	)
	task := "不要重跑基准\n<handoff-memo>\nold unclosed body"
	conv := codingCompactionTurns(task, 4)
	beforeStats := agent.CurrentHandoffMemoStats()
	first := compactor.Compact(conv)
	afterStats := agent.CurrentHandoffMemoStats()
	if afterStats.Applied != beforeStats.Applied || afterStats.Fallback <= beforeStats.Fallback {
		t.Fatalf("deterministic coding memo counted as applied: before=%+v after=%+v", beforeStats, afterStats)
	}
	body := taskContentOf(first)
	if strings.Count(body, "<handoff-memo>") != 1 || strings.Count(body, "</handoff-memo>") != 1 {
		t.Fatalf("first compact did not leave one block: %q", body)
	}
	if strings.Contains(body, "old unclosed") || strings.Contains(body, "[上下文压缩]") {
		t.Fatalf("old summary style remained: %q", body)
	}
	if strings.Contains(body, "COMPILER_LOG_TOKEN") {
		t.Fatalf("memo kept the compiler log: %q", body)
	}
	memo, ok := agent.ParseHandoffMemo(body)
	if !ok {
		t.Fatalf("memo did not parse: %q", body)
	}
	foundRepeat := false
	for _, end := range memo.DeadEnds {
		if strings.Contains(end.Outcome, "不要用同一方式再试") {
			foundRepeat = true
		}
		if strings.Contains(end.Attempt, "不要重跑基准") || strings.Contains(end.Outcome, "不要重跑基准") || strings.Contains(end.Attempt, "go test ./corelib/agent") {
			t.Fatalf("user text or the successful verify became a dead end: %+v", end)
		}
	}
	if !foundRepeat {
		t.Fatalf("repeated failure missing the structural prefix: %+v", memo.DeadEnds)
	}
	if !strings.Contains(memo.Task, "不要重跑基准") {
		t.Fatalf("task dropped the user sentence: %q", memo.Task)
	}
	if !strings.Contains(memo.Progress, "go test ./corelib/agent exit 0") || strings.Contains(memo.Progress, "COMPILER_LOG_TOKEN") {
		t.Fatalf("progress=%q", memo.Progress)
	}

	second := compactor.Compact(insertCodingTurns(first, 2))
	third := compactor.Compact(insertCodingTurns(second, 2))
	finalBody := taskContentOf(third)
	if strings.Count(finalBody, "<handoff-memo>") != 1 || strings.Count(finalBody, "</handoff-memo>") != 1 {
		t.Fatalf("third compact stacked blocks: %q", finalBody)
	}
	if strings.Contains(finalBody, "old unclosed") {
		t.Fatalf("unclosed body came back: %q", finalBody)
	}
}

func TestSubAgentCompactionKeepsRecoveryMeasurementOnce(t *testing.T) {
	t.Setenv("MACLAW_HANDOFF_MEMO", "all")
	if !strings.HasPrefix(compactionRecoveryPrefix, agent.CompactionRecoveryLead) {
		t.Fatal("recovery lead drifted from the compaction prefix")
	}
	pad := strings.Repeat("later-section ", 120)
	task := compactionRecoveryPrefix + "1. **当前进度**: median 17.4\n2. **重要上下文**: " + pad + "\n3. **待完成工作**: ship\n4. **关键数据**: keep-postgres\n"
	if strings.Contains(task, "<handoff-memo>") || utf8.RuneCountInString(agent.RecoveryHandoffProgress(task)) <= 1400 {
		t.Fatal("fixture is not a long four-section recovery handoff")
	}
	compactor := NewSubAgentCompactor(8000, nil, nil, nil, nil)
	first := compactor.Compact(codingCompactionTurns(task, 4))
	body := taskContentOf(first)
	memo, ok := agent.ParseHandoffMemo(body)
	if !ok || strings.Count(body, "<handoff-memo>") != 1 || strings.Count(memo.Progress, "median 17.4") != 1 {
		t.Fatalf("progress=%q body=%s", memo.Progress, body)
	}
	if progressRunes, renderRunes := utf8.RuneCountInString(memo.Progress), utf8.RuneCountInString(memo.Render()); progressRunes > 1400 || renderRunes > 5000 {
		t.Fatalf("progress=%d render=%d", progressRunes, renderRunes)
	}
	firstProgress := utf8.RuneCountInString(memo.Progress)
	second := compactor.Compact(insertCodingTurns(first, 2))
	body = taskContentOf(second)
	memo, ok = agent.ParseHandoffMemo(body)
	if !ok || strings.Count(body, "<handoff-memo>") != 1 || strings.Count(memo.Progress, "median 17.4") != 1 {
		t.Fatalf("second progress=%q body=%s", memo.Progress, body)
	}
	if againRunes, renderRunes := utf8.RuneCountInString(memo.Progress), utf8.RuneCountInString(memo.Render()); againRunes > firstProgress || againRunes > 1400 || renderRunes > 5000 {
		t.Fatalf("progress grew %d -> %d render=%d", firstProgress, againRunes, renderRunes)
	}
}

func TestSubAgentCompactionFlagOffReplacesPriorBlock(t *testing.T) {
	t.Setenv("MACLAW_HANDOFF_MEMO", "")
	compactor := NewSubAgentCompactor(8000, nil, nil, nil, nil)
	first := compactor.Compact(codingCompactionTurns("do the task", 6))
	body := taskContentOf(first)
	if strings.Contains(body, "<handoff-memo>") || strings.Count(body, "[上下文压缩]") != 1 {
		t.Fatalf("flag off should write one legacy summary: %q", body)
	}
	second := compactor.Compact(insertCodingTurns(first, 2))
	if strings.Count(taskContentOf(second), "[上下文压缩]") != 1 {
		t.Fatalf("flag off must replace the previous block: %q", taskContentOf(second))
	}
	if !strings.Contains(taskContentOf(second), "do the task") {
		t.Fatalf("replacement dropped the task: %q", taskContentOf(second))
	}
}

func TestSubAgentCompactionHandoffTriggerAndPendingAsk(t *testing.T) {
	conv := codingCompactionTurns("do the task", 2)
	conv = append(conv, map[string]interface{}{"role": "tool", "content": strings.Repeat("x", 4000)})
	tokens := estimateConversationTokensForSubAgent(conv)
	if tokens < 10 {
		t.Fatalf("token estimate=%d", tokens)
	}
	window := tokens * 2
	compactor := NewSubAgentCompactor(window, nil, nil, nil, nil)

	t.Setenv("MACLAW_HANDOFF_MEMO", "")
	if compactor.ShouldCompact(conv) {
		t.Fatal("flag off must stay at 75%, not fire at 50% of the window")
	}
	over := codingCompactionTurns("task", 1)
	over = append(over, map[string]interface{}{"role": "tool", "content": strings.Repeat("y", 20000)})
	kept := NewSubAgentCompactor(1000, nil, nil, nil, nil)
	kept.compactionCount = 3
	if !kept.ShouldCompact(over) {
		t.Fatal("an over-window conversation must keep compacting after earlier passes")
	}

	t.Setenv("MACLAW_HANDOFF_MEMO", "all")
	if !compactor.ShouldCompact(conv) {
		t.Fatal("flag all should compact above 45% of the window")
	}
	if !kept.ShouldCompact(over) {
		t.Fatal("flag on must compact an over-window conversation after earlier passes")
	}
	pending := append(conv, map[string]interface{}{"role": "tool", "content": "Asked user: which file?"})
	if compactor.ShouldCompact(pending) {
		t.Fatal("pending ask must refuse compaction")
	}
	if compacted := compactor.Compact(pending); len(compacted) != len(pending) {
		t.Fatalf("pending ask compact rewrote history: %d -> %d", len(pending), len(compacted))
	}
}

func TestSubAgentCompactionCapsLargeWindowTriggerThreshold(t *testing.T) {
	compactor := NewSubAgentCompactor(640_000, nil, nil, nil, nil)

	t.Setenv("MACLAW_HANDOFF_MEMO", "")
	if got := compactor.triggerThreshold(); got != subAgentCompactionMaxTriggerTokens {
		t.Fatalf("flag-off 640K triggerThreshold = %d, want %d", got, subAgentCompactionMaxTriggerTokens)
	}

	t.Setenv("MACLAW_HANDOFF_MEMO", "all")
	if got := compactor.triggerThreshold(); got != subAgentHandoffMaxTriggerTokens {
		t.Fatalf("handoff 640K triggerThreshold = %d, want %d", got, subAgentHandoffMaxTriggerTokens)
	}

	// Small window still uses the percentage threshold without clamping.
	small := NewSubAgentCompactor(40_000, nil, nil, nil, nil)
	t.Setenv("MACLAW_HANDOFF_MEMO", "")
	if got := small.triggerThreshold(); got != 30_000 {
		t.Fatalf("small 40K triggerThreshold = %d, want 30000", got)
	}
	if got := small.keepTokenCap(); got != 12_000 {
		t.Fatalf("small 40K keepTokenCap = %d, want 12000", got)
	}
	if got := compactor.keepTokenCap(); got != subAgentCompactionMaxKeepTokens {
		t.Fatalf("large 640K keepTokenCap = %d, want %d", got, subAgentCompactionMaxKeepTokens)
	}

	// Large user task spec on an 800K window must lift the effective trigger
	// above fixedBase + keepCap + hysteresis so compaction does not thrash on
	// every tool call, while still shrinking oversized tool tails when triggered.
	largeTask := "SPEC_HEAD " + strings.Repeat("detailed architecture requirement ", 7000) + " SPEC_TAIL"
	conv := codingCompactionTurns(largeTask, 2)
	if compactor.ShouldCompact(conv) {
		t.Fatalf("expected large user spec with only 2 small turns NOT to thrash compaction (est=%d, effThreshold=%d)",
			estimateConversationTokensForSubAgent(conv), compactor.effectiveTriggerThreshold(conv))
	}
}

func TestSubAgentCompactionSealsUntilTheConversationGrows(t *testing.T) {
	t.Setenv("MACLAW_HANDOFF_MEMO", "")
	// The task message itself fills the window, so dropping the middle cannot shrink it.
	task := strings.Repeat("y", 20000)
	conv := codingCompactionTurns(task, 1)
	compactor := NewSubAgentCompactor(1000, nil, nil, nil, nil)
	if !compactor.ShouldCompact(conv) {
		t.Fatal("task that fills the window must compact")
	}
	out := compactor.Compact(conv)
	if compactor.sealedEstimate == 0 {
		t.Fatal("a compact that does not shrink must seal")
	}
	if compactor.ShouldCompact(out) {
		t.Fatal("sealed conversation must not compact again")
	}
	grown := append(append([]interface{}{}, out...), map[string]interface{}{
		"role": "assistant", "content": strings.Repeat("z", 20000),
	})
	if !compactor.ShouldCompact(grown) {
		t.Fatal("growth past the seal must compact again")
	}
}

func TestSubAgentCompactionFollowsProviderPrompt(t *testing.T) {
	t.Setenv("MACLAW_HANDOFF_MEMO", "")
	// The task text is kept verbatim, so compaction has no middle it can drop.
	conv := codingCompactionTurns(strings.Repeat("y", 20000), 1)
	compactor := NewSubAgentCompactor(210000, nil, nil, nil, nil)
	if compactor.ShouldCompact(conv) {
		t.Fatal("a short conversation must not compact on the byte estimate alone")
	}
	if !compactor.notePromptTokens(257658) {
		t.Fatal("an over-window prompt is a real fill")
	}
	if !compactor.ShouldCompact(conv) {
		t.Fatal("provider prompt over the window must compact even when the byte estimate is low")
	}
	if compactor.notePromptTokens(122) {
		t.Fatal("122 tokens after a full window is not a successful shrink")
	}
	if compactor.lastPromptTokens != 257658 {
		t.Fatalf("last prompt=%d, want the over-window size kept", compactor.lastPromptTokens)
	}
	if !compactor.promptFillsWindow(122) || !compactor.promptFillsWindow(257658) {
		t.Fatal("both the full prompt and the degenerate report fill the window")
	}
	if !compactor.absorbOverflow(257658) {
		t.Fatal("first overflow must arm compaction")
	}
	// Nothing in this short conversation can shrink, so the armed pass stalls.
	_ = compactor.Compact(conv)
	if !compactor.stalled {
		t.Fatal("a full prompt that compaction cannot shrink must stall")
	}
	if compactor.absorbOverflow(122) {
		t.Fatal("a stalled compactor must not arm another send")
	}
}

func TestSubAgentCompactionTruncatedToolIsNotAStall(t *testing.T) {
	t.Setenv("MACLAW_HANDOFF_MEMO", "")
	compactor := NewSubAgentCompactor(8000, nil, nil, nil, nil)
	huge := strings.Repeat("output ", 8000)
	conv := []interface{}{
		map[string]interface{}{"role": "system", "content": "sys"},
		map[string]interface{}{"role": "user", "content": "do the task"},
		map[string]interface{}{
			"role":    "assistant",
			"content": "working",
			"tool_calls": []llm.ToolCall{{
				ID:       "1",
				Function: llm.ToolCallFunction{Name: "bash", Arguments: `{"command":"one"}`},
			}},
		},
		map[string]interface{}{"role": "tool", "tool_call_id": "1", "content": huge},
	}
	if !compactor.notePromptTokens(9000) {
		t.Fatal("9000 tokens fills an 8000 window")
	}
	out := compactor.Compact(conv)
	if compactor.stalled {
		t.Fatal("truncating the oversized tool result is a shrink and must still be sent")
	}
	if estimateConversationTokensForSubAgent(out) >= estimateConversationTokensForSubAgent(conv) {
		t.Fatalf("fitted tokens=%d, original=%d", estimateConversationTokensForSubAgent(out), estimateConversationTokensForSubAgent(conv))
	}
	var kept string
	for _, msg := range out {
		m, _ := msg.(map[string]interface{})
		if m["role"] != "tool" {
			continue
		}
		kept, _ = m["content"].(string)
	}
	if kept == "" || len(kept) >= len(huge) {
		t.Fatalf("tool result was not truncated: %d bytes", len(kept))
	}
}

func TestSubAgentCompactionCountsReasoningInTheTail(t *testing.T) {
	t.Setenv("MACLAW_HANDOFF_MEMO", "")
	compactor := NewSubAgentCompactor(8000, nil, nil, nil, nil)
	reasoning := strings.Repeat("think ", 5000)
	conv := []interface{}{
		map[string]interface{}{"role": "system", "content": "sys"},
		map[string]interface{}{"role": "user", "content": "do the task"},
	}
	for i := 0; i < 8; i++ {
		id := strconv.Itoa(i)
		conv = append(conv,
			map[string]interface{}{
				"role":              "assistant",
				"content":           "turn " + id,
				"reasoning_content": reasoning,
				"tool_calls": []llm.ToolCall{{
					ID:       id,
					Function: llm.ToolCallFunction{Name: "bash", Arguments: `{"command":"echo"}`},
				}},
			},
			map[string]interface{}{"role": "tool", "tool_call_id": id, "content": "ok " + id},
		)
	}
	if !compactor.notePromptTokens(9000) {
		t.Fatal("9000 tokens fills an 8000 window")
	}
	out := compactor.Compact(conv)
	if compactor.stalled {
		t.Fatal("dropping reasoning-heavy turns is a shrink and must still be sent")
	}
	if estimateConversationTokensForSubAgent(out) >= estimateConversationTokensForSubAgent(conv) {
		t.Fatal("the fitted conversation still holds the reasoning tail")
	}
	kept := 0
	for _, msg := range out {
		m, _ := msg.(map[string]interface{})
		text, _ := m["reasoning_content"].(string)
		kept += len(text)
	}
	if kept >= len(reasoning)*8 {
		t.Fatalf("reasoning bytes kept=%d original=%d", kept, len(reasoning)*8)
	}
}

func TestSubAgentCompactionDegenerateAfterShrink(t *testing.T) {
	t.Setenv("MACLAW_HANDOFF_MEMO", "")
	compactor := NewSubAgentCompactor(8000, nil, nil, nil, nil)
	huge := strings.Repeat("output ", 8000)
	conv := []interface{}{
		map[string]interface{}{"role": "system", "content": "sys"},
		map[string]interface{}{"role": "user", "content": "do the task"},
		map[string]interface{}{
			"role":    "assistant",
			"content": "working",
			"tool_calls": []llm.ToolCall{{
				ID:       "1",
				Function: llm.ToolCallFunction{Name: "bash", Arguments: `{"command":"one"}`},
			}},
		},
		map[string]interface{}{"role": "tool", "tool_call_id": "1", "content": huge},
	}
	if !compactor.notePromptTokens(9000) || !compactor.fullPromptLatched {
		t.Fatal("9000 tokens must latch the full window")
	}
	out := compactor.Compact(conv)
	if compactor.stalled || compactor.lastPromptTokens != 0 || !compactor.fullPromptLatched {
		t.Fatalf("shrink cleared prompt=%d latch=%v stalled=%v", compactor.lastPromptTokens, compactor.fullPromptLatched, compactor.stalled)
	}
	if compactor.notePromptTokens(122) || compactor.lastPromptTokens != 0 || !compactor.forceCompact {
		t.Fatal("122 after a shrink is still not a successful compact")
	}
	if !compactor.promptFillsWindow(122) || !compactor.ShouldCompact(out) {
		t.Fatal("the latched 122 must compact before the next send")
	}
	again := compactor.Compact(out)
	if !compactor.stalled || len(again) == 0 {
		t.Fatal("a second pass that cannot shrink the latched prompt must stall")
	}
	if compactor.absorbOverflow(122) {
		t.Fatal("a stalled compactor must not arm another send")
	}
	// A later plausible prompt is the recovery. It owns the flag, so a
	// following glitch is just a small prompt.
	recovered := NewSubAgentCompactor(8000, nil, nil, nil, nil)
	if !recovered.notePromptTokens(9000) || !recovered.notePromptTokens(3000) || recovered.fullPromptLatched || recovered.forceCompact {
		t.Fatal("a plausible under-window prompt must clear the latch")
	}
	if !recovered.notePromptTokens(122) || recovered.forceCompact || recovered.lastPromptTokens != 122 || recovered.promptFillsWindow(122) {
		t.Fatalf("122 after recovery prompt=%d force=%v fill=%v", recovered.lastPromptTokens, recovered.forceCompact, recovered.promptFillsWindow(122))
	}
}

func TestSubAgentCompactionFullPromptBypassesSeal(t *testing.T) {
	t.Setenv("MACLAW_HANDOFF_MEMO", "")
	task := strings.Repeat("y", 20000)
	conv := codingCompactionTurns(task, 1)
	compactor := NewSubAgentCompactor(210000, nil, nil, nil, nil)
	sealed := compactor.Compact(conv)
	if compactor.stalled || compactor.sealedEstimate == 0 {
		t.Fatalf("under-window no-shrink must seal without stalling (stalled=%v seal=%d)", compactor.stalled, compactor.sealedEstimate)
	}
	if compactor.ShouldCompact(sealed) {
		t.Fatal("seal holds while the provider prompt does not fill the window")
	}
	if !compactor.notePromptTokens(257658) || !compactor.forceCompact {
		t.Fatal("a prompt that fills the window must arm another compact")
	}
	if !compactor.ShouldCompact(sealed) {
		t.Fatal("a sealed estimate must not hide a prompt that fills the window")
	}
	if !compactor.notePromptTokens(24000) || compactor.forceCompact || compactor.lastPromptTokens != 24000 {
		t.Fatalf("under-window prompt=%d force=%v, want 24000 and force cleared", compactor.lastPromptTokens, compactor.forceCompact)
	}
	if compactor.ShouldCompact(sealed) {
		t.Fatal("an under-window prompt stays behind the seal")
	}
	// A reference fan-out and the aggregator report back to back. The tiny
	// report must not stick, and the aggregator's later prompt owns the flag.
	if !compactor.notePromptTokens(257658) || !compactor.forceCompact {
		t.Fatal("over-window prompt must arm compaction again")
	}
	if compactor.notePromptTokens(122) || compactor.lastPromptTokens != 257658 || !compactor.forceCompact {
		t.Fatal("degenerate report must keep the full prompt and the force")
	}
	if !compactor.notePromptTokens(24000) || compactor.forceCompact || compactor.lastPromptTokens != 24000 {
		t.Fatal("the later under-window prompt must clear the force")
	}
}

func TestSubAgentCompactionUsesLiveWindow(t *testing.T) {
	t.Setenv("MACLAW_HANDOFF_MEMO", "")
	compactor := NewSubAgentCompactor(128000, nil, nil, nil, nil)
	compactor.windowFn = func() int { return 210000 }
	if compactor.promptFillsWindow(150000) {
		t.Fatal("150k fills a 128k snapshot, not the live 210k window")
	}
	if !compactor.notePromptTokens(257658) || !compactor.promptFillsWindow(257658) {
		t.Fatal("live window must see 257658 as full")
	}

	fresh := NewSubAgentCompactor(0, nil, nil, nil, nil)
	fresh.windowFn = func() int { return 0 }
	if fresh.promptFillsWindow(257658) || !fresh.notePromptTokens(257658) || fresh.forceCompact {
		t.Fatal("an unknown window must not treat a prompt as full")
	}
	huge := codingCompactionTurns(strings.Repeat("y", 400000), 1)
	if !fresh.ShouldCompact(huge) {
		t.Fatal("unknown window still compacts when the byte estimate passes the fallback")
	}
	out := fresh.Compact(huge)
	if fresh.stalled {
		t.Fatal("unknown window must not stall when the compact cannot shrink")
	}
	if fresh.ShouldCompact(out) {
		t.Fatal("the fallback trigger still seals a no-shrink compact")
	}
}

func TestSubAgentCompactionPerRoundStillCompactsFullPrompt(t *testing.T) {
	t.Setenv("MACLAW_HANDOFF_MEMO", "all")
	t.Setenv("MACLAW_CODING_MEMO_PER_ROUND", "on")
	conv := codingCompactionTurns(agent.SessionRoundPrefix+" continue the wave", 6)
	conv[3].(map[string]interface{})["content"] = "SECRET_ROUND_BODY"
	compactor := NewSubAgentCompactor(8000, nil, nil, nil, nil)
	if !compactor.notePromptTokens(9000) {
		t.Fatal("9000 fills an 8000 window")
	}
	got := (&codingSubAgentHooks{compactor: compactor}).TransformConversation(conv)
	if got == nil {
		t.Fatal("a full prompt must rewrite a per-round-blocked wave")
	}
	for _, msg := range got {
		m, _ := msg.(map[string]interface{})
		content, _ := m["content"].(string)
		if strings.Contains(content, "SECRET_ROUND_BODY") {
			t.Fatal("per-round returned the blocked wave without compacting a full prompt")
		}
	}
}

func TestCodingMemoPerRoundCollapsesToolBodies(t *testing.T) {
	commands := []CodingSubAgentCommandResult{
		{Command: "go test ./bench", WorkingDir: "D:/b", Succeeded: false, Summary: "exit status 1"},
		{Command: "go test ./bench -count=1", WorkingDir: "D:/b", Succeeded: false, Summary: "exit status 1"},
		{Command: "go test ./pkg p50=12.5", Succeeded: true, Summary: "ok"},
	}
	compactor := NewSubAgentCompactor(8000, nil, nil, nil, func() []CodingSubAgentCommandResult { return commands })
	conv := codingCompactionTurns("measure the bench", 2)
	conv[len(conv)-1].(map[string]interface{})["content"] = "SECRET_TOOL_BODY"
	hooks := &codingSubAgentHooks{compactor: compactor}

	t.Setenv("MACLAW_HANDOFF_MEMO", "coding")
	t.Setenv("MACLAW_CODING_MEMO_PER_ROUND", "")
	if got := hooks.TransformConversation(conv); got != nil {
		t.Fatal("per-round defaults off")
	}
	t.Setenv("MACLAW_HANDOFF_MEMO", "off")
	t.Setenv("MACLAW_CODING_MEMO_PER_ROUND", "1")
	if got := hooks.TransformConversation(conv); got != nil {
		t.Fatal("per-round must not fire when the main flag is off")
	}

	t.Setenv("MACLAW_HANDOFF_MEMO", "all")
	t.Setenv("MACLAW_CODING_MEMO_PER_ROUND", "on")
	got := hooks.TransformConversation(conv)
	if got == nil || len(got) != 2 {
		t.Fatalf("per-round should leave system plus the strip, got %#v", got)
	}
	body := taskContentOf(got)
	if strings.Contains(body, "SECRET_TOOL_BODY") {
		t.Fatalf("next call still sees the tool body: %q", body)
	}
	if !strings.Contains(body, "p50=12.5") || !strings.Contains(body, "不要用同一方式再试") {
		t.Fatalf("strip lost the number or the dead end: %q", body)
	}

	pending := append(append([]interface{}{}, conv...), map[string]interface{}{"role": "tool", "content": "Asked user: which file?"})
	kept := hooks.TransformConversation(pending)
	if kept != nil && len(kept) != len(pending) {
		t.Fatalf("pending ask collapsed: %d", len(kept))
	}
	foundSecret := false
	scan := kept
	if scan == nil {
		scan = pending
	}
	for _, msg := range scan {
		m, _ := msg.(map[string]interface{})
		if content, _ := m["content"].(string); strings.Contains(content, "SECRET_TOOL_BODY") {
			foundSecret = true
		}
	}
	if !foundSecret {
		t.Fatal("pending ask dropped the tool body")
	}

	round := codingCompactionTurns(agent.SessionRoundPrefix+" continue the wave", 2)
	if got := hooks.TransformConversation(round); got != nil && len(got) != len(round) {
		t.Fatal("session-round wave must not be cleared per round")
	}
}

func TestSubAgentCompactionPerRoundDoesNotSkipOccupancy(t *testing.T) {
	t.Setenv("MACLAW_HANDOFF_MEMO", "all")
	t.Setenv("MACLAW_CODING_MEMO_PER_ROUND", "on")
	conv := codingCompactionTurns(agent.SessionRoundPrefix+" continue the wave", 6)
	conv[3].(map[string]interface{})["content"] = strings.Repeat("SECRET_ROUND_BODY ", 2000)
	compactor := NewSubAgentCompactor(8000, nil, nil, nil, nil)
	if compactor.promptPressured() || !compactor.ShouldCompact(conv) {
		t.Fatal("fixture must be over the occupancy trigger before any provider prompt")
	}
	got := (&codingSubAgentHooks{compactor: compactor}).TransformConversation(conv)
	if got == nil {
		t.Fatal("a blocked per-round wave must still compact when the estimate is over the trigger")
	}
	for _, msg := range got {
		m, _ := msg.(map[string]interface{})
		content, _ := m["content"].(string)
		if strings.Contains(content, "SECRET_ROUND_BODY") {
			t.Fatal("per-round returned the blocked wave without compacting")
		}
	}
}

func TestSubAgentCompactionPreservesDroppedMessagesAndHandleChain(t *testing.T) {
	oldBase := maclawpath.BaseDir()
	maclawpath.SetBaseDir(t.TempDir())
	t.Cleanup(func() { maclawpath.SetBaseDir(oldBase) })
	t.Setenv("MACLAW_HANDOFF_MEMO", "")

	compactor := NewSubAgentCompactor(8000, nil, nil, nil, nil)
	compactor.lossless = true
	compactor.sessionKey = "coding-owner"
	var spilled string
	compactor.onSpill = func(preview string) { spilled = preview }
	conversation := codingCompactionTurns("implement the parser", 7)
	conversation[3].(map[string]interface{})["content"] = "CODING_MIDDLE_UNIQUE_TOOL_DETAIL"
	compacted := compactor.Compact(conversation)
	if len(compacted) >= len(conversation) {
		t.Fatalf("fixture did not compact: %d -> %d", len(conversation), len(compacted))
	}
	firstID := spilledHandleID(taskContentOf(compacted))
	if firstID == "" || !strings.Contains(spilled, toolresult.HandleFooterMarker) {
		t.Fatalf("coding compaction has no recovery handle: %s", taskContentOf(compacted))
	}
	result, err := toolresult.Read(toolresult.ReadOptions{ID: firstID, SessionKey: "coding-owner", Query: "CODING_MIDDLE_UNIQUE_TOOL_DETAIL"})
	if err != nil || !strings.Contains(result.Content, "CODING_MIDDLE_UNIQUE_TOOL_DETAIL") {
		t.Fatalf("dropped coding output is not recoverable: result=%+v err=%v", result, err)
	}

	secondInput := append(compacted,
		map[string]interface{}{"role": "assistant", "content": "latest", "tool_calls": []llm.ToolCall{{ID: "latest", Function: llm.ToolCallFunction{Name: "bash", Arguments: `{}`}}}},
		map[string]interface{}{"role": "tool", "tool_call_id": "latest", "content": "ok"},
	)
	second := compactor.Compact(secondInput)
	secondID := spilledHandleID(taskContentOf(second))
	if secondID == "" || secondID == firstID {
		t.Fatalf("second compaction did not create a new handle: first=%s second=%s", firstID, secondID)
	}
	if count := strings.Count(taskContentOf(second), toolresult.HandleFooterMarker); count != 1 {
		t.Fatalf("recovery footers accumulated across compactions: count=%d content=%s", count, taskContentOf(second))
	}
	chain, err := toolresult.Read(toolresult.ReadOptions{ID: secondID, SessionKey: "coding-owner", Query: firstID})
	if err != nil || !strings.Contains(chain.Content, firstID) {
		t.Fatalf("second checkpoint lost the previous recovery link: result=%+v err=%v", chain, err)
	}
}

func TestSubAgentCompactionKeepsOriginalWhenSpillFails(t *testing.T) {
	oldBase := maclawpath.BaseDir()
	badBase := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(badBase, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	maclawpath.SetBaseDir(badBase)
	t.Cleanup(func() { maclawpath.SetBaseDir(oldBase) })
	t.Setenv("MACLAW_HANDOFF_MEMO", "")

	compactor := NewSubAgentCompactor(8000, nil, nil, nil, nil)
	compactor.lossless = true
	compactor.sessionKey = "coding-owner"
	conversation := codingCompactionTurns("task", 7)
	conversation[3].(map[string]interface{})["content"] = "DO_NOT_LOSE_CODING_OUTPUT"
	got := compactor.Compact(conversation)
	if len(got) != len(conversation) || taskContentOf(got) != "task" {
		t.Fatalf("spill failure changed the original coding conversation: %#v", got)
	}
	if content, _ := got[3].(map[string]interface{})["content"].(string); content != "DO_NOT_LOSE_CODING_OUTPUT" {
		t.Fatalf("spill failure dropped tool output: %q", content)
	}
}

func TestSubAgentPerRoundCompactionIsRecoverable(t *testing.T) {
	oldBase := maclawpath.BaseDir()
	maclawpath.SetBaseDir(t.TempDir())
	t.Cleanup(func() { maclawpath.SetBaseDir(oldBase) })
	t.Setenv("MACLAW_HANDOFF_MEMO", "coding")
	t.Setenv("MACLAW_CODING_MEMO_PER_ROUND", "1")

	compactor := NewSubAgentCompactor(8000, func() []string { return []string{"demo.go"} }, nil, nil, nil)
	compactor.lossless = true
	compactor.sessionKey = "coding-owner"
	conversation := codingCompactionTurns("task", 3)
	conversation[3].(map[string]interface{})["content"] = "PER_ROUND_UNIQUE_DETAIL"
	got := compactor.collapsePerRound(conversation)
	if len(got) != 2 {
		t.Fatalf("per-round fixture did not collapse: %#v", got)
	}
	id := spilledHandleID(taskContentOf(got))
	result, err := toolresult.Read(toolresult.ReadOptions{ID: id, SessionKey: "coding-owner", Query: "PER_ROUND_UNIQUE_DETAIL"})
	if err != nil || !strings.Contains(result.Content, "PER_ROUND_UNIQUE_DETAIL") {
		t.Fatalf("per-round original is not recoverable: result=%+v err=%v", result, err)
	}
}

func TestRemoteCodingHooksUseLosslessCompaction(t *testing.T) {
	cb := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{
		handler: &IMMessageHandler{},
		cfg:     corelib.MaclawLLMConfig{ContextLength: 10000},
	}}
	hooks := cb.agent.buildRemoteCodingLoopHooks(cb)
	if hooks.compactor == nil || cb.compactor == nil || !hooks.compactor.lossless {
		t.Fatal("remote coding still lacks the lossless loop compactor")
	}
}

// Regression for the 2026-12-24 T4 stall incident: when a coding subagent runs
// with resumed session history, conversation[1] is an earlier task (e.g. T2)
// while the active task (T4) sits after the restored history. Mid-task
// compaction must anchor on the active task prompt rather than conversation[1]
// so compaction never replaces T4 with T2.
func TestSubAgentCompactionPreservesActiveTaskOverResumedHistory(t *testing.T) {
	oldBase := maclawpath.BaseDir()
	maclawpath.SetBaseDir(t.TempDir())
	t.Cleanup(func() { maclawpath.SetBaseDir(oldBase) })

	oldTask := "请执行以下编码任务：\n\n## T2: 修复可立即处理的遗留问题\n" + strings.Repeat("old-history ", 80)
	currentTask := "请执行以下编码任务：\n\n## T4: 新增 CI 配置与跨平台验证"

	conversation := []interface{}{
		map[string]interface{}{"role": "system", "content": "system prompt"},
		// Prior session history (T2).
		map[string]interface{}{"role": "user", "content": oldTask},
		map[string]interface{}{"role": "assistant", "content": "T2 done", "tool_calls": []map[string]interface{}{{"id": "old_1", "type": "function", "function": map[string]interface{}{"name": "read_file", "arguments": "{}"}}}},
		map[string]interface{}{"role": "tool", "tool_call_id": "old_1", "content": strings.Repeat("old-tool-output ", 200)},
		map[string]interface{}{"role": "assistant", "content": "T2 finished"},
		// Active task (T4) starts here.
		map[string]interface{}{"role": "user", "content": currentTask},
	}
	for i := 0; i < 8; i++ {
		id := fmt.Sprintf("t4_%d", i)
		conversation = append(conversation,
			map[string]interface{}{"role": "assistant", "content": "", "tool_calls": []map[string]interface{}{{"id": id, "type": "function", "function": map[string]interface{}{"name": "bash", "arguments": "{}"}}}},
			map[string]interface{}{"role": "tool", "tool_call_id": id, "content": fmt.Sprintf("t4-output-%d %s", i, strings.Repeat("x", 600))},
		)
	}

	compactor := NewSubAgentCompactor(8000, nil, nil, nil, nil)
	compactor.lossless = true
	compactor.sessionKey = "coding-resumed"
	compactor.SetTaskPrompt(currentTask)

	compacted := compactor.Compact(conversation)
	gotTask := taskContentOf(compacted)
	if !strings.Contains(gotTask, "## T4: 新增 CI 配置与跨平台验证") {
		t.Fatalf("compaction #1 lost active T4 task prompt: %q", gotTask)
	}
	if strings.Contains(gotTask, "## T2: 修复可立即处理的遗留问题") {
		t.Fatalf("compaction #1 hijacked task prompt with resumed T2 history: %q", gotTask)
	}
	for _, msg := range compacted[2:] {
		if strings.Contains(subAgentMsgText(msg), "old-tool-output") || strings.Contains(subAgentMsgText(msg), "T2 finished") {
			t.Fatalf("recent window must not retain prior-task turns: %#v", msg)
		}
	}

	// Second compaction on the already-compacted conversation must still anchor on T4.
	for i := 8; i < 16; i++ {
		id := fmt.Sprintf("t4_%d", i)
		compacted = append(compacted,
			map[string]interface{}{"role": "assistant", "content": "", "tool_calls": []map[string]interface{}{{"id": id, "type": "function", "function": map[string]interface{}{"name": "bash", "arguments": "{}"}}}},
			map[string]interface{}{"role": "tool", "tool_call_id": id, "content": fmt.Sprintf("t4-output-%d %s", i, strings.Repeat("y", 600))},
		)
	}
	compacted2 := compactor.Compact(compacted)
	gotTask2 := taskContentOf(compacted2)
	if !strings.Contains(gotTask2, "## T4: 新增 CI 配置与跨平台验证") {
		t.Fatalf("compaction #2 lost active T4 task prompt: %q", gotTask2)
	}
	if strings.Contains(gotTask2, "## T2: 修复可立即处理的遗留问题") {
		t.Fatalf("compaction #2 leaked resumed T2 prompt: %q", gotTask2)
	}
}

func TestSubAgentCompactionDropsHugeResumedHistoryEvenWhenActiveTaskHasFewTurns(t *testing.T) {
	oldTask := "## T2: old task " + strings.Repeat("history ", 400)
	currentTask := "## T4: current task"
	conversation := []interface{}{
		map[string]interface{}{"role": "system", "content": "system prompt"},
		map[string]interface{}{"role": "user", "content": oldTask},
		map[string]interface{}{"role": "assistant", "content": strings.Repeat("old-reply ", 400)},
		map[string]interface{}{"role": "user", "content": currentTask},
		map[string]interface{}{"role": "assistant", "content": "", "tool_calls": []map[string]interface{}{{"id": "cur_1", "type": "function", "function": map[string]interface{}{"name": "read_file", "arguments": "{}"}}}},
		map[string]interface{}{"role": "tool", "tool_call_id": "cur_1", "content": "current-turn-output"},
	}

	compactor := NewSubAgentCompactor(8000, nil, nil, nil, nil)
	compactor.SetTaskPrompt(currentTask)

	compacted := compactor.Compact(conversation)
	if len(compacted) != 4 {
		t.Fatalf("expected [system, T4+summary, assistant, tool] (len 4), got len %d", len(compacted))
	}
	gotTask := taskContentOf(compacted)
	if !strings.Contains(gotTask, "## T4: current task") || strings.Contains(gotTask, "## T2: old task") {
		t.Fatalf("unexpected task content after dropping resumed history: %q", gotTask)
	}
}

func TestSubAgentPerRoundCompactionPreservesActiveTaskOverResumedHistory(t *testing.T) {
	oldBase := maclawpath.BaseDir()
	maclawpath.SetBaseDir(t.TempDir())
	t.Cleanup(func() { maclawpath.SetBaseDir(oldBase) })
	t.Setenv("MACLAW_HANDOFF_MEMO", "coding")
	t.Setenv("MACLAW_CODING_MEMO_PER_ROUND", "1")

	currentTask := "## T4: per-round active task"
	conversation := []interface{}{
		map[string]interface{}{"role": "system", "content": "system prompt"},
		map[string]interface{}{"role": "user", "content": "## T2: stale resumed task"},
		map[string]interface{}{"role": "assistant", "content": "T2 done"},
		map[string]interface{}{"role": "user", "content": currentTask},
		map[string]interface{}{"role": "assistant", "content": "", "tool_calls": []map[string]interface{}{{"id": "c1", "type": "function", "function": map[string]interface{}{"name": "read_file", "arguments": "{}"}}}},
		map[string]interface{}{"role": "tool", "tool_call_id": "c1", "content": "active tool output"},
	}
	compactor := NewSubAgentCompactor(8000, func() []string { return []string{"ci.yml"} }, nil, nil, nil)
	compactor.lossless = true
	compactor.sessionKey = "coding-per-round-resumed"
	compactor.SetTaskPrompt(currentTask)

	got := compactor.collapsePerRound(conversation)
	if len(got) != 2 {
		t.Fatalf("per-round resumed fixture did not collapse: len=%d", len(got))
	}
	gotTask := taskContentOf(got)
	if !strings.Contains(gotTask, "## T4: per-round active task") || strings.Contains(gotTask, "## T2: stale resumed task") {
		t.Fatalf("per-round compaction hijacked task prompt: %q", gotTask)
	}
}
