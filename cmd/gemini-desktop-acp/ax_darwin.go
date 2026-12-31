//go:build darwin

package main

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// This file is the macOS half of the UI automation layer: pure-Go bindings for
// the CoreFoundation / ApplicationServices Accessibility (AX) APIs and the
// CGEvent fallbacks, loaded with github.com/ebitengine/purego so the bridge
// still builds with CGO_ENABLED=0. Everything here is process-local; the driver
// in driver_darwin.go turns the AX tree into the UIDriver primitives.

const (
	cfStringEncodingUTF8 = 0x08000100 // kCFStringEncodingUTF8

	axValueCGPointType = 1 // kAXValueCGPointType
	axValueCGSizeType  = 2 // kAXValueCGSizeType

	cgEventLeftMouseDown = 1 // kCGEventLeftMouseDown
	cgEventLeftMouseUp   = 2 // kCGEventLeftMouseUp
	cgMouseButtonLeft    = 0 // kCGMouseButtonLeft
	cgEventTapHID        = 0 // kCGHIDEventTap

	cgFlagMaskShift   = 1 << 17 // kCGEventFlagMaskShift
	cgFlagMaskCommand = 1 << 20 // kCGEventFlagMaskCommand

	keyCodeA      = 0  // kVK_ANSI_A
	keyCodeG      = 5  // kVK_ANSI_G
	keyCodeV      = 9  // kVK_ANSI_V
	keyCodeReturn = 36 // kVK_Return
	keyCodeEscape = 53 // kVK_Escape
)

type axCGPoint struct{ X, Y float64 }
type axCGSize struct{ Width, Height float64 }

var (
	axLoadOnce sync.Once
	axLoadErr  error

	cfRelease                 func(uintptr)
	cfRetain                  func(uintptr)
	cfGetTypeID               func(uintptr) uintptr
	cfStringGetTypeID         func() uintptr
	cfArrayGetTypeID          func() uintptr
	cfNumberGetTypeID         func() uintptr
	cfBooleanGetTypeID        func() uintptr
	cfStringCreateWithCString func(uintptr, string, uint32) uintptr
	cfStringGetLength         func(uintptr) int64
	cfStringGetCString        func(uintptr, unsafe.Pointer, int64, uint32) bool
	cfArrayGetCount           func(uintptr) int64
	cfArrayGetValueAtIndex    func(uintptr, int64) uintptr
	cfBooleanGetValue         func(uintptr) uint8
	cfNumberGetValue          func(uintptr, int32, unsafe.Pointer) uint8

	cfBooleanTrue  uintptr
	cfBooleanFalse uintptr

	axUIElementCreateApplication  func(int32) uintptr
	axUIElementCreateSystemWide   func() uintptr
	axUIElementGetPid             func(uintptr, *int32) int32
	axUIElementCopyAttributeValue func(uintptr, uintptr, *uintptr) int32
	axUIElementSetAttributeValue  func(uintptr, uintptr, uintptr) int32
	axUIElementPerformAction      func(uintptr, uintptr) int32
	axIsProcessTrusted            func() uint8
	axIsProcessTrustedWithOptions func(uintptr) uint8
	axValueGetValue               func(uintptr, int32, unsafe.Pointer) uint8
	cfDictionaryCreate            func(uintptr, *uintptr, *uintptr, int64, uintptr, uintptr) uintptr

	axTrustedCheckPromptKey  uintptr
	cfTypeDictKeyCallbacks   uintptr
	cfTypeDictValueCallbacks uintptr
	axPromptBound            bool

	cgEventCreateMouseEvent    func(uintptr, uint32, axCGPoint, uint32) uintptr
	cgEventCreateKeyboardEvent func(uintptr, uint16, bool) uintptr
	cgEventSetFlags            func(uintptr, uint64)
	cgEventPost                func(uint32, uintptr)

	objcMsgSend             uintptr
	clsNSRunningApplication objc.Class
	selRunningAppWithPID    objc.SEL
	selActivateWithOptions  objc.SEL
	objcActivationBound     bool
)

func bindSymbol(handle uintptr, name string, fptr any) (err error) {
	sym, derr := purego.Dlsym(handle, name)
	if derr != nil {
		return fmt.Errorf("%s: %w", name, derr)
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%s: %v", name, r)
		}
	}()
	purego.RegisterFunc(fptr, sym)
	return nil
}

