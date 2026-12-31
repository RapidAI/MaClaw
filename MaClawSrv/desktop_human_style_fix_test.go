package main

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

func TestDesktopRunFinishSentenceOmitsContradictorySuccessPrefix(t *testing.T) {
	cases := []string{
		"现在没改成：GitHub 接口配额用完了（403 限流），已经确认指令收到。",
		"桌面确实恢复了，我这边被卡住的就一件：「钻石迷情」消消乐的界面层还没落盘。",
		"v1.0.0 的说明现在还改不了：写仓库的那个工具连续失败后被系统停用了。",
	}
	for _, body := range cases {
		got := desktopRunFinishSentence(desktopRunFinish{
			Status:  "success",
			Results: []string{body},
		})
		if strings.HasPrefix(got, "做成了。") {
			t.Fatalf("contradictory prefix survived for %q: got %q", body, got)
		}
		if got != body {
			t.Fatalf("expected honest body %q, got %q", body, got)
		}
	}

	// Genuine completion also returns the model's own prose without a host "做成了。" prefix.
	ok := desktopRunFinishSentence(desktopRunFinish{
		Status:  "success",
		Results: []string{"已发布《测试文章》 https://example.com/1"},
	})
	if strings.HasPrefix(ok, "做成了。") || ok != "已发布《测试文章》 https://example.com/1" {
		t.Fatalf("expected clean body without host 做成了。 prefix, got %q", ok)
	}
	// Empty results must not produce an isolated bare "做成了。" bubble.
	if empty := desktopRunFinishSentence(desktopRunFinish{Status: "success"}); empty != "" {
		t.Fatalf("expected empty string for empty success results, got %q", empty)
	}
}

func TestDesktopPictureAskedSkipsWorkerAndDeferredNotices(t *testing.T) {
	shouldSkip := []string{
		"主人通知：远程桌面服务器要关机了。需要开桌面/截图/点浏览器的活都推到明天早上之后再做。\n\n（你是这件事的执行者：不要用 action=say，也不要直接和主人说话。）",
		"转发主人通知：远程桌面服务器已经恢复，之前推迟的截图可以继续做。",
		"服务器要关机了，需要截图的活都推到明天早上再做。",
		"不用截图，直接文字告诉我结果。",
		"这一轮是例行检查，看看有没有新进度，需要截图的话再说。",
	}
	for _, req := range shouldSkip {
		if desktopPictureAsked(req) {
			t.Fatalf("expected desktopPictureAsked=false for %q", req)
		}
	}
	shouldAsk := []string{
		"截屏发我看看",
		"打开页面并截图给我",
		"show me the screen",
	}
	for _, req := range shouldAsk {
		if !desktopPictureAsked(req) {
			t.Fatalf("expected desktopPictureAsked=true for %q", req)
		}
	}
}

func TestDesktopWatchdogReplyAvoidsCurrentPageJargon(t *testing.T) {
	for _, why := range []string{"loop", "errors", "refused", "stalled", "user", "timeout"} {
		got := desktopWatchdogReply(why)
		if strings.Contains(got, "当前页面") {
			t.Fatalf("watchdog reply for %q still mentions 当前页面: %q", why, got)
		}
	}
}

func TestDesktopOutcomeNoticeOmitsRedundantRunningPrefix(t *testing.T) {
	alreadyNatural := []string{
		"桌面已恢复，8 项测试全过，release 版 APK 正在后台打包，好了我告诉你。",
		"v1.0.3 已经发上去了，12 关的版本，直接覆盖装就行。",
		"选关页的修复已经提交并跑过测试（12 项全过），v1.0.1 的签名包也按原发布密钥签好并校验过（可直接装机）。之前那个盯构建的巡查任务是 pgrep 匹配到自身在空转，不是构建没完，已决定停止。",
		"这轮构建又失败了，我已经用详细日志重跑一遍来定位真正原因，跑完接着修。",
		"Started the build in the background; I will report back once it completes.",
	}
	for _, content := range alreadyNatural {
		if got := desktopOutcomeNotice("running", "", content); got != "" {
			t.Fatalf("expected no redundant running prefix for %q, got %q", content, got)
		}
	}
	if got := desktopOutcomeNotice("running", "", ""); got == "" {
		t.Fatalf("expected running fallback notice when reply is empty")
	}
	if got := desktopOutcomeNotice("partial", "", "装好了也跑通了：竖屏一路正常，有两个横屏问题。"); got != "" {
		t.Fatalf("expected no contradictory partial prefix on QA report, got %q", got)
	}
	if got := desktopOutcomeNotice("partial", "", "已交给 Bot 5、论文定时发送、Bot 1，结果出来会直接发到这里。"); got != "" {
		t.Fatalf("expected no contradictory partial prefix on delegation handoff, got %q", got)
	}
}

