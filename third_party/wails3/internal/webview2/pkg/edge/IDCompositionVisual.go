//go:build windows

package edge

import "unsafe"

// iDCompositionVisualVtbl mirrors IDCompositionVisual's vtable in the order
// the runtime dcomp.dll lays it out. The float/animation, transform, and
// clip overloads sit in the order produced by mingw-w64's dcomp.h "plain C"
// branch (not the MSVC C++ header declaration order): each property's
// animation overload comes before its float overload, and SetClip's
// IDCompositionClip* overload comes before the D2D_RECT_F& overload.
//
// Measured against dcomp.dll on Windows 11 26300: slot 3 takes a pointer
// (SetOffsetX(animation)), slot 4 takes the float in XMM1
// (SetOffsetX(float)), and slot 13 is SetClip(IDCompositionClip*). The
// field names here describe that measured layout; SetClip resolves its slot
// dynamically from the RectangleClip probe so a header-order DLL works too.
type iDCompositionVisualVtbl struct {
	_IUnknownVtbl
	SetOffsetXAnimation        ComProc
	SetOffsetXFloat            ComProc
	SetOffsetYAnimation        ComProc
	SetOffsetYFloat            ComProc
	SetTransformObject         ComProc
	SetTransformMatrix         ComProc
	SetTransformParent         ComProc
	SetEffect                  ComProc
	SetBitmapInterpolationMode ComProc
	SetBorderMode              ComProc
	SetClipObject              ComProc
	SetClipRect                ComProc
	SetContent                 ComProc
	AddVisual                  ComProc
	RemoveVisual               ComProc
	RemoveAllVisuals           ComProc
	SetCompositeMode           ComProc
}

type iDCompositionVisual struct {
	vtbl *iDCompositionVisualVtbl
}

func (v *iDCompositionVisual) AddRef() uintptr {
	ret, _, _ := v.vtbl.AddRef.Call(uintptr(unsafe.Pointer(v)))

	return ret
}

func (v *iDCompositionVisual) Release() uintptr {
	ret, _, _ := v.vtbl.Release.Call(uintptr(unsafe.Pointer(v)))

	return ret
}

// SetClip restricts this visual (and its subtree) to the given clip object.
// Passing nil clears the clip.
//
// The clip object's probe picks the slot: the animation-first dcomp.dll
// layout (measured on Windows 11 26300, matching mingw-w64's plain-C
// dcomp.h branch) puts SetClip(IDCompositionClip*) at slot 13, while the
// header's float-first order puts it at slot 14.
func (v *iDCompositionVisual) SetClip(clip *iDCompositionRectangleClip) error {
	var clipPtr uintptr
	if clip != nil {
		clipPtr = uintptr(unsafe.Pointer(clip))
		clip.ensureFloatBase()
	}
	slot := 13
	if rectClipFloatBase.Load() == 3 {
		slot = 14
	}
	entry := *(*ComProc)(unsafe.Add(unsafe.Pointer(v.vtbl), uintptr(slot)*unsafe.Sizeof(uintptr(0))))
	hr, _, _ := entry.Call(uintptr(unsafe.Pointer(v)), clipPtr)
	return hresultErr(hr)
}