func loadAXFramework() error {
	axLoadOnce.Do(func() {
		defer func() {
			if r := recover(); r != nil {
				axLoadErr = fmt.Errorf("macOS AX 初始化失败: %v", r)
			}
		}()
		cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			axLoadErr = fmt.Errorf("加载 CoreFoundation 失败: %w", err)
			return
		}
		ax, err := purego.Dlopen("/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			axLoadErr = fmt.Errorf("加载 ApplicationServices 失败: %w", err)
			return
		}
		// AXUIElement* lives in HIServices; the umbrella framework normally
		// re-exports it, but fall back to the subframework when it does not.
		if _, serr := purego.Dlsym(ax, "AXUIElementCreateApplication"); serr != nil {
			if his, herr := purego.Dlopen("/System/Library/Frameworks/ApplicationServices.framework/Frameworks/HIServices.framework/HIServices", purego.RTLD_NOW|purego.RTLD_GLOBAL); herr == nil {
				ax = his
			}
		}
		cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			axLoadErr = fmt.Errorf("加载 CoreGraphics 失败: %w", err)
			return
		}

		bindings := []struct {
			handle uintptr
			name   string
			fptr   any
		}{
			{cf, "CFRelease", &cfRelease},
			{cf, "CFRetain", &cfRetain},
			{cf, "CFGetTypeID", &cfGetTypeID},
			{cf, "CFStringGetTypeID", &cfStringGetTypeID},
			{cf, "CFArrayGetTypeID", &cfArrayGetTypeID},
			{cf, "CFNumberGetTypeID", &cfNumberGetTypeID},
			{cf, "CFBooleanGetTypeID", &cfBooleanGetTypeID},
			{cf, "CFStringCreateWithCString", &cfStringCreateWithCString},
			{cf, "CFStringGetLength", &cfStringGetLength},
			{cf, "CFStringGetCString", &cfStringGetCString},
			{cf, "CFArrayGetCount", &cfArrayGetCount},
			{cf, "CFArrayGetValueAtIndex", &cfArrayGetValueAtIndex},
			{cf, "CFBooleanGetValue", &cfBooleanGetValue},
			{cf, "CFNumberGetValue", &cfNumberGetValue},
			{ax, "AXUIElementCreateApplication", &axUIElementCreateApplication},
			{ax, "AXUIElementCopyAttributeValue", &axUIElementCopyAttributeValue},
			{ax, "AXUIElementSetAttributeValue", &axUIElementSetAttributeValue},
			{ax, "AXUIElementPerformAction", &axUIElementPerformAction},
			{ax, "AXIsProcessTrusted", &axIsProcessTrusted},
			{ax, "AXValueGetValue", &axValueGetValue},
			{cg, "CGEventCreateMouseEvent", &cgEventCreateMouseEvent},
			{cg, "CGEventCreateKeyboardEvent", &cgEventCreateKeyboardEvent},
			{cg, "CGEventSetFlags", &cgEventSetFlags},
			{cg, "CGEventPost", &cgEventPost},
		}
		for _, b := range bindings {
			if berr := bindSymbol(b.handle, b.name, b.fptr); berr != nil {
				axLoadErr = fmt.Errorf("绑定 %s 失败: %w", b.name, berr)
				return
			}
		}
		if sym, serr := purego.Dlsym(cf, "kCFBooleanTrue"); serr == nil {
			cfBooleanTrue = readExportedRef(sym)
		}
		if sym, serr := purego.Dlsym(cf, "kCFBooleanFalse"); serr == nil {
			cfBooleanFalse = readExportedRef(sym)
		}
		if cfBooleanTrue == 0 || cfBooleanFalse == 0 {
			axLoadErr = fmt.Errorf("kCFBooleanTrue/kCFBooleanFalse 不可用")
		}
		// Optional: system-wide focused application (used for open-panel
		// detection). Missing these must not disable the whole driver.
		_ = bindSymbol(ax, "AXUIElementCreateSystemWide", &axUIElementCreateSystemWide)
		_ = bindSymbol(ax, "AXUIElementGetPid", &axUIElementGetPid)
		// Optional: prompt for Accessibility permission on the first check.
		if serr := bindSymbol(ax, "AXIsProcessTrustedWithOptions", &axIsProcessTrustedWithOptions); serr == nil {
			if err := bindSymbol(cf, "CFDictionaryCreate", &cfDictionaryCreate); err == nil {
				if sym, e := purego.Dlsym(cf, "kCFTypeDictionaryKeyCallBacks"); e == nil {
					cfTypeDictKeyCallbacks = sym
				}
				if sym, e := purego.Dlsym(cf, "kCFTypeDictionaryValueCallBacks"); e == nil {
					cfTypeDictValueCallbacks = sym
				}
				if sym, e := purego.Dlsym(ax, "kAXTrustedCheckOptionPrompt"); e == nil {
					axTrustedCheckPromptKey = readExportedRef(sym)
				}
				axPromptBound = axTrustedCheckPromptKey != 0 && cfTypeDictKeyCallbacks != 0 && cfTypeDictValueCallbacks != 0
			}
		}
		// Optional: NSRunningApplication activation fallback (works even when
		// AXFrontmost is not settable on the target application element).
		if _, e := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_NOW|purego.RTLD_GLOBAL); e == nil {
			if lobjc, e2 := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL); e2 == nil {
				if fn, e3 := purego.Dlsym(lobjc, "objc_msgSend"); e3 == nil {
					objcMsgSend = fn
					clsNSRunningApplication = objc.GetClass("NSRunningApplication")
					selRunningAppWithPID = objc.RegisterName("runningApplicationWithProcessIdentifier:")
					selActivateWithOptions = objc.RegisterName("activateWithOptions:")
					objcActivationBound = clsNSRunningApplication != 0 && objcMsgSend != 0
				}
			}
		}
	})
	return axLoadErr
}

