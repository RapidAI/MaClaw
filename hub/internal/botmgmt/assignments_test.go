package botmgmt

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

func assignFixture(t *testing.T) *Service {
	return primaryFixture(t, []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "bot_a", Name: "A", OwnerUserID: "alice", InstanceID: "inst_a", CreatedAt: "2026-02-01T00:00:00Z"},
		{ID: "bot_b", Name: "B", OwnerUserID: "alice", InstanceID: "inst_b", CreatedAt: "2026-03-01T00:00:00Z"},
	})
}

func TestSubBotMayDelegateToAPeer(t *testing.T) {
	svc := assignFixture(t)
	// Bots hand work to teammates directly; the main bot organizes and
	// reviews but is no longer a relay.
	note, err := svc.PostBotDelegateFromInstance(context.Background(), "tenant-a", "alice", "inst_a", BotCrossNote{Target: "B", Text: "x"})
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if note.Target == "" || note.Kind != "delegate" {
		t.Fatalf("note = %+v", note)
	}
	// Foreign or unknown targets are still refused.
	if _, err := svc.PostBotDelegateFromInstance(context.Background(), "tenant-a", "alice", "inst_a", BotCrossNote{Target: "no-such-bot", Text: "x"}); err == nil {
		t.Fatal("an unknown target must be refused")
	}
}

func TestReportStateCausationAndReview(t *testing.T) {
	svc := assignFixture(t)
	ctx := context.Background()
	d, err := svc.PostBotDelegateFromInstance(ctx, "tenant-a", "alice", "inst_main", BotCrossNote{Target: "A", Text: "写稿"})
	if err != nil {
		t.Fatal(err)
	}
	if d.RootID != d.ID || d.Hop != 0 {
		t.Fatalf("root/hop = %q %d", d.RootID, d.Hop)
	}
	q, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_a", BotCrossNote{State: "waiting_human", Text: "用哪个标题?", ExpectsReply: true, ReplyTo: d.ID})
	if err != nil || q.Topic != "question" || q.RootID != d.ID || q.Hop != 1 {
		t.Fatalf("question = %+v %v", q, err)
	}
	if _, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_a", BotCrossNote{State: "bogus", Text: "x"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad state err = %v", err)
	}
	as, _ := svc.ListAssignments(ctx, "tenant-a", "alice")
	if len(as) != 1 || as[0].State != "waiting_human" || as[0].OpenQuestion != q.ID {
		t.Fatalf("assignments = %+v", as)
	}
	r, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_a", BotCrossNote{State: "completed", Text: "写好了", ReplyTo: d.ID, Artifacts: []string{"/tmp/a.md"}})
	if err != nil || r.Topic != "done" {
		t.Fatalf("result = %+v %v", r, err)
	}
	if _, err := svc.ReviewAssignmentFromInstance(ctx, "tenant-a", "alice", "inst_b", d.ID, "accepted", ""); !errors.Is(err, ErrNotPrimary) {
		t.Fatalf("peer review without being reviewer: %v", err)
	}
	a, err := svc.ReviewAssignmentFromInstance(ctx, "tenant-a", "alice", "inst_main", d.ID, "returned", "标题太长")
	if err != nil || a.State != "returned" {
		t.Fatalf("review = %+v %v", a, err)
	}
	as, _ = svc.ListAssignments(ctx, "tenant-a", "alice")
	if len(as) != 2 || as[0].ParentID != d.ID || as[0].RootID != d.ID || !strings.Contains(as[0].Task, "标题太长") {
		t.Fatalf("returned child = %+v", as)
	}
}

func TestNamedReviewerMayReview(t *testing.T) {
	svc := assignFixture(t)
	ctx := context.Background()
	d, err := svc.PostBotDelegateFromInstance(ctx, "tenant-a", "alice", "inst_main", BotCrossNote{Target: "A", Text: "整理", Reviewer: "B"})
	if err != nil || d.Reviewer != "bot_b" {
		t.Fatalf("d = %+v %v", d, err)
	}
	if _, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_a", BotCrossNote{State: "completed", Text: "好了", ReplyTo: d.ID}); err != nil {
		t.Fatal(err)
	}
	if a, err := svc.ReviewAssignmentFromInstance(ctx, "tenant-a", "alice", "inst_b", d.ID, "accepted", "ok"); err != nil || a.State != "accepted" {
		t.Fatalf("review = %+v %v", a, err)
	}
}

func TestAssignmentsKillSwitch(t *testing.T) {
	t.Setenv("MACLAW_ASSIGNMENTS", "off")
	svc := assignFixture(t)
	ctx := context.Background()
	// Unknown states are ignored, not rejected, when off.
	if _, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_a", BotCrossNote{State: "bogus", Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReviewAssignmentFromInstance(ctx, "tenant-a", "alice", "inst_main", "x", "accepted", ""); err == nil {
		t.Fatal("review allowed while off")
	}
}

// Each bot has its own desktop: one busy bot must not hold the others.
func TestParallelDispatchSkipsOnlyTheBusyBot(t *testing.T) {
	svc := assignFixture(t)
	var mu sync.Mutex
	var got []string
	busyA := true
	svc.BotDispatch = true
	svc.dispatchAdmit = func(ctx context.Context, tenantID, userID, botID, content, phase, key string) (BotAdmission, error) {
		mu.Lock()
		defer mu.Unlock()
		if botID == "bot_a" && busyA {
			return BotAdmission{}, ErrDesktopBusy
		}
		got = append(got, botID)
		return BotAdmission{Accepted: true, RunID: "run_" + key}, nil
	}
	ctx := context.Background()
	for _, tgt := range []string{"A", "B"} {
		if _, err := svc.PostBotDelegateFromInstance(ctx, "tenant-a", "alice", "inst_main", BotCrossNote{Target: tgt, Text: "任务" + tgt}); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(got) >= 1 && got[0] == "bot_b" })
	mu.Lock()
	busyA = false
	mu.Unlock()
	svc.kickDispatch("tenant-a", "alice")
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(got) == 2 && got[1] == "bot_a" })
}

