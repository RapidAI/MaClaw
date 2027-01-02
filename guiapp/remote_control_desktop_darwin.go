//go:build darwin && cgo

package guiapp

/*
#cgo darwin CFLAGS: -DDARWIN -Wno-deprecated-declarations -Wno-unguarded-availability-new
#cgo darwin LDFLAGS: -framework CoreGraphics -framework ImageIO -framework CoreFoundation

#include <CoreGraphics/CoreGraphics.h>
#include <ImageIO/ImageIO.h>
#include <CoreFoundation/CoreFoundation.h>
#include <stdlib.h>
#include <dlfcn.h>

typedef CGImageRef (*rcCGWindowListCreateImageFn)(CGRect, uint32_t, uint32_t, uint32_t);

typedef struct {
    uint32_t displayID;
    int32_t  x;
    int32_t  y;
    int32_t  width;
    int32_t  height;
    int32_t  primary;
} rcMacMonitor;

static int rcMacEnumMonitors(rcMacMonitor* out, int maxCount) {
    if (!out || maxCount <= 0) return 0;
    CGDirectDisplayID ids[16];
    uint32_t count = 0;
    if (CGGetOnlineDisplayList(16, ids, &count) != kCGErrorSuccess || count == 0) {
        return 0;
    }
    CGDirectDisplayID mainID = CGMainDisplayID();
    int n = 0;
    for (uint32_t i = 0; i < count && n < maxCount; i++) {
        CGRect b = CGDisplayBounds(ids[i]);
        if (b.size.width <= 0 || b.size.height <= 0) continue;
        out[n].displayID = ids[i];
        out[n].x = (int32_t)b.origin.x;
        out[n].y = (int32_t)b.origin.y;
        out[n].width = (int32_t)b.size.width;
        out[n].height = (int32_t)b.size.height;
        out[n].primary = (ids[i] == mainID) ? 1 : 0;
        n++;
    }
    return n;
}

static void* rcMacCaptureDisplayRGBA(uint32_t displayID, int* outW, int* outH) {
    *outW = 0;
    *outH = 0;
    rcCGWindowListCreateImageFn fn = (rcCGWindowListCreateImageFn)dlsym(RTLD_DEFAULT, "CGWindowListCreateImage");
    if (!fn) return NULL;
    CGDirectDisplayID target = displayID ? (CGDirectDisplayID)displayID : CGMainDisplayID();
    CGRect bounds = CGDisplayBounds(target);
    if (bounds.size.width <= 0 || bounds.size.height <= 0) return NULL;

    CGImageRef img = fn(bounds, kCGWindowListOptionOnScreenOnly, kCGNullWindowID, kCGWindowImageDefault);
    if (!img) return NULL;
    size_t w = CGImageGetWidth(img);
    size_t h = CGImageGetHeight(img);
    if (w == 0 || h == 0) {
        CGImageRelease(img);
        return NULL;
    }
    size_t bytes = w * h * 4;
    void* buf = malloc(bytes);
    if (!buf) {
        CGImageRelease(img);
        return NULL;
    }
    CGColorSpaceRef cs = CGColorSpaceCreateDeviceRGB();
    CGContextRef ctx = CGBitmapContextCreate(
        buf, w, h, 8, w * 4, cs,
        kCGImageAlphaPremultipliedLast | kCGBitmapByteOrder32Big
    );
    CGColorSpaceRelease(cs);
    if (!ctx) {
        free(buf);
        CGImageRelease(img);
        return NULL;
    }
    CGContextDrawImage(ctx, CGRectMake(0, 0, (CGFloat)w, (CGFloat)h), img);
    CGContextRelease(ctx);
    CGImageRelease(img);
    *outW = (int)w;
    *outH = (int)h;
    return buf;
}

static void rcMacPostMouse(int evType, double x, double y, int button, int clickCount, uint64_t flags) {
    CGPoint pt = CGPointMake(x, y);
    CGEventRef ev = CGEventCreateMouseEvent(NULL, (CGEventType)evType, pt, (CGMouseButton)button);
    if (!ev) return;
    if (clickCount > 1) {
        CGEventSetIntegerValueField(ev, kCGMouseEventClickState, clickCount);
    }
    if (flags != 0) {
        CGEventSetFlags(ev, (CGEventFlags)flags);
    }
    CGEventPost(kCGHIDEventTap, ev);
    CFRelease(ev);
}

static void rcMacPostScroll(int32_t deltaY) {
    CGEventRef ev = CGEventCreateScrollWheelEvent(NULL, kCGScrollEventUnitPixel, 1, deltaY);
    if (!ev) return;
    CGEventPost(kCGHIDEventTap, ev);
    CFRelease(ev);
}

static void rcMacPostKey(uint16_t keyCode, int keyDown, uint64_t flags) {
    CGEventRef ev = CGEventCreateKeyboardEvent(NULL, (CGKeyCode)keyCode, keyDown != 0);
    if (!ev) return;
    if (flags != 0) {
        CGEventSetFlags(ev, (CGEventFlags)flags);
    }
    CGEventPost(kCGHIDEventTap, ev);
    CFRelease(ev);
}

static void rcMacPostUnicode(const uint16_t* units, int count) {
    if (!units || count <= 0) return;
    CGEventRef down = CGEventCreateKeyboardEvent(NULL, 0, true);
    if (down) {
        CGEventKeyboardSetUnicodeString(down, (UniCharCount)count, (const UniChar*)units);
        CGEventPost(kCGHIDEventTap, down);
        CFRelease(down);
    }
    CGEventRef up = CGEventCreateKeyboardEvent(NULL, 0, false);
    if (up) {
        CGEventKeyboardSetUnicodeString(up, (UniCharCount)count, (const UniChar*)units);
        CGEventPost(kCGHIDEventTap, up);
        CFRelease(up);
    }
}
*/
import "C"

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
	"github.com/RapidAI/CodeClaw/rdpd"
	xdraw "golang.org/x/image/draw"
)