// activateAppNative brings an application to the foreground through
// NSRunningApplication (NSApplicationActivateIgnoringOtherApps = 1<<1).
func activateAppNative(pid int) bool {
	if !objcActivationBound || pid <= 0 {
		return false
	}
	r1, _, _ := purego.SyscallN(objcMsgSend, uintptr(clsNSRunningApplication), uintptr(selRunningAppWithPID), uintptr(int32(pid)))
	app := r1
	if app == 0 {
		return false
	}
	_, _, _ = purego.SyscallN(objcMsgSend, app, uintptr(selActivateWithOptions), uintptr(2))
	return true
}

// readExportedRef reads the CFTypeRef stored in an exported CFTypeRef /
// CFStringRef variable whose address came from dlsym (kCFBooleanTrue,
// kAXTrustedCheckOptionPrompt).
func readExportedRef(sym uintptr) uintptr {
	p := *(*unsafe.Pointer)(unsafe.Pointer(&sym))
	if p == nil {
		return 0
	}
	return *(*uintptr)(p)
}

// frontmostAppPID returns the PID of the frontmost application, or 0 when the
// system-wide accessibility query is unavailable.
func frontmostAppPID() int {
	if axUIElementCreateSystemWide == nil || axUIElementGetPid == nil {
		return 0
	}
	sys := axUIElementCreateSystemWide()
	if sys == 0 {
		return 0
	}
	defer cfRelease(sys)
	ref, errCode := axCopy(sys, "AXFocusedApplication")
	if errCode != 0 || ref == 0 {
		return 0
	}
	defer cfRelease(ref)
	var pid int32
	if axUIElementGetPid(ref, &pid) != 0 || pid <= 0 {
		return 0
	}
	return int(pid)
}

func axCFBoolean(v bool) uintptr {
	if v {
		return cfBooleanTrue
	}
	return cfBooleanFalse
}

var axPromptOnce sync.Once

// axEnsureTrusted checks Accessibility permission; on the first denial it asks
// macOS to show the one-time prompt that leads to System Settings.
func axEnsureTrusted() bool {
	if axIsProcessTrusted() != 0 {
		return true
	}
	axPromptOnce.Do(func() {
		if !axPromptBound {
			return
		}
		keys := []uintptr{axTrustedCheckPromptKey}
		vals := []uintptr{axCFBoolean(true)}
		dict := cfDictionaryCreate(0, &keys[0], &vals[0], 1, cfTypeDictKeyCallbacks, cfTypeDictValueCallbacks)
		if dict != 0 {
			_ = axIsProcessTrustedWithOptions(dict)
			cfRelease(dict)
		}
	})
	return axIsProcessTrusted() != 0
}