func TestPeerAssignmentReportsReturnToDelegatingBot(t *testing.T) {
	svc := assignFixture(t)
	ctx := context.Background()
	d, err := svc.PostBotDelegateFromInstance(ctx, "tenant-a", "alice", "inst_a", BotCrossNote{Target: "B", Text: "整理 APK 测试结果"})
	if err != nil {
		t.Fatal(err)
	}
	for i, target := range []string{"", "main", "主", "bot_main"} {
		r, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_b", BotCrossNote{Target: target, State: "progress", Text: fmt.Sprintf("进度 %d", i), ReplyTo: d.ID})
		if err != nil {
			t.Fatal(err)
		}
		if r.Target != "bot_a" {
			t.Fatalf("target %q report target = %q, want bot_a", target, r.Target)
		}
	}
	mainBox, err := svc.BotMailbox(ctx, "tenant-a", "alice", "main", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range mainBox {
		if n.From == "bot_b" {
			t.Fatalf("peer assignment report leaked into main mailbox: %#v", n)
		}
	}
}

func TestPeerAssignmentRunEndReportsToDelegatingBot(t *testing.T) {
	svc := assignFixture(t)
	ctx := context.Background()
	d, err := svc.PostBotDelegateFromInstance(ctx, "tenant-a", "alice", "inst_a", BotCrossNote{Target: "B", Text: "整理文件"})
	if err != nil {
		t.Fatal(err)
	}
	if _, claimed, err := svc.ClaimBotCrossStart(ctx, "tenant-a", "alice", "bot_b", d.ID); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	if _, err := svc.NoteBotCrossRun(ctx, "tenant-a", "alice", "bot_b", d.ID, "run_peer_end"); err != nil {
		t.Fatal(err)
	}
	svc.reportDelegateRunEnd("tenant-a", "alice", "bot_b", "run_peer_end", "succeeded", Reply{Text: "整理好了", TaskOutcome: "done"}, nil)
	box, err := svc.BotMailbox(ctx, "tenant-a", "alice", "bot_a", nil, false)
	if err != nil || len(box) != 1 {
		t.Fatalf("bot_a mailbox = %#v %v", box, err)
	}
	if box[0].Target != "bot_a" || box[0].ReplyTo != d.ID || box[0].Topic != "done" {
		t.Fatalf("run-end report = %#v", box[0])
	}
	mainBox, err := svc.BotMailbox(ctx, "tenant-a", "alice", "main", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range mainBox {
		if n.From == "bot_b" {
			t.Fatalf("peer run-end report leaked into main mailbox: %#v", n)
		}
	}
}

func TestPeerAssignmentReportInfersDelegateAndRouterFromRun(t *testing.T) {
	svc := assignFixture(t)
	ctx := context.Background()
	d, err := svc.PostBotDelegateFromInstance(ctx, "tenant-a", "alice", "inst_a", BotCrossNote{Target: "B", Text: "整理文件"})
	if err != nil {
		t.Fatal(err)
	}
	if _, claimed, err := svc.ClaimBotCrossStart(ctx, "tenant-a", "alice", "bot_b", d.ID); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	if _, err := svc.NoteBotCrossRun(ctx, "tenant-a", "alice", "bot_b", d.ID, "run_peer_infer"); err != nil {
		t.Fatal(err)
	}
	r, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_b", BotCrossNote{State: "blocked", Text: "少一个输入", RunID: "run_peer_infer"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Target != "bot_a" || r.ReplyTo != d.ID {
		t.Fatalf("inferred report = %#v, want target bot_a reply_to %s", r, d.ID)
	}
}

func TestOwningDelegatePrefersAnswerToCausation(t *testing.T) {
	delegate := BotCrossNote{ID: "note_delegate", Kind: "delegate"}
	question := BotCrossNote{ID: "note_question", ReplyTo: delegate.ID}
	decoy := BotCrossNote{ID: "note_decoy", Kind: "delegate"}
	report := BotCrossNote{AnswerTo: question.ID, ReplyTo: decoy.ID}
	got := owningDelegate([]BotCrossNote{delegate, question, decoy}, report)
	if got == nil || got.ID != delegate.ID {
		t.Fatalf("owningDelegate = %#v, want %s", got, delegate.ID)
	}
}

func TestAssignmentArtifactRefsPreferBotFileStore(t *testing.T) {
	notes := []BotCrossNote{
		{ID: "d1", Owner: "alice", Kind: "delegate", From: "bot_a", Target: "bot_b", Text: "测", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "r1", Owner: "alice", Kind: "report", From: "bot_b", Target: "bot_a", ReplyTo: "d1", State: "completed", Text: "好了",
			Files: []BotMailFile{
				{Name: "shot.png", SHA: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Ref: "bf_shot0000000000000000001"},
				{Name: "orders.csv", SHA: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
			}},
	}
	list := assignmentsOf(notes, "alice")
	if len(list) != 1 {
		t.Fatalf("assignments = %#v", list)
	}
	refs := list[0].ArtifactRefs
	if len(refs) != 2 || refs[0] != "ref:bf_shot0000000000000000001/shot.png" {
		t.Fatalf("refs = %#v", refs)
	}
	if refs[1] != "file:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/orders.csv" {
		t.Fatalf("sha ref = %#v", refs)
	}
}
