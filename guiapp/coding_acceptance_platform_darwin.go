//go:build darwin && cgo

package guiapp

/*
#cgo CFLAGS: -x objective-c -Wno-deprecated-declarations
#cgo LDFLAGS: -framework Cocoa -framework CoreGraphics -framework ApplicationServices -framework Carbon

#import <Cocoa/Cocoa.h>
#import <ApplicationServices/ApplicationServices.h>
#include <libproc.h>
#include <dlfcn.h>
#include <string.h>
#include <stdint.h>
#include <stdlib.h>

// kCGWindowBounds and CGEvent locations both use the top-left of the main
// display. A click uses the rectangle from that list without flipping Y.
// CGEventPostToPid is resolved at runtime. A missing symbol does not fall
// back to CGEventPost or the HID event tap.

typedef unsigned char maclawAcceptBool;
extern maclawAcceptBool IsSecureEventInputEnabled(void) __attribute__((weak_import));

typedef void (*maclawAcceptPostFn)(pid_t, CGEventRef);
typedef AXError (*maclawAcceptGetWinFn)(AXUIElementRef, CGWindowID *);

typedef struct maclawAcceptWin {
	unsigned long long id;
	int pid;
	int area;
	int frame;
	int left;
	int top;
	int right;
	int bottom;
	char title[512];
	char className[256];
} maclawAcceptWin;

typedef struct maclawAcceptList {
	int count;
	int secure;
	int screenW;
	int screenH;
	char image[4096];
	maclawAcceptWin wins[16];
} maclawAcceptList;

typedef struct maclawAcceptControls {
	int password;
	int hung;
	int labelCount;
	char focused[512];
	char role[128];
	char labels[6144];
} maclawAcceptControls;

static maclawAcceptPostFn maclawAcceptPoster(void) {
	return (maclawAcceptPostFn)dlsym(RTLD_DEFAULT, "CGEventPostToPid");
}

int maclawAcceptSecure(void) {
	if (IsSecureEventInputEnabled == NULL) {
		return 0;
	}
	return IsSecureEventInputEnabled() ? 1 : 0;
}

static void maclawAcceptImage(int pid, char *buf, int cap) {
	if (buf == NULL || cap <= 0) {
		return;
	}
	buf[0] = 0;
	if (pid <= 0) {
		return;
	}
	if (proc_pidpath(pid, buf, (uint32_t)cap) <= 0) {
		buf[0] = 0;
	}
}

void maclawAcceptCopyImage(int pid, char *buf, int cap) {
	maclawAcceptImage(pid, buf, cap);
}

static int maclawAcceptReadInt(CFDictionaryRef info, CFStringRef key, int *out) {
	CFTypeRef raw = CFDictionaryGetValue(info, key);
	if (raw == NULL || CFGetTypeID(raw) != CFNumberGetTypeID()) {
		return 0;
	}
	return CFNumberGetValue((CFNumberRef)raw, kCFNumberIntType, out) ? 1 : 0;
}

static void maclawAcceptCopyString(CFTypeRef raw, char *buf, int cap) {
	if (buf == NULL || cap <= 0) {
		return;
	}
	buf[0] = 0;
	if (raw == NULL || CFGetTypeID(raw) != CFStringGetTypeID()) {
		return;
	}
	CFStringGetCString((CFStringRef)raw, buf, cap, kCFStringEncodingUTF8);
}

// maclawAcceptArea is width times height, saturated so a broken rectangle
// cannot wrap into a tiny or negative area and lose the rank.
static int maclawAcceptArea(int width, int height) {
	long long area;
	if (width <= 0 || height <= 0) {
		return 0;
	}
	area = (long long)width * (long long)height;
	if (area > 2147483647LL) {
		return 2147483647;
	}
	return (int)area;
}

// maclawAcceptFill reads one on-screen window. An empty kCGWindowName is
// still a window. layer 0 is a normal window. Any other layer is stored
// with frame cleared; a large elevated window can still be selected.
static int maclawAcceptFill(CFDictionaryRef info, maclawAcceptWin *win) {
	int pid = 0;
	int wid = 0;
	int layer = 0;
	CFDictionaryRef bounds;
	CGRect rect;
	int width;
	int height;
	if (win == NULL || info == NULL || CFGetTypeID(info) != CFDictionaryGetTypeID()) {
		return 0;
	}
	memset(win, 0, sizeof(*win));
	if (!maclawAcceptReadInt(info, kCGWindowOwnerPID, &pid) || pid <= 0) {
		return 0;
	}
	if (!maclawAcceptReadInt(info, kCGWindowNumber, &wid) || wid <= 0) {
		return 0;
	}
	bounds = (CFDictionaryRef)CFDictionaryGetValue(info, kCGWindowBounds);
	if (bounds == NULL || CFGetTypeID(bounds) != CFDictionaryGetTypeID()) {
		return 0;
	}
	rect = CGRectZero;
	if (!CGRectMakeWithDictionaryRepresentation(bounds, &rect)) {
		return 0;
	}
	width = (int)rect.size.width;
	height = (int)rect.size.height;
	if (width <= 0 || height <= 0) {
		return 0;
	}
	maclawAcceptReadInt(info, kCGWindowLayer, &layer);
	win->id = (unsigned long long)wid;
	win->pid = pid;
	win->area = maclawAcceptArea(width, height);
	win->frame = layer == 0 ? 1 : 0;
	win->left = (int)rect.origin.x;
	win->top = (int)rect.origin.y;
	win->right = win->left + width;
	win->bottom = win->top + height;
	maclawAcceptCopyString(CFDictionaryGetValue(info, kCGWindowName), win->title, (int)sizeof(win->title));
	maclawAcceptCopyString(CFDictionaryGetValue(info, kCGWindowOwnerName), win->className, (int)sizeof(win->className));
	return 1;
}

static CFArrayRef maclawAcceptWindowList(void) {
	return CGWindowListCopyWindowInfo(
		kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements,
		kCGNullWindowID);
}

int maclawAcceptTrusted(void) {
	return AXIsProcessTrusted() ? 1 : 0;
}

// maclawAcceptCollect walks every on-screen window of one process, front
// to back. *owned is a malloc'd array the caller frees. A window smaller
// than 32×32 does not take one of the 256 slots and does not stop the
// walk, so an overlay in front cannot hide a later main window. The first
// larger window drops that small prefix. At most 256 larger windows are
// stored; when every window is small, at most 256 of those are returned
// and acceptanceForeignRememberWindow keeps the ones the ranker prefers.
// out receives the screen, the secure-input flag, the image, and the
// count. The 16-slot wins array is for the foreground candidate list.
int maclawAcceptCollect(maclawAcceptList *out, maclawAcceptWin **owned, int pid) {
	CFArrayRef list;
	CFIndex n;
	CFIndex i;
	CGDirectDisplayID display;
	maclawAcceptWin *buf;
	int count;
	const int cap = 256;
	if (owned != NULL) {
		*owned = NULL;
	}
	if (out == NULL || owned == NULL) {
		return 0;
	}
	memset(out, 0, sizeof(*out));
	if (pid <= 0) {
		return 0;
	}
	out->secure = maclawAcceptSecure();
	display = CGMainDisplayID();
	out->screenW = (int)CGDisplayPixelsWide(display);
	out->screenH = (int)CGDisplayPixelsHigh(display);
	maclawAcceptImage(pid, out->image, (int)sizeof(out->image));
	list = maclawAcceptWindowList();
	if (list == NULL) {
		return 0;
	}
	buf = (maclawAcceptWin *)malloc((size_t)cap * sizeof(*buf));
	if (buf == NULL) {
		CFRelease(list);
		return 0;
	}
	count = 0;
	n = CFArrayGetCount(list);
	for (i = 0; i < n; i++) {
		maclawAcceptWin win;
		int sizable = 0;
		CFDictionaryRef info = (CFDictionaryRef)CFArrayGetValueAtIndex(list, i);
		if (!maclawAcceptFill(info, &win) || win.pid != pid) {
			continue;
		}
		if (win.area >= 32 * 32) {
			sizable = 1;
		}
		if (!sizable) {
			if (count > 0 && buf[0].area >= 32 * 32) {
				continue;
			}
			if (count >= cap) {
				continue;
			}
			buf[count++] = win;
			continue;
		}
		if (count > 0 && buf[0].area < 32 * 32) {
			count = 0;
		}
		if (count >= cap) {
			continue;
		}
		buf[count++] = win;
	}
	CFRelease(list);
	if (count == 0) {
		free(buf);
		return 0;
	}
	*owned = buf;
	out->count = count;
	return count;
}

// maclawAcceptFrontCandidates copies on-screen windows front to back.
// A window smaller than 32×32 (acceptanceForegroundMinArea) does not take
// one of the 16 slots. The scan continues until 16 sizable windows are
// stored. When none exist, one tiny layer-0 window is kept. This function
// does not pick.
int maclawAcceptFrontCandidates(maclawAcceptList *out) {
	CFArrayRef list;
	CFIndex n;
	CFIndex i;
	CGDirectDisplayID display;
	maclawAcceptWin tiny;
	int haveTiny;
	if (out == NULL) {
		return 0;
	}
	memset(out, 0, sizeof(*out));
	display = CGMainDisplayID();
	out->screenW = (int)CGDisplayPixelsWide(display);
	out->screenH = (int)CGDisplayPixelsHigh(display);
	list = maclawAcceptWindowList();
	if (list == NULL) {
		return 0;
	}
	haveTiny = 0;
	memset(&tiny, 0, sizeof(tiny));
	n = CFArrayGetCount(list);
	for (i = 0; i < n && out->count < 16; i++) {
		maclawAcceptWin win;
		CFDictionaryRef info = (CFDictionaryRef)CFArrayGetValueAtIndex(list, i);
		if (!maclawAcceptFill(info, &win)) {
			continue;
		}
		if (win.area < 32 * 32) {
			if (!haveTiny && win.frame) {
				tiny = win;
				haveTiny = 1;
			}
			continue;
		}
		out->wins[out->count++] = win;
	}
	if (out->count == 0 && haveTiny) {
		out->wins[0] = tiny;
		out->count = 1;
	}
	CFRelease(list);
	return out->count;
}

int maclawAcceptWindow(unsigned long long wid, maclawAcceptWin *out) {
	CFArrayRef list;
	CFIndex n;
	CFIndex i;
	int found = 0;
	if (out == NULL || wid == 0) {
		return 0;
	}
	memset(out, 0, sizeof(*out));
	list = maclawAcceptWindowList();
	if (list == NULL) {
		return 0;
	}
	n = CFArrayGetCount(list);
	for (i = 0; i < n; i++) {
		maclawAcceptWin win;
		CFDictionaryRef info = (CFDictionaryRef)CFArrayGetValueAtIndex(list, i);
		if (!maclawAcceptFill(info, &win) || win.id != wid) {
			continue;
		}
		*out = win;
		found = 1;
		break;
	}
	CFRelease(list);
	return found;
}

// maclawAcceptAnswers is the pump probe. kAXErrorCannotComplete means the
// process did not answer. Any other AX result means it did, including a
// missing attribute. A window that never answers is not driven.
int maclawAcceptAnswers(int pid) {
	AXUIElementRef ax;
	CFTypeRef value = NULL;
	AXError err;
	if (pid <= 0) {
		return 0;
	}
	ax = AXUIElementCreateApplication((pid_t)pid);
	if (ax == NULL) {
		return 0;
	}
	AXUIElementSetMessagingTimeout(ax, 0.5f);
	err = AXUIElementCopyAttributeValue(ax, kAXWindowsAttribute, &value);
	if (value != NULL) {
		CFRelease(value);
	}
	CFRelease(ax);
	if (err == kAXErrorCannotComplete) {
		return 0;
	}
	return 1;
}

// maclawAcceptRaise activates the process, then raises the AX window whose
// private window id matches the CGWindow just chosen. A missing private
// symbol still activates the process; the foreground read then refuses a
// different front window. This does not search by title.
int maclawAcceptRaise(int pid, unsigned long long wid) {
	AXUIElementRef ax;
	CFTypeRef windows = NULL;
	AXError err;
	maclawAcceptGetWinFn getwin;
	if (pid <= 0 || wid == 0) {
		return -1;
	}
	@autoreleasepool {
		NSRunningApplication *app = [NSRunningApplication runningApplicationWithProcessIdentifier:(pid_t)pid];
		if (app != nil) {
			[app activateWithOptions:NSApplicationActivateIgnoringOtherApps];
		}
	}
	ax = AXUIElementCreateApplication((pid_t)pid);
	if (ax == NULL) {
		return -1;
	}
	AXUIElementSetMessagingTimeout(ax, 0.5f);
	err = AXUIElementCopyAttributeValue(ax, kAXWindowsAttribute, &windows);
	if (err == kAXErrorCannotComplete) {
		if (windows != NULL) {
			CFRelease(windows);
		}
		CFRelease(ax);
		return -25204;
	}
	getwin = (maclawAcceptGetWinFn)dlsym(RTLD_DEFAULT, "_AXUIElementGetWindow");
	if (getwin != NULL && windows != NULL && CFGetTypeID(windows) == CFArrayGetTypeID()) {
		CFArrayRef arr = (CFArrayRef)windows;
		CFIndex n = CFArrayGetCount(arr);
		CFIndex i;
		for (i = 0; i < n; i++) {
			AXUIElementRef el = (AXUIElementRef)CFArrayGetValueAtIndex(arr, i);
			CGWindowID got = 0;
			AXError raiseErr;
			if (el == NULL || getwin(el, &got) != kAXErrorSuccess || (unsigned long long)got != wid) {
				continue;
			}
			raiseErr = AXUIElementPerformAction(el, kAXRaiseAction);
			if (raiseErr == kAXErrorCannotComplete) {
				CFRelease(windows);
				CFRelease(ax);
				return -25204;
			}
			break;
		}
	}
	if (windows != NULL) {
		CFRelease(windows);
	}
	CFRelease(ax);
	return 0;
}

static int maclawAcceptAttr(AXUIElementRef el, CFStringRef attr, CFTypeRef *out) {
	AXError err;
	*out = NULL;
	err = AXUIElementCopyAttributeValue(el, attr, out);
	if (err == kAXErrorCannotComplete) {
		return -25204;
	}
	if (err != kAXErrorSuccess) {
		if (*out != NULL) {
			CFRelease(*out);
			*out = NULL;
		}
		return 0;
	}
	return 1;
}

static void maclawAcceptPushLabel(maclawAcceptControls *out, const char *text) {
	char *dst;
	if (out == NULL || text == NULL || text[0] == 0 || out->labelCount >= 24) {
		return;
	}
	dst = out->labels + (out->labelCount * 256);
	strncpy(dst, text, 255);
	dst[255] = 0;
	out->labelCount++;
}

// The walk never reads kAXValueAttribute. A secure text field sets the
// password flag and contributes no caption. The first unanswered element
// fails the whole observation.
static void maclawAcceptWalk(AXUIElementRef el, int depth, maclawAcceptControls *out) {
	CFTypeRef sub = NULL;
	CFTypeRef role = NULL;
	CFTypeRef title = NULL;
	CFTypeRef focused = NULL;
	CFTypeRef children = NULL;
	int rc;
	int secret = 0;
	int isFocused = 0;
	char text[512];
	if (el == NULL || out == NULL || out->hung || depth > 5) {
		return;
	}
	rc = maclawAcceptAttr(el, kAXSubroleAttribute, &sub);
	if (rc == -25204) {
		out->hung = 1;
		return;
	}
	if (sub != NULL && CFGetTypeID(sub) == CFStringGetTypeID() &&
		CFStringCompare((CFStringRef)sub, kAXSecureTextFieldSubrole, 0) == kCFCompareEqualTo) {
		secret = 1;
		out->password = 1;
	}
	rc = maclawAcceptAttr(el, kAXRoleAttribute, &role);
	if (rc == -25204) {
		if (sub != NULL) {
			CFRelease(sub);
		}
		out->hung = 1;
		return;
	}
	if (!secret) {
		rc = maclawAcceptAttr(el, kAXTitleAttribute, &title);
		if (rc == -25204) {
			if (sub != NULL) {
				CFRelease(sub);
			}
			if (role != NULL) {
				CFRelease(role);
			}
			out->hung = 1;
			return;
		}
		if (title == NULL) {
			rc = maclawAcceptAttr(el, kAXDescriptionAttribute, &title);
			if (rc == -25204) {
				if (sub != NULL) {
					CFRelease(sub);
				}
				if (role != NULL) {
					CFRelease(role);
				}
				out->hung = 1;
				return;
			}
		}
	}
	rc = maclawAcceptAttr(el, kAXFocusedAttribute, &focused);
	if (rc == -25204) {
		if (sub != NULL) {
			CFRelease(sub);
		}
		if (role != NULL) {
			CFRelease(role);
		}
		if (title != NULL) {
			CFRelease(title);
		}
		out->hung = 1;
		return;
	}
	if (focused != NULL && CFGetTypeID(focused) == CFBooleanGetTypeID() && CFBooleanGetValue((CFBooleanRef)focused)) {
		isFocused = 1;
	}
	text[0] = 0;
	if (!secret) {
		maclawAcceptCopyString(title, text, (int)sizeof(text));
	}
	if (isFocused) {
		if (!secret) {
			strncpy(out->focused, text, sizeof(out->focused) - 1);
			out->focused[sizeof(out->focused) - 1] = 0;
			maclawAcceptCopyString(role, out->role, (int)sizeof(out->role));
		} else {
			maclawAcceptCopyString(kAXSecureTextFieldSubrole, out->role, (int)sizeof(out->role));
		}
	}
	if (!secret) {
		maclawAcceptPushLabel(out, text);
	}
	if (sub != NULL) {
		CFRelease(sub);
	}
	if (role != NULL) {
		CFRelease(role);
	}
	if (title != NULL) {
		CFRelease(title);
	}
	if (focused != NULL) {
		CFRelease(focused);
	}
	rc = maclawAcceptAttr(el, kAXChildrenAttribute, &children);
	if (rc == -25204) {
		out->hung = 1;
		return;
	}
	if (children != NULL && CFGetTypeID(children) == CFArrayGetTypeID()) {
		CFArrayRef arr = (CFArrayRef)children;
		CFIndex n = CFArrayGetCount(arr);
		CFIndex i;
		if (n > 40) {
			n = 40;
		}
		for (i = 0; i < n && !out->hung; i++) {
			maclawAcceptWalk((AXUIElementRef)CFArrayGetValueAtIndex(arr, i), depth + 1, out);
		}
	}
	if (children != NULL) {
		CFRelease(children);
	}
}

int maclawAcceptReadControls(int pid, maclawAcceptControls *out) {
	AXUIElementRef ax;
	CFTypeRef window = NULL;
	AXError err;
	if (out == NULL) {
		return 0;
	}
	memset(out, 0, sizeof(*out));
	if (pid <= 0) {
		return 0;
	}
	ax = AXUIElementCreateApplication((pid_t)pid);
	if (ax == NULL) {
		return 0;
	}
	AXUIElementSetMessagingTimeout(ax, 0.5f);
	err = AXUIElementCopyAttributeValue(ax, kAXFocusedWindowAttribute, &window);
	if (err == kAXErrorCannotComplete) {
		if (window != NULL) {
			CFRelease(window);
		}
		CFRelease(ax);
		out->hung = 1;
		return 1;
	}
	if (window != NULL) {
		maclawAcceptWalk((AXUIElementRef)window, 0, out);
		CFRelease(window);
	}
	CFRelease(ax);
	return out->hung ? 1 : 0;
}

int maclawAcceptPostKey(int pid, int code) {
	maclawAcceptPostFn post;
	CGEventRef down;
	CGEventRef up;
	if (pid <= 0) {
		return 0;
	}
	post = maclawAcceptPoster();
	if (post == NULL) {
		return 0;
	}
	if (maclawAcceptSecure()) {
		return 2;
	}
	down = CGEventCreateKeyboardEvent(NULL, (CGKeyCode)code, true);
	up = CGEventCreateKeyboardEvent(NULL, (CGKeyCode)code, false);
	if (down == NULL || up == NULL) {
		if (down != NULL) {
			CFRelease(down);
		}
		if (up != NULL) {
			CFRelease(up);
		}
		return 0;
	}
	post((pid_t)pid, down);
	post((pid_t)pid, up);
	CFRelease(down);
	CFRelease(up);
	return 1;
}

int maclawAcceptPostClick(int pid, int x, int y) {
	maclawAcceptPostFn post;
	CGPoint at;
	CGEventRef down;
	CGEventRef up;
	if (pid <= 0) {
		return 0;
	}
	post = maclawAcceptPoster();
	if (post == NULL) {
		return 0;
	}
	if (maclawAcceptSecure()) {
		return 2;
	}
	at = CGPointMake((CGFloat)x, (CGFloat)y);
	down = CGEventCreateMouseEvent(NULL, kCGEventLeftMouseDown, at, kCGMouseButtonLeft);
	up = CGEventCreateMouseEvent(NULL, kCGEventLeftMouseUp, at, kCGMouseButtonLeft);
	if (down == NULL || up == NULL) {
		if (down != NULL) {
			CFRelease(down);
		}
		if (up != NULL) {
			CFRelease(up);
		}
		return 0;
	}
	post((pid_t)pid, down);
	post((pid_t)pid, up);
	CFRelease(down);
	CFRelease(up);
	return 1;
}
*/
import "C"