var (
	axAttrMu    sync.Mutex
	axAttrCache = map[string]uintptr{}
)

// axAttr returns a cached CFString for an AX attribute / action name. The
// CFStrings live for the lifetime of the process (a fixed, tiny set).
func axAttr(name string) uintptr {
	axAttrMu.Lock()
	defer axAttrMu.Unlock()
	if ref, ok := axAttrCache[name]; ok {
		return ref
	}
	ref := cfStringCreateWithCString(0, name, cfStringEncodingUTF8)
	if ref != 0 {
		axAttrCache[name] = ref
	}
	return ref
}

func cfStringGo(ref uintptr) string {
	if ref == 0 || cfGetTypeID(ref) != cfStringGetTypeID() {
		return ""
	}
	n := cfStringGetLength(ref)
	if n <= 0 {
		return ""
	}
	// UTF-16 length -> worst-case UTF-8 is 4 bytes per unit (surrogate pairs are
	// 2 units for 4 bytes, so 4*n is a safe upper bound).
	size := int(n)*4 + 8
	buf := make([]byte, size)
	if !cfStringGetCString(ref, unsafe.Pointer(&buf[0]), int64(size), cfStringEncodingUTF8) {
		return ""
	}
	if i := bytes.IndexByte(buf, 0); i >= 0 {
		buf = buf[:i]
	}
	return string(buf)
}

func cfBoolGo(ref uintptr) bool {
	if ref == 0 || cfGetTypeID(ref) != cfBooleanGetTypeID() {
		return false
	}
	return cfBooleanGetValue(ref) != 0
}

func cfNumberGo(ref uintptr) (float64, bool) {
	if ref == 0 || cfGetTypeID(ref) != cfNumberGetTypeID() {
		return 0, false
	}
	var f float64
	if cfNumberGetValue(ref, 6 /* kCFNumberDoubleType */, unsafe.Pointer(&f)) == 0 {
		return 0, false
	}
	return f, true
}

func axCopy(el uintptr, attr string) (uintptr, int32) {
	if el == 0 {
		return 0, -1
	}
	var ref uintptr
	errCode := axUIElementCopyAttributeValue(el, axAttr(attr), &ref)
	return ref, errCode
}

func axStringAttr(el uintptr, attr string) string {
	ref, errCode := axCopy(el, attr)
	if errCode != 0 || ref == 0 {
		return ""
	}
	defer cfRelease(ref)
	if cfGetTypeID(ref) == cfStringGetTypeID() {
		return cfStringGo(ref)
	}
	return ""
}

func axBoolAttr(el uintptr, attr string) (bool, bool) {
	ref, errCode := axCopy(el, attr)
	if errCode != 0 || ref == 0 {
		return false, false
	}
	defer cfRelease(ref)
	if cfGetTypeID(ref) == cfBooleanGetTypeID() {
		return cfBoolGo(ref), true
	}
	return false, false
}

// axValueAttr flattens a CFString / CFBoolean / CFNumber attribute to text.
func axValueAttr(el uintptr, attr string) (string, bool) {
	ref, errCode := axCopy(el, attr)
	if errCode != 0 || ref == 0 {
		return "", false
	}
	defer cfRelease(ref)
	switch cfGetTypeID(ref) {
	case cfStringGetTypeID():
		return cfStringGo(ref), true
	case cfBooleanGetTypeID():
		if cfBooleanGetValue(ref) != 0 {
			return "1", true
		}
		return "0", true
	case cfNumberGetTypeID():
		if f, ok := cfNumberGo(ref); ok {
			return strconv.FormatFloat(f, 'g', -1, 64), true
		}
	}
	return "", false
}

func axPointAttr(el uintptr, attr string) (axCGPoint, bool) {
	ref, errCode := axCopy(el, attr)
	if errCode != 0 || ref == 0 {
		return axCGPoint{}, false
	}
	defer cfRelease(ref)
	var p axCGPoint
	if axValueGetValue(ref, axValueCGPointType, unsafe.Pointer(&p)) == 0 {
		return axCGPoint{}, false
	}
	return p, true
}

