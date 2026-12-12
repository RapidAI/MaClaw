package botmgmt

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// pendingAnswerSrv is a MaClawSrv stand-in that serves the open commitment
// list the way srv does: newest first, with the wait reason and the open
// question the person is being asked.
type pendingAnswerSrv struct {
	turnKeySrv
	mu          sync.Mutex
	commitments []srvCommitmentRow
}

func (s *pendingAnswerSrv) handler(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/commitments") {
		s.mu.Lock()
		items := s.commitments
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
		return
	}
	s.turnKeySrv.handler(w, r)
}

// Hub has to see the commitment that is waiting for this person. Without
// it the fallback reads the answer as a work order and opens a second task
// while the card waits for an answer that already arrived (hub3,
// 2026-12-12).
func TestPendingDesktopAnswerReadsTheWaitingCommitment(t *testing.T) {
	fake := &pendingAnswerSrv{commitments: []srvCommitmentRow{{
		ID:           "cmt_question",
		BotID:        "bot_alice",
		Status:       "waiting",
		WaitReason:   "user_input",
		OpenQuestion: "Mac mini 现在够不到。你方便怎么给？",
	}}}
	srv := httptest.NewServer(http.HandlerFunc(fake.handler))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	pending := svc.pendingDesktopAnswer(context.Background(), desktopSteerRequest{
		TenantID: "tenant-a",
		UserID:   "alice",
		BotID:    "bot_alice",
	})
	if pending == nil {
		t.Fatal("the waiting commitment was not read")
	}
	if pending.ID != "cmt_question" {
		t.Fatalf("pending id = %q, want cmt_question", pending.ID)
	}
	if pending.OpenQuestion == "" {
		t.Fatal("the question that is open was lost")
	}
}

// A wait that is not on the person is not an answer: a timer wait keeps its
// own wakeup, and a reply to it is an ordinary message.
func TestPendingDesktopAnswerIgnoresAWaitThatIsNotOnThePerson(t *testing.T) {
	fake := &pendingAnswerSrv{commitments: []srvCommitmentRow{{
		ID:         "cmt_timer",
		BotID:      "bot_alice",
		Status:     "waiting",
		WaitReason: "timer",
	}}}
	srv := httptest.NewServer(http.HandlerFunc(fake.handler))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	if pending := svc.pendingDesktopAnswer(context.Background(), desktopSteerRequest{
		TenantID: "tenant-a",
		UserID:   "alice",
		BotID:    "bot_alice",
	}); pending != nil {
		t.Fatalf("a timer wait became an answer: %+v", pending)
	}
}

// Another bot's waiting question is not this person's answer.
func TestPendingDesktopAnswerIgnoresAnotherBot(t *testing.T) {
	fake := &pendingAnswerSrv{commitments: []srvCommitmentRow{{
		ID:         "cmt_other",
		BotID:      "bot_bob",
		Status:     "waiting",
		WaitReason: "user_input",
	}}}
	srv := httptest.NewServer(http.HandlerFunc(fake.handler))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	if pending := svc.pendingDesktopAnswer(context.Background(), desktopSteerRequest{
		TenantID: "tenant-a",
		UserID:   "alice",
		BotID:    "bot_alice",
	}); pending != nil {
		t.Fatalf("another bot's question became an answer: %+v", pending)
	}
}

// The fallback settles a reply to the open question on that question. It
// never opens a task of its own, and the words are not the order.
func TestDesktopFallbackIntakeAnswersTheOpenQuestion(t *testing.T) {
	pending := &desktopPendingAnswer{ID: "cmt_question", OpenQuestion: "Mac mini 现在够不到。你方便怎么给？"}
	got := desktopFallbackIntakeWithPending(desktopSteerRequest{Content: "已经存入知识库，你检索下"}, nil, "timeout", pending)
	if got.Kind != "continue" {
		t.Fatalf("kind = %q, want continue", got.Kind)
	}
	if got.CommitmentID != pending.ID {
		t.Fatalf("commitment = %q, want %q", got.CommitmentID, pending.ID)
	}
	if got.Instruction != "" {
		t.Fatalf("instruction = %q, want empty: the words are the answer", got.Instruction)
	}
	if strings.TrimSpace(got.Ack) == "" {
		t.Fatal("the person reads no line")
	}
}

// A letter picks one of the offered choices. The person answered in a
// single character and the card must move on.
func TestDesktopFallbackIntakeAcceptsAnOptionLetter(t *testing.T) {
	pending := &desktopPendingAnswer{ID: "cmt_question", OpenQuestion: "Mac mini 现在够不到。你方便怎么给？"}
	got := desktopFallbackIntakeWithPending(desktopSteerRequest{Content: "A"}, nil, "timeout", pending)
	if got.Kind != "continue" || got.CommitmentID != pending.ID {
		t.Fatalf("the option did not settle the question: %+v", got)
	}
}

// A new order while a question is open is still a new order. The person can
// ask for something else while waiting.
func TestDesktopFallbackIntakeKeepsANewOrderWhileAQuestionIsOpen(t *testing.T) {
	pending := &desktopPendingAnswer{ID: "cmt_question", OpenQuestion: "Mac mini 现在够不到。你方便怎么给？"}
	got := desktopFallbackIntakeWithPending(desktopSteerRequest{Content: "帮我把桌面上那个文件删了"}, nil, "timeout", pending)
	if got.Kind != "new" {
		t.Fatalf("kind = %q, want new", got.Kind)
	}
	if got.CommitmentID != "" {
		t.Fatalf("commitment = %q, want empty", got.CommitmentID)
	}
}

// A refusal ends the wait, it does not answer it.
func TestDesktopFallbackIntakeTreatsARefusalAsNotAnAnswer(t *testing.T) {
	pending := &desktopPendingAnswer{ID: "cmt_question", OpenQuestion: "Mac mini 现在够不到。你方便怎么给？"}
	got := desktopFallbackIntakeWithPending(desktopSteerRequest{Content: "算了"}, nil, "timeout", pending)
	if got.Kind == "continue" {
		t.Fatalf("the refusal became an answer: %+v", got)
	}
}

// Without an open question the fallback is unchanged.
func TestDesktopFallbackIntakeWithoutAnOpenQuestionIsUnchanged(t *testing.T) {
	got := desktopFallbackIntakeWithPending(desktopSteerRequest{Content: "发个小红书"}, nil, "timeout", nil)
	if got.Kind != "new" {
		t.Fatalf("kind = %q, want new", got.Kind)
	}
	got = desktopFallbackIntakeWithPending(desktopSteerRequest{Content: "你好"}, nil, "timeout", nil)
	if got.Kind != "reply" {
		t.Fatalf("kind = %q, want reply", got.Kind)
	}
}
