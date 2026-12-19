//go:build windows && !server && !cef

package application

import (
	"testing"

	"github.com/wailsapp/wails/v3/pkg/w32"
)

// A window that clips itself to a rounded region must be layered: the region
// removes the corners from the window, and the removed area is painted by
// nobody. On an opaque window that hole is composited as solid black (the
// "black blocks" in the four corners of the Windows 10 shell); with
// WS_EX_LAYERED it keeps per-pixel alpha and the desktop shows through.
func TestFramelessWindowExStyleLayersCornerClippedWindows(t *testing.T) {
	options := WebviewWindowOptions{Frameless: true}

	if style := framelessWindowExStyle(options, false); style&uint32(w32.WS_EX_LAYERED) != 0 {
		t.Fatalf("window without a corner clip must not be layered (style %#x)", style)
	}

	options.Windows.FramelessCornerRadius = 8
	style := framelessWindowExStyle(options, false)
	if style&uint32(w32.WS_EX_LAYERED) == 0 {
		t.Fatalf("corner-clipped window must be layered (style %#x)", style)
	}
	if style&uint32(w32.WS_EX_APPWINDOW) == 0 {
		t.Fatalf("corner-clipped window lost WS_EX_APPWINDOW (style %#x)", style)
	}
}

// A window that will not be clipped (not frameless, or a transparent
// background) must not be layered: the layer style is only there to make the
// region cut-out transparent.
func TestFramelessWindowExStyleSkipsLayerWithoutAnActiveCornerClip(t *testing.T) {
	options := WebviewWindowOptions{Frameless: false}
	options.Windows.FramelessCornerRadius = 8
	if style := framelessWindowExStyle(options, false); style&uint32(w32.WS_EX_LAYERED) != 0 {
		t.Fatalf("window without a frame must not be layered (style %#x)", style)
	}

	options = WebviewWindowOptions{Frameless: true, BackgroundType: BackgroundTypeTransparent}
	options.Windows.FramelessCornerRadius = 8
	if style := framelessWindowExStyle(options, false); style&uint32(w32.WS_EX_LAYERED) != 0 {
		t.Fatalf("transparent window must not be layered by the corner option (style %#x)", style)
	}
}

// Visual hosting puts a DirectComposition target on the HWND. A GDI region
// (or WS_EX_LAYERED) on that same HWND kills the process on Windows 10 at the
// first navigation, so a visual-hosted window rounds itself through a
// DirectComposition clip on the composition root visual instead: no region
// clip, no layered style, and no GDI redirection surface covering the cut-out
// corners.
func TestFramelessCornerClipYieldsToVisualHosting(t *testing.T) {
	options := WebviewWindowOptions{Frameless: true}
	options.Windows.FramelessCornerRadius = 8
	options.Windows.WebView2CompositionHosting = true

	if framelessCornerClipActive(options) {
		t.Fatal("visual hosting must not take a GDI corner clip")
	}
	if !framelessCornerDCompActive(options) {
		t.Fatal("visual hosting must round through the DirectComposition clip")
	}
	style := framelessWindowExStyle(options, false)
	if style&uint32(w32.WS_EX_LAYERED) != 0 {
		t.Fatalf("visual-hosted window must not be layered for corners (style %#x)", style)
	}
	if style&uint32(w32.WS_EX_NOREDIRECTIONBITMAP) == 0 {
		t.Fatalf("visual-hosted rounded window must drop the redirection surface (style %#x)", style)
	}

	options.Windows.WebView2CompositionHosting = false
	if !framelessCornerClipActive(options) {
		t.Fatal("a local frameless window with a radius still clips through a region")
	}
	if framelessCornerDCompActive(options) {
		t.Fatal("a local frameless window must not take the DirectComposition clip")
	}
	if style := framelessWindowExStyle(options, false); style&uint32(w32.WS_EX_LAYERED) == 0 {
		t.Fatal("the same window without visual hosting must stay layered")
	}
}

// The DirectComposition corner path only applies to a frameless solid window
// that actually asked for a radius.
func TestFramelessCornerDCompRequiresRadiusAndSolidFrameless(t *testing.T) {
	options := WebviewWindowOptions{Frameless: true}
	options.Windows.WebView2CompositionHosting = true
	options.Windows.FramelessCornerRadius = 8
	if !framelessCornerDCompActive(options) {
		t.Fatal("frameless solid visual-hosted window with a radius must be clipped")
	}

	noRadius := options
	noRadius.Windows.FramelessCornerRadius = 0
	if framelessCornerDCompActive(noRadius) {
		t.Fatal("zero radius must not add a composition clip")
	}
	notFrameless := options
	notFrameless.Frameless = false
	if framelessCornerDCompActive(notFrameless) {
		t.Fatal("decorated window must not add a composition clip")
	}
	transparent := options
	transparent.BackgroundType = BackgroundTypeTransparent
	if framelessCornerDCompActive(transparent) {
		t.Fatal("non-solid window must not add a composition clip")
	}
}

// Go's syscall.SyscallN passes float arguments in XMM registers on amd64
// only; the DirectComposition clip setters are float COM calls, so no other
// architecture may take the DirectComposition corner path.
func TestFramelessCornerDCompClipIsAmd64Only(t *testing.T) {
	if !framelessCornerDCompClipSupported("amd64") {
		t.Fatal("amd64 must support the DirectComposition corner clip")
	}
	for _, arch := range []string{"arm64", "386"} {
		if framelessCornerDCompClipSupported(arch) {
			t.Fatalf("%s must not take the DirectComposition corner clip (float COM args are not passed in V registers)", arch)
		}
	}
}

// The IgnoreMouseEvents path keeps its own transparent/layered combination,
// and an explicit ExStyle still wins outright.
func TestFramelessWindowExStyleKeepsExplicitExStyle(t *testing.T) {
	options := WebviewWindowOptions{Frameless: true, BackgroundType: BackgroundTypeTransparent}
	if style := framelessWindowExStyle(options, true); style&uint32(w32.WS_EX_TRANSPARENT) == 0 {
		t.Fatalf("IgnoreMouseEvents window lost WS_EX_TRANSPARENT (style %#x)", style)
	}

	options.Windows.ExStyle = 0x00040000
	if style := framelessWindowExStyle(options, false); style != 0x00040000 {
		t.Fatalf("explicit ExStyle must win, got %#x", style)
	}
}
