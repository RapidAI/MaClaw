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

func TestDelegateCycleRefusedAndSubDelegateInheritsParent(t *testing.T) {
	settings := &memSettings{}
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	seedRecord(t, settings, "t", record{
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
		Bots: []Bot{
			{ID: "bot_5", Name: "Bot 5", InstanceID: "inst_5", OwnerUserID: "alice"},
			{ID: "bot_1", Name: "Bot 1", InstanceID: "inst_1", OwnerUserID: "alice"},
			{ID: "bot_3", Name: "Bot 3", InstanceID: "inst_3", OwnerUserID: "alice"},
		},
		CrossNotes: []BotCrossNote{
			{ID: "note_d1", Owner: "alice", From: "bot_5", Target: "bot_1", Kind: "delegate", Text: "发截图", StartedAt: now.Format(time.RFC3339), StartedBy: "hub", CreatedAt: now.Format(time.RFC3339)},
		},
	})
	svc := NewService(settings)
	svc.Now = func() time.Time { return now }
	ctx := context.Background()

	// Direct cycle: bot_1 delegating back to bot_5 must be refused.
	if _, err := svc.PostBotCrossTalk(ctx, "t", "alice", "bot_1", BotCrossNote{Kind: "delegate", Target: "bot_5", Text: "帮我发截图"}); !errors.Is(err, ErrDelegateCycle) {
		t.Fatalf("direct delegate cycle err = %v, want ErrDelegateCycle", err)
	}

	// Sub-delegate to a third bot succeeds and inherits ParentID from active assignment.
	sub, err := svc.PostBotCrossTalk(ctx, "t", "alice", "bot_1", BotCrossNote{Kind: "delegate", Target: "bot_3", Text: "帮我发截图"})
	if err != nil {
		t.Fatalf("sub-delegate failed: %v", err)
	}
	if sub.ParentID != "note_d1" || sub.RootID != "note_d1" || sub.Hop != 1 {
		t.Fatalf("sub-delegate causation = parent:%q root:%q hop:%d", sub.ParentID, sub.RootID, sub.Hop)
	}

	// Mark sub-delegate started so bot_3 is now an active worker of bot_1.
	rec := storedRecord(t, settings, "t")
	for i := range rec.CrossNotes {
		if rec.CrossNotes[i].ID == sub.ID {
			rec.CrossNotes[i].StartedAt = now.Format(time.RFC3339)
			rec.CrossNotes[i].StartedBy = "hub"
		}
	}
	seedRecord(t, settings, "t", rec)

	// Transitive cycle: bot_3 delegating back to bot_1 OR bot_5 must be refused.
	if _, err := svc.PostBotCrossTalk(ctx, "t", "alice", "bot_3", BotCrossNote{Kind: "delegate", Target: "bot_1", Text: "再转回 Bot 1"}); !errors.Is(err, ErrDelegateCycle) {
		t.Fatalf("direct cycle bot_3->bot_1 err = %v, want ErrDelegateCycle", err)
	}
	if _, err := svc.PostBotCrossTalk(ctx, "t", "alice", "bot_3", BotCrossNote{Kind: "delegate", Target: "bot_5", Text: "再转回 Bot 5"}); !errors.Is(err, ErrDelegateCycle) {
		t.Fatalf("transitive cycle bot_3->bot_5 err = %v, want ErrDelegateCycle", err)
	}

	// Concurrent open assignments: add a second open delegate bot_2 -> bot_1;
	// bot_1 must still be refused from delegating back to the older delegator bot_5.
	rec = storedRecord(t, settings, "t")
	rec.Bots = append(rec.Bots, Bot{ID: "bot_2", Name: "Bot 2", InstanceID: "inst_2", OwnerUserID: "alice"})
	rec.CrossNotes = append(rec.CrossNotes, BotCrossNote{
		ID: "note_d2", Owner: "alice", From: "bot_2", Target: "bot_1", Kind: "delegate",
		Text: "第二个任务", StartedAt: now.Add(time.Minute).Format(time.RFC3339), StartedBy: "hub", CreatedAt: now.Add(time.Minute).Format(time.RFC3339),
	})
	seedRecord(t, settings, "t", rec)
	if _, err := svc.PostBotCrossTalk(ctx, "t", "alice", "bot_1", BotCrossNote{Kind: "delegate", Target: "bot_5", Text: "转回较早的上级"}); !errors.Is(err, ErrDelegateCycle) {
		t.Fatalf("concurrent open assignment cycle bot_1->bot_5 err = %v, want ErrDelegateCycle", err)
	}
}
