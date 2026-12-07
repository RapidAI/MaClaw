//go:build windows

package browser

import (
	"testing"
	"time"
)

// The rects are the ones measured on Chrome 158 (2026-12-08) with a real
// external-protocol prompt: a parked browser at [-1400,0,-120,800] carried
// it at [-1401,778,-1074,801], an on-screen browser at [120,120,1400,920]
// carried it at [126,892,523,915], and a long deep link made the strip
// span the window at [126,892,1363,915].
func TestExternalPromptMatches(t *testing.T) {
	parked := guardRect{left: -1400, top: 0, right: -120, bottom: 800}
	onscreen := guardRect{left: 120, top: 120, right: 1400, bottom: 920}
	cases := []struct {
		name   string
		prompt guardRect
		owner  guardRect
		want   bool
	}{
		{"parked short url", guardRect{-1401, 778, -1074, 801}, parked, true},
		{"on screen short url", guardRect{126, 892, 523, 915}, onscreen, true},
		{"on screen long url", guardRect{126, 892, 1363, 915}, onscreen, true},
		{"omnibox dropdown under the toolbar", guardRect{126, 200, 900, 420}, onscreen, false},
		{"popup window with a title", guardRect{126, 300, 726, 700}, onscreen, false},
		{"tall strip", guardRect{126, 792, 1363, 915}, onscreen, false},
		{"strip on the wrong side", guardRect{1300, 892, 1400, 915}, onscreen, false},
		{"strip above the browser", guardRect{126, -20, 523, 3}, onscreen, false},
		{"empty rect", guardRect{0, 0, 0, 0}, onscreen, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := externalPromptMatches(tc.prompt, tc.owner); got != tc.want {
				t.Fatalf("externalPromptMatches(%+v, %+v) = %v, want %v", tc.prompt, tc.owner, got, tc.want)
			}
		})
	}
}

func TestUTF16Equals(t *testing.T) {
	units := func(s string) []uint16 {
		out := make([]uint16, 0, len(s))
		for _, c := range s {
			out = append(out, uint16(c))
		}
		return out
	}
	if !utf16Equals(units(guardChromeWidget), guardChromeWidget) {
		t.Fatal("the class name did not match itself")
	}
	if utf16Equals(units("Chrome_WidgetWin_0"), guardChromeWidget) {
		t.Fatal("a different class matched")
	}
	if utf16Equals(units("Chrome_WidgetWin_1x"), guardChromeWidget) {
		t.Fatal("a longer class matched")
	}
	if utf16Equals(nil, guardChromeWidget) {
		t.Fatal("an empty class matched")
	}
}

func TestExternalGuardClaimCooldown(t *testing.T) {
	const hwnd = uintptr(4242)
	if !externalGuardClaim(hwnd) {
		t.Fatal("first claim refused")
	}
	if externalGuardClaim(hwnd) {
		t.Fatal("second claim inside the cooldown was allowed")
	}
	externalGuardMu.Lock()
	externalGuardDismissed[hwnd] = time.Now().Add(-externalGuardDismissTTL - time.Second)
	externalGuardMu.Unlock()
	if !externalGuardClaim(hwnd) {
		t.Fatal("claim after the cooldown refused")
	}
}
