package guiapp

import (
	"errors"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/brand"
	"github.com/RapidAI/CodeClaw/corelib/localrelay"
	"github.com/RapidAI/CodeClaw/corelib/scheduler"
)

// The relay prompt sentences name the target and the app window; the window
// name follows the build's brand so OEM builds do not toast "MaClaw".
func TestLocalRelayPromptLineNamesTargetAndWindow(t *testing.T) {
	window := brand.Current().DisplayName
	cases := []struct {
		kind   string
		target string
		lead   string
	}{
		{"acp", "claude code", "使用本机的claude code"},
		{"acp", "", "使用本机的本地 ACP（编程工具）"},
		{"network", "192.168.1.10", "连接 192.168.1.10"},
		{"write", "D:\\报告.docx", "保存文件到 D:\\报告.docx"},
		{"list", "D:\\报表", "查看文件夹 D:\\报表"},
		{"mcp", "playwright", "使用本机 MCP 服务 playwright"},
		{"read", "D:\\notes.txt", "读取 D:\\notes.txt"},
	}
	for _, tc := range cases {
		got := localRelayPromptLine(localrelay.Prompt{Kind: tc.kind, Target: tc.target})
		if !strings.HasPrefix(got, tc.lead) {
			t.Fatalf("kind %q: %q does not lead with %q", tc.kind, got, tc.lead)
		}
		if !strings.HasSuffix(got, "，请在 "+window+" 窗口里允许或拒绝。") {
			t.Fatalf("kind %q: %q does not end with the %s window ask", tc.kind, got, window)
		}
	}
}

// The scheduled-task completion balloon keeps the success title on a soft
// delivery warning and escalates the icon with the state: info for success,
// warning for the soft warning, error for a failure — same vocabulary as the
// 任务异常 balloon.
func TestScheduledTaskCompletionNotificationTitlesAndIcons(t *testing.T) {
	notifs, _, restore := stubTrayNotifyEnv(t, true)
	defer restore()

	reset := func() { *notifs = nil }

	t.Run("success", func(t *testing.T) {
		reset()
		showScheduledTaskCompletionNotification("周报整理", "报告已生成", "", false, nil)
		if len(*notifs) != 1 || (*notifs)[0].title != "定时任务完成" || (*notifs)[0].icon != 1 {
			t.Fatalf("unexpected notification: %+v", *notifs)
		}
		if (*notifs)[0].msg != "周报整理: 报告已生成" {
			t.Fatalf("body %q", (*notifs)[0].msg)
		}
	})

	t.Run("soft delivery warning keeps the success title", func(t *testing.T) {
		reset()
		result := "已发送" + "\n\n" + scheduler.DeliveryWarningPrefix + "频道不可用"
		showScheduledTaskCompletionNotification("周报整理", result, "", false, nil)
		if len(*notifs) != 1 || (*notifs)[0].title != "定时任务完成（投递有警告）" || (*notifs)[0].icon != 2 {
			t.Fatalf("unexpected notification: %+v", *notifs)
		}
	})

	t.Run("failure uses the error icon", func(t *testing.T) {
		reset()
		showScheduledTaskCompletionNotification("巡检", "", "连接超时", true, errors.New("连接超时"))
		if len(*notifs) != 1 || (*notifs)[0].title != "定时任务失败" || (*notifs)[0].icon != 3 {
			t.Fatalf("unexpected notification: %+v", *notifs)
		}
		if (*notifs)[0].msg != "巡检: 连接超时" {
			t.Fatalf("body %q", (*notifs)[0].msg)
		}
	})

	t.Run("nothing to report stays quiet", func(t *testing.T) {
		reset()
		showScheduledTaskCompletionNotification("巡检", "", "", false, nil)
		if len(*notifs) != 0 {
			t.Fatalf("empty result notified: %+v", *notifs)
		}
	})
}
