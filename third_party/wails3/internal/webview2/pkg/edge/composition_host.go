//go:build windows

package edge

import (
	"errors"
	"unsafe"
)

type compositionHost struct {
	device *iDCompositionDevice
	target *iDCompositionTarget
	visual *iDCompositionVisual
	clip   *iDCompositionRectangleClip

	// Last rounded clip applied to the root visual (DIPs), so repeated
	// reconcile ticks do not churn the composition batch.
	clipApplied bool
	clipWidth   float32
	clipHeight  float32
	clipRadius  float32
}

func newCompositionHost(hwnd uintptr) (*compositionHost, error) {
	device, err := dCompositionCreateDevice2()
	if err != nil {
		return nil, err
	}
	target, err := device.CreateTargetForHwnd(hwnd, true)
	if err != nil {
		device.Release()
		return nil, err
	}
	visual, err := device.CreateVisual()
	if err != nil {
		target.Release()
		device.Release()
		return nil, err
	}
	return &compositionHost{
		device: device,
		target: target,
		visual: visual,
	}, nil
}

func (h *compositionHost) attachController(controller *ICoreWebView2CompositionController) error {
	if h == nil || h.device == nil || h.target == nil || h.visual == nil || controller == nil {
		return errors.New("direct composition host is not initialized")
	}
	if err := controller.PutRootVisualTarget((*IUnknown)(unsafe.Pointer(h.visual))); err != nil {
		return err
	}
	if err := h.target.SetRoot(h.visual); err != nil {
		return err
	}
	return h.device.Commit()
}

// applyRoundedClip clips the composition root visual (and with it the
// WebView2 content hosted on it) to a rounded rectangle whose bounds cover the
// client area. Coordinates are physical pixels: a window-bound composition
// target does not scale them by the window DPI.
func (h *compositionHost) applyRoundedClip(width, height, radius float32) error {
	if h == nil || h.device == nil || h.visual == nil {
		return errors.New("direct composition host is not initialized")
	}
	if width <= 0 || height <= 0 || radius <= 0 {
		return nil
	}
	if h.clipApplied && h.clipWidth == width && h.clipHeight == height && h.clipRadius == radius {
		return nil
	}
	if h.clip == nil {
		clip, err := h.device.CreateRectangleClip()
		if err != nil {
			return err
		}
		h.clip = clip
	}
	if err := h.clip.setBounds(0, 0, width, height); err != nil {
		return err
	}
	if err := h.clip.setRadius(radius); err != nil {
		return err
	}
	if err := h.visual.SetClip(h.clip); err != nil {
		return err
	}
	if err := h.device.Commit(); err != nil {
		return err
	}
	h.clipApplied = true
	h.clipWidth = width
	h.clipHeight = height
	h.clipRadius = radius
	return nil
}

// clearRoundedClip removes the rounded clip from the root visual so a
// maximised or fullscreen window fills its whole rectangle.
func (h *compositionHost) clearRoundedClip() error {
	if h == nil || h.device == nil || h.visual == nil {
		return nil
	}
	if !h.clipApplied && h.clip == nil {
		return nil
	}
	if err := h.visual.SetClip(nil); err != nil {
		return err
	}
	if err := h.device.Commit(); err != nil {
		return err
	}
	h.clipApplied = false
	return nil
}

func (h *compositionHost) release() {
	if h == nil {
		return
	}
	if h.clip != nil {
		h.clip.Release()
		h.clip = nil
	}
	if h.visual != nil {
		h.visual.Release()
		h.visual = nil
	}
	if h.target != nil {
		h.target.Release()
		h.target = nil
	}
	if h.device != nil {
		h.device.Release()
		h.device = nil
	}
}
