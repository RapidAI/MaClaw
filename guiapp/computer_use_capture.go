package guiapp

import (
	"fmt"
	"log"
	"runtime"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/accessibility"
	"github.com/RapidAI/CodeClaw/corelib/computeruse"
	"github.com/RapidAI/CodeClaw/corelib/remote"
)

const computerUseCropMargin = 8

// computerUseStitchPixelBudget is the largest virtual desktop computer_observe
// will stitch. The same threshold already warned after a capture; a stitch
// past it is refused before the screenshot so clicks stay on one window.
const computerUseStitchPixelBudget int64 = 8_000_000

// refuseStitchedCapture reports that screen_index=-1 would stitch more pixels
// than computer_observe can click reliably. A non-negative screen index is a
// single monitor and is never refused. A zero or unknown size is not refused.
func refuseStitchedCapture(screenIdx int, stitchPx int64) bool {
	return screenIdx < 0 && stitchPx > computerUseStitchPixelBudget
}

// computerUseVirtualStitchSize is the bounding box of every attached display,
// which is the image NativeScreenshotVirtual would return.
func computerUseVirtualStitchSize() (w, h int, px int64, ok bool) {
	displays, err := remote.EnumDisplays()
	if err != nil || len(displays) == 0 {
		return 0, 0, 0, false
	}
	minX, minY := 0, 0
	maxX, maxY := 0, 0
	seen := false
	for _, d := range displays {
		if d.Width <= 0 || d.Height <= 0 {
			continue
		}
		if !seen {
			minX, minY = d.X, d.Y
			maxX, maxY = d.X+d.Width, d.Y+d.Height
			seen = true
			continue
		}
		if d.X < minX {
			minX = d.X
		}
		if d.Y < minY {
			minY = d.Y
		}
		if right := d.X + d.Width; right > maxX {
			maxX = right
		}
		if bottom := d.Y + d.Height; bottom > maxY {
			maxY = bottom
		}
	}
	if !seen {
		return 0, 0, 0, false
	}
	w, h = maxX-minX, maxY-minY
	if w <= 0 || h <= 0 {
		return 0, 0, 0, false
	}
	return w, h, int64(w) * int64(h), true
}

type computerUseCapture struct {
	PNG    string
	Meta   computeruse.ScreenMeta
	Width  int
	Height int
}

func captureComputerUseScreen(screenIdx int, windowHint string, cropFocused bool) (computerUseCapture, error) {
	// While the Skydive work card is on screen, capture WITHOUT hiding it:
	// non-CAPTUREBLT GDI BitBlt excludes WS_EX_LAYERED windows and photographs
	// the app underneath the card. Hiding/showing the card on every observation
	// made the always-on-top HUD visibly blink. Only when that native path is
	// unavailable or blank do we fall back to CAPTUREBLT — and even then the
	// card stays on screen (its rectangle is masked in the image).
	if skydiveWorkCardNativeShown.Load() {
		if c, ok := captureComputerUseScreenNoLayered(screenIdx, windowHint, cropFocused); ok {
			return c, nil
		}
	}
	// Full exclusion for the transient indicators (circle/label/canvas), never
	// the work card. Not gated on skydiveBound(): effect/diff fallback captures
	// run outside a bound tool call too.
	skydiveCaptureExclusionEnter()
	defer skydiveCaptureExclusionLeave()
	c, err := captureComputerUseScreenInner(screenIdx, windowHint, cropFocused)
	if err != nil {
		return c, err
	}
	if skydiveWorkCardNativeShown.Load() {
		if masked, ok := maskWorkCardInCapture(c.PNG, c.Meta); ok {
			c.PNG = masked
		}
	}
	return c, nil
}

