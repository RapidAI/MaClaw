package guiapp

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

func TestInjectSessionJournalRecall(t *testing.T) {
	const key = "test-guiapp-journal-recall"
	agent.ClearSessionJournal(key)
	t.Cleanup(func() { agent.ClearSessionJournal(key) })

	base := []interface{}{
		map[string]string{"role": "system", "content": "sys"},
		map[string]string{"role": "user", "content": "skydive_asr 下载失败怎么修"},
	}

	j := agent.SessionJournalFor(key)
	j.Record(agent.JournalKindCmdError, "ERROR guiapp/skydive_asr.go:142 语音识别模型下载失败", "h-asr")

	// Uncompacted session: zero overhead.
	if got := injectSessionJournalRecall(base, key, "skydive_asr 下载失败怎么修"); len(got) != len(base) {
		t.Fatalf("expected no injection before compaction, got len=%d", len(got))
	}

	j.MarkCompacted()

	// Unrelated prompt: no noise injected.
	if got := injectSessionJournalRecall(base, key, "weather sunny california"); len(got) != len(base) {
		t.Fatalf("expected no injection for unrelated prompt, got len=%d", len(got))
	}

	// Matching prompt after compaction: injects once.
	withRecall := injectSessionJournalRecall(base, key, "skydive_asr 下载失败怎么修")
	if len(withRecall) != len(base)+1 {
		t.Fatalf("expected 1 injected recall message, got len=%d", len(withRecall))
	}
	last, ok := withRecall[len(withRecall)-1].(map[string]string)
	if !ok || last["role"] != "system" || !strings.Contains(last["content"], "skydive_asr.go:142") {
		t.Fatalf("unexpected recall message: %#v", withRecall[len(withRecall)-1])
	}

	// Idempotent: calling again does not duplicate the recall message.
	twice := injectSessionJournalRecall(withRecall, key, "skydive_asr 下载失败怎么修")
	if len(twice) != len(withRecall) {
		t.Fatalf("expected idempotent recall injection, got len=%d want %d", len(twice), len(withRecall))
	}

	// Next user turn with a new topic must STILL receive recall.
	j.Record(agent.JournalKindFileEdit, "edit_file corelib/toolresult/chunk.go zero-alloc UTF-8 split", "h-chunk")
	nextTurn := append(twice, map[string]string{"role": "user", "content": "chunk.go UTF-8 split"})
	nextWithRecall := injectSessionJournalRecall(nextTurn, key, "chunk.go UTF-8 split")
	if len(nextWithRecall) != len(nextTurn)+1 {
		t.Fatalf("expected fresh recall on new user turn, got len=%d want %d", len(nextWithRecall), len(nextTurn)+1)
	}
	last2, ok := nextWithRecall[len(nextWithRecall)-1].(map[string]string)
	if !ok || !strings.Contains(last2["content"], "chunk.go") {
		t.Fatalf("unexpected second-turn recall: %#v", nextWithRecall[len(nextWithRecall)-1])
	}
}
