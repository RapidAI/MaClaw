package botmgmt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// An ask naming a commitment that is waiting for the person records their
// words as the answer. The bot's question still reaches them, and no second
// task starts beside the waiting commitment.
func TestHubCommitmentAskRecordsTheAnswer(t *testing.T) {
	fake := &intakeSrv{
		intake:         `{"kind":"ask","commitment_id":"cmt_question","instruction":"周报，收件人未定","ack":"发给谁？","told":"发给谁？","pace":"ask","phase":"plan","spec":true}`,
		commitmentWait: "user_input",
	}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	adm, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "发给老王", "execute", "turn-cq")
	if err != nil {
		t.Fatal(err)
	}
	if !adm.Settled || adm.RunID != "" {
		t.Fatalf("the ask became a task: %+v", adm)
	}
	fake.mu.Lock()
	answers := len(fake.commitmentAnswers)
	posts := len(fake.posts)
	fake.mu.Unlock()
	if answers != 1 {
		t.Fatalf("answers=%d want 1", answers)
	}
	if posts != 0 {
		t.Fatalf("posts=%v want none", posts)
	}
}

// A queued ask naming a waiting commitment records the person's words when
// the queue replays it. The commitment parked behind a busy desktop resumes
// instead of waiting for an answer that already arrived.
func TestQueuedAskRecordsTheCommitmentAnswer(t *testing.T) {
	fake := &intakeSrv{
		intake:         `{"kind":"new","instruction":"","ack":"好。","pace":"direct"}`,
		commitmentWait: "user_input",
	}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	if _, err := svc.enqueueDesktopMessage("tenant-a", "alice", "bot_alice", desktopQueueItem{
		ClientMessageID: "turn-cq",
		Content:         "发给老王",
		Phase:           "execute",
		Kind:            "ask",
		CommitmentID:    "cmt_question",
		Instruction:     "发给老王",
	}); err != nil {
		t.Fatal(err)
	}
	key := desktopQueueKey("tenant-a", "alice", "bot_alice")
	svc.mu.Lock()
	items := append([]*desktopQueueItem(nil), svc.desktopQueues[key]...)
	svc.mu.Unlock()
	if len(items) != 1 {
		t.Fatalf("queued items=%d want 1", len(items))
	}
	if err := svc.dispatchQueuedItem("tenant-a", "alice", "bot_alice", items[0]); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	answers := len(fake.commitmentAnswers)
	posts := len(fake.posts)
	fake.mu.Unlock()
	if answers != 1 {
		t.Fatalf("answers=%d want 1", answers)
	}
	if posts != 0 {
		t.Fatalf("posts=%v want none", posts)
	}
}
