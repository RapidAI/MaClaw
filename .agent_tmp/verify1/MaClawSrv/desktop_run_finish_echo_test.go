package main

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/browser"
)

// 2026-12-06, Bot 4 的 CSDN 综述：收据里已经有宿主实测的发布行，模型自己
// 的总结又把同一条发布行和同一个链接说了一遍，聊天里读起来就是重复了两遍。
func TestDesktopDropEchoedResultsDropsTheRepeatedPublishLine(t *testing.T) {
	measured := []string{"已发布《GUI 智能体离人类还有多远？拆解最热论文 ScreenSpot-Efficiency 与 H-GATE》 https://blog.csdn.net/znsoft/article/details/171927537"}
	report := "已发布《GUI 智能体离人类还有多远？拆解最热论文 ScreenSpot-Efficiency 与 H-GATE》\n" +
		"链接：https://blog.csdn.net/znsoft/article/details/171927537"
	if got := desktopDropEchoedResults(measured, report); strings.TrimSpace(got) != "" {
		t.Fatalf("echo not dropped: %q", got)
	}
}

func TestDesktopDropEchoedResultsKeepsWhatTheMeasuredLineDoesNotSay(t *testing.T) {
	measured := []string{"已发布《综述》 https://blog.csdn.net/znsoft/article/details/171927537"}
	report := "已发布《综述》\n正文里我另外补了三处说明。"
	got := desktopDropEchoedResults(measured, report)
	if !strings.Contains(got, "补了三处说明") {
		t.Fatalf("new information dropped: %q", got)
	}
	if strings.Contains(got, "已发布《综述》") {
		t.Fatalf("echo kept: %q", got)
	}
}

func TestDesktopDropEchoedResultsKeepsAReportAboutSomethingElse(t *testing.T) {
	measured := []string{"已发布《综述》 https://blog.csdn.net/znsoft/article/details/171927537"}
	report := "知乎那篇也发出去了 https://zhuanlan.zhihu.com/p/123456"
	if got := desktopDropEchoedResults(measured, report); strings.TrimSpace(got) != report {
		t.Fatalf("other report changed: %q", got)
	}
}

// The tests above only prove the dedup helper itself; nothing proved the
// receipt uses it. This drives the composition: the run measured the
// publish, the model's own report says the same thing again, and the
// receipt must carry that line once. With the dedup call removed from
// desktopComposeRunFinish the receipt carried it twice and the person
// read the same result twice (2026-12-06, Bot 4 的 CSDN 综述).
func TestDesktopComposeRunFinishDropsTheEchoedPublishLine(t *testing.T) {
	run := "run-echo-wiring"
	scope := agentruntime.Scope{TenantID: "tenant-echo", UserID: "alice", InstanceID: "inst-echo", RunID: run}
	desktopPublishRecordUpdate(scope, func(r *desktopPublishRecord) {
		r.State = browser.PublishLive
		r.Title = "GUI 智能体离人类还有多远"
		r.URL = "https://blog.csdn.net/znsoft/article/details/171927537"
	})
	t.Cleanup(func() { desktopPublishRecordTake(run) })
	msg := agentservice.Message{
		TenantID:   scope.TenantID,
		UserID:     scope.UserID,
		InstanceID: scope.InstanceID,
		Content:    "已发布《GUI 智能体离人类还有多远》\n链接：https://blog.csdn.net/znsoft/article/details/171927537",
	}
	fin, ok := desktopComposeRunFinish(run, msg, agentservice.TaskOutcomeDone, "")
	if !ok {
		t.Fatal("no finish record")
	}
	count := 0
	for _, line := range fin.Results {
		if strings.Contains(line, "171927537") {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("the publish line appears %d times in the receipt: %v", count, fin.Results)
	}
}

func TestDesktopDropEchoedResultsWithoutMeasuredLinesKeepsTheReport(t *testing.T) {
	report := "做完了。"
	if got := desktopDropEchoedResults(nil, report); got != report {
		t.Fatalf("report changed: %q", got)
	}
}
