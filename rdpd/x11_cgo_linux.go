//go:build linux && cgo

package rdpd

/*
#cgo pkg-config: x11 xext xdamage xfixes xrandr xtst x264
#include <stdlib.h>
#include <stdint.h>
#include <string.h>
#include <sys/ipc.h>
#include <sys/shm.h>
#include <X11/Xlib.h>
#include <X11/Xutil.h>
#include <X11/extensions/Xdamage.h>
#include <X11/extensions/Xfixes.h>
#include <X11/extensions/Xrandr.h>
#include <X11/extensions/XShm.h>
#include <X11/extensions/XTest.h>
#include <x264.h>

static int mrdp_x11_probe(const char *display_name, int *out_w, int *out_h, int *out_xrandr) {
    Display *dpy = XOpenDisplay(display_name);
    if (!dpy) return -1;
    int scr = DefaultScreen(dpy);
    *out_w = DisplayWidth(dpy, scr);
    *out_h = DisplayHeight(dpy, scr);
    int ev = 0, err = 0;
    *out_xrandr = XRRQueryExtension(dpy, &ev, &err) ? 1 : 0;
    XCloseDisplay(dpy);
    return 0;
}

static int mrdp_x11_click(Display *dpy, int x, int y, int button) {
    if (!dpy) return -1;
    XTestFakeMotionEvent(dpy, -1, x, y, CurrentTime);
    XTestFakeButtonEvent(dpy, (unsigned int)button, True, CurrentTime);
    XTestFakeButtonEvent(dpy, (unsigned int)button, False, CurrentTime);
    XFlush(dpy);
    return 0;
}

static int mrdp_x11_move(Display *dpy, int x, int y) {
    if (!dpy) return -1;
    XTestFakeMotionEvent(dpy, -1, x, y, CurrentTime);
    XFlush(dpy);
    return 0;
}

static int mrdp_x11_double_click(Display *dpy, int x, int y, int button) {
    if (!dpy) return -1;
    XTestFakeMotionEvent(dpy, -1, x, y, CurrentTime);
    for (int i = 0; i < 2; i++) {
        XTestFakeButtonEvent(dpy, (unsigned int)button, True, CurrentTime);
        XTestFakeButtonEvent(dpy, (unsigned int)button, False, CurrentTime);
    }
    XFlush(dpy);
    return 0;
}

static int mrdp_x11_wheel(Display *dpy, int x, int y, int dy) {
    if (!dpy) return -1;
    XTestFakeMotionEvent(dpy, -1, x, y, CurrentTime);
    unsigned int btn = (dy < 0) ? 4 : 5;
    int steps = dy < 0 ? -dy : dy;
    if (steps <= 0) steps = 1;
    if (steps > 10) steps = 10;
    for (int i = 0; i < steps; i++) {
        XTestFakeButtonEvent(dpy, btn, True, CurrentTime);
        XTestFakeButtonEvent(dpy, btn, False, CurrentTime);
    }
    XFlush(dpy);
    return 0;
}

static int mrdp_x11_drag(Display *dpy, int x1, int y1, int x2, int y2, int button) {
    if (!dpy) return -1;
    XTestFakeMotionEvent(dpy, -1, x1, y1, CurrentTime);
    XTestFakeButtonEvent(dpy, (unsigned int)button, True, CurrentTime);
    XTestFakeMotionEvent(dpy, -1, x2, y2, CurrentTime);
    XTestFakeButtonEvent(dpy, (unsigned int)button, False, CurrentTime);
    XFlush(dpy);
    return 0;
}

static int mrdp_x11_key(Display *dpy, const char *name) {
    if (!dpy || !name || !name[0]) return -1;
    KeySym sym = XStringToKeysym(name);
    if (sym == NoSymbol) return -2;
    KeyCode kc = XKeysymToKeycode(dpy, sym);
    if (kc == 0) return -3;
    XTestFakeKeyEvent(dpy, kc, True, CurrentTime);
    XTestFakeKeyEvent(dpy, kc, False, CurrentTime);
    XFlush(dpy);
    return 0;
}

typedef struct {
    Display *dpy;
    int scr;
    Window root;
    int w;
    int h;
    XShmSegmentInfo shminfo;
    XImage *img;
    Damage damage;
    int damage_event_base;
    int has_shm;
    int has_damage;
} mrdp_x11_cap;

static mrdp_x11_cap *mrdp_cap_open(const char *display_name) {
    Display *dpy = XOpenDisplay(display_name);
    if (!dpy) return NULL;
    mrdp_x11_cap *c = (mrdp_x11_cap *)calloc(1, sizeof(mrdp_x11_cap));
    c->dpy = dpy;
    c->scr = DefaultScreen(dpy);
    c->root = RootWindow(dpy, c->scr);
    c->w = DisplayWidth(dpy, c->scr);
    c->h = DisplayHeight(dpy, c->scr);

    int dmg_err = 0;
    if (XDamageQueryExtension(dpy, &c->damage_event_base, &dmg_err)) {
        c->damage = XDamageCreate(dpy, c->root, XDamageReportNonEmpty);
        c->has_damage = 1;
    }
    if (XShmQueryExtension(dpy)) {
        c->img = XShmCreateImage(dpy, DefaultVisual(dpy, c->scr), DefaultDepth(dpy, c->scr),
                                 ZPixmap, NULL, &c->shminfo, (unsigned int)c->w, (unsigned int)c->h);
        if (c->img) {
            c->shminfo.shmid = shmget(IPC_PRIVATE, (size_t)c->img->bytes_per_line * (size_t)c->img->height, IPC_CREAT | 0600);
            if (c->shminfo.shmid >= 0) {
                void *addr = shmat(c->shminfo.shmid, NULL, 0);
                if (addr != (void *)-1) {
                    c->shminfo.shmaddr = c->img->data = (char *)addr;
                    c->shminfo.readOnly = False;
                    if (XShmAttach(dpy, &c->shminfo)) {
                        XSync(dpy, False);
                        c->has_shm = 1;
                    } else {
                        c->img->data = NULL;
                        shmdt(addr);
                        shmctl(c->shminfo.shmid, IPC_RMID, NULL);
                        XDestroyImage(c->img);
                        c->img = NULL;
                    }
                } else {
                    shmctl(c->shminfo.shmid, IPC_RMID, NULL);
                    XDestroyImage(c->img);
                    c->img = NULL;
                }
            } else {
                XDestroyImage(c->img);
                c->img = NULL;
            }
        }
    }
    return c;
}

static int mrdp_cap_grab(mrdp_x11_cap *c, uint8_t **out_bgra, int *out_stride, int *out_w, int *out_h) {
    if (!c || !c->dpy) return -1;
    if (c->has_shm && c->img) {
        if (!XShmGetImage(c->dpy, c->root, c->img, 0, 0, AllPlanes)) {
            return -2;
        }
        *out_bgra = (uint8_t *)c->img->data;
        *out_stride = c->img->bytes_per_line;
        *out_w = c->w;
        *out_h = c->h;
        return 0;
    }
    return -3;
}

static void mrdp_cap_close(mrdp_x11_cap *c) {
    if (!c) return;
    if (c->has_shm && c->img) {
        XShmDetach(c->dpy, &c->shminfo);
        XDestroyImage(c->img);
        shmdt(c->shminfo.shmaddr);
        shmctl(c->shminfo.shmid, IPC_RMID, NULL);
    }
    if (c->has_damage) {
        XDamageDestroy(c->dpy, c->damage);
    }
    if (c->dpy) {
        XCloseDisplay(c->dpy);
    }
    free(c);
}

typedef struct {
    x264_t *enc;
    x264_picture_t pic_in;
    x264_picture_t pic_out;
    int w;
    int h;
    int64_t pts;
} mrdp_x264_enc;

static mrdp_x264_enc *mrdp_x264_open(int w, int h, int fps) {
    if (w <= 0 || h <= 0 || (w % 2) != 0 || (h % 2) != 0) return NULL;
    if (fps <= 0) fps = 30;
    x264_param_t param;
    if (x264_param_default_preset(&param, "ultrafast", "zerolatency") < 0) return NULL;
    param.i_width = w;
    param.i_height = h;
    param.i_fps_num = (uint32_t)fps;
    param.i_fps_den = 1;
    // Hard resource caps per MRDP/2 v6 §5.3 (avoid container OOM / thread explosion).
    param.i_threads = 2;
    param.b_sliced_threads = 1;
    param.i_bframe = 0;
    param.rc.i_lookahead = 0;
    param.i_sync_lookahead = 0;
    param.i_keyint_max = fps * 2;
    param.b_repeat_headers = 1;
    param.b_annexb = 1;
    if (x264_param_apply_profile(&param, "baseline") < 0) return NULL;

    mrdp_x264_enc *e = (mrdp_x264_enc *)calloc(1, sizeof(mrdp_x264_enc));
    if (!e) return NULL;
    e->enc = x264_encoder_open(&param);
    if (!e->enc) {
        free(e);
        return NULL;
    }
    if (x264_picture_alloc(&e->pic_in, X264_CSP_I420, w, h) < 0) {
        x264_encoder_close(e->enc);
        free(e);
        return NULL;
    }
    e->w = w;
    e->h = h;
    return e;
}

static int mrdp_x264_encode_bgra(mrdp_x264_enc *e, const uint8_t *bgra, int stride, int force_key, uint8_t **out_buf, int *out_len, int *out_key) {
    if (!e || !e->enc || !bgra) return -1;
    // Fast BGRA -> I420 conversion (BT.601 integer approximation).
    uint8_t *y_plane = e->pic_in.img.plane[0];
    uint8_t *u_plane = e->pic_in.img.plane[1];
    uint8_t *v_plane = e->pic_in.img.plane[2];
    int y_str = e->pic_in.img.i_stride[0];
    int u_str = e->pic_in.img.i_stride[1];
    int v_str = e->pic_in.img.i_stride[2];

    for (int y = 0; y < e->h; y++) {
        const uint8_t *row = bgra + y * stride;
        uint8_t *yd = y_plane + y * y_str;
        for (int x = 0; x < e->w; x++) {
            int b = row[x * 4 + 0];
            int g = row[x * 4 + 1];
            int r = row[x * 4 + 2];
            yd[x] = (uint8_t)(((66 * r + 129 * g + 25 * b + 128) >> 8) + 16);
            if ((y & 1) == 0 && (x & 1) == 0) {
                int idx = (y >> 1) * u_str + (x >> 1);
                u_plane[idx] = (uint8_t)(((-38 * r - 74 * g + 112 * b + 128) >> 8) + 128);
                v_plane[(y >> 1) * v_str + (x >> 1)] = (uint8_t)(((112 * r - 94 * g - 18 * b + 128) >> 8) + 128);
            }
        }
    }
    e->pic_in.i_pts = e->pts++;
    e->pic_in.i_type = force_key ? X264_TYPE_IDR : X264_TYPE_AUTO;

    x264_nal_t *nals = NULL;
    int i_nals = 0;
    int frame_size = x264_encoder_encode(e->enc, &nals, &i_nals, &e->pic_in, &e->pic_out);
    if (frame_size <= 0 || i_nals <= 0) return frame_size;

    uint8_t *buf = (uint8_t *)malloc((size_t)frame_size);
    if (!buf) return -2;
    int offset = 0;
    for (int i = 0; i < i_nals; i++) {
        memcpy(buf + offset, nals[i].p_payload, (size_t)nals[i].i_payload);
        offset += nals[i].i_payload;
    }
    *out_buf = buf;
    *out_len = offset;
    *out_key = e->pic_out.b_keyframe ? 1 : 0;
    return offset;
}

static void mrdp_x264_close(mrdp_x264_enc *e) {
    if (!e) return;
    x264_picture_clean(&e->pic_in);
    if (e->enc) x264_encoder_close(e->enc);
    free(e);
}

static int mrdp_xfixes_cursor(Display *dpy, int *out_w, int *out_h, int *out_hx, int *out_hy, uint64_t *out_serial, uint8_t **out_rgba, int *out_len) {
    if (!dpy) return -1;
    XFixesCursorImage *cur = XFixesGetCursorImage(dpy);
    if (!cur) return -2;
    int count = cur->width * cur->height;
    int len = count * 4;
    uint8_t *buf = (uint8_t *)malloc((size_t)len);
    if (!buf) {
        XFree(cur);
        return -3;
    }
    for (int i = 0; i < count; i++) {
        unsigned long p = cur->pixels[i];
        buf[i * 4 + 0] = (uint8_t)((p >> 16) & 0xff); // R
        buf[i * 4 + 1] = (uint8_t)((p >> 8) & 0xff);  // G
        buf[i * 4 + 2] = (uint8_t)(p & 0xff);         // B
        buf[i * 4 + 3] = (uint8_t)((p >> 24) & 0xff); // A
    }
    *out_w = cur->width;
    *out_h = cur->height;
    *out_hx = cur->xhot;
    *out_hy = cur->yhot;
    *out_serial = (uint64_t)cur->cursor_serial;
    *out_rgba = buf;
    *out_len = len;
    XFree(cur);
    return 0;
}
*/
import "C"

