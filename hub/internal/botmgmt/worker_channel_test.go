package botmgmt

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func workerFixture(t *testing.T) (*Service, *memSettings, time.Time) {
	settings := &memSettings{}
	now := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	seedRecord(t, settings, "t", record{
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
		Bots: []Bot{
			{ID: "bot_r", Name: "router", InstanceID: "inst_r", OwnerUserID: "alice"},
			{ID: "bot_w", Name: "worker", InstanceID: "inst_w", OwnerUserID: "alice"},
		},
		CrossNotes: []BotCrossNote{{ID: "note_d1", Owner: "alice", From: "bot_r", Target: "bot_w", Kind: "delegate", Text: "写一句话", StartedAt: now.Format(time.RFC3339), StartedBy: "hub", CreatedAt: now.Format(time.RFC3339)}},
	})
	svc := NewService(settings)
	svc.Now = func() time.Time { return now }
	return svc, settings, now
}

func TestWorkerCannotSayToPerson(t *testing.T) {
	svc, _, _ := workerFixture(t)
	_, err := svc.Say(context.Background(), "t", "alice", "bot_w", "", "冬天来了", "k1")
	var we *WorkerSayError
	if !errors.As(err, &we) || we.AssignmentID != "note_d1" || we.Router != "bot_r" {
		t.Fatalf("worker say must be refused, got %v", err)
	}
	if _, err := svc.Say(context.Background(), "t", "alice", "bot_r", "", "冬天来了", "k2"); err != nil {
		t.Fatalf("router must still speak: %v", err)
	}
}

func TestWorkerBriefDropsDirectSay(t *testing.T) {
	got := workerBrief("写一句关于冬天的话（20字以内）。完成后用 desktop action=say 直接把这句话告诉人，不要发布到任何网站。", "note_d1", "bot_r")
	if strings.Contains(got, "直接把这句话告诉人") || strings.Contains(got, "desktop action=say 直接") {
		t.Fatal(got)
	}
	if !strings.Contains(got, "写一句关于冬天的话") || !strings.Contains(got, "reply_to=note_d1 target=bot_r") || !strings.Contains(got, "不要用 action=say") {
		t.Fatal(got)
	}
	again := workerBrief(got, "note_d1", "bot_r")
	if again != got || strings.Count(again, workerBriefMarker) != 1 {
		t.Fatalf("worker brief stacked: %q", again)
	}
}

func TestWorkerSayReleasedAfterTerminalReport(t *testing.T) {
	for _, tc := range []struct {
		name string
		note BotCrossNote
		free bool
	}{
		{name: "structured completed", note: BotCrossNote{State: "completed", Text: "写好了", ReplyTo: "note_d1"}, free: true},
		{name: "legacy done topic", note: BotCrossNote{Topic: "done", Text: "写好了", ReplyTo: "note_d1"}, free: true},
		{name: "blocked stays open", note: BotCrossNote{State: "blocked", Text: "还缺输入", ReplyTo: "note_d1"}, free: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, _ := workerFixture(t)
			ctx := context.Background()
			if _, err := svc.PostBotReportFromInstance(ctx, "t", "alice", "inst_w", tc.note); err != nil {
				t.Fatal(err)
			}
			_, err := svc.Say(ctx, "t", "alice", "bot_w", "", "冬天来了", "k-after-"+tc.name)
			var we *WorkerSayError
			if tc.free && err != nil {
				t.Fatalf("terminal report should release worker say: %v", err)
			}
			if !tc.free && !errors.As(err, &we) {
				t.Fatalf("non-terminal report should keep worker mode, got %v", err)
			}
		})
	}
}

func TestRouterDedupSurvivesRestart(t *testing.T) {
	svc, settings, now := workerFixture(t)
	f := watchFinding{TenantID: "t", UserID: "alice", BotID: "bot_r", RunID: "run_9", Reason: "stalled"}
	svc.watcherReport(f)
	restarted := NewService(settings) // fresh in-memory state, same store
	restarted.Now = func() time.Time { return now.Add(time.Minute) }
	told := 0
	old := routerTell
	routerTell = func(*Service, string, string, string, string, string) error { told++; return nil }
	defer func() { routerTell = old }()
	restarted.watcherReport(f)
	if told != 0 {
		t.Fatal("re-notified after restart")
	}
	restarted.watcherReport(watchFinding{TenantID: "t", UserID: "alice", BotID: "bot_r", RunID: "run_10", Reason: "stalled"})
	if told != 1 {
		t.Fatal("new run must still be told")
	}
}