import (
	"context"
	"errors"
	"testing"
	"time"
	"unsafe"
)

func init() {
	acceptanceForeignOSLaunch = acceptanceUnixLaunch
	acceptanceForeignOSDisplay = darwinAcceptanceDisplay
	acceptanceForeignOSWindows = darwinAcceptanceWindows
	acceptanceForeignOSAnswers = darwinAcceptanceAnswers
	acceptanceForeignOSActivate = darwinAcceptanceActivate
	acceptanceForeignOSForeground = darwinAcceptanceForeground
	acceptanceForeignOSConfirm = darwinAcceptanceActiveID
	acceptanceForeignOSRect = darwinAcceptanceRect
	acceptanceForeignOSControls = darwinAcceptanceControls
	acceptanceForeignOSKey = darwinAcceptanceKey
	acceptanceForeignOSClick = darwinAcceptanceClick
}

func platformDesktopAcceptanceSession() (desktopAcceptanceSession, string) {
	if testing.Testing() {
		return nil, acceptanceReasonTestNoDesktop
	}
	return &foreignDesktopSession{}, ""
}

func platformAcceptanceListens(project string) []acceptanceListen {
	return nil
}

func darwinAcceptanceDisplay() error {
	if testing.Testing() {
		return errors.New("refusing to launch a window under test")
	}
	if C.maclawAcceptTrusted() == 0 {
		return errAcceptanceNoAX
	}
	return nil
}