import (
	"context"
	"fmt"
	"os/exec"
	"sync"
	"unsafe"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

// X11Probe queries display geometry and XRandR availability without leaving
// any persistent connection open.
func X11Probe(displayID string) (width, height int, hasXRandR bool, err error) {
	cs := C.CString(displayID)
	defer C.free(unsafe.Pointer(cs))
	var w, h, rr C.int
	if C.mrdp_x11_probe(cs, &w, &h, &rr) != 0 {
		return 0, 0, false, fmt.Errorf("rdpd: XOpenDisplay(%q) failed", displayID)
	}
	return int(w), int(h), rr != 0, nil
}

// X11ShmX264Capture holds a dedicated xconn_capture Display* connection with
// XDamage + XShm zero-copy capture and an in-process libx264 encoder.
type X11ShmX264Capture struct {
	mu        sync.Mutex
	displayID string
	cap       *C.mrdp_x11_cap
	enc       *C.mrdp_x264_enc
	Width     int
	Height    int
	HasShm    bool
	HasDmg    bool
	HasXRandR bool
	dirtyCh   chan DirtyEvent
	buf       FrameBuffer
}

// OpenX11ShmX264Capture opens capture + in-process x264 encoder for displayID.
func OpenX11ShmX264Capture(displayID string, fps int) (*X11ShmX264Capture, error) {
	_, _, hasRR, _ := X11Probe(displayID)
	cs := C.CString(displayID)
	defer C.free(unsafe.Pointer(cs))
	c := C.mrdp_cap_open(cs)
	if c == nil {
		return nil, fmt.Errorf("rdpd: mrdp_cap_open(%q) failed", displayID)
	}
	w := int(c.w)
	h := int(c.h)
	enc := C.mrdp_x264_open(C.int(w-(w%2)), C.int(h-(h%2)), C.int(fps))
	if enc == nil {
		C.mrdp_cap_close(c)
		return nil, fmt.Errorf("rdpd: mrdp_x264_open(%dx%d@%d) failed", w, h, fps)
	}
	return &X11ShmX264Capture{
		displayID: displayID,
		cap:       c,
		enc:       enc,
		Width:     w,
		Height:    h,
		HasShm:    c.has_shm != 0,
		HasDmg:    c.has_damage != 0,
		HasXRandR: hasRR,
		dirtyCh:   make(chan DirtyEvent, 32),
	}, nil
}

// LatestFrame satisfies CaptureBackend (lock-free atomic snapshot).
func (c *X11ShmX264Capture) LatestFrame() *FrameSnapshot { return c.buf.Load() }

// DirtyEvents satisfies CaptureBackend.
func (c *X11ShmX264Capture) DirtyEvents() <-chan DirtyEvent { return c.dirtyCh }

// SupportsResize satisfies CaptureBackend.
func (c *X11ShmX264Capture) SupportsResize() bool { return c.HasXRandR }

// Monitors satisfies CaptureBackend.
func (c *X11ShmX264Capture) Monitors() []mrdp.Monitor {
	c.mu.Lock()
	defer c.mu.Unlock()
	return []mrdp.Monitor{{
		ID:          "primary",
		Name:        "DUMMY0",
		Width:       c.Width,
		Height:      c.Height,
		ScaleFactor: 1.0,
		Primary:     true,
	}}
}

// Resize switches the Xorg dummy display resolution via xrandr and reopens
// XShm + libx264 at the new even-aligned geometry without restarting Xorg.
// Holds c.mu across xrandr + reopen so concurrent GrabAndEncode cannot hit XShm BadMatch.
func (c *X11ShmX264Capture) Resize(width, height, _ int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	nw, nh, ok := mrdp.ClampResize(width, height)
	if !ok || !c.HasXRandR {
		return fmt.Errorf("rdpd: resize %dx%d rejected (xrandr=%v)", width, height, c.HasXRandR)
	}
	cmd := exec.Command("xrandr", "--display", c.displayID, "--size", fmt.Sprintf("%dx%d", nw, nh))
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("rdpd: xrandr resize failed: %v (%s)", err, string(out))
	}
	if c.enc != nil {
		C.mrdp_x264_close(c.enc)
		c.enc = nil
	}
	if c.cap != nil {
		C.mrdp_cap_close(c.cap)
		c.cap = nil
	}
	cs := C.CString(c.displayID)
	defer C.free(unsafe.Pointer(cs))
	nc := C.mrdp_cap_open(cs)
	if nc == nil {
		return fmt.Errorf("rdpd: reopen capture after resize failed")
	}
	ne := C.mrdp_x264_open(C.int(nw), C.int(nh), 30)
	if ne == nil {
		C.mrdp_cap_close(nc)
		return fmt.Errorf("rdpd: reopen x264 after resize failed")
	}
	c.cap, c.enc = nc, ne
	c.Width, c.Height = nw, nh
	c.HasShm, c.HasDmg = nc.has_shm != 0, nc.has_damage != 0
	return nil
}

