package main

import (
	"strings"
	"testing"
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

	// Genuine completion still gets the receipt prefix.
	ok := desktopRunFinishSentence(desktopRunFinish{
		Status:  "success",
		Results: []string{"已发布《测试文章》 https://example.com/1"},
	})
	if !strings.HasPrefix(ok, "做成了。") {
		t.Fatalf("expected 做成了。 prefix for genuine completion, got %q", ok)
	}
}

func TestDesktopPictureAskedSkipsWorkerAndDeferredNotices(t *testing.T) {
	shouldSkip := []string{
		"主人通知：远程桌面服务器要关机了。需要开桌面/截图/点浏览器的活都推到明天早上之后再做。\n\n（你是这件事的执行者：不要用 action=say，也不要直接和主人说话。）",
		"转发主人通知：远程桌面服务器已经恢复，之前推迟的截图可以继续做。",
		"服务器要关机了，需要截图的活都推到明天早上再做。",
		"不用截图，直接文字告诉我结果。",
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
	}
	for _, content := range alreadyNatural {
		if got := desktopOutcomeNotice("running", "", content); got != "" {
			t.Fatalf("expected no redundant running prefix for %q, got %q", content, got)
		}
	}
	if got := desktopOutcomeNotice("running", "", "已经启动训练。"); got == "" {
		t.Fatalf("expected running prefix when reply does not mention background progress")
	}
	if got := desktopOutcomeNotice("partial", "", "装好了也跑通了：竖屏一路正常，有两个横屏问题。"); got != "" {
		t.Fatalf("expected no contradictory partial prefix on QA report, got %q", got)
	}
}
