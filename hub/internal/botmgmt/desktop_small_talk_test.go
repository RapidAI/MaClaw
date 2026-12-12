package botmgmt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The decision never arrived. A greeting is still a greeting: it is
// answered in words and starts no run. On 2026-12-11 the bot on hub3
// answered "你不好" with "收到「你不好」，这就开始做。" and opened a
// desktop run for it.
func TestHubIntakeTimeoutKeepsAGreetingOutOfTheTaskPath(t *testing.T) {
	prev := desktopIntakeBudget
	desktopIntakeBudget = 40 * time.Millisecond
	t.Cleanup(func() { desktopIntakeBudget = prev })
	fake := &intakeSrv{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/bot-intake") {
			time.Sleep(time.Second)
			return
		}
		fake.handle(w, r)
	}))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	adm, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "你不好", "execute", "turn-chat")
	if err != nil {
		t.Fatal(err)
	}
	if adm.RunID != "" || !adm.Settled {
		t.Fatalf("the greeting started a run: %+v", adm)
	}
	if strings.TrimSpace(adm.Reply.Text) == "" {
		t.Fatalf("the greeting was answered with nothing: %+v", adm)
	}
	if strings.Contains(adm.Reply.Text, "这就开始做") || strings.Contains(adm.Reply.Text, "收到") {
		t.Fatalf("the greeting was answered like a task receipt: %q", adm.Reply.Text)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.posts) != 0 {
		t.Fatalf("the greeting posted a run: %v", fake.posts)
	}
}

// A reply that carries no line is still a reply: it is answered and starts
// no run.
func TestHubEmptyReplyIsAnsweredAndStartsNoRun(t *testing.T) {
	fake := &intakeSrv{intake: `{"kind":"reply","pace":"reply"}`}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	adm, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "你好", "execute", "turn-reply")
	if err != nil {
		t.Fatal(err)
	}
	if !adm.Settled || adm.RunID != "" {
		t.Fatalf("the empty reply became a task: %+v", adm)
	}
	if strings.TrimSpace(adm.Reply.Text) == "" {
		t.Fatalf("the empty reply was answered with nothing: %+v", adm)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.posts) != 0 {
		t.Fatalf("the empty reply posted a run: %v", fake.posts)
	}
}

// The fallback decision starts no work it cannot name. A greeting is
// still a greeting, and a message whose decision never arrived stays a
// discussion: only an explicit execute is the person saying "do this".
func TestDesktopFallbackIntakeStartsOnlyWhatWasAsked(t *testing.T) {
	for _, content := range []string{"发个小红书", "查一下北京天气", "继续"} {
		got := desktopFallbackIntake(desktopSteerRequest{Content: content}, nil, "timeout")
		if got.Kind != "discuss" {
			t.Fatalf("desktopFallbackIntake(%q) = %+v, want a discussion", content, got)
		}
		got = desktopFallbackIntake(desktopSteerRequest{Content: content, Phase: "execute"}, nil, "timeout")
		if got.Kind != "new" {
			t.Fatalf("desktopFallbackIntake(%q) with execute = %+v, want a new task", content, got)
		}
		if got.Instruction != content {
			t.Fatalf("desktopFallbackIntake(%q) instruction = %q", content, got.Instruction)
		}
	}
}