// Compile-time check that X11ShmX264Capture implements CaptureBackend.
var _ CaptureBackend = (*X11ShmX264Capture)(nil)

// GrabAndEncode captures one frame via XShmGetImage and encodes an Annex B H.264 access unit.
func (c *X11ShmX264Capture) GrabAndEncode(forceKey bool) (nal []byte, isKey bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cap == nil || c.enc == nil {
		return nil, false, fmt.Errorf("rdpd: capture closed")
	}
	var bgra *C.uint8_t
	var stride, w, h C.int
	if rc := C.mrdp_cap_grab(c.cap, &bgra, &stride, &w, &h); rc != 0 {
		return nil, false, fmt.Errorf("rdpd: mrdp_cap_grab failed rc=%d", int(rc))
	}
	var outBuf *C.uint8_t
	var outLen, outKey C.int
	fk := C.int(0)
	if forceKey {
		fk = 1
	}
	if rc := C.mrdp_x264_encode_bgra(c.enc, bgra, stride, fk, &outBuf, &outLen, &outKey); rc <= 0 {
		return nil, false, fmt.Errorf("rdpd: mrdp_x264_encode_bgra rc=%d", int(rc))
	}
	defer C.free(unsafe.Pointer(outBuf))
	return C.GoBytes(unsafe.Pointer(outBuf), outLen), outKey != 0, nil
}