func axSizeAttr(el uintptr, attr string) (axCGSize, bool) {
	ref, errCode := axCopy(el, attr)
	if errCode != 0 || ref == 0 {
		return axCGSize{}, false
	}
	defer cfRelease(ref)
	var s axCGSize
	if axValueGetValue(ref, axValueCGSizeType, unsafe.Pointer(&s)) == 0 {
		return axCGSize{}, false
	}
	return s, true
}

func axSetStringAttr(el uintptr, attr, value string) int32 {
	ref := cfStringCreateWithCString(0, value, cfStringEncodingUTF8)
	if ref == 0 {
		return -1
	}
	defer cfRelease(ref)
	return axUIElementSetAttributeValue(el, axAttr(attr), ref)
}

func axSetBoolAttr(el uintptr, attr string, value bool) int32 {
	return axUIElementSetAttributeValue(el, axAttr(attr), axCFBoolean(value))
}

func axPerform(el uintptr, action string) int32 {
	return axUIElementPerformAction(el, axAttr(action))
}

// ---------------- AX tree snapshot ----------------

type axNode struct {
	ref uintptr // retained; released by axReleaseTree

	role    string
	subrole string

	title      string
	desc       string
	help       string
	value      string
	identifier string

	enabled    bool
	enabledSet bool

	selected    bool
	selectedSet bool

	expanded    bool
	expandedSet bool

	minimized bool

	pos          axCGPoint
	size         axCGSize
	hasBounds    bool
	boundsLoaded bool
	parent       *axNode

	depth    int
	children []*axNode
}

// hasAncestorRole reports whether any proper ancestor of n has one of the
// given AX roles.
func (n *axNode) hasAncestorRole(roles ...string) bool {
	for p := n.parent; p != nil; p = p.parent {
		for _, r := range roles {
			if p.role == r {
				return true
			}
		}
	}
	return false
}

// bounds reads AXPosition/AXSize lazily: status polling almost never needs
// geometry, and eager bounds on every node cost two extra IPC calls each.
// Callers hold the driver mutex, so no extra locking is needed.
func (n *axNode) bounds() (x, y, w, h float64, ok bool) {
	if !n.boundsLoaded {
		n.boundsLoaded = true
		if p, pok := axPointAttr(n.ref, "AXPosition"); pok {
			if sz, sok := axSizeAttr(n.ref, "AXSize"); sok {
				n.pos, n.size, n.hasBounds = p, sz, true
			}
		}
	}
	if !n.hasBounds {
		return 0, 0, 0, 0, false
	}
	return n.pos.X, n.pos.Y, n.size.Width, n.size.Height, true
}

