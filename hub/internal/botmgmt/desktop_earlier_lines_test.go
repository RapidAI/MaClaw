package botmgmt

import (
	"strings"
	"testing"
)

func TestClipEarlierDesktopLinePreservesClosingQuestion(t *testing.T) {
	head := "Android 包也重新打出来了：容器内存上限 3GB，调低内存占用后 arm64 release APK 正常出包，Linux 包在同一轮也重编了。"
	middle := strings.Repeat("指标：flutter analyze 0 问题，flutter test 10/10 通过；两个平台产物都已交给测试 bot 复测。", 4)
	tail := "GitHub 仓库还卡在你这里：定了公开还是私有我就建库、推代码，把五平台工作流真跑一遍。"
	full := head + "\n" + middle + "\n" + tail

	clipped := clipEarlierDesktopLine(full)
	if !strings.Contains(clipped, "Android 包也重新打出来了") {
		t.Fatalf("expected opening context preserved, got %q", clipped)
	}
	if !strings.Contains(clipped, tail) {
		t.Fatalf("expected closing question preserved, got %q", clipped)
	}
	if len([]rune(clipped)) > 305 {
		t.Fatalf("expected clipped length bounded, got %d runes", len([]rune(clipped)))
	}
}
