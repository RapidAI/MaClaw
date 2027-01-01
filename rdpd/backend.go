// Package rdpd implements the maclaw-rdpd resident remote desktop daemon.
// CGO bindings for Linux X11/XDamage/XShm/XFixes/XRandR/libx264 are isolated
// under linux&&cgo build tags; all core protocol, worker, idempotency, settle,
// redaction, and HTTP/mux serving logic is pure Go.
package rdpd

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

// DisplayContext binds one DisplayWorker to its own isolated per-display
// desktop environment (never inheriting PID 1 env vars).
type DisplayContext struct {
	DisplayID      string
	DBusAddress    string
	PulseServer    string
	CDPPort        int
	ScreenToken    string
	ExecutorID     string
	InitialWidth   int
	InitialHeight  int
	InitialDPI     int
	SupportsXRandR bool
}

// FrameSnapshot is an immutable captured screen frame swapped atomically.
type FrameSnapshot struct {
	Seq       uint64
	Width     int
	Height    int
	PNG       []byte
	RGBA      []byte // optional raw RGBA pixels (Width*Height*4) for zero-PNG H.264 encoding
	DirtyRect mrdp.Rect
}

// FrameBuffer holds a lock-free latestFrame pointer shared between the capture
// loop, video encoder fan-out, and Bot Observe snapshots.
type FrameBuffer struct {
	latest atomic.Pointer[FrameSnapshot]
}

// Store atomically publishes a newly captured frame.
func (fb *FrameBuffer) Store(snap *FrameSnapshot) {
	fb.latest.Store(snap)
}

// Load returns the most recently published frame (or nil if none yet).
func (fb *FrameBuffer) Load() *FrameSnapshot {
	return fb.latest.Load()
}

// DirtyEvent describes a screen damage notification.
type DirtyEvent struct {
	Rect mrdp.Rect
}

// CaptureBackend supplies screen frames, damage events, and XRandR resize.
type CaptureBackend interface {
	LatestFrame() *FrameSnapshot
	DirtyEvents() <-chan DirtyEvent
	Resize(width, height, dpi int) error
	SupportsResize() bool
	Monitors() []mrdp.Monitor
	Close() error
}

// InputBackend injects mouse, keyboard, wheel, touch, and IME text commits.
type InputBackend interface {
	ExecuteAction(ctx context.Context, act mrdp.BotAction, uiNodes []mrdp.UINode) error
	TextCommit(ctx context.Context, commit mrdp.TextCommit) error
	ReleaseAll() error
	Close() error
}

// PerceptionBackend provides persistent EWMH, AT-SPI2, and Browser-level CDP snapshots.
type PerceptionBackend interface {
	Windows(ctx context.Context) ([]mrdp.WindowInfo, *mrdp.WindowInfo, error)
	UINodes(ctx context.Context, includeA11y, includeCDP bool, maxDepth int) ([]mrdp.UINode, string, error)
	CDPNetworkIdle(ctx context.Context) bool
	Close() error
}

// FakeBackend is an in-memory backend used for pure-Go offline tests across
// Windows, macOS, and Linux without Xorg or CGO.
type FakeBackend struct {
	mu           sync.Mutex
	Width        int
	Height       int
	DPI          int
	ResizeOK     bool
	Frame        *FrameSnapshot
	DirtyCh      chan DirtyEvent
	Wins         []mrdp.WindowInfo
	ActiveWin    *mrdp.WindowInfo
	Nodes        []mrdp.UINode
	URL          string
	NetworkIdle  bool
	Executed     []mrdp.BotAction
	Committed    []mrdp.TextCommit
	Released     int
	buf          FrameBuffer
}

// NewFakeBackend constructs an initialized in-memory backend.
func NewFakeBackend(w, h int) *FakeBackend {
	fb := &FakeBackend{
		Width:       w,
		Height:      h,
		DPI:         96,
		ResizeOK:    true,
		DirtyCh:     make(chan DirtyEvent, 32),
		NetworkIdle: true,
		ActiveWin:   &mrdp.WindowInfo{ID: "w1", Title: "Browser", App: "chromium", Active: true, Bounds: mrdp.Rect{X: 0, Y: 0, W: w, H: h}},
		Wins:        []mrdp.WindowInfo{{ID: "w1", Title: "Browser", App: "chromium", Active: true, Bounds: mrdp.Rect{X: 0, Y: 0, W: w, H: h}}},
	}
	fb.buf.Store(&FrameSnapshot{Seq: 1, Width: w, Height: h, PNG: []byte("fake-png"), DirtyRect: mrdp.Rect{X: 0, Y: 0, W: w, H: h}})
	return fb
}

func (f *FakeBackend) LatestFrame() *FrameSnapshot          { return f.buf.Load() }
func (f *FakeBackend) DirtyEvents() <-chan DirtyEvent       { return f.DirtyCh }
func (f *FakeBackend) SupportsResize() bool                 { return f.ResizeOK }
func (f *FakeBackend) Close() error                         { return nil }
func (f *FakeBackend) Monitors() []mrdp.Monitor {
	f.mu.Lock()
	defer f.mu.Unlock()
	return []mrdp.Monitor{{ID: "primary", Name: "Virtual-1", Width: f.Width, Height: f.Height, ScaleFactor: float64(f.DPI) / 96.0, Primary: true}}
}

func (f *FakeBackend) Resize(w, h, dpi int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Width, f.Height = w, h
	if dpi > 0 {
		f.DPI = dpi
	}
	return nil
}

func (f *FakeBackend) EmitDirty(r mrdp.Rect) {
	select {
	case f.DirtyCh <- DirtyEvent{Rect: r}:
	default:
	}
}

func (f *FakeBackend) ExecuteAction(_ context.Context, act mrdp.BotAction, _ []mrdp.UINode) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Executed = append(f.Executed, act)
	return nil
}

func (f *FakeBackend) TextCommit(_ context.Context, commit mrdp.TextCommit) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Committed = append(f.Committed, commit)
	return nil
}

func (f *FakeBackend) ReleaseAll() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Released++
	return nil
}

func (f *FakeBackend) Windows(_ context.Context) ([]mrdp.WindowInfo, *mrdp.WindowInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	wins := make([]mrdp.WindowInfo, len(f.Wins))
	copy(wins, f.Wins)
	var active *mrdp.WindowInfo
	if f.ActiveWin != nil {
		cp := *f.ActiveWin
		active = &cp
	}
	return wins, active, nil
}

func (f *FakeBackend) UINodes(_ context.Context, _, _ bool, _ int) ([]mrdp.UINode, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	nodes := make([]mrdp.UINode, len(f.Nodes))
	copy(nodes, f.Nodes)
	return nodes, f.URL, nil
}

func (f *FakeBackend) CDPNetworkIdle(_ context.Context) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.NetworkIdle
}
