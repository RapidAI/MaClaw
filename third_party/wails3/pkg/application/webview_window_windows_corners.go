//go:build windows && !server

package application

import (
	"fmt"
	"log"
	"runtime"
	"syscall"
	"time"

	"github.com/wailsapp/wails/v3/pkg/w32"
)

// Frameless corner rounding for Windows versions without native DWM rounding
// (Windows 10). Two mutually exclusive mechanisms:
//   - HWND-hosted windows get a rounded-rectangle window region applied to
//     the window and its descendant chain (framelessCornerClipActive).
//   - Visual-hosted windows (WebView2CompositionHosting) cannot take a
//     region — a DirectComposition target and SetWindowRgn cannot share the
//     HWND — so the composition root visual is clipped instead
//     (framelessCornerDCompActive / updateFramelessCornerVisual).
// The region is purely geometric: recomputed on every WM_SIZE, dropped while
// maximised or fullscreen, and re-applied on restore. All functions in this
// file run on the window's main thread.

// framelessCornerClipActive reports whether this window actually receives a
// GDI region clip. The radius alone is not enough: a DirectComposition
// target (WebView2 visual hosting) and a window region cannot share the
// HWND. Windows 10 remote sessions request both — visual hosting because
// windowed hosting stalls over RDP, and a region because Win10 has no DWM
// rounding. SetWindowRgn on that HWND during the first navigation kills the
// process with no Go panic. Those sessions round through
// framelessCornerDCompActive instead; a local Windows 10 console has no
// visual hosting, so it still clips through a region.
func framelessCornerClipActive(options WebviewWindowOptions) bool {
	return options.Frameless &&
		options.Windows.FramelessCornerRadius > 0 &&
		options.BackgroundType == BackgroundTypeSolid &&
		!options.Windows.WebView2CompositionHosting
}

// framelessCornerDCompActive reports whether a visual-hosted (WebView2
// composition hosting) frameless window gets its rounded corners from a
// DirectComposition clip on the composition root visual.
//
// A visual-hosted window must not take the GDI region path: SetWindowRgn on
// an HWND that carries a DirectComposition target kills the process at first
// navigation on Windows 10, and WS_EX_LAYERED on the same window is not a
// safe substitute either. The root visual already hosts the WebView2 content,
// so clipping it there rounds the rendered content without touching the HWND
// shape; the window is created without a redirection surface
// (WS_EX_NOREDIRECTIONBITMAP) so the cut-out pixels show the desktop behind
// it, like the native Windows 11 DWM corners.
func framelessCornerDCompActive(options WebviewWindowOptions) bool {
	// The clip is driven through float COM setters (see
	// IDCompositionRectangleClip.go). Go's syscall.SyscallN mirrors argument
	// words into the floating-point registers on amd64 only
	// (internal/runtime/syscall/windows/asm_windows_amd64.s); on arm64 the
	// word stays in an integer register and the callee reads garbage in s0.
	// Windows 11 (including arm64) rounds natively through DWM and never takes
	// this path; a Windows 10 arm64 session keeps square corners rather than a
	// clip built from garbage.
	if !framelessCornerDCompClipSupported(runtime.GOARCH) {
		return false
	}
	return options.Frameless &&
		options.Windows.FramelessCornerRadius > 0 &&
		options.BackgroundType == BackgroundTypeSolid &&
		options.Windows.WebView2CompositionHosting
}

// framelessCornerDCompClipSupported reports whether a DirectComposition clip
// can be applied on this CPU architecture. Only amd64 passes float arguments
// through syscall.SyscallN correctly.
func framelessCornerDCompClipSupported(goarch string) bool {
	return goarch == "amd64"
}

// framelessCornersEnabled reports whether this window receives corner
// rounding — either a GDI region clip or the DirectComposition visual clip.
func (w *windowsWebviewWindow) framelessCornersEnabled() bool {
	return framelessCornerClipActive(w.parent.options) || framelessCornerDCompActive(w.parent.options)
}

// framelessCornerRadiusPhysical scales the configured DIP radius by the
// window's current DPI.
func (w *windowsWebviewWindow) framelessCornerRadiusPhysical() int {
	radius := w.parent.options.Windows.FramelessCornerRadius
	dpi := uint32(96)
	if current, _ := w.DPI(); current != 0 {
		dpi = uint32(current)
	}
	scaled := (radius*int(dpi) + 48) / 96
	if scaled < 1 {
		scaled = 1
	}
	return scaled
}

