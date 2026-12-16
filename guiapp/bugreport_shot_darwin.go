//go:build darwin && cgo

package guiapp

/*
#cgo darwin CFLAGS: -x objective-c -Wno-deprecated-declarations
#cgo darwin LDFLAGS: -framework Cocoa

#import <Cocoa/Cocoa.h>
#import <dispatch/dispatch.h>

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
*/
import "C"

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unsafe"

	wruntime "github.com/RapidAI/CodeClaw/guiapp/wruntime"
)

// captureBugReportWindowPNG photographs the active MaClaw window before the
// report dialog opens. The capture goes through /usr/sbin/screencapture with
// the window id (-l): the window is read from its own pixels instead of a
// screen crop, so whatever covers it is not in the picture. -o keeps the
// window shadow out of the screenshot.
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
	if output, err := cmd.CombinedOutput(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("main window screenshot timed out")
		}
		if msg := strings.TrimSpace(string(output)); msg != "" {
			return nil, fmt.Errorf("main window screenshot failed: %v (%s)", err, msg)
		}
		return nil, fmt.Errorf("main window screenshot failed: %v", err)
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
