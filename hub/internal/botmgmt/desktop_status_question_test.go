package botmgmt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The decision never arrived, and the message asks how the running work is
// going. It is a question, not an order: it is answered with the state of
// the work and starts no run.
//
// 2026-12-12: on hub3 the intake decision timed out for every message
// (srv 8s + late 5s, both exhausted), so "已经改完了？" came back as a new
// task with the person's own words as the order. Their question about the
// job they were waiting for started a second job, and the task list filled
// with their own questions.
func TestHubIntakeTimeoutKeepsAStatusQuestionOutOfTheTaskPath(t *testing.T) {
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
	for _, content := range []string{"已经改完了？", "好了吗", "进度怎么样了", "还在跑吗"} {
		adm, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", content, "execute", "turn-status-"+content)
		if err != nil {
			t.Fatalf("%q: %v", content, err)
		}
		if adm.RunID != "" || !adm.Settled {
			t.Fatalf("the status question %q started a run: %+v", content, adm)
		}
		if strings.TrimSpace(adm.Reply.Text) == "" {
			t.Fatalf("the status question %q was answered with nothing: %+v", content, adm)
		}
		if strings.Contains(adm.Reply.Text, "这就开始做") || strings.Contains(adm.Reply.Text, "收到") {
			t.Fatalf("the status question %q was answered like a task receipt: %q", content, adm.Reply.Text)
		}
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.posts) != 0 {
		t.Fatalf("the status questions posted runs: %v", fake.posts)
	}
}

// The fallback decision keeps a question out of the task path.
func TestDesktopFallbackIntakeKeepsAStatusQuestionOutOfTheTaskPath(t *testing.T) {
	for _, content := range []string{"已经改完了？", "好了吗", "进度怎么样了"} {
		got := desktopFallbackIntake(desktopSteerRequest{Content: content}, nil, "timeout")
		if got.Kind != "status" {
			t.Fatalf("desktopFallbackIntake(%q) = %+v, want a status question", content, got)
		}
		if got.Instruction != content {
			t.Fatalf("desktopFallbackIntake(%q) instruction = %q", content, got.Instruction)
		}
	}
}

// A message whose decision never arrived is settled locally. A request
// that names work is started: dropping it loses the request outright.
//
// This is the production shape of the bug, both ways round: on hub3 the
// intake decision timed out for four of every five messages, and every
// message became a task with the person's own words as the order. The
// fix has to keep the first half (a greeting, a status question and a
// bare confirmation start nothing) and drop the second half (a request
// is not thrown away).
func TestDesktopFallbackIntakeWithoutADecisionStartsOnlyTheWorkItNames(t *testing.T) {
	for _, content := range []string{"发个小红书", "查一下北京天气", "用flutter开发手机native版本阿"} {
		got := desktopFallbackIntake(desktopSteerRequest{Content: content}, nil, "timeout")
		if got.Kind != "new" {
			t.Fatalf("desktopFallbackIntake(%q) = %+v, want a new task", content, got)
		}
		if got.Instruction != content {
			t.Fatalf("desktopFallbackIntake(%q) instruction = %q, want the order", content, got.Instruction)
		}
		if got.RunID != "" {
			t.Fatalf("desktopFallbackIntake(%q) run = %q, want none", content, got.RunID)
		}
	}
	for _, content := range []string{"继续", "确认"} {
		got := desktopFallbackIntake(desktopSteerRequest{Content: content}, nil, "timeout")
		if got.Kind != "discuss" {
			t.Fatalf("desktopFallbackIntake(%q) = %+v, want a discussion", content, got)
		}
		if got.Instruction != "" {
			t.Fatalf("desktopFallbackIntake(%q) instruction = %q, want none", content, got.Instruction)
		}
		if got.RunID != "" {
			t.Fatalf("desktopFallbackIntake(%q) run = %q, want none", content, got.RunID)
		}
		if strings.TrimSpace(got.Ack) == "" {
			t.Fatalf("desktopFallbackIntake(%q) has no line for the person", content)
		}
	}
}

// The person pressed the control that starts the work. Those words are the
// order, and the missing decision must not swallow it.
func TestDesktopFallbackIntakeKeepsAnExplicitExecuteAsATask(t *testing.T) {
	for _, content := range []string{"发个小红书", "查一下北京天气", "用flutter开发手机native版本阿"} {
		got := desktopFallbackIntake(desktopSteerRequest{Content: content, Phase: "execute"}, nil, "timeout")
		if got.Kind != "new" {
			t.Fatalf("desktopFallbackIntake(%q) = %+v, want a new task", content, got)
		}
		if got.Instruction != content {
			t.Fatalf("desktopFallbackIntake(%q) instruction = %q", content, got.Instruction)
		}
	}
}

// The answer to a question the bot asked belongs to the run that asked,
// and that route survives a missing decision: the run id came with the
// message and a live run is the one fact that can still be read.
func TestDesktopFallbackIntakeRoutesAnAnswerToTheRunThatAsked(t *testing.T) {
	running := []desktopRunBrief{{RunID: "run_ask", Task: "装安卓构建工具"}}
	got := desktopFallbackIntake(desktopSteerRequest{Content: "确认", AskRun: "run_ask"}, running, "timeout")
	if got.Kind != "continue" || got.RunID != "run_ask" {
		t.Fatalf("the answer did not reach the run that asked: %+v", got)
	}
	if got.Reason != desktopIntakeReasonAnswer {
		t.Fatalf("the answer lost its reason: %+v", got)
	}
	// A run that is gone has nothing to continue. The answer is then a
	// message of its own, and it starts no task by itself.
	got = desktopFallbackIntake(desktopSteerRequest{Content: "确认", AskRun: "run_gone"}, running, "timeout")
	if got.Kind != "discuss" {
		t.Fatalf("an answer to a finished run became work: %+v", got)
	}
}
