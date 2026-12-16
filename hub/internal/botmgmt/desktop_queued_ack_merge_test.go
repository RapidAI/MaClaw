package botmgmt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A message parked behind a live run must say it is parked first, while still
// keeping intake's understanding line. The stored queue item keeps only the
// task ack so a later held re-park does not repeat the queue wording.
func TestQueuedAdmitLeadsWithQueueLineAndKeepsTaskAck(t *testing.T) {
	fake := &intakeSrv{intake: `{"kind":"new","instruction":"打开报表","ack":"我去打开报表。","pace":"direct"}`}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	first, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "打开报表", "execute", "turn-q1")
	if err != nil || first.RunID == "" {
		t.Fatalf("first = %+v %v", first, err)
	}
	fake.mu.Lock()
	fake.intake = `{"kind":"new","instruction":"重新找30多块钱的纯牛奶","ack":"我重新去京东按自营挑纯牛奶。","pace":"direct"}`
	fake.mu.Unlock()

	content := "重新找30多块钱的纯牛奶"
	second, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", content, "execute", "turn-q2")
	if err != nil || !second.Queued {
		t.Fatalf("second = %+v %v", second, err)
	}
	wantPrefix := desktopQueuedAck("", content)
	if !strings.HasPrefix(second.Ack, wantPrefix) {
		t.Fatalf("queued ack %q does not lead with the queue line %q", second.Ack, wantPrefix)
	}
	if !strings.Contains(second.Ack, "我重新去京东按自营挑纯牛奶。") {
		t.Fatalf("queued ack %q dropped intake's task line", second.Ack)
	}
	key := desktopQueueKey("tenant-a", "alice", "bot_alice")
	svc.mu.Lock()
	items := append([]*desktopQueueItem(nil), svc.desktopQueues[key]...)
	svc.mu.Unlock()
	if len(items) != 1 {
		t.Fatalf("queued items = %d, want 1", len(items))
	}
	if got := strings.TrimSpace(items[0].Ack); got != "我重新去京东按自营挑纯牛奶。" {
		t.Fatalf("stored queue ack = %q, want only the task ack", got)
	}
}
