package botmgmt

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestRunEndKeepsWaitingHumanOpen(t *testing.T) {
	for _, withReplyTo := range []bool{true, false} {
		runEndKeepsWaitingHumanOpen(t, withReplyTo)
	}
}

func runEndKeepsWaitingHumanOpen(t *testing.T, withReplyTo bool) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "bot_pub", Name: "发布员", OwnerUserID: "alice", InstanceID: "inst_pub", CreatedAt: "2026-02-01T00:00:00Z"},
	})
	ctx := context.Background()
	d, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_main", BotCrossNote{Kind: "delegate", Target: "bot_pub", Text: "写介绍", Order: "写产品介绍"})
	if err != nil {
		t.Fatal(err)
	}
	if _, claimed, err := svc.ClaimBotCrossStart(ctx, "tenant-a", "alice", "bot_pub", d.ID); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	if _, err := svc.NoteBotCrossRun(ctx, "tenant-a", "alice", "bot_pub", d.ID, "run_q"); err != nil {
		t.Fatal(err)
	}
	q := BotCrossNote{Topic: "question", State: "waiting_human", ExpectsReply: true, Text: "中文还是英文？", RunID: "run_q"}
	if withReplyTo {
		q.ReplyTo = d.ID
	}
	if _, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_pub", q); err != nil {
		t.Fatal(err)
	}
	svc.reportDelegateRunEnd("tenant-a", "alice", "bot_pub", "run_q", "succeeded", Reply{Text: "中文还是英文？"}, nil)
	list, err := svc.ListAssignments(ctx, "tenant-a", "alice")
	if err != nil || len(list) != 1 {
		t.Fatalf("list %v %v", list, err)
	}
	if list[0].State != "waiting_human" || list[0].OpenQuestion == "" {
		t.Fatalf("replyTo=%v assignment = %#v", withReplyTo, list[0])
	}
}

// A worker that already filed notify_main(state=completed) must not get a
// second Hub run-end report — especially not a false 求助 when the watchdog
// later flips the outcome to partial.
func TestRunEndSkipsWhenWorkerAlreadyFiledTerminalReport(t *testing.T) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "bot_pub", Name: "发布员", OwnerUserID: "alice", InstanceID: "inst_pub", CreatedAt: "2026-02-01T00:00:00Z"},
	})
	ctx := context.Background()
	d, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_main", BotCrossNote{Kind: "delegate", Target: "bot_pub", Text: "测游戏", Order: "测一局"})
	if err != nil {
		t.Fatal(err)
	}
	if _, claimed, err := svc.ClaimBotCrossStart(ctx, "tenant-a", "alice", "bot_pub", d.ID); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	if _, err := svc.NoteBotCrossRun(ctx, "tenant-a", "alice", "bot_pub", d.ID, "run_done_once"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_pub", BotCrossNote{
		Topic: "done", State: "completed", Text: "172.17.0.12 上进了一局", RunID: "run_done_once", ReplyTo: d.ID,
	}); err != nil {
		t.Fatal(err)
	}
	before, err := svc.BotMailbox(ctx, "tenant-a", "alice", "main", nil, false)
	if err != nil || len(before) != 1 {
		t.Fatalf("before = %#v %v", before, err)
	}
	svc.reportDelegateRunEnd("tenant-a", "alice", "bot_pub", "run_done_once", "succeeded", Reply{
		Text: "只做完了一部分，还没有完成。\n这件还没完全做成，只完成了一部分。\n172.17.0.12 上进了一局",
		TaskOutcome: "partial",
	}, nil)
	after, err := svc.BotMailbox(ctx, "tenant-a", "alice", "main", nil, false)
	if err != nil || len(after) != 1 {
		t.Fatalf("run-end must not add a second report: %#v %v", after, err)
	}
	if after[0].ID != before[0].ID || after[0].Topic != "done" {
		t.Fatalf("worker completed report was replaced: before=%#v after=%#v", before[0], after[0])
	}
}

func TestRunEndSkipsEvenWhenSettleFailedAfterCompletedReport(t *testing.T) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "bot_pub", Name: "发布员", OwnerUserID: "alice", InstanceID: "inst_pub", CreatedAt: "2026-02-01T00:00:00Z"},
	})
	ctx := context.Background()
	d, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_main", BotCrossNote{Kind: "delegate", Target: "bot_pub", Text: "测游戏", Order: "测一局"})
	if err != nil {
		t.Fatal(err)
	}
	if _, claimed, err := svc.ClaimBotCrossStart(ctx, "tenant-a", "alice", "bot_pub", d.ID); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	if _, err := svc.NoteBotCrossRun(ctx, "tenant-a", "alice", "bot_pub", d.ID, "run_done_err"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_pub", BotCrossNote{
		Topic: "done", State: "completed", Text: "已经测完", RunID: "run_done_err", ReplyTo: d.ID,
	}); err != nil {
		t.Fatal(err)
	}
	svc.reportDelegateRunEnd("tenant-a", "alice", "bot_pub", "run_done_err", "failed", Reply{Text: "settle blew up"}, fmt.Errorf("settle blew up"))
	after, err := svc.BotMailbox(ctx, "tenant-a", "alice", "main", nil, false)
	if err != nil || len(after) != 1 || after[0].Topic != "done" {
		t.Fatalf("settle error must not override completed report: %#v %v", after, err)
	}
	if strings.Contains(after[0].Text, "失败") {
		t.Fatalf("false failure report: %q", after[0].Text)
	}
}

