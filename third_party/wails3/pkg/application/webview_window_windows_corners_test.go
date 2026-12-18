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
// on that same HWND kills the process on Windows 10 at the first navigation,
// so the radius must not turn the window layered and must not clip it.
func TestFramelessCornerClipYieldsToVisualHosting(t *testing.T) {
	options := WebviewWindowOptions{Frameless: true}
	options.Windows.FramelessCornerRadius = 8
	options.Windows.WebView2CompositionHosting = true

	if framelessCornerClipActive(options) {
		t.Fatal("visual hosting must not take a GDI corner clip")
	}
	if style := framelessWindowExStyle(options, false); style&uint32(w32.WS_EX_LAYERED) != 0 {
		t.Fatalf("visual-hosted window must not be layered for corners (style %#x)", style)
	}

	options.Windows.WebView2CompositionHosting = false
	if !framelessCornerClipActive(options) {
		t.Fatal("a local frameless window with a radius still clips")
	}
	if style := framelessWindowExStyle(options, false); style&uint32(w32.WS_EX_LAYERED) == 0 {
		t.Fatal("the same window without visual hosting must stay layered")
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