func captureComputerUseScreenNoLayered(screenIdx int, windowHint string, cropFocused bool) (computerUseCapture, bool) {
	if runtime.GOOS != "windows" {
		return computerUseCapture{}, false
	}
	crop, cropOK := resolveObserveWindowCrop(windowHint, cropFocused && screenIdx >= 0)
	if cropOK {
		title := strings.TrimSpace(crop.Title)
		fg := strings.TrimSpace(cuForegroundTitle())
		if title != "" && !computeruse.CropIsForeground(title, fg) {
			return computerUseCapture{}, false
		}
		if png, err := remote.NativeScreenshotRectNoLayered(crop.X, crop.Y, crop.Width, crop.Height); err == nil && png != "" && !remote.IsBlankImage(png) {
			w, h := 0, 0
			if iw, ih, ok := decodeImageSizeB64(png); ok {
				w, h = iw, ih
			}
			meta := computeruse.ScreenMeta{ScreenIndex: screenIdx, CropTitle: crop.Title}
			computeruse.ApplyDisplayGeometry(&meta, crop.X, crop.Y, crop.Width, crop.Height, w, h)
			return computerUseCapture{PNG: png, Meta: meta, Width: w, Height: h}, true
		}
	}
	png, err := captureDesktopScreenshotNoLayered(screenIdx)
	if err != nil || png == "" || remote.IsBlankImage(png) {
		return computerUseCapture{}, false
	}
	w, h := 0, 0
	if iw, ih, ok := decodeImageSizeB64(png); ok {
		w, h = iw, ih
	}
	meta := screenMetaFromCapture(screenIdx, w, h)
	if cropOK {
		if cropped, ok := cropCaptureToWindow(png, meta, crop); ok {
			return cropped, true
		}
	}
	return computerUseCapture{PNG: png, Meta: meta, Width: w, Height: h}, true
}

func captureDesktopScreenshotNoLayered(screenIndex int) (string, error) {
	if screenIndex < 0 {
		return remote.NativeScreenshotVirtualNoLayered()
	}
	displays, err := remote.EnumDisplays()
	if err == nil && screenIndex >= 0 && screenIndex < len(displays) {
		d := displays[screenIndex]
		if d.Width > 0 && d.Height > 0 {
			return remote.NativeScreenshotRectNoLayered(d.X, d.Y, d.Width, d.Height)
		}
	}
	return remote.NativeScreenshotVirtualNoLayered()
}

func captureComputerUseScreenInner(screenIdx int, windowHint string, cropFocused bool) (computerUseCapture, error) {
	crop, cropOK := resolveObserveWindowCrop(windowHint, cropFocused && screenIdx >= 0)
	if cropOK {
		// NativeScreenshotRect photographs whatever is painted at the window
		// rectangle. A background window's rectangle belongs to the app
		// covering it, and labeling those pixels with this title makes the
		// next click land on the wrong window.
		title := strings.TrimSpace(crop.Title)
		fg := strings.TrimSpace(cuForegroundTitle())
		if title != "" && !computeruse.CropIsForeground(title, fg) {
			if fg == "" {
				return computerUseCapture{}, fmt.Errorf("window %q is not in the foreground", title)
			}
			return computerUseCapture{}, fmt.Errorf("window %q is not in the foreground (now %q)", title, fg)
		}
	}
	if cropOK && runtime.GOOS == "windows" {
		if png, err := remote.NativeScreenshotRect(crop.X, crop.Y, crop.Width, crop.Height); err == nil && png != "" && !remote.IsBlankImage(png) {
			w, h := 0, 0
			if iw, ih, ok := decodeImageSizeB64(png); ok {
				w, h = iw, ih
			}
			meta := computeruse.ScreenMeta{ScreenIndex: screenIdx, CropTitle: crop.Title}
			computeruse.ApplyDisplayGeometry(&meta, crop.X, crop.Y, crop.Width, crop.Height, w, h)
			return computerUseCapture{PNG: png, Meta: meta, Width: w, Height: h}, nil
		}
	}

	png, err := captureDesktopScreenshot(screenIdx)
	if err != nil {
		return computerUseCapture{}, err
	}
	w, h := 0, 0
	if iw, ih, ok := decodeImageSizeB64(png); ok {
		w, h = iw, ih
	}
	meta := screenMetaFromCapture(screenIdx, w, h)
	if cropOK {
		if cropped, ok := cropCaptureToWindow(png, meta, crop); ok {
			return cropped, nil
		}
	}
	return computerUseCapture{PNG: png, Meta: meta, Width: w, Height: h}, nil
}

