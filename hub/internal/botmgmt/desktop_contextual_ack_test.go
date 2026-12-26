package botmgmt

import (
	"strings"
	"testing"
)

func TestDesktopStartedAckWithContextUsesThreadTitleForShortFollowUp(t *testing.T) {
	got := desktopStartedAckWithContext("zh", "可以了，你再试一次", false, "在 GitHub 创建 angrybird 仓库并提交代码")
	if strings.Contains(got, "收到「可以了") || strings.Contains(got, "这就开始做") {
		t.Fatalf("ack should not use mechanical echo template, got %q", got)
	}
	if !strings.Contains(got, "在 GitHub 创建 angrybird") {
		t.Fatalf("ack should ground in thread title, got %q", got)
	}

	gotEN := desktopStartedAckWithContext("en", "try again", false, "Create angrybird repo on GitHub")
	if !strings.Contains(gotEN, "Create angrybird repo") {
		t.Fatalf("english ack should ground in thread title, got %q", gotEN)
	}
}
