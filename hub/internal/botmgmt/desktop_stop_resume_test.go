package botmgmt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// A stop that names work that is no longer running must be answered, not
// turned into a new task. The person's own words would otherwise be handed
// to the bot as a work order, and the thing they asked to stop would start
// again.
func TestHubStopWithoutALiveRunDoesNotStartANewTask(t *testing.T) {
	fake := &intakeSrv{intake: `{"kind":"stop","run_id":"run_gone","ack":"已经停了。","pace":"direct"}`}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/cancel") {
			http.Error(w, "no such run", http.StatusNotFound)
			return
		}
		fake.handle(w, r)
	}))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	adm, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "取消京东任务", "execute", "turn-stop")
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
	if !adm.Settled || adm.RunID != "" {
		t.Fatalf("admission = %+v, want a settled stop with no run", adm)
	}
	if adm.Ack != "已经停了。" {
		t.Fatalf("ack = %q, want the model's own line", adm.Ack)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.posts) != 0 {
		t.Fatalf("the stop became a new task: posts=%v", fake.posts)
	}
}

// A cancel that fails must not be answered by starting the words as a task
// either. The failure is reported instead: a stop that quietly did nothing
// leaves the person believing it stopped.
func TestHubStopWhoseCancelFailsDoesNotStartANewTask(t *testing.T) {
	fake := &intakeSrv{intake: `{"kind":"new","instruction":"打开京东","ack":"我去打开京东。","pace":"direct"}`}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/cancel") {
			http.Error(w, "cancel broken", http.StatusInternalServerError)
			return
		}
		fake.handle(w, r)
	}))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	first, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "打开京东", "execute", "turn-a")
	if err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	fake.intake = `{"kind":"stop","run_id":"` + first.RunID + `","ack":"停下了。","pace":"direct"}`
	fake.mu.Unlock()
	adm, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "取消京东任务", "execute", "turn-stop")
	if err == nil {
		t.Fatalf("a failed cancel was reported as a stop: %+v", adm)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.posts) != 1 {
		t.Fatalf("posts=%v, want only the first task", fake.posts)
	}
}

// The auto hand back continues the work the takeover was waiting for, so the
// note is bound to that commitment instead of standing on its own as a new
// task.
func TestDesktopAutoHandBackBindsTheCommitmentItResumes(t *testing.T) {
	fake := &intakeSrv{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/commitments") {
			_, _ = w.Write([]byte(`{"items":[
				{"id":"cmt_old","bot_id":"bot_alice","status":"waiting","wait_reason":"user_input","created_at":"2026-12-09T01:00:00Z"},
				{"id":"cmt_task","bot_id":"bot_alice","status":"waiting","wait_reason":"user_input","created_at":"2026-12-09T01:30:00Z"},
				{"id":"cmt_later","bot_id":"bot_alice","status":"waiting","wait_reason":"user_input","created_at":"2026-12-09T03:00:00Z"}
			]}`))
			return
		}
		fake.handle(w, r)
	}))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	var admitted int
	var got string
	prev := desktopResumeAdmit
	desktopResumeAdmit = func(s *Service, ctx context.Context, tenantID, userID, botID, content, phase, key string) error {
		admitted++
		got = desktopCommitmentIDFrom(ctx)
		return nil
	}
	t.Cleanup(func() { desktopResumeAdmit = prev })
	svc.resumeAfterHandBack("tenant-a", "alice"+desktop.BotUserSep+"bot_alice", "watch-key", map[string]any{
		"since":   float64(1796781600),
		"trigger": "idle",
	})
	if admitted != 1 {
		t.Fatalf("admitted = %d, want 1", admitted)
	}
	if got != "cmt_task" {
		t.Fatalf("resume bound to %q, want the commitment the takeover waited for", got)
	}
}

// Nothing left to continue means nothing is resumed. A note with no task
// behind it starts a new one, and the bot opens the same page again — the
// loop that kept a stopped task coming back.
func TestDesktopAutoHandBackWithoutAnOpenCommitmentIsNotAdmitted(t *testing.T) {
	fake := &intakeSrv{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/commitments") {
			_, _ = w.Write([]byte(`{"items":[
				{"id":"cmt_done","bot_id":"bot_alice","status":"completed","wait_reason":"none","created_at":"2026-12-09T01:30:00Z"}
			]}`))
			return
		}
		fake.handle(w, r)
	}))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	var admitted int
	prev := desktopResumeAdmit
	desktopResumeAdmit = func(s *Service, ctx context.Context, tenantID, userID, botID, content, phase, key string) error {
		admitted++
		return nil
	}
	t.Cleanup(func() { desktopResumeAdmit = prev })
	svc.resumeAfterHandBack("tenant-a", "alice"+desktop.BotUserSep+"bot_alice", "watch-key", map[string]any{
		"since":   float64(1796781600),
		"trigger": "idle",
	})
	if admitted != 0 {
		t.Fatalf("admitted = %d, want no resume without an open commitment", admitted)
	}
}