// captureComputerUseThumb captures the same foreground crop as
// captureComputerUseScreen but returns a gridW×gridH luminance grid. On
// Windows the GDI path downsamples directly, so the Skydive diff loop does not
// pay for PNG encode/decode/base64 every tick. ok is false when the crop is
// not in the foreground or the platform has no fast path; the caller falls
// back to the PNG capture.
func captureComputerUseThumb(screenIdx int, windowHint string, cropFocused bool, gridW, gridH int) (pixels []byte, meta computeruse.ScreenMeta, ok bool) {
	if gridW <= 0 || gridH <= 0 {
		return nil, computeruse.ScreenMeta{}, false
	}
	crop, cropOK := resolveObserveWindowCrop(windowHint, cropFocused && screenIdx >= 0)
	if cropOK {
		title := strings.TrimSpace(crop.Title)
		fg := strings.TrimSpace(cuForegroundTitle())
		if title != "" && !computeruse.CropIsForeground(title, fg) {
			return nil, computeruse.ScreenMeta{}, false
		}
	}
	if runtime.GOOS != "windows" {
		return nil, computeruse.ScreenMeta{}, false
	}
	if cropOK {
		if px, err := nativeScreenshotThumbRect(crop.X, crop.Y, crop.Width, crop.Height, gridW, gridH); err == nil && len(px) == gridW*gridH {
			m := computeruse.ScreenMeta{ScreenIndex: screenIdx, CropTitle: crop.Title}
			computeruse.ApplyDisplayGeometry(&m, crop.X, crop.Y, crop.Width, crop.Height, crop.Width, crop.Height)
			return px, m, true
		}
	}
	if px, w, h, err := nativeScreenshotThumbScreen(gridW, gridH); err == nil && len(px) == gridW*gridH {
		return px, screenMetaFromCapture(screenIdx, w, h), true
	}
	return nil, computeruse.ScreenMeta{}, false
}

func resolveObserveWindowCrop(windowHint string, cropFocused bool) (accessibility.WindowBounds, bool) {
	if !cropFocused {
		return accessibility.WindowBounds{}, false
	}
	hint := strings.TrimSpace(windowHint)
	var b accessibility.WindowBounds
	var ok bool
	if hint != "" {
		b, ok = accessibility.NamedWindowBounds(hint)
	}
	if !ok {
		b, ok = accessibility.ForegroundWindowBounds()
	}
	if !ok || b.Width < 64 || b.Height < 64 {
		return accessibility.WindowBounds{}, false
	}
	return expandWindowCrop(b, computerUseCropMargin), true
}

func expandWindowCrop(b accessibility.WindowBounds, margin int) accessibility.WindowBounds {
	if margin < 0 {
		margin = 0
	}
	b.X -= margin
	b.Y -= margin
	b.Width += 2 * margin
	b.Height += 2 * margin
	if b.Width < 64 {
		b.Width = 64
	}
	if b.Height < 64 {
		b.Height = 64
	}
	if b.Width > 16384 {
		b.Width = 16384
	}
	if b.Height > 16384 {
		b.Height = 16384
	}
	return b
}

func cropCaptureToWindow(png string, meta computeruse.ScreenMeta, crop accessibility.WindowBounds) (computerUseCapture, bool) {
	ix, iy := computeruse.MapScreenToCapture(meta, crop.X, crop.Y)
	iw, ih := computeruse.ScaleSize(meta, crop.Width, crop.Height)
	cropped, err := cropPNGBase64(png, ix, iy, iw, ih)
	if err != nil || cropped == "" {
		return computerUseCapture{}, false
	}
	w, h := 0, 0
	if cw, ch, ok := decodeImageSizeB64(cropped); ok {
		w, h = cw, ch
	}
	if w < 64 || h < 64 {
		return computerUseCapture{}, false
	}
	out := computeruse.ScreenMeta{ScreenIndex: meta.ScreenIndex, CropTitle: crop.Title}
	computeruse.ApplyDisplayGeometry(&out, crop.X, crop.Y, crop.Width, crop.Height, w, h)
	return computerUseCapture{PNG: cropped, Meta: out, Width: w, Height: h}, true
}

