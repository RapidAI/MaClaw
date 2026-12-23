//go:build windows

package guiapp

import "testing"

func TestSkydiveAsyncKeyStateDownChecksHighBitOnly(t *testing.T) {
	cases := []struct {
		name string
		raw  uintptr
		want bool
	}{
		{name: "idle", raw: 0x0000, want: false},
		{name: "sticky_pressed_since_last_call_only", raw: 0x0001, want: false},
		{name: "currently_down", raw: 0x8000, want: true},
		{name: "currently_down_and_sticky", raw: 0x8001, want: true},
		{name: "sign_extended_short_down", raw: 0xFFFF8000, want: true},
	}
	for _, tc := range cases {
		if got := skydiveAsyncKeyStateDown(tc.raw); got != tc.want {
			t.Errorf("%s (0x%X): got %v, want %v", tc.name, tc.raw, got, tc.want)
		}
	}
}

func TestSkydiveRawInputProbesIgnoreStickyBit(t *testing.T) {
	prev := skydiveAsyncKeyStateCall
	t.Cleanup(func() { skydiveAsyncKeyStateCall = prev })

	// Every key and mouse button reports only 0x0001 ("was pressed earlier,
	// not held now") — e.g. right after clicking the Skydive arm button.
	skydiveAsyncKeyStateCall = func(vk int) uintptr {
		return 0x0001
	}
	codes, ok := skydiveRawHeldKeyCodes()
	if !ok {
		t.Fatal("skydiveRawHeldKeyCodes returned ok=false")
	}
	if len(codes) != 0 {
		t.Fatalf("sticky 0x0001 reported held keys: %v", codes)
	}
	held, ok := skydiveRawMouseButton()
	if !ok {
		t.Fatal("skydiveRawMouseButton returned ok=false")
	}
	if held {
		t.Fatal("sticky 0x0001 reported held mouse button")
	}

	// Now report one key and one mouse button actually held down (0x8000).
	skydiveAsyncKeyStateCall = func(vk int) uintptr {
		if vk == 0x41 || vk == skydiveVKLBUTTON {
			return 0x8000
		}
		return 0x0001
	}
	codes, ok = skydiveRawHeldKeyCodes()
	if !ok || len(codes) != 1 || codes[0] != 0x41 {
		t.Fatalf("held key detection: codes=%v ok=%v, want [65] true", codes, ok)
	}
	held, ok = skydiveRawMouseButton()
	if !ok || !held {
		t.Fatalf("held mouse button detection: held=%v ok=%v, want true true", held, ok)
	}

	// An injected mouse button must be ignored by skydiveRawMouseButton.
	skydiveRegisterInjectedKeys([]int{skydiveVKLBUTTON})
	defer skydiveReleaseInjectedKeys([]int{skydiveVKLBUTTON})
	held, ok = skydiveRawMouseButton()
	if !ok || held {
		t.Fatalf("injected mouse button should be ignored: held=%v ok=%v", held, ok)
	}
}
