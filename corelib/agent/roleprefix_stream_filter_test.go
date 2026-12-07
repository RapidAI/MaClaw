package agent

import (
	"strings"
	"testing"
)

func TestRolePrefixRejectMarkerDropsTheUnflushedDraft(t *testing.T) {
	var got []string
	f := newRolePrefixStreamFilter(func(s string) { got = append(got, s) })
	f.Write("Need web access. Check the catalog for web tools.")
	f.Write("\x02")
	f.Write("我先查一下可用的联网工具，然后获取北京实时天气。")
	f.Flush()

	if len(got) != 2 || got[0] != "\x02" {
		t.Fatalf("deltas=%#v", got)
	}
	if strings.Contains(got[1], "Need web") || got[1] != "我先查一下可用的联网工具，然后获取北京实时天气。" {
		t.Fatalf("answer=%q", got[1])
	}
}

func TestRolePrefixRejectMarkerStaysForwardedWhileHalted(t *testing.T) {
	var got []string
	f := newRolePrefixStreamFilter(func(s string) { got = append(got, s) })
	f.Write("ok\nBrowser: bad\n")
	if !f.halted {
		t.Fatal("expected the Browser line to halt")
	}
	f.Write("\x02")
	f.Write("after")
	f.Flush()
	if !f.halted {
		t.Fatal("the retract cleared the halt")
	}
	saw := false
	for _, delta := range got {
		if strings.Contains(delta, "after") || strings.Contains(delta, "Browser") {
			t.Fatalf("suppressed text leaked: %#v", got)
		}
		if delta == "\x02" {
			saw = true
		}
	}
	if !saw {
		t.Fatalf("deltas=%#v", got)
	}
}