var (
	rcDarwinTileDiffer = rdpd.NewTileDiffer(rdpd.DefaultTileSize)
	rcDarwinHeldButton atomic.Int32  // -1 = none, 0 = left, 1 = right, 2 = middle
	rcDarwinHeldAt     atomic.Int64  // UnixNano of last mouse down/drag
	rcDarwinModFlags   atomic.Uint64 // CGEventFlags bitmask for active modifiers
	rcDarwinModAt      atomic.Int64  // UnixNano of last modifier keydown
	rcDarwinMonCacheMu sync.Mutex
	rcDarwinMonCache   []darwinMonitorEntry
	rcDarwinMonCacheAt time.Time
)

func init() {
	rcDarwinHeldButton.Store(-1)
}

type darwinMonitorEntry struct {
	mon       mrdp.Monitor
	cgID      uint32
	screenIdx int // 1-based index for `screencapture -D`
}

func enumDarwinMonitorEntries() []darwinMonitorEntry {
	now := time.Now()
	rcDarwinMonCacheMu.Lock()
	if len(rcDarwinMonCache) > 0 && now.Sub(rcDarwinMonCacheAt) < time.Second {
		cp := make([]darwinMonitorEntry, len(rcDarwinMonCache))
		copy(cp, rcDarwinMonCache)
		rcDarwinMonCacheMu.Unlock()
		return cp
	}
	rcDarwinMonCacheMu.Unlock()

	var raw [16]C.rcMacMonitor
	n := int(C.rcMacEnumMonitors(&raw[0], 16))
	if n <= 0 {
		return nil
	}
	entries := make([]darwinMonitorEntry, 0, n)
	for i := 0; i < n; i++ {
		entries = append(entries, darwinMonitorEntry{
			mon: mrdp.Monitor{
				Name:        fmt.Sprintf("DISPLAY%d", i+1),
				X:           int(raw[i].x),
				Y:           int(raw[i].y),
				Width:       int(raw[i].width),
				Height:      int(raw[i].height),
				ScaleFactor: 1.0,
				Primary:     raw[i].primary != 0,
			},
			cgID:      uint32(raw[i].displayID),
			screenIdx: i + 1,
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].mon.Primary != entries[j].mon.Primary {
			return entries[i].mon.Primary
		}
		if entries[i].mon.X != entries[j].mon.X {
			return entries[i].mon.X < entries[j].mon.X
		}
		return entries[i].mon.Y < entries[j].mon.Y
	})
	for i := range entries {
		entries[i].mon.ID = strconv.Itoa(i)
	}
	rcDarwinMonCacheMu.Lock()
	rcDarwinMonCache = make([]darwinMonitorEntry, len(entries))
	copy(rcDarwinMonCache, entries)
	rcDarwinMonCacheAt = now
	rcDarwinMonCacheMu.Unlock()
	return entries
}

