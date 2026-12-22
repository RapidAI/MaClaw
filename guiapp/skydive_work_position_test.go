package guiapp

import "testing"

// G3: placement is decided by the pure helper from live rects; failed
// probes fall back to centering over the main window, never off-screen.
func TestSkydiveWorkPlacementModes(t *testing.T) {
	const cardW, cardH = 440, 340
	// center over the main window.
	x, y, ok := skydiveWorkPlacement(skydiveWorkPositionCenter, nil, 1920, 1080, 100, 80, 1600, 900, cardW, cardH)
	if !ok || x != 680 || y != 360 {
		t.Fatalf("center = (%d,%d) ok=%v, want (680,360) true", x, y, ok)
	}
	// follow centers over the foreground rect.
	fg := &skydiveRect{X: 200, Y: 100, W: 1200, H: 800}
	x, y, ok = skydiveWorkPlacement(skydiveWorkPositionFollow, fg, 1920, 1080, 100, 80, 1600, 900, cardW, cardH)
	if !ok || x != 580 || y != 330 {
		t.Fatalf("follow = (%d,%d) ok=%v, want (580,330) true", x, y, ok)
	}
	// follow with a failed probe falls back to the main window.
	x, y, ok = skydiveWorkPlacement(skydiveWorkPositionFollow, nil, 1920, 1080, 100, 80, 1600, 900, cardW, cardH)
	if !ok || x != 680 || y != 360 {
		t.Fatalf("follow fallback = (%d,%d) ok=%v, want (680,360) true", x, y, ok)
	}
	// top_right sits at the screen's top-right corner with margin.
	x, y, ok = skydiveWorkPlacement(skydiveWorkPositionTopRight, nil, 1920, 1080, 100, 80, 1600, 900, cardW, cardH)
	if !ok || x != 1920-cardW-16 || y != 16 {
		t.Fatalf("top_right = (%d,%d) ok=%v, want (%d,16) true", x, y, ok, 1920-cardW-16)
	}
	// top_right without a usable screen size falls back to center.
	x, y, ok = skydiveWorkPlacement(skydiveWorkPositionTopRight, nil, 0, 0, 100, 80, 1600, 900, cardW, cardH)
	if !ok || x != 680 || y != 360 {
		t.Fatalf("top_right fallback = (%d,%d) ok=%v, want (680,360) true", x, y, ok)
	}
	// Degenerate main rect: keep the card where it was.
	if _, _, ok = skydiveWorkPlacement(skydiveWorkPositionCenter, nil, 1920, 1080, 0, 0, 0, 0, cardW, cardH); ok {
		t.Fatal("zero main rect should report ok=false")
	}
	// Unknown mode falls back to center.
	x, y, ok = skydiveWorkPlacement("bogus", nil, 1920, 1080, 100, 80, 1600, 900, cardW, cardH)
	if !ok || x != 680 || y != 360 {
		t.Fatalf("bogus mode = (%d,%d) ok=%v, want (680,360) true", x, y, ok)
	}
}

func TestSkydiveSetWorkCardPositionModeValidation(t *testing.T) {
	prev := skydiveWorkPositionModeGet()
	t.Cleanup(func() { _ = (&App{}).SkydiveSetWorkCardPositionMode(prev) })
	app := &App{}
	if err := app.SkydiveSetWorkCardPositionMode("follow"); err != nil {
		t.Fatalf("follow: %v", err)
	}
	if got := skydiveWorkPositionModeGet(); got != "follow" {
		t.Fatalf("mode = %q, want follow", got)
	}
	if err := app.SkydiveSetWorkCardPositionMode("top_right"); err != nil {
		t.Fatalf("top_right: %v", err)
	}
	if err := app.SkydiveSetWorkCardPositionMode("middle"); err == nil {
		t.Fatal("unknown mode must be rejected")
	}
	if got := skydiveWorkPositionModeGet(); got != "top_right" {
		t.Fatalf("mode after rejection = %q, want top_right", got)
	}
}

// Placement and compactness are decided before arming and fixed for
// the session, so the bindings refuse changes while armed.
func TestSkydiveWorkCardPreferencesLockedWhileArmed(t *testing.T) {
	withSkydiveArmHooks(t)
	prevMode := skydiveWorkPositionModeGet()
	prevCompact := skydiveWorkCompactGet()
	t.Cleanup(func() {
		skydiveDisarmFromControl()
		_ = (&App{}).SkydiveSetWorkCardPositionMode(prevMode)
		_ = (&App{}).SkydiveSetWorkCardCompact(prevCompact)
	})
	app := &App{}
	if err := app.SkydiveSetWorkCardPositionMode("center"); err != nil {
		t.Fatalf("disarmed set: %v", err)
	}
	if err := app.SkydiveSetWorkCardCompact(false); err != nil {
		t.Fatalf("disarmed set: %v", err)
	}
	if _, err := app.SkydiveArm("desktop-user:proj", false); err != nil {
		t.Fatalf("SkydiveArm: %v", err)
	}
	if err := app.SkydiveSetWorkCardPositionMode("follow"); err == nil {
		t.Fatal("position change while armed must be rejected")
	}
	if err := app.SkydiveSetWorkCardCompact(true); err == nil {
		t.Fatal("compact change while armed must be rejected")
	}
	if got := skydiveWorkPositionModeGet(); got != "center" {
		t.Fatalf("mode while armed = %q, want center", got)
	}
	if skydiveWorkCompactGet() {
		t.Fatal("compact while armed must stay false")
	}
	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatalf("SkydiveDisarm: %v", err)
	}
	if err := app.SkydiveSetWorkCardPositionMode("follow"); err != nil {
		t.Fatalf("position change after disarm: %v", err)
	}
}