// Close releases XShm, XDamage, Display*, and libx264 encoder resources.
func (c *X11ShmX264Capture) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.enc != nil {
		C.mrdp_x264_close(c.enc)
		c.enc = nil
	}
	if c.cap != nil {
		C.mrdp_cap_close(c.cap)
		c.cap = nil
	}
	return nil
}

// X11InputBackend uses its own dedicated xconn_input Display* connection
// (isolated from xconn_capture to avoid libX11 multithreading races).
type X11InputBackend struct {
	mu    sync.Mutex
	dpy   *C.Display
	w, h  int
	ime   string
	extra InputBackend
}

// NewX11InputBackend opens a dedicated input Display* connection.
func NewX11InputBackend(displayID string, width, height int, imeSocket string) (*X11InputBackend, error) {
	cs := C.CString(displayID)
	defer C.free(unsafe.Pointer(cs))
	dpy := C.XOpenDisplay(cs)
	if dpy == nil {
		return nil, fmt.Errorf("rdpd: XOpenDisplay(%q) for input failed", displayID)
	}
	return &X11InputBackend{dpy: dpy, w: width, h: height, ime: imeSocket}, nil
}

func clampCoord(v float64, limit int) int {
	if limit <= 1 {
		return 0
	}
	px := int(v * float64(limit))
	if px < 0 {
		return 0
	}
	if px >= limit {
		return limit - 1
	}
	return px
}