func enumLocalMonitors() []mrdp.Monitor {
	entries := enumDarwinMonitorEntries()
	out := make([]mrdp.Monitor, len(entries))
	for i, e := range entries {
		out[i] = e.mon
	}
	return out
}

func resolveDarwinMonitor(displayID string) (darwinMonitorEntry, bool) {
	entries := enumDarwinMonitorEntries()
	if len(entries) == 0 {
		return darwinMonitorEntry{}, false
	}
	id := strings.TrimSpace(displayID)
	if id == "" || strings.EqualFold(id, "primary") {
		return entries[0], true
	}
	for _, e := range entries {
		if strings.EqualFold(e.mon.ID, id) || strings.EqualFold(e.mon.Name, id) {
			return e, true
		}
	}
	return entries[0], true
}

func captureDarwinDisplayRGBA(displayID string, maxWidth int) (*image.RGBA, int, int, string, error) {
	entry, hasEntry := resolveDarwinMonitor(displayID)
	var cgID uint32
	screenIdx := 1
	resolvedID := "0"
	if hasEntry {
		cgID = entry.cgID
		screenIdx = entry.screenIdx
		resolvedID = entry.mon.ID
	}

	var cw, ch C.int
	ptr := C.rcMacCaptureDisplayRGBA(C.uint32_t(cgID), &cw, &ch)
	var full *image.RGBA
	if ptr != nil && cw > 0 && ch > 0 {
		w, h := int(cw), int(ch)
		raw := C.GoBytes(ptr, C.int(w*h*4))
		C.free(ptr)
		full = &image.RGBA{Pix: raw, Stride: w * 4, Rect: image.Rect(0, 0, w, h)}
	} else {
		if ptr != nil {
			C.free(ptr)
		}
		// Fallback for macOS 15+ where CGWindowListCreateImage may return NULL:
		// use Apple's built-in screencapture CLI (-x silent, -D display index)
		// with a bounded timeout so a TCC permission prompt never stalls guiapp.
		tmp, err := os.CreateTemp("", "maclaw-rc-*.png")
		if err != nil {
			return nil, 0, 0, resolvedID, fmt.Errorf("macOS 截屏失败（请检查系统设置→隐私与安全性→屏幕录制权限）: %w", err)
		}
		tmpPath := tmp.Name()
		_ = tmp.Close()
		defer os.Remove(tmpPath)

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/usr/sbin/screencapture", "-x", "-D", strconv.Itoa(screenIdx), "-t", "png", tmpPath)
		if out, err := cmd.CombinedOutput(); err != nil {
			return nil, 0, 0, resolvedID, fmt.Errorf("macOS screencapture 失败（请授予屏幕录制权限）: %v (%s)", err, strings.TrimSpace(string(out)))
		}
		rawPNG, err := os.ReadFile(tmpPath)
		if err != nil {
			return nil, 0, 0, resolvedID, err
		}
		dec, err := png.Decode(bytes.NewReader(rawPNG))
		if err != nil {
			return nil, 0, 0, resolvedID, err
		}
		b := dec.Bounds()
		if r, ok := dec.(*image.RGBA); ok && b.Min == (image.Point{}) {
			full = r
		} else {
			full = image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
			draw.Draw(full, full.Bounds(), dec, b.Min, draw.Src)
		}
	}

	srcW, srcH := full.Bounds().Dx(), full.Bounds().Dy()
	if maxWidth <= 0 || srcW <= maxWidth {
		return full, srcW, srcH, resolvedID, nil
	}
	dstW := maxWidth
	dstH := int(math.Round(float64(srcH) * float64(maxWidth) / float64(srcW)))
	if dstH < 1 {
		dstH = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), full, full.Bounds(), draw.Src, nil)
	return dst, srcW, srcH, resolvedID, nil
}

