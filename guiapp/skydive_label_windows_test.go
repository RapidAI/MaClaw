//go:build windows

package guiapp

import "testing"

func TestSkydiveLabelWindowsOptionsNonActivating(t *testing.T) {
	opts := skydiveLabelWindowsOptions()
	want := skydiveWorkExNoActivate | skydiveWorkExToolwin | skydiveWorkExLayered | skydiveWorkExTopmost
	if opts.ExStyle&want != want {
		t.Fatalf("ExStyle = 0x%x, want all bits of 0x%x", opts.ExStyle, want)
	}
	if opts.ExStyle&skydiveWorkExTransparent != 0 {
		t.Fatalf("ExStyle = 0x%x must not include WS_EX_TRANSPARENT", opts.ExStyle)
	}
	if !opts.HiddenOnTaskbar {
		t.Fatal("HiddenOnTaskbar must be true for skydive label window")
	}
}