func darwinAcceptanceWindows(ctx context.Context, pid int) (acceptanceForeignScan, error) {
	if testing.Testing() {
		return acceptanceForeignScan{}, errors.New("refusing to list windows under test")
	}
	if err := ctx.Err(); err != nil {
		return acceptanceForeignScan{}, err
	}
	var list C.maclawAcceptList
	var owned *C.maclawAcceptWin
	n := int(C.maclawAcceptCollect(&list, &owned, C.int(pid)))
	if owned != nil {
		defer C.free(unsafe.Pointer(owned))
	}
	scan := acceptanceForeignScan{
		Secure:  list.secure != 0,
		ScreenW: int(list.screenW),
		ScreenH: int(list.screenH),
	}
	if owned == nil || n <= 0 {
		return scan, nil
	}
	if n > 256 {
		n = 256
	}
	image := darwinCBytes(list.image[:])
	wins := unsafe.Slice(owned, n)
	for i := 0; i < n; i++ {
		scan.Windows = acceptanceForeignRememberWindow(scan.Windows, darwinForeignWindow(wins[i], image))
	}
	return scan, nil
}

func darwinAcceptanceAnswers(pid int, id uintptr) bool {
	if testing.Testing() || pid <= 0 || id == 0 {
		return false
	}
	return C.maclawAcceptAnswers(C.int(pid)) == 1
}

