package rdpd

import (
	"testing"
)

func TestSelectTextCommitRoute(t *testing.T) {
	if got := SelectTextCommitRoute("hello world", true); got != TextRouteASCII {
		t.Fatalf("expected %s, got %s", TextRouteASCII, got)
	}
	if got := SelectTextCommitRoute("你好，世界", true); got != TextRouteFcitx5IME {
		t.Fatalf("expected %s, got %s", TextRouteFcitx5IME, got)
	}
	if got := SelectTextCommitRoute("你好，世界", false); got != TextRouteClipboard {
		t.Fatalf("expected %s, got %s", TextRouteClipboard, got)
	}
}
