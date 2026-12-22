package guiapp

import "testing"

import "github.com/wailsapp/wails/v3/pkg/application"

func TestSkydiveWorkCardSize(t *testing.T) {
	if w, h := skydiveWorkCardSize(false); w != 440 || h != 340 {
		t.Fatalf("full size = %dx%d, want 440x340", w, h)
	}
	if w, h := skydiveWorkCardSize(true); w != 380 || h != 64 {
		t.Fatalf("compact size = %dx%d, want 380x64", w, h)
	}
}

func TestSkydiveSetWorkCardCompactPreference(t *testing.T) {
	prev := skydiveWorkCompactGet()
	t.Cleanup(func() { _ = (&App{}).SkydiveSetWorkCardCompact(prev) })
	if err := (&App{}).SkydiveSetWorkCardCompact(true); err != nil {
		t.Fatalf("set compact: %v", err)
	}
	if !skydiveWorkCompactGet() {
		t.Fatal("compact preference not stored")
	}
}

// Resizing happens only when the preference differs from the
// applied size, so a show storm never spams SetSize.
func TestSkydiveWorkApplySizeDedupes(t *testing.T) {
	prevPref := skydiveWorkCompactGet()
	prevApplied := skydiveWorkCompactApplied
	prevFn := skydiveWorkApplySizeFn
	calls := 0
	var gotW, gotH int
	skydiveWorkApplySizeFn = func(_ *application.WebviewWindow, w, h int) { calls++; gotW, gotH = w, h }
	t.Cleanup(func() {
		_ = (&App{}).SkydiveSetWorkCardCompact(prevPref)
		skydiveWorkCompactMu.Lock()
		skydiveWorkCompactApplied = prevApplied
		skydiveWorkCompactMu.Unlock()
		skydiveWorkApplySizeFn = prevFn
	})
	_ = (&App{}).SkydiveSetWorkCardCompact(false)
	skydiveWorkCompactMu.Lock()
	skydiveWorkCompactApplied = nil
	skydiveWorkCompactMu.Unlock()
	win := &application.WebviewWindow{}
	skydiveWorkApplySize(win)
	if calls != 1 || gotW != 440 || gotH != 340 {
		t.Fatalf("first apply: calls=%d size=%dx%d, want 1 call 440x340", calls, gotW, gotH)
	}
	skydiveWorkApplySize(win)
	if calls != 1 {
		t.Fatalf("unchanged preference re-applied: calls=%d, want 1", calls)
	}
	_ = (&App{}).SkydiveSetWorkCardCompact(true)
	skydiveWorkApplySize(win)
	if calls != 2 || gotW != 380 || gotH != 64 {
		t.Fatalf("compact apply: calls=%d size=%dx%d, want 2 calls 380x64", calls, gotW, gotH)
	}
}