func darwinAcceptanceActivate(pid int, id uintptr) error {
	if testing.Testing() {
		return errors.New("refusing to activate a window under test")
	}
	if pid <= 0 || id == 0 {
		return errors.New("refusing window id")
	}
	switch int(C.maclawAcceptRaise(C.int(pid), C.ulonglong(uint64(id)))) {
	case 0:
		return acceptancePollForeground(id, func(time.Duration) (uintptr, bool) {
			return darwinAcceptanceActiveID()
		})
	case -25204:
		return errAcceptanceHung
	default:
		return errors.New("activate failed")
	}
}

func darwinFrontWindow() (acceptanceForeignWindow, int, int, bool) {
	if testing.Testing() {
		return acceptanceForeignWindow{}, 0, 0, false
	}
	var list C.maclawAcceptList
	count := int(C.maclawAcceptFrontCandidates(&list))
	if count <= 0 {
		return acceptanceForeignWindow{}, 0, 0, false
	}
	if count > len(list.wins) {
		count = len(list.wins)
	}
	windows := make([]acceptanceForeignWindow, 0, count)
	for i := 0; i < count; i++ {
		windows = append(windows, darwinForeignWindow(list.wins[i], ""))
	}
	chosen, ok := acceptanceDarwinFrontChoice(windows)
	if !ok {
		return acceptanceForeignWindow{}, 0, 0, false
	}
	return chosen, int(list.screenW), int(list.screenH), true
}