func captureDesktopFrameROICrop(req desktopFrameRequest, _ bool) (desktopFrameResult, error) {
	img, srcW, srcH, did, err := captureDarwinDisplayRGBA(req.DisplayID, 0)
	if err != nil {
		return desktopFrameResult{}, err
	}
	res, err := cropAndEncodeDesktopImage(img, srcW, srcH, req)
	if err == nil {
		res.DisplayID = did
	}
	return res, err
}

func captureDesktopFrameJPEG(maxWidth, quality int, _ bool, displayID string) (desktopFrameResult, error) {
	img, srcW, srcH, did, err := captureDarwinDisplayRGBA(displayID, maxWidth)
	if err != nil {
		return desktopFrameResult{}, err
	}
	b := img.Bounds()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return desktopFrameResult{}, fmt.Errorf("jpeg encode: %w", err)
	}
	return desktopFrameResult{
		JPEGBase64: base64.StdEncoding.EncodeToString(buf.Bytes()),
		Width:      b.Dx(),
		Height:     b.Dy(),
		SrcWidth:   srcW,
		SrcHeight:  srcH,
		MIME:       "image/jpeg",
		DisplayID:  did,
	}, nil
}

func captureDesktopTileFrame(maxWidth, quality int, forceFull, _ bool) (any, error) {
	img, _, _, _, err := captureDarwinDisplayRGBA("", maxWidth)
	if err != nil {
		return nil, err
	}
	return rcDarwinTileDiffer.Diff(img, quality, forceFull), nil
}

func darwinModifierMaskForKeyCode(kc uint16) uint64 {
	const (
		cgFlagShift     = 0x00020000
		cgFlagControl   = 0x00040000
		cgFlagAlternate = 0x00080000
		cgFlagCommand   = 0x00100000
	)
	switch kc {
	case 0x38, 0x3C: // ShiftLeft, ShiftRight
		return cgFlagShift
	case 0x3B, 0x3E: // ControlLeft, ControlRight
		return cgFlagControl
	case 0x3A, 0x3D: // AltLeft, AltRight
		return cgFlagAlternate
	case 0x37, 0x36: // MetaLeft, MetaRight
		return cgFlagCommand
	default:
		return 0
	}
}

func activeDarwinModFlags() uint64 {
	flags := rcDarwinModFlags.Load()
	if flags == 0 {
		return 0
	}
	// Auto-expire stuck modifiers if a keyup packet was dropped >15s ago.
	if last := rcDarwinModAt.Load(); last > 0 && time.Since(time.Unix(0, last)) > 15*time.Second {
		rcDarwinModFlags.Store(0)
		return 0
	}
	return flags
}

func updateDarwinModFlags(mask uint64, down bool) uint64 {
	if mask == 0 {
		return activeDarwinModFlags()
	}
	if down {
		rcDarwinModAt.Store(time.Now().UnixNano())
	}
	for {
		cur := rcDarwinModFlags.Load()
		var next uint64
		if down {
			next = cur | mask
		} else {
			next = cur &^ mask
		}
		if rcDarwinModFlags.CompareAndSwap(cur, next) {
			return next
		}
	}
}

