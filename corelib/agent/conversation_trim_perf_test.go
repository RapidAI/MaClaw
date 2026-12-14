package agent

import (
	"fmt"
	"strings"
	"testing"
)

func BenchmarkTrimConversation_100Groups(b *testing.B) {
	msgs := make([]interface{}, 0, 201)
	msgs = append(msgs, map[string]interface{}{"role": "system", "content": "system prompt"})
	payload := strings.Repeat("diagnostic log entry line with details ", 60)
	for i := 0; i < 100; i++ {
		msgs = append(msgs,
			map[string]interface{}{"role": "user", "content": fmt.Sprintf("question %d: %s", i, payload)},
			map[string]interface{}{"role": "assistant", "content": fmt.Sprintf("answer %d: %s", i, payload)},
		)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		out := TrimConversation(msgs, 8000, 0, nil)
		if len(out) == 0 {
			b.Fatal("empty trim result")
		}
	}
}

func BenchmarkTrimHistory_100Groups(b *testing.B) {
	entries := make([]ConversationEntry, 0, 200)
	payload := strings.Repeat("tool output details line ", 80)
	for i := 0; i < 100; i++ {
		entries = append(entries,
			ConversationEntry{Role: "user", Content: fmt.Sprintf("step %d: %s", i, payload)},
			ConversationEntry{Role: "assistant", Content: fmt.Sprintf("result %d: %s", i, payload)},
		)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		out := TrimHistory(entries)
		if len(out) == 0 {
			b.Fatal("empty history trim result")
		}
	}
}

func BenchmarkPlanSQLiteEntries_200Entries1Added(b *testing.B) {
	payload := strings.Repeat("tool output details line ", 40)
	baseline := make([]ConversationEntry, 200)
	for i := range baseline {
		baseline[i] = ConversationEntry{
			ID:        fmt.Sprintf("node-%04d", i),
			ParentID:  fmt.Sprintf("node-%04d", i-1),
			Role:      "assistant",
			Content:   fmt.Sprintf("turn %d: %s", i, payload),
			Timestamp: int64(1700000000000 + i*1000),
		}
	}
	entries := append(append([]ConversationEntry(nil), baseline...), ConversationEntry{
		ID:        "node-0200",
		ParentID:  "node-0199",
		Role:      "user",
		Content:   "latest follow up question",
		Timestamp: 1700000200000,
	})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		plan, err := planSQLiteEntries(entries, baseline)
		if err != nil || len(plan.upserts) != 1 || len(plan.deletes) != 0 {
			b.Fatalf("unexpected plan: err=%v upserts=%d deletes=%d", err, len(plan.upserts), len(plan.deletes))
		}
	}
}