func darwinFrontChoice() (acceptanceForeignWindow, int, int, bool) {
	chosen, screenW, screenH, ok := darwinFrontWindow()
	if !ok {
		return acceptanceForeignWindow{}, 0, 0, false
	}
	var image [4096]C.char
	C.maclawAcceptCopyImage(C.int(chosen.PID), &image[0], C.int(len(image)))
	chosen.Image = darwinCBytes(image[:])
	return chosen, screenW, screenH, true
}

func darwinAcceptanceForeground() (desktopObservation, bool) {
	if testing.Testing() {
		return desktopObservation{}, false
	}
	win, screenW, screenH, ok := darwinFrontChoice()
	if !ok {
		return desktopObservation{}, false
	}
	obs := win.observation(screenW, screenH)
	if C.maclawAcceptSecure() != 0 {
		obs.PasswordEdit = true
	}
	controls, err := darwinAcceptanceControls(obs.processID, obs.windowID)
	if errors.Is(err, errAcceptanceHung) {
		obs.unresponsive = true
		return obs, true
	}
	if err == nil {
		obs = acceptanceApplyForeignControls(obs, controls)
	}
	return obs, obs.windowID != 0 && obs.processID > 0
}

func darwinAcceptanceActiveID() (uintptr, bool) {
	if testing.Testing() {
		return 0, false
	}
	win, _, _, ok := darwinFrontWindow()
	if !ok || win.ID == 0 {
		return 0, false
	}
	return win.ID, true
}