func applyRemoteDesktopInput(ev desktopInputEvent) error {
	kind := strings.ToLower(strings.TrimSpace(ev.Kind))
	entry, hasEntry := resolveDarwinMonitor(ev.DisplayID)
	nx := clampNormCoord(ev.X)
	ny := clampNormCoord(ev.Y)
	px, py := nx*1440, ny*900
	if hasEntry && entry.mon.Width > 0 && entry.mon.Height > 0 {
		px = float64(entry.mon.X) + nx*float64(entry.mon.Width-1)
		py = float64(entry.mon.Y) + ny*float64(entry.mon.Height-1)
	}

	const (
		cgEventLeftMouseDown     = 1
		cgEventLeftMouseUp       = 2
		cgEventRightMouseDown    = 3
		cgEventRightMouseUp      = 4
		cgEventMouseMoved        = 5
		cgEventLeftMouseDragged  = 6
		cgEventRightMouseDragged = 7
		cgEventOtherMouseDown    = 25
		cgEventOtherMouseUp      = 26
		cgEventOtherMouseDragged = 27
	)
	btnCode := 0
	downType, upType := cgEventLeftMouseDown, cgEventLeftMouseUp
	switch strings.ToLower(strings.TrimSpace(ev.Button)) {
	case "right":
		btnCode = 1
		downType, upType = cgEventRightMouseDown, cgEventRightMouseUp
	case "middle":
		btnCode = 2
		downType, upType = cgEventOtherMouseDown, cgEventOtherMouseUp
	}
	flags := C.uint64_t(activeDarwinModFlags())

	switch kind {
	case "move":
		evType := cgEventMouseMoved
		moveBtn := 0
		held := rcDarwinHeldButton.Load()
		if held >= 0 {
			if last := rcDarwinHeldAt.Load(); last > 0 && time.Since(time.Unix(0, last)) > 30*time.Second {
				rcDarwinHeldButton.Store(-1)
				held = -1
			} else {
				rcDarwinHeldAt.Store(time.Now().UnixNano())
			}
		}
		switch held {
		case 0:
			evType = cgEventLeftMouseDragged
			moveBtn = 0
		case 1:
			evType = cgEventRightMouseDragged
			moveBtn = 1
		case 2:
			evType = cgEventOtherMouseDragged
			moveBtn = 2
		}
		C.rcMacPostMouse(C.int(evType), C.double(px), C.double(py), C.int(moveBtn), 1, flags)
	case "down":
		rcDarwinHeldButton.Store(int32(btnCode))
		rcDarwinHeldAt.Store(time.Now().UnixNano())
		C.rcMacPostMouse(C.int(downType), C.double(px), C.double(py), C.int(btnCode), 1, flags)
	case "up":
		rcDarwinHeldButton.Store(-1)
		C.rcMacPostMouse(C.int(upType), C.double(px), C.double(py), C.int(btnCode), 1, flags)
	case "click":
		rcDarwinHeldButton.Store(-1)
		C.rcMacPostMouse(C.int(downType), C.double(px), C.double(py), C.int(btnCode), 1, flags)
		C.rcMacPostMouse(C.int(upType), C.double(px), C.double(py), C.int(btnCode), 1, flags)
	case "dblclick":
		rcDarwinHeldButton.Store(-1)
		C.rcMacPostMouse(C.int(downType), C.double(px), C.double(py), C.int(btnCode), 1, flags)
		C.rcMacPostMouse(C.int(upType), C.double(px), C.double(py), C.int(btnCode), 1, flags)
		C.rcMacPostMouse(C.int(downType), C.double(px), C.double(py), C.int(btnCode), 2, flags)
		C.rcMacPostMouse(C.int(upType), C.double(px), C.double(py), C.int(btnCode), 2, flags)
	case "wheel":
		if math.IsNaN(ev.DeltaY) || math.IsInf(ev.DeltaY, 0) {
			return nil
		}
		delta := int32(-math.Round(ev.DeltaY))
		if delta != 0 {
			if ev.X > 0 || ev.Y > 0 {
				C.rcMacPostMouse(cgEventMouseMoved, C.double(px), C.double(py), 0, 1, flags)
			}
			C.rcMacPostScroll(C.int32_t(delta))
		}
	case "keydown", "keyup":
		kc, ok := mapCodeToMacKeyCode(ev.Code, ev.Key)
		if !ok {
			return nil
		}
		isDown := kind == "keydown"
		curFlags := updateDarwinModFlags(darwinModifierMaskForKeyCode(kc), isDown)
		downInt := 0
		if isDown {
			downInt = 1
		}
		C.rcMacPostKey(C.uint16_t(kc), C.int(downInt), C.uint64_t(curFlags))
	case "text":
		text := rcTruncateInputRunes(ev.Text, 4096)
		if text == "" {
			return nil
		}
		u16 := utf16.Encode([]rune(text))
		for _, chunk := range chunkUTF16ForCGEvent(u16, 16) {
			C.rcMacPostUnicode((*C.uint16_t)(unsafe.Pointer(&chunk[0])), C.int(len(chunk)))
		}
	default:
		return errors.New("unsupported desktop input kind")
	}
	return nil
}