// label is the accessible control name used for matching known UI controls.
func (n *axNode) label() string {
	for _, s := range []string{n.title, n.desc, n.help, n.identifier} {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	// Some controls (AXRow menu entries, value-labelled buttons) carry their
	// accessible name in AXValue. Numeric values are toggle state, not names.
	if v := strings.TrimSpace(n.value); v != "" {
		if _, err := strconv.ParseFloat(v, 64); err != nil {
			return v
		}
	}
	return ""
}

// textValue is the human-visible text of a static-text / edit node.
func (n *axNode) textValue() string {
	for _, s := range []string{n.value, n.title, n.desc} {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	return ""
}

func (n *axNode) candidateNames() []string {
	out := make([]string, 0, 5)
	for _, s := range []string{n.title, n.desc, n.help, n.identifier} {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	// Checkbox/radio AXValue is "0"/"1"; do not treat the state as a name.
	if v := strings.TrimSpace(n.value); v != "" {
		if _, err := strconv.ParseFloat(v, 64); err != nil {
			out = append(out, v)
		}
	}
	return out
}

func (n *axNode) nameIn(names []string) bool {
	for _, candidate := range n.candidateNames() {
		for _, want := range names {
			if strings.EqualFold(strings.TrimSpace(candidate), strings.TrimSpace(want)) {
				return true
			}
		}
	}
	return false
}

func (n *axNode) nameContains(hints []string) bool {
	for _, candidate := range n.candidateNames() {
		lower := strings.ToLower(candidate)
		for _, hint := range hints {
			if strings.Contains(lower, strings.ToLower(hint)) {
				return true
			}
		}
	}
	return false
}

func (n *axNode) toggleOn() bool {
	if n.selectedSet && n.selected {
		return true
	}
	v := strings.ToLower(strings.TrimSpace(n.value))
	switch v {
	case "1", "true", "on", "yes":
		return true
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil && f != 0 {
		return true
	}
	return false
}

func (n *axNode) enabledOrUnset() bool {
	return !n.enabledSet || n.enabled
}

func roleIsButtonLike(role string) bool {
	switch role {
	case "AXButton", "AXPopUpButton", "AXMenuButton", "AXMenuItem", "AXComboBox", "AXCheckBox", "AXRadioButton", "AXLink", "AXDisclosureTriangle", "AXTab":
		return true
	}
	return false
}

func roleIsToggle(role string) bool {
	switch role {
	case "AXButton", "AXRadioButton", "AXCheckBox", "AXTab":
		return true
	}
	return false
}

func roleIsEdit(role string) bool {
	switch role {
	case "AXTextArea", "AXTextField", "AXSearchField":
		return true
	}
	return false
}

type axWalkStats struct {
	nodes     int
	truncated bool
	errs      int
}

func (n *axNode) release() {
	if n == nil {
		return
	}
	for _, c := range n.children {
		c.release()
	}
	if n.ref != 0 {
		cfRelease(n.ref)
		n.ref = 0
	}
	n.children = nil
}

// forEach visits nodes in preorder (document order for Chromium AX trees).
func (n *axNode) forEach(fn func(*axNode) bool) {
	if n == nil {
		return
	}
	if !fn(n) {
		return
	}
	for _, c := range n.children {
		c.forEach(fn)
	}
}

// axReadTree snapshots the AX subtree under root. Ownership of root's existing
// retain transfers to the returned tree; children are retained while reading.
//
// Attribute reads are deliberately role-scoped: Chromium's AX tree has many
// container nodes (AXGroup/AXScrollArea/...), and reading title/desc/value/
// bounds for every one of them made each status poll take seconds on long
// conversations. Containers now only contribute children; leaf controls read
// the fields the driver actually matches on, and bounds are lazy.
func axReadTree(root uintptr, maxDepth, maxNodes int) (*axNode, axWalkStats) {
	var stats axWalkStats
	var walk func(el uintptr, depth int, retain bool) *axNode
	walk = func(el uintptr, depth int, retain bool) *axNode {
		if el == 0 {
			return nil
		}
		stats.nodes++
		if retain {
			cfRetain(el)
		}
		n := &axNode{ref: el, depth: depth}
		n.role = axStringAttr(el, "AXRole")
		leaf := false

		switch n.role {
		case "AXWindow":
			n.subrole = axStringAttr(el, "AXSubrole")
			n.title = axStringAttr(el, "AXTitle")
			if min, ok := axBoolAttr(el, "AXMinimized"); ok {
				n.minimized = min
			}
		case "AXStaticText":
			n.value, _ = axValueAttr(el, "AXValue")
			if strings.TrimSpace(n.value) == "" {
				n.title = axStringAttr(el, "AXTitle")
				n.desc = axStringAttr(el, "AXDescription")
			}
			leaf = true
		case "AXHeading":
			n.value, _ = axValueAttr(el, "AXValue")
			if strings.TrimSpace(n.value) == "" {
				n.title = axStringAttr(el, "AXTitle")
				n.desc = axStringAttr(el, "AXDescription")
			}
		case "AXTextArea", "AXTextField", "AXSearchField":
			n.value, _ = axValueAttr(el, "AXValue")
			n.title = axStringAttr(el, "AXTitle")
			n.desc = axStringAttr(el, "AXDescription")
			if en, ok := axBoolAttr(el, "AXEnabled"); ok {
				n.enabled, n.enabledSet = en, true
			}
			leaf = true
		case "AXButton", "AXPopUpButton", "AXMenuButton", "AXComboBox", "AXCheckBox", "AXRadioButton", "AXTab", "AXDisclosureTriangle":
			n.title = axStringAttr(el, "AXTitle")
			n.desc = axStringAttr(el, "AXDescription")
			n.help = axStringAttr(el, "AXHelp")
			if v, ok := axValueAttr(el, "AXValue"); ok {
				n.value = v
			}
			if en, ok := axBoolAttr(el, "AXEnabled"); ok {
				n.enabled, n.enabledSet = en, true
			}
			if n.role == "AXRadioButton" || n.role == "AXCheckBox" || n.role == "AXTab" {
				if sel, ok := axBoolAttr(el, "AXSelected"); ok {
					n.selected, n.selectedSet = sel, true
				}
			}
			if n.role == "AXPopUpButton" || n.role == "AXMenuButton" || n.role == "AXButton" || n.role == "AXComboBox" {
				if exp, ok := axBoolAttr(el, "AXExpanded"); ok {
					n.expanded, n.expandedSet = exp, true
				}
			}
		case "AXLink":
			n.title = axStringAttr(el, "AXTitle")
			n.desc = axStringAttr(el, "AXDescription")
			n.help = axStringAttr(el, "AXHelp")
			if v, ok := axValueAttr(el, "AXValue"); ok {
				n.value = v
			}
			if en, ok := axBoolAttr(el, "AXEnabled"); ok {
				n.enabled, n.enabledSet = en, true
			}
			leaf = true
		case "AXMenuItem":
			n.title = axStringAttr(el, "AXTitle")
			n.desc = axStringAttr(el, "AXDescription")
			n.help = axStringAttr(el, "AXHelp")
			if v, ok := axValueAttr(el, "AXValue"); ok {
				n.value = v
			}
			if en, ok := axBoolAttr(el, "AXEnabled"); ok {
				n.enabled, n.enabledSet = en, true
			}
			if sel, ok := axBoolAttr(el, "AXSelected"); ok {
				n.selected, n.selectedSet = sel, true
			}
		case "AXRow", "AXCell":
			n.title = axStringAttr(el, "AXTitle")
			n.desc = axStringAttr(el, "AXDescription")
			if v, ok := axValueAttr(el, "AXValue"); ok {
				n.value = v
			}
			if en, ok := axBoolAttr(el, "AXEnabled"); ok {
				n.enabled, n.enabledSet = en, true
			}
			if sel, ok := axBoolAttr(el, "AXSelected"); ok {
				n.selected, n.selectedSet = sel, true
			}
		}

		if !leaf && depth < maxDepth && stats.nodes < maxNodes {
			childrenRef, errCode := axCopy(el, "AXChildren")
			if errCode == 0 && childrenRef != 0 {
				if cfGetTypeID(childrenRef) == cfArrayGetTypeID() {
					count := cfArrayGetCount(childrenRef)
					for i := int64(0); i < count; i++ {
						if stats.nodes >= maxNodes {
							stats.truncated = true
							break
						}
						child := cfArrayGetValueAtIndex(childrenRef, i)
						if child == 0 {
							continue
						}
						if cn := walk(child, depth+1, true); cn != nil {
							cn.parent = n
							n.children = append(n.children, cn)
						}
					}
				}
				cfRelease(childrenRef)
			} else if errCode != 0 {
				stats.errs++
			}
		} else if !leaf && depth >= maxDepth {
			stats.truncated = true
		}
		return n
	}
	rootNode := walk(root, 0, false)
	return rootNode, stats
}

// ---------------- CGEvent helpers ----------------

func cgClick(x, y float64) error {
	pt := axCGPoint{X: x, Y: y}
	down := cgEventCreateMouseEvent(0, cgEventLeftMouseDown, pt, cgMouseButtonLeft)
	if down == 0 {
		return fmt.Errorf("CGEventCreateMouseEvent(down) 失败")
	}
	up := cgEventCreateMouseEvent(0, cgEventLeftMouseUp, pt, cgMouseButtonLeft)
	if up == 0 {
		cfRelease(down)
		return fmt.Errorf("CGEventCreateMouseEvent(up) 失败")
	}
	cgEventPost(cgEventTapHID, down)
	cgEventPost(cgEventTapHID, up)
	cfRelease(down)
	cfRelease(up)
	return nil
}

func cgKey(key uint16, flags uint64) {
	down := cgEventCreateKeyboardEvent(0, key, true)
	if down != 0 {
		if flags != 0 {
			cgEventSetFlags(down, flags)
		}
		cgEventPost(cgEventTapHID, down)
		cfRelease(down)
	}
	up := cgEventCreateKeyboardEvent(0, key, false)
	if up != 0 {
		if flags != 0 {
			cgEventSetFlags(up, flags)
		}
		cgEventPost(cgEventTapHID, up)
		cfRelease(up)
	}
}
