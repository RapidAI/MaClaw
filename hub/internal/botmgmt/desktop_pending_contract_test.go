package botmgmt

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestApplyCommitmentProjectionCarriesWaitingContract(t *testing.T) {
	var c srvCommitmentRow
	raw := `{"id":"cmt_default","bot_id":"bot_1","title":"整理周报","status":"waiting","wait_reason":"user_input","open_question":"这次用哪个路径？","pending_ask":{"question":"这次用哪个路径？","input_type":"choice","options":["继续用 InferX","先观察"],"requirement":"defaultable","default_answer":"继续用 InferX","asked_at":"2026-12-16T02:00:00Z","default_apply_at":"2026-12-16T02:10:00Z"},"created_at":"2026-12-16T01:59:00Z","updated_at":"2026-12-16T02:00:00Z"}`
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatalf("decode srv commitment row: %v", err)
	}
	row := &ActiveDesktopRun{}
	applyCommitmentProjection(row, c)
	if !row.WaitingForUser {
		t.Fatal("a user_input wait must wait for the person")
	}
	ask := row.CommitmentPendingAsk
	if ask == nil {
		t.Fatal("the pending ask did not reach the task row")
	}
	if ask.Requirement != "defaultable" || ask.DefaultAnswer != "继续用 InferX" {
		t.Fatalf("contract = (%q,%q), want defaultable with the declared option", ask.Requirement, ask.DefaultAnswer)
	}
	if len(ask.Options) != 2 || ask.Options[1] != "先观察" {
		t.Fatalf("options = %#v", ask.Options)
	}
	if ask.AskedAt == nil || ask.DefaultApplyAt == nil {
		t.Fatalf("times = asked:%v apply:%v, want both set", ask.AskedAt, ask.DefaultApplyAt)
	}
	if ask.DefaultApplyAt.Sub(*ask.AskedAt) != 10*time.Minute {
		t.Fatalf("grace window = %v, want 10m", ask.DefaultApplyAt.Sub(*ask.AskedAt))
	}
	encoded, err := json.Marshal(row)
	if err != nil {
		t.Fatalf("marshal row: %v", err)
	}
	if !strings.Contains(string(encoded), `"default_answer":"继续用 InferX"`) || !strings.Contains(string(encoded), `"default_apply_at"`) {
		t.Fatalf("task row JSON lost the waiting contract: %s", encoded)
	}
}

func TestDesktopIntakeDecodesOptionAnswer(t *testing.T) {
	var decision desktopIntake
	if err := json.Unmarshal([]byte(`{"kind":"continue","commitment_id":"cmt_default","answer":"先观察","ack":"收到，按你说的继续。"}`), &decision); err != nil {
		t.Fatalf("decode intake: %v", err)
	}
	if decision.Kind != "continue" || decision.CommitmentID != "cmt_default" || decision.Answer != "先观察" {
		t.Fatalf("decision = %+v, want the option label carried as the answer", decision)
	}
}

func TestDesktopIntakeCarriesClarifyOptionsToReplyCard(t *testing.T) {
	told := "这条消息是在回复「整理周报」还是「整理月报」？"
	options := []string{"回复「整理周报」：继续", "回复「整理月报」：继续", "都不是，这是新任务：继续"}
	raw, err := json.Marshal(map[string]any{
		"kind": "ask", "told": told, "ack": told, "pace": "ask", "phase": "plan", "ask_options": options,
	})
	if err != nil {
		t.Fatalf("marshal intake: %v", err)
	}
	fake := &intakeSrv{intake: string(raw)}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	adm, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "继续", "execute", "turn-clarify")
	if err != nil {
		t.Fatalf("AdmitDesktopMessage: %v", err)
	}
	if !adm.Settled || adm.RunID != "" {
		t.Fatalf("clarify admission = %+v, want a settled non-task reply", adm)
	}
	if adm.Reply.AskUserQuestion != told || adm.Reply.AskUserInputType != "choice" {
		t.Fatalf("reply ask card = %+v, want the clarify question as a choice card", adm.Reply)
	}
	var gotOptions []string
	if err := json.Unmarshal([]byte(adm.Reply.AskUserOptionsJSON), &gotOptions); err != nil {
		t.Fatalf("decode ask options %q: %v", adm.Reply.AskUserOptionsJSON, err)
	}
	if len(gotOptions) != len(options) || gotOptions[2] != options[2] {
		t.Fatalf("ask options = %#v, want %#v", gotOptions, options)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.posts) != 0 {
		t.Fatalf("a clarify reply must not start a task, posts=%v", fake.posts)
	}
}
