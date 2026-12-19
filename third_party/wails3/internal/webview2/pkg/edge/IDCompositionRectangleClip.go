//go:build windows

package edge

import (
	"math"
	"sync/atomic"
	"syscall"
	"unsafe"
)

// iDCompositionRectangleClipVtbl mirrors IDCompositionRectangleClip's vtable
// through its twelve float/animation setter pairs. The field names follow
// the order declared in dcomp.h for MSVC C++, but the runtime object orders
// each property's animation overload before its float overload (mingw-w64's
// plain-C dcomp.h branch records the layout the DLL actually uses). Which
// order a given dcomp.dll serves is probed once per process in floatSlot, so
// the struct here only fixes the number and grouping of slots: twelve
// properties in order (Left, Top, Right, Bottom, then the four corner X/Y
// radii), each a two-slot pair.
type iDCompositionRectangleClipVtbl struct {
	_IUnknownVtbl
	SetLeftFloat                   ComProc
	SetLeftAnimation               ComProc
	SetTopFloat                    ComProc
	SetTopAnimation                ComProc
	SetRightFloat                  ComProc
	SetRightAnimation              ComProc
	SetBottomFloat                 ComProc
	SetBottomAnimation             ComProc
	SetTopLeftRadiusXFloat         ComProc
	SetTopLeftRadiusXAnimation     ComProc
	SetTopLeftRadiusYFloat         ComProc
	SetTopLeftRadiusYAnimation     ComProc
	SetTopRightRadiusXFloat        ComProc
	SetTopRightRadiusXAnimation    ComProc
	SetTopRightRadiusYFloat        ComProc
	SetTopRightRadiusYAnimation    ComProc
	SetBottomLeftRadiusXFloat      ComProc
	SetBottomLeftRadiusXAnimation  ComProc
	SetBottomLeftRadiusYFloat      ComProc
	SetBottomLeftRadiusYAnimation  ComProc
	SetBottomRightRadiusXFloat     ComProc
	SetBottomRightRadiusXAnimation ComProc
	SetBottomRightRadiusYFloat     ComProc
	SetBottomRightRadiusYAnimation ComProc
}

type iDCompositionRectangleClip struct {
	vtbl *iDCompositionRectangleClipVtbl
}

func hresultErr(hr uintptr) error {
	if hr == 0 {
		return nil
	}
	return syscall.Errno(hr)
}

func (c *iDCompositionRectangleClip) AddRef() uintptr {
	ret, _, _ := c.vtbl.AddRef.Call(uintptr(unsafe.Pointer(c)))
	return ret
}

func (c *iDCompositionRectangleClip) Release() uintptr {
	ret, _, _ := c.vtbl.Release.Call(uintptr(unsafe.Pointer(c)))
	return ret
}

// Property ids of the float setters, in vtable order (each property has an
// animation setter and a float setter adjacent to each other).
const (
	rectClipPropLeft = iota
	rectClipPropTop
	rectClipPropRight
	rectClipPropBottom
	rectClipPropTopLeftX
	rectClipPropTopLeftY
	rectClipPropTopRightX
	rectClipPropTopRightY
	rectClipPropBottomLeftX
	rectClipPropBottomLeftY
	rectClipPropBottomRightX
	rectClipPropBottomRightY
)

// rectClipFloatBase caches the vtable index of the first float setter:
// 3 when the DLL follows dcomp.h's MSVC declaration order (float first) and
// 4 when it puts the animation overload first, which is what the dcomp.dll
// measured on Windows 11 26300 does. 0 means it has not been probed yet.
var rectClipFloatBase atomic.Int32

// callFloat invokes a float setter through syscall.SyscallN. That relies on
// the runtime trampoline mirroring the argument words into XMM0-3, which only
// the amd64 implementation does (internal/runtime/syscall/windows/
// asm_windows_amd64.s); arm64 loads x0-x7 only and leaves s0 untouched. The
// caller (application.framelessCornerDCompActive) therefore restricts this
// path to amd64.
func (c *iDCompositionRectangleClip) callFloat(slot int, v float32) uintptr {
	fn := *(*ComProc)(unsafe.Add(unsafe.Pointer(c.vtbl), uintptr(slot)*unsafe.Sizeof(uintptr(0))))
	hr, _, _ := syscall.SyscallN(uintptr(fn), uintptr(unsafe.Pointer(c)), uintptr(math.Float32bits(v)))
	return hr
}

// ensureFloatBase probes the loaded dcomp.dll once: calling the animation
// overload with a nil animation is rejected with E_INVALIDARG, while the
// float overload accepts 0. The result is the vtable index of the first
// float setter (3 = header order, 4 = animation-first order) and also tells
// IDCompositionVisual where its SetClip(IDCompositionClip*) overload sits,
// because the same header choice flips both interfaces together.
func (c *iDCompositionRectangleClip) ensureFloatBase() int {
	if base := int(rectClipFloatBase.Load()); base != 0 {
		return base
	}
	base := 4
	switch {
	case hresultErr(c.callFloat(3, 0)) == nil:
		base = 3
	case hresultErr(c.callFloat(4, 0)) == nil:
		base = 4
	}
	rectClipFloatBase.Store(int32(base))
	return base
}

// floatSlot returns the vtable index of the float setter for prop.
func (c *iDCompositionRectangleClip) floatSlot(prop int) int {
	return c.ensureFloatBase() + prop*2
}

func (c *iDCompositionRectangleClip) setProp(prop int, v float32) error {
	return hresultErr(c.callFloat(c.floatSlot(prop), v))
}

// setBounds sets the clip rectangle in the visual's coordinate space.
func (c *iDCompositionRectangleClip) setBounds(left, top, right, bottom float32) error {
	if err := c.setProp(rectClipPropLeft, left); err != nil {
		return err
	}
	if err := c.setProp(rectClipPropTop, top); err != nil {
		return err
	}
	if err := c.setProp(rectClipPropRight, right); err != nil {
		return err
	}
	return c.setProp(rectClipPropBottom, bottom)
}

// setRadius sets the same corner radius on all four corners.
func (c *iDCompositionRectangleClip) setRadius(radius float32) error {
	for prop := rectClipPropTopLeftX; prop <= rectClipPropBottomRightY; prop++ {
		if err := c.setProp(prop, radius); err != nil {
			return err
		}
	}
	return nil
}