func captureDesktopAudioChunk() desktopAudioResult {
	return desktopAudioResult{MIME: "audio/wav"}
}

var macKeyCodeTable = map[string]uint16{
	"KeyA": 0x00, "KeyS": 0x01, "KeyD": 0x02, "KeyF": 0x03, "KeyH": 0x04, "KeyG": 0x05,
	"KeyZ": 0x06, "KeyX": 0x07, "KeyC": 0x08, "KeyV": 0x09, "KeyB": 0x0B, "KeyQ": 0x0C,
	"KeyW": 0x0D, "KeyE": 0x0E, "KeyR": 0x0F, "KeyY": 0x10, "KeyT": 0x11,
	"Digit1": 0x12, "Digit2": 0x13, "Digit3": 0x14, "Digit4": 0x15, "Digit6": 0x16,
	"Digit5": 0x17, "Equal": 0x18, "Digit9": 0x19, "Digit7": 0x1A, "Minus": 0x1B,
	"Digit8": 0x1C, "Digit0": 0x1D, "BracketRight": 0x1E, "KeyO": 0x1F, "KeyU": 0x20,
	"BracketLeft": 0x21, "KeyI": 0x22, "KeyP": 0x23, "Enter": 0x24, "KeyL": 0x25,
	"KeyJ": 0x26, "Quote": 0x27, "KeyK": 0x28, "Semicolon": 0x29, "Backslash": 0x2A,
	"Comma": 0x2B, "Slash": 0x2C, "KeyN": 0x2D, "KeyM": 0x2E, "Period": 0x2F,
	"Tab": 0x30, "Space": 0x31, "Backquote": 0x32, "Backspace": 0x33, "Escape": 0x35,
	"MetaLeft": 0x37, "MetaRight": 0x36, "ShiftLeft": 0x38, "CapsLock": 0x39,
	"AltLeft": 0x3A, "ControlLeft": 0x3B, "ShiftRight": 0x3C, "AltRight": 0x3D, "ControlRight": 0x3E,
	"Delete": 0x75, "Home": 0x73, "End": 0x77, "PageUp": 0x74, "PageDown": 0x79,
	"ArrowLeft": 0x7B, "ArrowRight": 0x7C, "ArrowDown": 0x7D, "ArrowUp": 0x7E,
	"F1": 0x7A, "F2": 0x78, "F3": 0x63, "F4": 0x76, "F5": 0x60, "F6": 0x61,
	"F7": 0x62, "F8": 0x64, "F9": 0x65, "F10": 0x6D, "F11": 0x67, "F12": 0x6F,
}

func mapCodeToMacKeyCode(code, key string) (uint16, bool) {
	if kc, ok := macKeyCodeTable[strings.TrimSpace(code)]; ok {
		return kc, true
	}
	if kc, ok := macKeyCodeTable[strings.TrimSpace(key)]; ok {
		return kc, true
	}
	return 0, false
}