func darwinAcceptanceRect(id uintptr) (int, int, int, int, bool) {
	if testing.Testing() || id == 0 {
		return 0, 0, 0, 0, false
	}
	var win C.maclawAcceptWin
	if C.maclawAcceptWindow(C.ulonglong(uint64(id)), &win) == 0 {
		return 0, 0, 0, 0, false
	}
	return int(win.left), int(win.top), int(win.right), int(win.bottom), true
}

func darwinAcceptanceControls(pid int, id uintptr) (acceptanceForeignControls, error) {
	if testing.Testing() || pid <= 0 {
		return acceptanceForeignControls{}, nil
	}
	_ = id
	var raw C.maclawAcceptControls
	if C.maclawAcceptReadControls(C.int(pid), &raw) != 0 || raw.hung != 0 {
		return acceptanceForeignControls{}, errAcceptanceHung
	}
	return darwinControlsFrom(raw), nil
}

func darwinAcceptanceKey(pid int, key string) error {
	if testing.Testing() {
		return errors.New("refusing to send input under test")
	}
	if pid <= 0 {
		return errors.New("refusing process id")
	}
	code, ok := acceptanceDarwinKeyCode(key)
	if !ok {
		return errors.New("unknown key")
	}
	switch C.maclawAcceptPostKey(C.int(pid), C.int(code)) {
	case 0:
		return errors.New("CGEventPostToPid unavailable")
	case 2:
		return acceptanceForeignSecureFault()
	default:
		return nil
	}
}

