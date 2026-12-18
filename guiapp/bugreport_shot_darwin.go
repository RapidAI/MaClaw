//go:build darwin && cgo

package guiapp

/*
#cgo darwin CFLAGS: -x objective-c -Wno-deprecated-declarations
#cgo darwin LDFLAGS: -framework Cocoa -framework CoreGraphics -framework ImageIO -framework CoreFoundation

#import <Cocoa/Cocoa.h>
#import <dispatch/dispatch.h>
#import <CoreGraphics/CoreGraphics.h>
#import <ImageIO/ImageIO.h>
#import <CoreFoundation/CoreFoundation.h>
#import <stdlib.h>
#import <dlfcn.h>

// bugReportResolveWindowNumberOnMain picks the NSWindow to photograph: the
// key window (the main window or the file companion the user clicked in)
// when the app is active, otherwise the supplied main-window pointer. It
// must run on the main thread because AppKit window state is read there.
static long bugReportResolveWindowNumberOnMain(void *fallbackWindow) {
	NSWindow *win = [NSApp keyWindow];
	if (win == nil || ![win isVisible] || [win windowNumber] <= 0) {
		win = nil;
		if (fallbackWindow != NULL) {
			NSWindow *candidate = (__bridge NSWindow *)fallbackWindow;
			if (candidate != nil && [candidate isVisible] && [candidate windowNumber] > 0) {
				win = candidate;
			}
		}
	}
	return win != nil ? (long)[win windowNumber] : 0;
}

// bugReportResolveWindowNumber hops to the main queue when needed. The wait
// is bounded so a main thread that never drains its queue cannot wedge the
// binding; a call already on the main thread runs inline without waiting.
static long bugReportResolveWindowNumber(void *fallbackWindow) {
	if ([NSThread isMainThread]) {
		return bugReportResolveWindowNumberOnMain(fallbackWindow);
	}
	__block long number = 0;
	dispatch_semaphore_t sem = dispatch_semaphore_create(0);
	dispatch_async(dispatch_get_main_queue(), ^{
		number = bugReportResolveWindowNumberOnMain(fallbackWindow);
		dispatch_semaphore_signal(sem);
	});
	if (dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, 2LL * NSEC_PER_SEC)) != 0) {
		return -1;
	}
	return number;
}

// bugReportEncodeCGImagePNG encodes a CGImageRef to PNG in a malloc'd buffer.
// Caller must free the returned pointer. Returns NULL on failure.
static const void* bugReportEncodeCGImagePNG(CGImageRef image, size_t* outLen) {
    CFMutableDataRef pngData = CFDataCreateMutable(kCFAllocatorDefault, 0);
    if (!pngData) return NULL;
    CGImageDestinationRef dest = CGImageDestinationCreateWithData(pngData, CFSTR("public.png"), 1, NULL);
    if (!dest) { CFRelease(pngData); return NULL; }
    CGImageDestinationAddImage(dest, image, NULL);
    bool ok = CGImageDestinationFinalize(dest);
    CFRelease(dest);
    if (!ok) { CFRelease(pngData); return NULL; }
    CFIndex len = CFDataGetLength(pngData);
    if (len <= 0) { CFRelease(pngData); return NULL; }
    void* buf = malloc((size_t)len);
    if (!buf) { CFRelease(pngData); return NULL; }
    CFDataGetBytes(pngData, CFRangeMake(0, len), (UInt8*)buf);
    CFRelease(pngData);
    *outLen = (size_t)len;
    return buf;
}

// bugReportCaptureWindowIDPNG captures one window in-process by its
// CGWindowID. Own windows are readable without the Screen Recording TCC
// grant; the /usr/sbin/screencapture child process is not, because it sees
// the window as another process's — which is why this runs before the
// screencapture fallback. CGWindowListCreateImage is API_UNAVAILABLE in the
// macOS 15+ SDK headers but the symbol exists at runtime, so load it via
// dlsym (same trick as screenshot_capture_darwin.go).
// kCGWindowImageBoundsIgnoreFraming drops the shadow, matching -o.
// Caller must free the returned pointer. Returns NULL on failure.
static const void* bugReportCaptureWindowIDPNG(long windowNumber, size_t* outLen) {
    *outLen = 0;
    typedef CGImageRef (*bugReportCGWindowListCreateImageFn)(CGRect, uint32_t, uint32_t, uint32_t);
    bugReportCGWindowListCreateImageFn fn = (bugReportCGWindowListCreateImageFn)dlsym(RTLD_DEFAULT, "CGWindowListCreateImage");
    if (!fn) return NULL;
    CGImageRef img = fn(CGRectInfinite, kCGWindowListOptionIncludingWindow, (uint32_t)windowNumber, kCGWindowImageBoundsIgnoreFraming);
    if (!img) return NULL;
    if (CGImageGetWidth(img) == 0 || CGImageGetHeight(img) == 0) {
        CGImageRelease(img);
        return NULL;
    }
    const void* buf = bugReportEncodeCGImagePNG(img, outLen);
    CGImageRelease(img);
    return buf;
}
*/
import "C"

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	wruntime "github.com/RapidAI/CodeClaw/guiapp/wruntime"
)

