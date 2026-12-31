package rdpd

import (
	"context"
	"net"
	"time"
)

// TextCommitRoute names the 3-tier delivery route for host IME TextCommit.
const (
	TextRouteASCII     = "xtest_ascii"
	TextRouteFcitx5IME = "fcitx5_ime"
	TextRouteClipboard = "clipboard_fallback"
)

// IsPrintableASCII reports whether s contains only printable ASCII characters
// (0x20..0x7E) that can be injected directly via XTEST without an IM bridge.
func IsPrintableASCII(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// CommitViaFcitx5Socket sends UTF-8 text to the per-display libmaclaw_ime.so
// Unix socket so fcitx5 invokes mostRecentInputContext()->commitString(utf8).
func CommitViaFcitx5Socket(ctx context.Context, sockPath, utf8 string) error {
	var d net.Dialer
	d.Timeout = 300 * time.Millisecond
	conn, err := d.DialContext(ctx, "unix", sockPath)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
	_, err = conn.Write([]byte(utf8))
	return err
}

// SelectTextCommitRoute chooses L1 (ASCII XTEST), L2 (fcitx5 Unix socket), or
// L3 (atomic clipboard paste fallback) without any keyword/regex heuristics.
func SelectTextCommitRoute(text string, hasFcitxSocket bool) string {
	if IsPrintableASCII(text) {
		return TextRouteASCII
	}
	if hasFcitxSocket {
		return TextRouteFcitx5IME
	}
	return TextRouteClipboard
}
