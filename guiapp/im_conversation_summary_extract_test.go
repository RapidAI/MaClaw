package guiapp

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

func TestExtractKeyDataFromEntries_NoMojibakeAndFiltersInvalidPaths(t *testing.T) {
	entries := []agent.ConversationEntry{
		{
			Role: "tool",
			Content: strings.Join([]string{
				`保存至 C:\Users\ma139\workspace\dd_play3.py`,
				`共解析 42 篇论文数据`,
				`C:\Users\ma139\Documents\WindowsPowerShell\Microsoft.PowerShell_profile.ps1，因为在此系统上禁止运行脚本`,
				`C:\Users\ma139\workspace\dd_play2.py（10418`,
			}, "\n"),
		},
	}

	refs := extractKeyDataFromEntries(entries)
	joined := strings.Join(refs, "\n")

	if strings.Contains(joined, "鏂囦欢") || strings.Contains(joined, "鏁版嵁") {
		t.Fatalf("mojibake found in extracted key data: %s", joined)
	}
	if !strings.Contains(joined, "文件路径: C:\\Users\\ma139\\workspace\\dd_play3.py") {
		t.Fatalf("expected valid windows path to be extracted, got: %v", refs)
	}
	if !strings.Contains(joined, "数据统计: 共解析 42 篇论文数据") {
		t.Fatalf("expected Chinese data statistic to be extracted, got: %v", refs)
	}
	if strings.Contains(joined, "因为在此系统上禁止运行脚本") {
		t.Fatalf("invalid error-tail path should be filtered out, got: %v", refs)
	}
	if strings.Contains(joined, "dd_play2.py（10418") {
		t.Fatalf("unclosed CJK paren path should be filtered out, got: %v", refs)
	}
}

func TestExtractKeyToolArg_ReadFileDoesNotFallbackToQuery(t *testing.T) {
	got := extractKeyToolArg("read_file", `{"path":"","query":"APK 钻石迷情 gem match-3 flutter v1.0.0"}`)
	if got != "" {
		t.Fatalf("expected empty key arg when read_file path is empty, got %q", got)
	}

	gotPath := extractKeyToolArg("read_file", `{"path":"src/main.go","query":"ignored"}`)
	if gotPath != "src/main.go" {
		t.Fatalf("expected src/main.go, got %q", gotPath)
	}

	entries := []agent.ConversationEntry{
		{
			Role: "assistant",
			ToolCalls: []interface{}{
				map[string]interface{}{
					"id":   "tc-1",
					"type": "function",
					"function": map[string]interface{}{
						"name":      "read_file",
						"arguments": `{"path":"","query":"APK 钻石迷情 gem match-3"}`,
					},
				},
			},
		},
	}
	readFiles, _ := compactionFileLists(entries)
	if len(readFiles) != 0 {
		t.Fatalf("expected empty readFiles when path is empty, got %v", readFiles)
	}
}

func TestExtractTurnBoundaryIndices_SkipsCompactionEntriesAndSyntheticAck(t *testing.T) {
	entries := []agent.ConversationEntry{
		{Role: "user", Content: "最初的任务目标"},
		{Role: "assistant", Content: "收到，开始排查"},
		{Role: "user", Content: compactionPlaceholder + "\n\n旧工作摘要"},
		{Role: "assistant", Content: "好的，我已了解之前的工作摘要。"},
		{Role: "user", Content: "继续第二步"},
		{Role: "assistant", Content: "执行第二步"},
	}

	indices := extractTurnBoundaryIndices(entries, 10)
	for _, idx := range indices {
		if idx == 2 || idx == 3 {
			t.Fatalf("compaction entry or synthetic ack at idx %d must not be selected as tier-1 anchor; indices=%v", idx, indices)
		}
	}
}

func TestTrimCheckpointHistory_RepeatedCompactionsNeverStack(t *testing.T) {
	cb := &sharedAgentLoopCallbacks{
		checkpointHistory: []agent.ConversationEntry{
			{Role: "user", Content: "实现并调试 dd_play3.py"},
			{Role: "assistant", Content: "好的，开始实现"},
		},
	}

	for round := 0; round < 5; round++ {
		for step := 0; step < 18; step++ {
			id := "tc-" + strings.Repeat("x", 4)
			cb.checkpointHistory = append(cb.checkpointHistory,
				agent.ConversationEntry{
					Role: "assistant",
					ToolCalls: []interface{}{
						map[string]interface{}{
							"id":   id,
							"type": "function",
							"function": map[string]interface{}{
								"name":      "bash",
								"arguments": `{"command":"python dd_play3.py"}`,
							},
						},
					},
				},
				agent.ConversationEntry{
					Role:       "tool",
					ToolCallID: id,
					Content:    `输出路径 C:\Users\ma139\workspace\dd_play3.py ` + strings.Repeat("log ", 200),
				},
			)
		}
		trimmed := cb.trimCheckpointHistory()
		compCount := 0
		for _, e := range trimmed {
			if isCompactionHandoffEntry(e) {
				compCount++
				text, _ := e.Content.(string)
				if len([]rune(text)) > 4100 {
					t.Fatalf("round %d: visible checkpoint handoff too large: %d runes", round, len([]rune(text)))
				}
				if strings.Contains(text, "鏂囦欢") || strings.Contains(text, "鏁版嵁") {
					t.Fatalf("round %d: mojibake leaked into checkpoint handoff", round)
				}
			}
		}
		if compCount > 1 {
			t.Fatalf("round %d: expected at most 1 compaction entry, got %d", round, compCount)
		}
	}
}

func TestPreviousCompactionSummary_ReloadedPlaceholderWithoutCompactionSource(t *testing.T) {
	reloaded := []agent.ConversationEntry{
		{
			Role: "user",
			Content: compactionPlaceholder + "\n\n<read-files>\nsrc/a.go\n</read-files>\n\n已完成 A 模块重构\n\n[tool_result_handle]\nid: h-1\n",
		},
	}
	got := previousCompactionSummary(reloaded)
	if !strings.Contains(got, "已完成 A 模块重构") {
		t.Fatalf("expected reloaded placeholder body to be preserved, got %q", got)
	}
	if strings.Contains(got, "<read-files>") || strings.Contains(got, "[tool_result_handle]") {
		t.Fatalf("expected tags and handle footer to be stripped, got %q", got)
	}
}