// updateFramelessCornerRegion reapplies or clears the rounded clip according
// to the current window state. It is safe to call at any time: the shape is
// recomputed from live window metrics, so resize, DPI change, maximise and
// restore all converge through this one entry point.
func (w *windowsWebviewWindow) updateFramelessCornerRegion() {
	if framelessCornerDCompActive(w.parent.options) {
		w.updateFramelessCornerVisual()
		return
	}
	if !w.framelessCornersEnabled() {
		return
	}
	if w.isCurrentlyFullscreen || w.isMaximised() {
		// A maximised or fullscreen window covers the work area edge-to-edge;
		// rounding its corners would cut visible content out of the screen
		// edges.
		w.clearFramelessCornerRegion()
		return
	}
	if w.isMinimizing {
		// A minimised window is invisible and parked off-screen with bogus
		// metrics. Leaving the existing clip untouched avoids a pointless
		// clear/re-apply cycle across the minimise/restore transition.
		return
	}
	rect := w32.GetWindowRect(w.hwnd)
	if rect == nil {
		return
	}
	width := int(rect.Right - rect.Left)
	height := int(rect.Bottom - rect.Top)
	if width <= 0 || height <= 0 {
		return
	}
	radius := w.framelessCornerRadiusPhysical()
	if radius*2 >= width || radius*2 >= height {
		radius = min(width, height) / 2
		if radius < 1 {
			return
		}
	}
	if w.applyCornerRegionToTree(width, height, radius) {
		// Only record convergence on success: when GDI region creation or
		// SetWindowRgn transiently fails (resource exhaustion), storing the
		// signature would freeze the unclipped state until some unrelated
		// geometry change. Leaving it stale lets the reconciler retry.
		w.cornerRegionSignature = w.cornerClipSignature()
		w.refreshLayeredShape()
	}
}

// refreshLayeredShape re-applies the layered-window attributes after the
// window region changed. A corner-clipped window is layered (see
// framelessWindowExStyle) so that the region cut-out keeps per-pixel alpha
// and the desktop shows through instead of an unwritten black hole. The
// layered hit-test region follows the window region only after the layered
// attributes are refreshed, so this must run after every SetWindowRgn.
func (w *windowsWebviewWindow) refreshLayeredShape() {
	if w.hwnd == 0 {
		return
	}
	if exStyle := w32.GetWindowLong(w.hwnd, w32.GWL_EXSTYLE); exStyle&w32.WS_EX_LAYERED == 0 {
		return
	}
	// LWA_ALPHA with alpha 255 keeps the painted body fully opaque; the
	// region cut-out stays outside the window and therefore transparent.
	w32.SetLayeredWindowAttributes(w.hwnd, 0, 255, w32.LWA_ALPHA)
}

// clearFramelessCornerRegion removes the clip from the window and every
// descendant that received one. Passing a null region handle restores the
// default rectangular shape.
func (w *windowsWebviewWindow) clearFramelessCornerRegion() {
	if w.hwnd == 0 {
		return
	}
	if w.parent.options.Windows.WebView2CompositionHosting {
		if w.chromium != nil {
			_ = w.chromium.ClearRoundedCornerClip()
		}
		return
	}
	w32.SetWindowRgn(w.hwnd, 0, true)
	w.forEachDescendant(func(child w32.HWND) {
		w32.SetWindowRgn(child, 0, true)
	})
	w.refreshLayeredShape()
	w.cornerRegionSignature = w.cornerClipSignature()
}