func TestDesktopSayIsConfirmationAsk(t *testing.T) {
	shouldFlag := []string{
		"本地写好的 docs/SIGNING.md 还没推到 GitHub，就差一次推送确认。这一步要你点一下同意，我才好推上去——同意的话我就推了？",
		"這一步要你點一下同意，確認嗎？",
		"Please confirm before I push this commit.",
		"这一步需要你确认是否现在推送到主分支？",
	}
	for _, text := range shouldFlag {
		if !desktopSayIsConfirmationAsk(text) {
			t.Fatalf("expected confirmation ask to be flagged: %q", text)
		}
	}

	shouldAllow := []string{
		"release 包已经打好，正在交给 Bot 5 复测。",
		"另外 GitHub 仓库还没建，授权也没完成，推上去之前需要你在 GitHub 的设备授权页面上用验证码 2AD9-F059 确认授权，确认好了跟我说一声。",
		"不需要你点一下确认，已经按之前约定直接推上去了。",
		"你刚确认过了，正在推送中。",
	}
	for _, text := range shouldAllow {
		if desktopSayIsConfirmationAsk(text) {
			t.Fatalf("unexpected confirmation ask flag for %q", text)
		}
	}

	// End-to-end check on desktopSay: DM confirmation ask is refused with use_ask_user,
	// while a room wake turn is not refused by the DM-only ask_user guard.
	out, err := desktopSay(context.Background(), agentruntime.TurnRequest{}, map[string]any{
		"message": "这一步要你点一下同意，同意的话我就推了？",
	})
	if err != nil {
		t.Fatalf("desktopSay returned unexpected error: %v", err)
	}
	if !strings.Contains(out, "NOT SENT use_ask_user") {
		t.Fatalf("expected NOT SENT use_ask_user for DM confirmation ask, got %q", out)
	}

	// Group room wake must not be rejected with use_ask_user (ask_user is DM-only).
	roomReq := agentruntime.TurnRequest{
		Input: agentservice.ExecuteRequest{
			Message: agentservice.Message{
				Metadata: map[string]string{"bot_room": "1", "bot_room_id": "room_abc"},
			},
		},
	}
	roomOut, roomErr := desktopSay(context.Background(), roomReq, map[string]any{
		"message": "这一步要你点一下同意，同意的话我就推了？",
	})
	if strings.Contains(roomOut, "use_ask_user") {
		t.Fatalf("group room wake must not be rejected with use_ask_user, got %q (err=%v)", roomOut, roomErr)
	}
}

func TestDesktopOneLineStripsInvisibleWatermarks(t *testing.T) {
	raw := "\u200b\u202c\ufeff\u200c\u2061\u2062" + "项目\u200b成员\u200c三池\u2062核查表" + "\ufeff\u200d"
	got := desktopOneLine(raw, 80)
	if got != "项目成员三池核查表" {
		t.Fatalf("desktopOneLine leaked invisible watermarks: %q", got)
	}
}

func TestDesktopRunFailureSentenceOmitsDontWorryLeadBeforeAskUser(t *testing.T) {
	reports := []string{
		"每天核查「有没有更新」，按哪种口径算？\n\n  A. 以最近跟进日期为准\n  B. 每天对比快照\n\n请输入：选项字母或内容",
		"Which option should we use?\n\n  A. Option 1\n  B. Option 2\n\nType the option letter or its text",
		"請提供更多資訊。\n\n請直接輸入您的回覆",
		"尚未保存【京东】的支付密码，请通过下方安全卡片输入：",
		"这一步需要你在当前桌面的浏览器里完成登录或验证。\n\n请在电脑上完成，或点「接管」继续。",
	}
	for _, report := range reports {
		for _, remediated := range []bool{false, true} {
			got := desktopRunFailureSentence(desktopRunFinish{
				Status:     "failed",
				Blocker:    "resource",
				Remediated: remediated,
				Report:     report,
			})
			if strings.Contains(got, "你不用管") || strings.Contains(got, "要么换个做法") {
				t.Fatalf("contradictory resource lead survived (remediated=%v): %q", remediated, got)
			}
			if got != report {
				t.Fatalf("expected clean ask_user report (remediated=%v), got %q", remediated, got)
			}
		}
	}
}

func TestDesktopPublishAskDoesNotTrapGitHubAuthOrRelease(t *testing.T) {
	nonArticle := []string{
		"在当前云端桌面浏览器里重新发起 GitHub 授权流程：打开 github.com 登录并把仓库设为 public，然后发布 v1.0.0。",
		"在 github.com 上发布 v1.0.0 release 并上传 APK",
		"在 gitee.com 上发布 v1.2.0 发行版",
		"在平台发送一条测试消息给队友",
	}
	for _, req := range nonArticle {
		if desktopPublishAskRe.MatchString(req) {
			t.Fatalf("code forge / non-article task wrongly matched desktopPublishAskRe: %q", req)
		}
	}
	// Real article publishing mentioning a GitHub repo as source still matches.
	if !desktopPublishAskRe.MatchString("解读这个 github.com/foo/bar 项目并发布到知乎专栏") {
		t.Fatal("real article publishing task referencing GitHub source must still match")
	}
}

func TestDesktopTransientOfflineBlockerClearedAfterSuccessfulStep(t *testing.T) {
	run := "run-transient-offline-recovered"
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", InstanceID: "i", RunID: run}
	t.Cleanup(func() {
		desktopClearRunFinishFacts(run)
		desktopTrajRuns.Delete(desktopTrajRunKey(scope))
	})
	desktopNoteRunBlocker(run, "desktop_node_offline")
	if got := desktopRunFactOf(run).classes; len(got) != 1 || got[0] != "desktop_node_offline" {
		t.Fatalf("expected desktop_node_offline recorded, got %v", got)
	}
	// A later successful desktop step (including navigate early-return) proves the desktop came back online.
	desktopFailClassRecord(scope, "navigate", map[string]any{"url": "https://github.com"}, "navigated", nil)
	if got := desktopRunFactOf(run).classes; len(got) != 0 {
		t.Fatalf("expected transient desktop_node_offline cleared after ok navigate, got %v", got)
	}
	desktopNoteRunBlocker(run, "desktop_unavailable")
	desktopFailClassRecord(scope, "bash", map[string]any{"command": "git status"}, "ok", nil)
	if got := desktopRunFactOf(run).classes; len(got) != 0 {
		t.Fatalf("expected transient desktop_unavailable cleared after ok bash, got %v", got)
	}
}