func TestRunEndDoesNotStackPartialStatusLine(t *testing.T) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "bot_pub", Name: "发布员", OwnerUserID: "alice", InstanceID: "inst_pub", CreatedAt: "2026-02-01T00:00:00Z"},
	})
	ctx := context.Background()
	d, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_main", BotCrossNote{Kind: "delegate", Target: "bot_pub", Text: "测游戏", Order: "测一局"})
	if err != nil {
		t.Fatal(err)
	}
	if _, claimed, err := svc.ClaimBotCrossStart(ctx, "tenant-a", "alice", "bot_pub", d.ID); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	if _, err := svc.NoteBotCrossRun(ctx, "tenant-a", "alice", "bot_pub", d.ID, "run_partial_once"); err != nil {
		t.Fatal(err)
	}
	text := "只做完了一部分，还没有完成。\n这件还没完全做成，只完成了一部分。\n走到角色在画面里。"
	svc.reportDelegateRunEnd("tenant-a", "alice", "bot_pub", "run_partial_once", "succeeded", Reply{Text: text, TaskOutcome: "partial"}, nil)
	items, err := svc.BotMailbox(ctx, "tenant-a", "alice", "main", nil, false)
	if err != nil || len(items) != 1 {
		t.Fatalf("mailbox = %#v %v", items, err)
	}
	if items[0].Topic != "blocked" {
		t.Fatalf("topic = %s", items[0].Topic)
	}
	if strings.Count(items[0].Text, "只做完了一部分，还没有完成。") != 1 {
		t.Fatalf("status line stacked: %q", items[0].Text)
	}
}

func TestRunEndSkipsInfraUnreadableBlockedHelpAndFeedHidesIt(t *testing.T) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "bot_pub", Name: "发布员", OwnerUserID: "alice", InstanceID: "inst_pub", CreatedAt: "2026-02-01T00:00:00Z"},
	})
	ctx := context.Background()
	d, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_main", BotCrossNote{Kind: "delegate", Target: "bot_pub", Text: "测游戏", Order: "测一局"})
	if err != nil {
		t.Fatal(err)
	}
	if _, claimed, err := svc.ClaimBotCrossStart(ctx, "tenant-a", "alice", "bot_pub", d.ID); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	if _, err := svc.NoteBotCrossRun(ctx, "tenant-a", "alice", "bot_pub", d.ID, "run_unreachable"); err != nil {
		t.Fatal(err)
	}

	// 1. Transient Hub<->MaClawSrv unreachable error must NOT emit a blocked (求助) note.
	svc.reportDelegateRunEnd("tenant-a", "alice", "bot_pub", "run_unreachable", "failed", Reply{
		Text: "这条没做成：" + desktopRunErrUnreachable + "。你说一声我再试一次。",
	}, fmt.Errorf("%s", desktopRunErrUnreachable))

	mailbox, err := svc.BotMailbox(ctx, "tenant-a", "alice", "main", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(mailbox) != 0 {
		t.Fatalf("infra-unreadable error must not emit a blocked/help note, got %#v", mailbox)
	}

	// 2. Historical infra-unreadable blocked notes already in storage must be hidden from BotFeed.
	if _, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_pub", BotCrossNote{
		Topic: "blocked", Text: "失败 / failed: 这条没做成：" + desktopRunErrUnreachable + "。你说一声我再试一次。", RunID: "run_old", ReplyTo: d.ID,
	}); err != nil {
		t.Fatal(err)
	}
	// A real task failure must still appear in BotFeed.
	if _, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_pub", BotCrossNote{
		Topic: "blocked", Text: "失败 / failed: APK 安装失败", RunID: "run_real_fail", ReplyTo: d.ID,
	}); err != nil {
		t.Fatal(err)
	}
	feed, err := svc.BotFeed(ctx, "tenant-a", "alice", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	sawReal := false
	for _, n := range feed {
		if strings.Contains(n.Text, desktopRunErrUnreachable) {
			t.Fatalf("BotFeed leaked infra-unreadable blocked note: %#v", n)
		}
		if strings.Contains(n.Text, "APK 安装失败") {
			sawReal = true
		}
	}
	if !sawReal {
		t.Fatalf("BotFeed dropped real blocked report: %#v", feed)
	}
}