// applyCornerRegionToTree clips the window and all descendants to the rounded
// shape. Descendants need their own region in the descendant's coordinate
// space: whether or not the parent's clip reaches them depends on the windows
// in between (WebView2's widget chain uses several nested HWNDs, some of which
// composite through swap chains rather than plain child painting), so each
// window in the tree receives the exact intersection of the rounded shape with
// its own rectangle.
func (w *windowsWebviewWindow) applyCornerRegionToTree(width, height, radius int) bool {
	ellipse := radius * 2
	// GDI rounded regions exclude the rectangle's right and bottom edges, so
	// a round rect built on the exact window rectangle covers one pixel less
	// on those sides and the window loses its outer right/bottom pixel rows.
	// Widening the rectangle by one compensates: coverage then reaches the
	// full width/height exactly. (Verified empirically: GetRgnBox on a
	// 1000x800 window reported 999x799 before this compensation.)
	parentRgn := w32.CreateRoundRectRgn(0, 0, width+1, height+1, ellipse, ellipse)
	if parentRgn == 0 {
		return false
	}
	if w32.SetWindowRgn(w.hwnd, parentRgn, true) == 0 {
		// The system did not take ownership of the region; delete it ourselves.
		w32.DeleteObject(w32.HGDIOBJ(parentRgn))
		return false
	}

	windowRect := w32.GetWindowRect(w.hwnd)
	if windowRect == nil {
		return false
	}
	originX := windowRect.Left
	originY := windowRect.Top

	w.forEachDescendant(func(child w32.HWND) {
		childRect := w32.GetWindowRect(child)
		if childRect == nil {
			return
		}
		// Child rectangle in the parent's window-coordinate space.
		left := childRect.Left - originX
		top := childRect.Top - originY
		right := childRect.Right - originX
		bottom := childRect.Bottom - originY
		if right <= left || bottom <= top {
			// GetWindowRect does not report failure through the w32 wrapper
			// (it always returns a rectangle), so a child destroyed mid-walk
			// shows up as a zero rectangle. Clipping it to the empty
			// intersection would blank it; skipping leaves the previous clip
			// in place and the reconciler converges within a tick.
			return
		}

		// Intersect the rounded shape with the child rectangle, then translate
		// into child coordinates. Same right/bottom-edge compensation as the
		// parent region above.
		shape := w32.CreateRoundRectRgn(0, 0, width+1, height+1, ellipse, ellipse)
		if shape == 0 {
			return
		}
		childBox := w32.CreateRectRgn(int(left), int(top), int(right), int(bottom))
		if childBox == 0 {
			w32.DeleteObject(w32.HGDIOBJ(shape))
			return
		}
		intersection := w32.CreateRectRgn(0, 0, 0, 0)
		if intersection == 0 {
			w32.DeleteObject(w32.HGDIOBJ(shape))
			w32.DeleteObject(w32.HGDIOBJ(childBox))
			return
		}
		if w32.CombineRgn(intersection, shape, childBox, w32.RGN_AND) == 0 {
			w32.DeleteObject(w32.HGDIOBJ(shape))
			w32.DeleteObject(w32.HGDIOBJ(childBox))
			w32.DeleteObject(w32.HGDIOBJ(intersection))
			return
		}
		w32.DeleteObject(w32.HGDIOBJ(shape))
		w32.DeleteObject(w32.HGDIOBJ(childBox))
		w32.OffsetRgn(intersection, int(-left), int(-top))
		if w32.SetWindowRgn(child, intersection, true) == 0 {
			w32.DeleteObject(w32.HGDIOBJ(intersection))
		}
	})
	return true
}

// descendantEnumState carries the callback target for one EnumChildWindows
// walk. It must not be re-created per walk: syscall.NewCallback allocates an
// immutable thunk that is never released, and the corner reconciler
// enumerates every tick — a per-walk callback would leak a thunk each time.
// All callers run on the window's main thread (WndProc, run(), or InvokeAsync
// from the reconciler) and EnumChildWindows is synchronous, so the shared
// state needs no locking and cannot re-enter.
var descendantEnumState struct {
	fn func(w32.HWND)
}

var descendantEnumCallback = syscall.NewCallback(func(hwnd uintptr, lparam uintptr) uintptr {
	if descendantEnumState.fn != nil {
		descendantEnumState.fn(w32.HWND(hwnd))
	}
	return 1
})

// forEachDescendant invokes fn for every descendant window. EnumChildWindows
// enumerates recursively, so every descendant is visited exactly once.
func (w *windowsWebviewWindow) forEachDescendant(fn func(w32.HWND)) {
	descendantEnumState.fn = fn
	w32.EnumChildWindowsRaw(w.hwnd, descendantEnumCallback)
	descendantEnumState.fn = nil
}

// cornerClipSignature captures everything the corner clip depends on: window
// rectangle, window state, DPI-scaled radius and the full descendant list
// with rectangles. WebView2 creates some of its widget windows (notably the
// "Intermediate D3D Window" presentation surface) lazily after the first
// frames and recreates them on GPU device loss, so the descendant set is part
// of the signature: their appearance invalidates the clip and triggers a
// re-application.
func (w *windowsWebviewWindow) cornerClipSignature() string {
	if w.hwnd == 0 {
		return "no-hwnd"
	}
	rect := w32.GetWindowRect(w.hwnd)
	if rect == nil {
		return "no-rect"
	}
	// Positions are deliberately excluded: regions live in window-relative
	// coordinates, so moving the window never invalidates the clip — only
	// sizes, state, radius and the descendant set do. Child rectangles are
	// relativised to the window origin for the same reason.
	sig := fmt.Sprintf("%dx%d;r%d;max%v;fs%v;min%v",
		rect.Right-rect.Left, rect.Bottom-rect.Top,
		w.framelessCornerRadiusPhysical(),
		w.isMaximised(), w.isCurrentlyFullscreen, w.isMinimizing)
	w.forEachDescendant(func(child w32.HWND) {
		if cr := w32.GetWindowRect(child); cr != nil {
			sig += fmt.Sprintf(";c%x:%d,%d,%d,%d", uintptr(child),
				cr.Left-rect.Left, cr.Top-rect.Top, cr.Right-rect.Left, cr.Bottom-rect.Top)
		}
	})
	return sig
}