func captureDesktopScreenshotNative(screenIndex int) (string, error) {
	if screenIndex < 0 {
		return remote.NativeScreenshotVirtual()
	}
	displays, err := remote.EnumDisplays()
	if err == nil && screenIndex >= 0 && screenIndex < len(displays) {
		d := displays[screenIndex]
		if d.Width > 0 && d.Height > 0 {
			return remote.NativeScreenshotRect(d.X, d.Y, d.Width, d.Height)
		}
	}
	return remote.NativeScreenshot()
}

type computerUseSettleShot struct {
	png  string
	meta computeruse.ScreenMeta
}

var (
	computerUseSettleMu sync.Mutex
	computerUseSettle   computerUseSettleShot
)

func storeComputerUseSettle(png string, meta computeruse.ScreenMeta) {
	computerUseSettleMu.Lock()
	computerUseSettle = computerUseSettleShot{png: png, meta: meta}
	computerUseSettleMu.Unlock()
}

func clearComputerUseSettle() {
	computerUseSettleMu.Lock()
	computerUseSettle = computerUseSettleShot{}
	computerUseSettleMu.Unlock()
}

// takeComputerUseSettle returns the post-action shot only when it is the
// window just operated. Either way the shot is dropped, so a later action
// cannot reuse it. An empty crop title is not a window match: WindowTitlesMatch
// treats an empty title as unknown and would otherwise accept every window.
func takeComputerUseSettle(window string) (computerUseSettleShot, bool) {
	computerUseSettleMu.Lock()
	shot := computerUseSettle
	computerUseSettle = computerUseSettleShot{}
	computerUseSettleMu.Unlock()
	title := strings.TrimSpace(shot.meta.CropTitle)
	window = strings.TrimSpace(window)
	if shot.png == "" || title == "" || window == "" {
		return computerUseSettleShot{}, false
	}
	if !computeruse.WindowTitlesMatch(title, window) {
		return computerUseSettleShot{}, false
	}
	return shot, true
}

func captureSettleScreenshot() (string, error) {
	last := cuSession().LastObserve()
	if last != nil && last.Meta.Width > 0 && last.Meta.Height > 0 {
		x1, y1 := computeruse.MapCaptureToScreen(last.Meta, 0, 0)
		x2, y2 := computeruse.MapCaptureToScreen(last.Meta, last.Meta.Width, last.Meta.Height)
		w, h := x2-x1, y2-y1
		if w > 0 && h > 0 && runtime.GOOS == "windows" {
			if png, err := remote.NativeScreenshotRect(x1, y1, w, h); err == nil && png != "" && !remote.IsBlankImage(png) {
				storeComputerUseSettle(png, last.Meta)
				return png, nil
			}
		}
		clearComputerUseSettle()
		idx := last.Meta.ScreenIndex
		return captureDesktopScreenshot(idx)
	}
	clearComputerUseSettle()
	return captureDesktopScreenshot(0)
}

// computerUseDisplayList is the attached-monitor list a monitor fallback
// shows instead of claiming the image is the foreground window.
func computerUseDisplayList() string {
	displays, err := remote.EnumDisplays()
	if err != nil || len(displays) == 0 {
		return ""
	}
	var b strings.Builder
	n := 0
	for i, d := range displays {
		if d.Width <= 0 || d.Height <= 0 {
			continue
		}
		if n > 0 {
			b.WriteString("; ")
		}
		fmt.Fprintf(&b, "screen_index=%d %dx%d", i, d.Width, d.Height)
		n++
	}
	return b.String()
}

