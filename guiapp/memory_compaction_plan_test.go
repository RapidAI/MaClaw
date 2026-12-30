package guiapp

import (
	"fmt"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

func TestSubAgentCompactor_MicroCompactDoesNotBumpCompactionCountOrStall(t *testing.T) {
	c := NewSubAgentCompactor(20_000, nil, nil, nil, nil)
	conv := []interface{}{
		map[string]interface{}{"role": "system", "content": "coding sys"},
		map[string]interface{}{"role": "user", "content": "refactor module"},
	}
	for i := 0; i < 10; i++ {
		id := fmt.Sprintf("call-%d", i)
		conv = append(conv,
			map[string]interface{}{
				"role":              "assistant",
				"content":           "reading file",
				"reasoning_content": "thinking trace",
				"tool_calls": []interface{}{
					map[string]interface{}{
						"id":   id,
						"type": "function",
						"function": map[string]interface{}{
							"name":      "read_file",
							"arguments": fmt.Sprintf(`{"path":"pkg/file_%d.go"}`, i),
						},
					},
				},
			},
			map[string]interface{}{
				"role":         "tool",
				"tool_call_id": id,
				"content":      strings.Repeat("func foo() { return 1 }\n", 260),
			},
		)
	}

	pruned, didPrune := c.MicroCompact(conv)
	if !didPrune {
		t.Fatal("expected Stage 1 MicroCompact to fold old read_file outputs")
	}
	if c.compactionCount != 0 {
		t.Fatalf("MicroCompact must not increment compactionCount, got %d", c.compactionCount)
	}
	if c.stalled {
		t.Fatal("MicroCompact must not set stalled")
	}
	if estimateConversationTokensForSubAgent(pruned) >= estimateConversationTokensForSubAgent(conv) {
		t.Fatal("expected MicroCompact to shrink token estimate")
	}
}

func TestSubAgentCompactor_MicroCompactSkipsTrivialSavingsAndAppliesCooldown(t *testing.T) {
	c := NewSubAgentCompactor(320_000, nil, nil, nil, nil)
	conv := []interface{}{
		map[string]interface{}{"role": "system", "content": "coding sys"},
		map[string]interface{}{"role": "user", "content": strings.Repeat("task spec context ", 25000)},
	}
	// Add 1 old foldable tool output (~400 tokens, < 1% of the ~75k baseline)
	// plus 6 recent groups that stay protected by KeepRecentGroups.
	for i := 0; i < 7; i++ {
		id := fmt.Sprintf("call-trivial-%d", i)
		payload := strings.Repeat("x", 1400)
		conv = append(conv,
			map[string]interface{}{
				"role":    "assistant",
				"content": "inspecting",
				"tool_calls": []interface{}{
					map[string]interface{}{
						"id":   id,
						"type": "function",
						"function": map[string]interface{}{
							"name":      "read_file",
							"arguments": fmt.Sprintf(`{"path":"pkg/f_%d.go"}`, i),
						},
					},
				},
			},
			map[string]interface{}{
				"role":         "tool",
				"tool_call_id": id,
				"content":      payload,
			},
		)
	}

	beforeEst := estimateConversationTokensForSubAgent(conv)
	c.lastPromptTokens = beforeEst + 25_000
	out, didPrune := c.MicroCompact(conv)
	if didPrune {
		t.Fatalf("expected MicroCompact to skip trivial (<8%% and <4000 tokens) savings to preserve KV cache")
	}
	if len(out) != len(conv) {
		t.Fatalf("expected conversation to remain untouched when skipped")
	}
	if c.microHighWater <= c.lastPromptTokens {
		t.Fatalf("expected cooldown high-water mark to be armed above lastPromptTokens (%d), got %d", c.lastPromptTokens, c.microHighWater)
	}
	if _, didPruneAgain := c.MicroCompact(conv); didPruneAgain {
		t.Fatalf("expected second MicroCompact within cooldown to stay skipped")
	}
}

func TestSubAgentCompactor_MutationTaskKeepsNotesFailedEditsAndSemanticSummary(t *testing.T) {
	c := NewSubAgentCompactor(10_000, nil, nil, nil, nil)
	c.expectsMutationFn = func() bool { return true }
	c.summarizeFn = func(prompt string) string {
		return "1. **当前目标与验收标准**: 修复认证刷新\n2. **已确认根因与关键代码位置**: auth.go:RefreshToken 并发竞态"
	}
	middle := []interface{}{
		map[string]interface{}{"role": "assistant", "content": "已确认根因是 auth.go 中 token 刷新缺少互斥锁"},
		map[string]interface{}{"role": "tool", "content": "edit_file failed: old_string not found in auth.go"},
	}

	summary := c.buildCompactionSummary(middle, "fix auth refresh")
	if c.lastSummaryMode != "llm" {
		t.Fatalf("expected llm summary mode, got %q", c.lastSummaryMode)
	}
	if !strings.Contains(summary, "## 语义交接摘要") || !strings.Contains(summary, "RefreshToken") {
		t.Fatalf("expected semantic handoff summary, got: %s", summary)
	}
	if !strings.Contains(summary, "## 此前已记录的探查结论与笔记") {
		t.Fatalf("expected mutation task to retain notes, got: %s", summary)
	}
	if !strings.Contains(summary, "## 此前已失败的工具调用（勿重复探测）") || !strings.Contains(summary, "old_string not found") {
		t.Fatalf("expected mutation task to retain failed edit_file call, got: %s", summary)
	}
}

func TestWriteRegisteredSkillsSection_CompactsOverflowSkills(t *testing.T) {
	skills := make([]NLSkillDefinition, 0, 30)
	for i := 0; i < 30; i++ {
		skills = append(skills, NLSkillDefinition{
			Name:        fmt.Sprintf("skill-%02d", i),
			Description: fmt.Sprintf("description for skill %02d", i),
			UsageCount:  i,
			Status:      "active",
		})
	}
	var b strings.Builder
	writeRegisteredSkillsSection(&b, skills)
	out := b.String()

	if !strings.Contains(out, "其余已注册 Skill") {
		t.Fatalf("expected compact index line for >20 skills, got:\n%s", out)
	}
	// Top-used skill-29 must appear with its full description.
	if !strings.Contains(out, "- skill-29: description for skill 29") {
		t.Fatalf("expected high-usage skill-29 in detailed section, got:\n%s", out)
	}
	// Low-usage skill-00 must appear in compact name index, not detailed line.
	if strings.Contains(out, "- skill-00: description for skill 00") {
		t.Fatalf("expected low-usage skill-00 to be compacted, got:\n%s", out)
	}
	if !strings.Contains(out, "skill-00") {
		t.Fatalf("expected skill-00 name to remain discoverable in compact index, got:\n%s", out)
	}
}

func TestSemanticTrustedKnowledgeReadProjection_CapsTotalBytes(t *testing.T) {
	results := make([]knowledge.SearchResult, 0, 8)
	for i := 0; i < 8; i++ {
		results = append(results, knowledge.SearchResult{
			CardTitle: fmt.Sprintf("Doc %d", i),
			Snippet:   strings.Repeat("这是一段很长的知识库正文内容用于测试输出字节上限。", 100),
		})
	}
	out := semanticTrustedKnowledgeReadProjection(results)
	if len(out) > semanticTrustedKnowledgeMaxProjectionBytes+512 {
		t.Fatalf("expected projection to be bounded near %d bytes, got %d", semanticTrustedKnowledgeMaxProjectionBytes, len(out))
	}
	if !strings.Contains(out, "已省略") {
		t.Fatalf("expected truncation notice when hits exceed cap, got len=%d", len(out))
	}
}

func TestBackgroundTurnWithPendingRecoverySlotFailsFast(t *testing.T) {
	h := &IMMessageHandler{
		memory: agent.NewConversationMemory(),
	}
	h.memory.UpsertUnfinishedSlot("desktop-user", &agent.UnfinishedTaskSlot{
		UserID: "desktop-user",
		SlotID: "inflight-recovery-123",
		Status: agent.UnfinishedTaskSlotStatusInterrupted,
		Source: agent.UnfinishedTaskSlotSourceInFlightRecovery,
	})
	msg := &IMUserMessage{
		UserID:       "desktop-user",
		Text:         "[队友消息] ping",
		IsBackground: true,
	}
	trimmed := msg.Text
	res := h.prepareIMMessagePreflight(msg, &trimmed)
	if !res.Handled || res.Response == nil {
		t.Fatalf("expected background turn with pending recovery slot to fail fast in preflight, got handled=%v", res.Handled)
	}
}

func TestContentRetrievalKnowledgeUnavailableFailsFastAfterTwoErrors(t *testing.T) {
	cb := &sharedAgentLoopCallbacks{
		handler: &IMMessageHandler{
			semanticTrustedKnowledgeRead: func(principalID, query string) (string, error) {
				return "", fmt.Errorf("trusted_knowledge_read_unavailable")
			},
		},
		userID:                     "desktop-user",
		userText:                   "北京天气，生成pdf",
		contentRetrievalMemoryDone: true,
	}

	first := cb.runContentKnowledgeSearch(`{"query":"北京天气，生成pdf"}`)
	if cb.contentRetrievalKnowledgeDone {
		t.Fatal("store error must stay fail-closed (knowledgeDone=false)")
	}
	if !strings.Contains(first, "请重试 knowledge_search") {
		t.Fatalf("expected retry guidance on 1st unavailable error, got %q", first)
	}

	second := cb.runContentKnowledgeSearch(`{"query":"北京天气，生成pdf"}`)
	if cb.contentRetrievalKnowledgeDone {
		t.Fatal("2nd store error must still stay fail-closed (knowledgeDone=false)")
	}
	if cb.contentRetrievalKnowledgeNudges < 2 {
		t.Fatalf("expected knowledge nudges to be exhausted on 2nd unavailable error, got %d", cb.contentRetrievalKnowledgeNudges)
	}
	if !strings.Contains(second, "不要继续重试 knowledge_search") {
		t.Fatalf("expected fast-fail stop instruction on 2nd unavailable error, got %q", second)
	}
}