// startCornerRegionReconciler runs a low-frequency reconciler for the life of
// the window. Event-driven hooks (WM_SIZE, navigation, DPI change) apply the
// clip eagerly, but the WebView2 widget chain can gain or recreate descendants
// without any windowing event on the host — the reconciler converges the clip
// within a second in those cases. It only re-applies when the signature
// actually changed, so a steady-state window costs one cheap enumeration per
// tick and no region churn or redraw.
func (w *windowsWebviewWindow) startCornerRegionReconciler() {
	if !w.framelessCornersEnabled() || w.cornerReconcileStop != nil {
		return
	}
	stop := make(chan struct{})
	w.cornerReconcileStop = stop
	go func() {
		ticker := time.NewTicker(750 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				InvokeAsync(w.reconcileFramelessCornerRegion)
			}
		}
	}()
}

// stopCornerRegionReconciler terminates the reconciler goroutine, if running.
func (w *windowsWebviewWindow) stopCornerRegionReconciler() {
	if w.cornerReconcileStop != nil {
		close(w.cornerReconcileStop)
		w.cornerReconcileStop = nil
	}
}

// reconcileFramelessCornerRegion re-applies the clip only when the captured
// signature no longer matches the last applied one. Runs on the main thread
// via InvokeAsync, serialising with the WndProc-driven updates.
func (w *windowsWebviewWindow) reconcileFramelessCornerRegion() {
	if !w.framelessCornersEnabled() || w.hwnd == 0 || !w32.IsWindow(w.hwnd) {
		return
	}
	if framelessCornerDCompActive(w.parent.options) {
		// The composition clip depends only on the window size, state and
		// radius; the host tracks the last applied values so repeated ticks
		// are free. It also re-applies after a WebView2 recovery rebuilt
		// the composition host.
		w.updateFramelessCornerVisual()
		return
	}
	if w.cornerClipSignature() == w.cornerRegionSignature {
		return
	}
	w.updateFramelessCornerRegion()
}

// updateFramelessCornerVisual applies (or clears) the DirectComposition
// rounded clip on a visual-hosted window. A window-bound composition target
// works in physical pixels (measured: a DIP-sized clip only covered the
// top-left 640x480 of a 960x720 client at 150% DPI), so both the client size
// and the DIP radius are scaled to physical pixels before being applied.
func (w *windowsWebviewWindow) updateFramelessCornerVisual() {
	if w.hwnd == 0 || !w32.IsWindow(w.hwnd) || w.chromium == nil {
		return
	}
	if w.isCurrentlyFullscreen || w.isMaximised() {
		if err := w.chromium.ClearRoundedCornerClip(); err != nil {
			w.logCornerClipError(fmt.Sprintf("ClearRoundedCornerClip failed: %v", err))
		} else {
			w.cornerClipLogErr = ""
		}
		return
	}
	if w.isMinimizing {
		return
	}
	client := w32.GetClientRect(w.hwnd)
	if client == nil {
		return
	}
	width := float64(client.Right - client.Left)
	height := float64(client.Bottom - client.Top)
	if width <= 0 || height <= 0 {
		return
	}
	radius := float64(w.framelessCornerRadiusPhysical())
	if radius*2 >= width || radius*2 >= height {
		radius = width / 2
		if height < width {
			radius = height / 2
		}
	}
	if radius < 0.5 {
		radius = 0.5
	}
	if err := w.chromium.ApplyRoundedCornerClip(width, height, radius); err != nil {
		w.logCornerClipError(fmt.Sprintf("ApplyRoundedCornerClip w=%v h=%v r=%v failed: %v", width, height, radius, err))
	} else {
		w.cornerClipLogErr = ""
	}
}

// logCornerClipError logs a DirectComposition corner-clip failure once. The
// reconciler retries every 750 ms tick, so an unchanged failure would
// otherwise repeat two lines per second for the life of the window; callers
// clear cornerClipLogErr on success so a failure that recurs after recovery
// is logged again.
func (w *windowsWebviewWindow) logCornerClipError(msg string) {
	if w.cornerClipLogErr == msg {
		return
	}
	w.cornerClipLogErr = msg
	log.Printf("[corner] %s", msg)
}
