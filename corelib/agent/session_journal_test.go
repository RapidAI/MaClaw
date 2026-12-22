package agent

import (
	"fmt"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/tooldef"
)

func TestSessionJournalUncompactedZeroOverheadAndPostCompactRecall(t *testing.T) {
	j := NewSessionJournal(64)
	j.Record(JournalKindCmdError, "ERROR guiapp/skydive_asr.go:142 语音识别模型下载失败", "h1")
	j.Record(JournalKindFileEdit, "edit_file corelib/toolresult/rank.go updated BM25 scoring", "h2")
	j.Record(JournalKindDecision, "决定先用纯 Go 内存分块，暂不接入 SQLite FTS5", "h3")

	// Before compaction, Recall must return nothing (zero token overhead).
	if got := j.Recall("skydive_asr 语音识别", 2400); got != "" {
		t.Fatalf("expected empty recall before compaction, got:\n%s", got)
	}

	j.MarkCompacted()

	// Relevant Chinese + path prompt recalls the exact event.
	got := j.Recall("skydive_asr 语音识别下载失败怎么修", 2400)
	if !strings.Contains(got, "[session_journal_recall]") || !strings.Contains(got, "skydive_asr.go:142") || !strings.Contains(got, "handle=h1") {
		t.Fatalf("expected recall hit for skydive_asr, got:\n%s", got)
	}

	// Unrelated prompt returns nothing (no noise injected).
	if unrelated := j.Recall("weather tomorrow sunny california", 2400); unrelated != "" {
		t.Fatalf("expected zero noise for unrelated prompt, got:\n%s", unrelated)
	}

	// State snapshot stays strictly <= 2KB and prioritizes tasks/errors/edits.
	snap := j.FormatStateSnapshot(2048)
	if snap == "" || len(snap) > 2048 {
		t.Fatalf("unexpected snapshot len=%d:\n%s", len(snap), snap)
	}
	if !strings.Contains(snap, "skydive_asr.go") || !strings.Contains(snap, "rank.go") {
		t.Fatalf("snapshot missing expected entries:\n%s", snap)
	}
}

func TestSessionJournalRingBufferCap(t *testing.T) {
	j := NewSessionJournal(5)
	for i := 1; i <= 12; i++ {
		j.Record(JournalKindDecision, fmt.Sprintf("decision-%d", i), "")
	}
	if j.Len() != 5 {
		t.Fatalf("expected 5 retained entries, got %d", j.Len())
	}
}

func TestCheckpointConversationRecordsJournalAndSnapshot(t *testing.T) {
	j := NewSessionJournal(64)
	root := t.TempDir()
	msgs := []interface{}{
		map[string]string{"role": "system", "content": "system prompt"},
	}
	for i := 0; i < 16; i++ {
		msgs = append(msgs, map[string]string{
			"role":    "user",
			"content": fmt.Sprintf("task %d: inspect module-%d details %s", i, i, strings.Repeat("x", 420)),
		})
		if i == 2 {
			msgs = append(msgs, map[string]string{
				"role":    "tool",
				"content": "ERROR: panic in worker_pool.go:218 send on closed channel " + strings.Repeat("y", 420),
			})
		} else {
			msgs = append(msgs, map[string]string{
				"role":    "assistant",
				"content": fmt.Sprintf("checked module-%d %s", i, strings.Repeat("z", 420)),
			})
		}
	}

	res := CheckpointConversation(msgs, ContextCheckpointOptions{
		ContextLimit: 2400,
		SessionKey:   "journal-test",
		Root:         root,
		KeepGroups:   4,
		Tools:        []map[string]interface{}{tooldef.BuildToolDef("read_tool_result", "read", map[string]interface{}{"type": "object"})},
		Journal:      j,
	})
	if !res.Applied {
		t.Fatalf("expected checkpoint to apply, reason=%s before=%d after=%d", res.Reason, res.BeforeTokens, res.AfterTokens)
	}
	if !j.IsCompacted() || j.Len() == 0 {
		t.Fatalf("expected journal compacted with events, compacted=%v len=%d", j.IsCompacted(), j.Len())
	}
	recalled := j.Recall("worker_pool closed channel", 2400)
	if !strings.Contains(recalled, "worker_pool.go:218") {
		t.Fatalf("expected dropped error to be recalled, got:\n%s", recalled)
	}
}