// computerUseStitchRefusalNote describes a refused virtual-desktop stitch.
// A later crop that has a window title is that window. A capture that fell
// back to a monitor says which screen was actually taken.
func computerUseStitchRefusalNote(w, h int, captured bool, cap computerUseCapture) string {
	if !captured {
		return fmt.Sprintf("capture: refused screen_index=-1 (%dx%d). The screenshot failed after that refusal. Pass window=<app title>.\n", w, h)
	}
	if title := strings.TrimSpace(cap.Meta.CropTitle); title != "" {
		return fmt.Sprintf("capture: refused screen_index=-1 (%dx%d). This result is the foreground window %q. Pass window=<app title> to observe a specific app.\n", w, h, title)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "capture: refused screen_index=-1 (%dx%d). The window crop failed. This result is a full monitor, not the foreground window. Captured screen_index=%d", w, h, cap.Meta.ScreenIndex)
	if cap.Width > 0 && cap.Height > 0 {
		fmt.Fprintf(&b, " (%dx%d)", cap.Width, cap.Height)
	}
	b.WriteByte('.')
	if list := computerUseDisplayList(); list != "" {
		b.WriteString(" Displays: ")
		b.WriteString(list)
		b.WriteByte('.')
	}
	b.WriteString(" Pass window=<app title>.\n")
	return b.String()
}

const computerUseWindowHungText = "the target window is not responding. Call computer_done."

var computerUseWindowHungFn func(id uint64) bool

func cuWindowHung(sess *computeruse.Session) bool {
	if sess == nil {
		return false
	}
	if sess.WindowHung() {
		return true
	}
	last := sess.LastObserve()
	if last == nil {
		return false
	}
	title := strings.TrimSpace(last.Meta.CropTitle)
	if title == "" {
		return false
	}
	var id uint64
	if computeruse.CropIsForeground(title, cuForegroundTitle()) {
		id = cuForegroundID()
	}
	if id == 0 {
		id = accessibility.NamedWindowID(title)
	}
	return cuWindowHungTarget(sess, title, id)
}

func cuWindowHungTarget(sess *computeruse.Session, title string, id uint64) bool {
	if sess == nil {
		return false
	}
	if sess.WindowHung() {
		return true
	}
	if id == 0 {
		return false
	}
	fn := computerUseWindowHungFn
	if fn == nil {
		fn = accessibility.WindowIsHung
	}
	if !fn(id) {
		return false
	}
	sess.NoteWindowHung()
	sess.InvalidateRefs()
	sess.RecordAction("window_hung", fmt.Sprintf("window=%q id=%d", title, id), false, "window not responding", false)
	log.Printf("[computer-use] target window is not responding %q id=%d", title, id)
	return true
}

func cuRequireSameWindow(sess *computeruse.Session) string {
	if cuWindowHung(sess) {
		return computerUseWindowHungText
	}
	return cuSameWindow(sess, true)
}

// cuReassertOperatedWindow runs immediately before the pointer or key is
// sent. The first check is before label reads, and a covering window can
// come back during that work. A raise note from the first check stays when
// this window is still in front.
func cuReassertOperatedWindow(sess *computeruse.Session) string {
	if cuWindowHung(sess) {
		return computerUseWindowHungText
	}
	return cuSameWindow(sess, false)
}

func cuSameWindow(sess *computeruse.Session, clearNote bool) string {
	if sess == nil {
		return ""
	}
	last := sess.LastObserve()
	if last == nil || strings.TrimSpace(last.Meta.CropTitle) == "" {
		return ""
	}
	if clearNote {
		computerUseRaisedNote = ""
	}
	fg := cuForegroundTitle()
	if computeruse.CropIsForeground(last.Meta.CropTitle, fg) {
		return ""
	}
	if skydiveBound() {
		computerUseRaisedNote = ""
		sess.InvalidateRefs()
		return fmt.Sprintf("foreground window changed (observed %q, now %q); call computer_observe again", last.Meta.CropTitle, fg)
	}
	// The app being driven is still the crop. Bring it forward and continue
	// instead of spending a turn on another observe.
	if cuRestoreOperatedApp(sess, last.Meta.CropTitle, true) {
		return ""
	}
	computerUseRaisedNote = ""
	fg = cuForegroundTitle()
	sess.InvalidateRefs()
	line := computerUseRememberExperience(computeruse.ExperienceAppID(fg), computeruse.NoteWindowChanged, false)
	msg := fmt.Sprintf("foreground window changed (observed %q, now %q); call computer_observe again", last.Meta.CropTitle, fg)
	return computerUseAppendExperience(msg, line)
}
