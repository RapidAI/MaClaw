package botmgmt

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// askAnswerSrv is a MaClawSrv stand-in for a bot that asked a question and
// is waiting for the answer.
type askAnswerSrv struct {
	mu          sync.Mutex
	intakes     []map[string]any
	supplements []string
	posts       []string
}

func (s *askAnswerSrv) handle(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
		_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/bot-intake"):
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		s.mu.Lock()
		s.intakes = append(s.intakes, body)
		s.mu.Unlock()
		_, _ = w.Write([]byte(`{"kind":"continue","run_id":"run_ask","ack":"收到，我装上编译组件继续做。","pace":"direct"}`))
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/supplement"):
		raw, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.supplements = append(s.supplements, string(raw))
		s.mu.Unlock()
		_, _ = w.Write([]byte(`{"accepted":true,"state":"queued"}`))
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
		writeInstanceSettings(w, r)
	case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/runs/"):
		s.mu.Lock()
		s.posts = append(s.posts, r.URL.Path)
		s.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"async":true,"run":{"id":"run_new","status":"running"}}`))
	default:
		http.NotFound(w, r)
	}
}

// The person answers the question the bot asked. The answer goes to that
// run and starts no task of its own.
//
// 2026-12-12: on hub3 the bot asked the person to install the Android
// build tools, the person answered 「确认」, and that answer became a task
// named 「确认」 — six times over — while the work it answered waited.
func TestHubAnswerToAQuestionReachesThatRunAndStartsNoTask(t *testing.T) {
	fake := &askAnswerSrv{}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	// The run that asked is live: Hub is following it, and the answer
	// belongs to it.
	runOnDesktop(svc, "run_ask", time.Now(), time.Now())
	ctx := WithDesktopAskRun(context.Background(), "run_ask")
	adm, err := svc.AdmitDesktopMessage(ctx, "tenant-a", "alice", "bot_alice", "确认", "execute", "turn-answer")
	if err != nil {
		t.Fatal(err)
	}
	if adm.RunID == "run_new" {
		t.Fatalf("the answer started a new task: %+v", adm)
	}
	if !adm.Settled {
		t.Fatalf("the answer was not settled on its run: %+v", adm)
	}
	if strings.TrimSpace(adm.Reply.Text) == "" {
		t.Fatalf("the answer was acknowledged with nothing: %+v", adm)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.supplements) == 0 {
		t.Fatalf("the answer was not delivered to the run it answers: %v", fake.posts)
	}
	if len(fake.posts) != 0 {
		t.Fatalf("the answer posted a new task: %v", fake.posts)
	}
}

// The question the message answers travels to the server decision, so the
// route can be decided without asking the model.
func TestHubSendsTheAskedRunToTheDecision(t *testing.T) {
	fake := &askAnswerSrv{}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	runOnDesktop(svc, "run_ask", time.Now(), time.Now())
	ctx := WithDesktopAskRun(context.Background(), "run_ask")
	if _, err := svc.AdmitDesktopMessage(ctx, "tenant-a", "alice", "bot_alice", "确认", "execute", "turn-ask-run"); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.intakes) == 0 {
		t.Fatal("the decision was never asked")
	}
	if got := fake.intakes[0]["ask_run"]; got != "run_ask" {
		t.Fatalf("the decision was asked without the run it answers: %v", fake.intakes[0])
	}
}