func darwinAcceptanceClick(pid, x, y int) error {
	if testing.Testing() {
		return errors.New("refusing to send input under test")
	}
	if pid <= 0 {
		return errors.New("refusing process id")
	}
	switch C.maclawAcceptPostClick(C.int(pid), C.int(x), C.int(y)) {
	case 0:
		return errors.New("CGEventPostToPid unavailable")
	case 2:
		return acceptanceForeignSecureFault()
	default:
		return nil
	}
}

func darwinForeignWindow(win C.maclawAcceptWin, image string) acceptanceForeignWindow {
	return acceptanceForeignWindow{
		ID:     uintptr(uint64(win.id)),
		PID:    int(win.pid),
		Area:   int(win.area),
		Frame:  win.frame != 0,
		Title:  darwinCBytes(win.title[:]),
		Class:  darwinCBytes(win.className[:]),
		Image:  image,
		Left:   int(win.left),
		Top:    int(win.top),
		Right:  int(win.right),
		Bottom: int(win.bottom),
	}
}

func darwinControlsFrom(raw C.maclawAcceptControls) acceptanceForeignControls {
	out := acceptanceForeignControls{
		Password:  raw.password != 0,
		Focused:   darwinCBytes(raw.focused[:]),
		FocusKind: darwinCBytes(raw.role[:]),
	}
	n := int(raw.labelCount)
	if n > 24 {
		n = 24
	}
	for i := 0; i < n; i++ {
		label := darwinCBytes(raw.labels[i*256 : (i+1)*256])
		if label != "" {
			out.Labels = append(out.Labels, label)
		}
	}
	return out
}

func darwinCBytes(buf []C.char) string {
	n := 0
	for n < len(buf) && buf[n] != 0 {
		n++
	}
	b := make([]byte, n)
	for i := 0; i < n; i++ {
		b[i] = byte(buf[i])
	}
	return string(b)
}