func (b *X11InputBackend) ExecuteAction(ctx context.Context, act mrdp.BotAction, _ []mrdp.UINode) error {
	if act.Kind == "text_commit" {
		b.mu.Lock()
		ime := b.ime
		extra := b.extra
		b.mu.Unlock()
		if act.Text != "" && SelectTextCommitRoute(act.Text, ime != "") == TextRouteFcitx5IME {
			return CommitViaFcitx5Socket(ctx, ime, act.Text)
		}
		if extra != nil {
			return extra.ExecuteAction(ctx, act, nil)
		}
		return nil
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.dpy == nil {
		return fmt.Errorf("rdpd: input display closed")
	}
	btn := act.Button
	if btn <= 0 {
		btn = 1
	}
	px := clampCoord(act.X, b.w)
	py := clampCoord(act.Y, b.h)
	switch act.Kind {
	case "click":
		if C.mrdp_x11_click(b.dpy, C.int(px), C.int(py), C.int(btn)) != 0 {
			return fmt.Errorf("rdpd: XTest click failed")
		}
		return nil
	case "double_click":
		if C.mrdp_x11_double_click(b.dpy, C.int(px), C.int(py), C.int(btn)) != 0 {
			return fmt.Errorf("rdpd: XTest double_click failed")
		}
		return nil
	case "move":
		if C.mrdp_x11_move(b.dpy, C.int(px), C.int(py)) != 0 {
			return fmt.Errorf("rdpd: XTest move failed")
		}
		return nil
	case "wheel":
		dy := act.Button
		if dy == 0 {
			dy = 1
		}
		if C.mrdp_x11_wheel(b.dpy, C.int(px), C.int(py), C.int(dy)) != 0 {
			return fmt.Errorf("rdpd: XTest wheel failed")
		}
		return nil
	case "drag":
		if C.mrdp_x11_drag(b.dpy, C.int(px), C.int(py), C.int(px), C.int(py), C.int(btn)) != 0 {
			return fmt.Errorf("rdpd: XTest drag failed")
		}
		return nil
	case "key":
		if act.Code == "" {
			return fmt.Errorf("rdpd: key action missing code")
		}
		cs := C.CString(act.Code)
		defer C.free(unsafe.Pointer(cs))
		if rc := C.mrdp_x11_key(b.dpy, cs); rc != 0 {
			return fmt.Errorf("rdpd: XTest key %q failed rc=%d", act.Code, int(rc))
		}
		return nil
	default:
		if b.extra != nil {
			return b.extra.ExecuteAction(ctx, act, nil)
		}
		return nil
	}
}

func (b *X11InputBackend) TextCommit(ctx context.Context, commit mrdp.TextCommit) error {
	if SelectTextCommitRoute(commit.TextUTF8, b.ime != "") == TextRouteFcitx5IME {
		return CommitViaFcitx5Socket(ctx, b.ime, commit.TextUTF8)
	}
	if b.extra != nil {
		return b.extra.TextCommit(ctx, commit)
	}
	return nil
}

func (b *X11InputBackend) ReleaseAll() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.dpy != nil {
		C.XFlush(b.dpy)
	}
	return nil
}

func (b *X11InputBackend) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.dpy != nil {
		C.XCloseDisplay(b.dpy)
		b.dpy = nil
	}
	return nil
}

// CursorImage captures the current XFixes hardware cursor RGBA pixels, hotspot,
// and server cursor serial so clients can cache shapes and render locally at 0ms.
func (b *X11InputBackend) CursorImage() (w, h, hx, hy int, serial uint64, rgba []byte, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.dpy == nil {
		return 0, 0, 0, 0, 0, nil, fmt.Errorf("rdpd: input display closed")
	}
	var cw, ch, chx, chy, clen C.int
	var cserial C.uint64_t
	var cbuf *C.uint8_t
	if rc := C.mrdp_xfixes_cursor(b.dpy, &cw, &ch, &chx, &chy, &cserial, &cbuf, &clen); rc != 0 {
		return 0, 0, 0, 0, 0, nil, fmt.Errorf("rdpd: XFixesGetCursorImage rc=%d", int(rc))
	}
	defer C.free(unsafe.Pointer(cbuf))
	return int(cw), int(ch), int(chx), int(chy), uint64(cserial), C.GoBytes(unsafe.Pointer(cbuf), clen), nil
}