// captureBugReportWindowPNG photographs the active MaClaw window before the
// report dialog opens. The window belongs to this app, so the capture ladder
// starts in-process: CGWindowListCreateImage reads own windows without the
// Screen Recording TCC grant, which a self-signed rebuild keeps losing. The
// /usr/sbin/screencapture helper (-l window id, -o no shadow) is the fallback
// for when the in-process path comes up empty; it only sees the window once
// Screen Recording is granted, so a failure there checks the grant and points
// the user at System Settings instead of the raw helper error.
func captureBugReportWindowPNG() ([]byte, error) {
	var fallback unsafe.Pointer
	if win := wruntime.MainWindow(); win != nil {
		fallback = win.NativeWindow()
	}
	windowNumber := int64(C.bugReportResolveWindowNumber(fallback))
	if windowNumber < 0 {
		return nil, fmt.Errorf("main window resolution timed out")
	}
	if windowNumber == 0 {
		return nil, fmt.Errorf("main window is not visible")
	}

	if data := bugReportCaptureWindowIDPNG(windowNumber); len(data) > 0 {
		return data, nil
	}
	log.Printf("[bug-report] in-process window capture failed; falling back to screencapture (window %d)", windowNumber)

	tmpFile, err := os.CreateTemp("", "maclaw-bugreport-*.png")
	if err != nil {
		return nil, fmt.Errorf("prepare main window screenshot: %w", err)
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	_ = os.Remove(tmpPath)
	defer os.Remove(tmpPath)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/sbin/screencapture", "-x", "-o", "-l", strconv.FormatInt(windowNumber, 10), tmpPath)
	// Bound the wait if the helper leaves a child holding the output pipe.
	cmd.WaitDelay = 2 * time.Second
	output, runErr := cmd.CombinedOutput()
	if runErr != nil {
		detail := runErr.Error()
		if ctx.Err() == context.DeadlineExceeded {
			detail = "timed out"
		} else if msg := strings.TrimSpace(string(output)); msg != "" {
			detail = fmt.Sprintf("%s (%s)", runErr, msg)
		}
		hasPerm := HasScreenRecordingPermission()
		if !hasPerm {
			bugReportScreenRecordingPromptOnce.Do(RequestScreenRecordingPermission)
		}
		return nil, fmt.Errorf("%s", bugReportCaptureFailureMessage(hasPerm, detail))
	}
	data, err := os.ReadFile(tmpPath)
	if err != nil {
		return nil, fmt.Errorf("read main window screenshot: %w", err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("main window screenshot is empty")
	}
	return data, nil
}

// bugReportCaptureWindowIDPNG photographs one window in-process by its
// CGWindowID and returns the PNG bytes. Empty on failure; the caller then
// falls back to the screencapture helper.
func bugReportCaptureWindowIDPNG(windowNumber int64) []byte {
	var outLen C.size_t
	ptr := C.bugReportCaptureWindowIDPNG(C.long(windowNumber), &outLen)
	if ptr == nil {
		return nil
	}
	data := C.GoBytes(unsafe.Pointer(ptr), C.int(outLen))
	C.free(unsafe.Pointer(ptr))
	return data
}

// bugReportScreenRecordingPromptOnce shows the system Screen Recording
// prompt at most once per process, so a failing capture guides the user
// instead of repeating the same dead end.
var bugReportScreenRecordingPromptOnce sync.Once
