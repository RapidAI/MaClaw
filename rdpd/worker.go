package rdpd

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

// snapshotPNG returns PNG bytes for MBot Observe/ActAndSettle callers,
// lazily encoding FrameSnapshot.RGBA when the high-FPS capture backend
// skips hot-path PNG encoding.
func snapshotPNG(snap *FrameSnapshot) []byte {
	if snap == nil {
		return nil
	}
	if len(snap.PNG) > 0 {
		return snap.PNG
	}
	if snap.Width <= 0 || snap.Height <= 0 || len(snap.RGBA) < snap.Width*snap.Height*4 {
		return nil
	}
	img := &image.RGBA{
		Pix:    snap.RGBA[:snap.Width*snap.Height*4],
		Stride: snap.Width * 4,
		Rect:   image.Rect(0, 0, snap.Width, snap.Height),
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil
	}
	return buf.Bytes()
}

const idempotencyCacheLimit = 64

// DisplayWorker manages one isolated virtual or physical screen inside maclaw-rdpd.
type DisplayWorker struct {
	ctx        DisplayContext
	capture    CaptureBackend
	input      InputBackend
	perception PerceptionBackend

	mu           sync.Mutex
	displayEpoch uint64
	width        int
	height       int
	dpi          int
	leaseState   string
	leaseHolder  string

	// Idempotency LRU for ActAndSettle (tool_call_id dedup).
	idemOrder []string
	idemCache map[string]mrdp.ActAndSettleResponse
	inFlight  map[string]bool

	// Takeover diff tracking.
	takeoverStartMS    int64
	takeoverEpochStart uint64
	visitedWindows     []string

	// Clipboard anti-echo tracking.
	lastClipSHA string
}

// NewDisplayWorker constructs a DisplayWorker for one screen context.
func NewDisplayWorker(dctx DisplayContext, capB CaptureBackend, inpB InputBackend, perB PerceptionBackend) *DisplayWorker {
	w := dctx.InitialWidth
	h := dctx.InitialHeight
	if w <= 0 {
		w = 1280
	}
	if h <= 0 {
		h = 720
	}
	dpi := dctx.InitialDPI
	if dpi <= 0 {
		dpi = 96
	}
	return &DisplayWorker{
		ctx:          dctx,
		capture:      capB,
		input:        inpB,
		perception:   perB,
		displayEpoch: 1,
		width:        w,
		height:       h,
		dpi:          dpi,
		leaseState:   mrdp.LeaseIdle,
		idemCache:    map[string]mrdp.ActAndSettleResponse{},
		inFlight:     map[string]bool{},
	}
}

// DisplayEpoch returns the current monotonic coordinate epoch.
func (w *DisplayWorker) DisplayEpoch() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.displayEpoch
}

// SyncLease applies an authoritative lease update pushed by desktopd.
func (w *DisplayWorker) SyncLease(state, holder string) {
	w.mu.Lock()
	prev := w.leaseState
	w.leaseState = state
	w.leaseHolder = holder
	if state == mrdp.LeaseHumanTakeover && prev != mrdp.LeaseHumanTakeover {
		w.takeoverStartMS = time.Now().UnixMilli()
		w.takeoverEpochStart = w.displayEpoch
		w.visitedWindows = nil
	}
	w.mu.Unlock()
	if prev != state {
		_ = w.input.ReleaseAll()
	}
}

// Resize handles dynamic XRandR resizing with validation and epoch bump.
func (w *DisplayWorker) Resize(req mrdp.ResizeDisplay) (uint64, string) {
	nw, nh, ok := mrdp.ClampResize(req.Width, req.Height)
	if !ok || !w.capture.SupportsResize() {
		return w.DisplayEpoch(), mrdp.ErrResizeRejected
	}
	dpi := req.DPI
	if dpi <= 0 {
		dpi = 96
	}
	if err := w.capture.Resize(nw, nh, dpi); err != nil {
		return w.DisplayEpoch(), mrdp.ErrResizeRejected
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.width = nw
	w.height = nh
	w.dpi = dpi
	w.displayEpoch++
	return w.displayEpoch, ""
}

// Observe returns a hybrid redacted UI + lock-free screenshot snapshot.
func (w *DisplayWorker) Observe(ctx context.Context, req mrdp.ObserveRequest) mrdp.ObserveResponse {
	w.mu.Lock()
	epoch := w.displayEpoch
	width, height := w.width, w.height
	w.mu.Unlock()

	resp := mrdp.ObserveResponse{
		ExecutorID:   w.ctx.ExecutorID,
		DisplayEpoch: epoch,
		Width:        width,
		Height:       height,
	}
	if req.IncludeWindows {
		wins, active, err := w.perception.Windows(ctx)
		if err == nil {
			resp.Windows = wins
			resp.ActiveWindow = active
		}
	}
	if req.IncludeA11y || req.IncludeCDP {
		nodes, url, err := w.perception.UINodes(ctx, req.IncludeA11y, req.IncludeCDP, req.MaxDepth)
		if err == nil {
			// Source-side mandatory password redaction before leaving the container.
			resp.UINodes = mrdp.RedactUINodes(nodes)
			resp.ActiveURL = url
		}
	}
	if req.ScreenshotMode != "" && req.ScreenshotMode != "none" {
		if snap := w.capture.LatestFrame(); snap != nil {
			if snap.Width > 0 && snap.Height > 0 {
				resp.Width = snap.Width
				resp.Height = snap.Height
			}
			resp.ImagePNG = snapshotPNG(snap)
			dr := snap.DirtyRect
			resp.DirtyRect = &dr
		}
	}
	return resp
}

// ActAndSettle executes a batch of Bot actions idempotently and waits for
// XDamage/CDP visual settle while ignoring tiny cursor-blink damage.
func (w *DisplayWorker) ActAndSettle(ctx context.Context, req mrdp.ActAndSettleRequest) mrdp.ActAndSettleResponse {
	start := time.Now()
	w.mu.Lock()
	if req.IdempotencyKey != "" {
		if cached, ok := w.idemCache[req.IdempotencyKey]; ok {
			cached.Replayed = true
			w.mu.Unlock()
			return cached
		}
		if w.inFlight[req.IdempotencyKey] {
			epoch := w.displayEpoch
			w.mu.Unlock()
			return mrdp.ActAndSettleResponse{
				ExecutorID:   w.ctx.ExecutorID,
				DisplayEpoch: epoch,
				ErrorCode:    mrdp.ErrActionInFlight,
			}
		}
	}
	if w.leaseState == mrdp.LeaseHumanTakeover {
		epoch := w.displayEpoch
		w.mu.Unlock()
		return mrdp.ActAndSettleResponse{
			ExecutorID:   w.ctx.ExecutorID,
			DisplayEpoch: epoch,
			ErrorCode:    mrdp.ErrLeaseHeldByHuman,
		}
	}
	epoch := w.displayEpoch
	width, height := w.width, w.height
	if req.Precondition != nil && req.Precondition.DisplayEpoch != 0 && req.Precondition.DisplayEpoch != epoch {
		w.mu.Unlock()
		return mrdp.ActAndSettleResponse{
			ExecutorID:   w.ctx.ExecutorID,
			DisplayEpoch: epoch,
			ErrorCode:    mrdp.ErrPreconditionFailed,
		}
	}
	if req.IdempotencyKey != "" {
		w.inFlight[req.IdempotencyKey] = true
	}
	w.mu.Unlock()

	defer func() {
		if req.IdempotencyKey != "" {
			w.mu.Lock()
			delete(w.inFlight, req.IdempotencyKey)
			w.mu.Unlock()
		}
	}()

	_, beforeWin, _ := w.perception.Windows(ctx)
	beforeNodes, beforeURL, _ := w.perception.UINodes(ctx, true, true, 0)
	if req.Precondition != nil && req.Precondition.ActiveWindowID != "" {
		if beforeWin == nil || beforeWin.ID != req.Precondition.ActiveWindowID {
			return mrdp.ActAndSettleResponse{
				ExecutorID:   w.ctx.ExecutorID,
				DisplayEpoch: epoch,
				ErrorCode:    mrdp.ErrPreconditionFailed,
			}
		}
	}

	executed := 0
	for _, act := range req.Actions {
		if err := w.input.ExecuteAction(ctx, act, beforeNodes); err != nil {
			break
		}
		executed++
	}

	settled, reason, dirty := w.waitSettle(ctx, req.SettlePolicy, width*height)
	_, afterWin, _ := w.perception.Windows(ctx)
	_, afterURL, _ := w.perception.UINodes(ctx, false, true, 0)

	resp := mrdp.ActAndSettleResponse{
		ExecutorID:    w.ctx.ExecutorID,
		DisplayEpoch:  epoch,
		ExecutedCount: executed,
		Settled:       settled,
		SettleReason:  reason,
		ElapsedMS:     time.Since(start).Milliseconds(),
		DirtyBBox:     dirty,
		WindowChanged: (beforeWin == nil) != (afterWin == nil) || (beforeWin != nil && afterWin != nil && beforeWin.ID != afterWin.ID),
		URLChanged:    beforeURL != afterURL,
		ActiveURL:     afterURL,
	}
	if req.ReturnScreenshot {
		if snap := w.capture.LatestFrame(); snap != nil {
			resp.PostScreenshot = snapshotPNG(snap)
		}
	}
	if req.IdempotencyKey != "" {
		w.storeIdempotent(req.IdempotencyKey, resp)
	}
	return resp
}

func (w *DisplayWorker) waitSettle(ctx context.Context, pol mrdp.SettlePolicy, totalArea int) (bool, string, *mrdp.Rect) {
	quiet := time.Duration(pol.QuietMS) * time.Millisecond
	if quiet <= 0 {
		quiet = 120 * time.Millisecond
	}
	maxWait := time.Duration(pol.MaxWaitMS) * time.Millisecond
	if maxWait <= 0 {
		maxWait = 1500 * time.Millisecond
	}
	minRatio := pol.MinDirtyAreaRatio
	if minRatio <= 0 {
		minRatio = 0.002
	}
	if totalArea <= 0 {
		totalArea = 1
	}

	deadline := time.NewTimer(maxWait)
	defer deadline.Stop()
	quietTimer := time.NewTimer(quiet)
	defer quietTimer.Stop()

	sawSignificant := false
	var bbox *mrdp.Rect
	dirtyCh := w.capture.DirtyEvents()

	for {
		select {
		case <-ctx.Done():
			return false, mrdp.SettleTimeoutAnimated, bbox
		case ev := <-dirtyCh:
			area := ev.Rect.W * ev.Rect.H
			if float64(area)/float64(totalArea) < minRatio {
				// Ignore tiny cursor blink / spinner micro-damage.
				continue
			}
			sawSignificant = true
			bbox = mergeRect(bbox, ev.Rect)
			if !quietTimer.Stop() {
				select {
				case <-quietTimer.C:
				default:
				}
			}
			quietTimer.Reset(quiet)
		case <-quietTimer.C:
			if pol.WatchCDPNetworkIdle && w.perception.CDPNetworkIdle(ctx) {
				if !sawSignificant {
					return true, mrdp.SettleNoChange, nil
				}
				return true, mrdp.SettleCDPIdle, bbox
			}
			if !sawSignificant {
				return true, mrdp.SettleNoChange, nil
			}
			return true, mrdp.SettleQuiet, bbox
		case <-deadline.C:
			if sawSignificant {
				return false, mrdp.SettleTimeoutAnimated, bbox
			}
			return true, mrdp.SettleNoChange, nil
		}
	}
}

// HandoffSummary produces a redacted snapshot summarizing human takeover changes.
func (w *DisplayWorker) HandoffSummary(ctx context.Context) mrdp.TakeoverHandoffSummary {
	obs := w.Observe(ctx, mrdp.ObserveRequest{
		IncludeWindows: true,
		IncludeA11y:    true,
		IncludeCDP:     true,
		ScreenshotMode: "full",
	})
	w.mu.Lock()
	defer w.mu.Unlock()
	visited := make([]string, len(w.visitedWindows))
	copy(visited, w.visitedWindows)
	return mrdp.TakeoverHandoffSummary{
		DisplayEpochStart: w.takeoverEpochStart,
		DisplayEpochEnd:   obs.DisplayEpoch,
		StartedAtMS:       w.takeoverStartMS,
		EndedAtMS:         time.Now().UnixMilli(),
		ActiveWindow:      obs.ActiveWindow,
		ActiveURL:         obs.ActiveURL,
		VisitedWindows:    visited,
		UINodes:           obs.UINodes,
		ScreenshotPNG:     obs.ImagePNG,
	}
}

// Close releases backend resources for this display.
func (w *DisplayWorker) Close() {
	_ = w.input.ReleaseAll()
	_ = w.capture.Close()
	_ = w.input.Close()
	_ = w.perception.Close()
}

func (w *DisplayWorker) storeIdempotent(key string, resp mrdp.ActAndSettleResponse) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, exists := w.idemCache[key]; !exists {
		if len(w.idemOrder) >= idempotencyCacheLimit {
			oldest := w.idemOrder[0]
			w.idemOrder = w.idemOrder[1:]
			delete(w.idemCache, oldest)
		}
		w.idemOrder = append(w.idemOrder, key)
	}
	w.idemCache[key] = resp
}

func mergeRect(a *mrdp.Rect, b mrdp.Rect) *mrdp.Rect {
	if a == nil {
		cp := b
		return &cp
	}
	x1 := min(a.X, b.X)
	y1 := min(a.Y, b.Y)
	x2 := max(a.X+a.W, b.X+b.W)
	y2 := max(a.Y+a.H, b.Y+b.H)
	return &mrdp.Rect{X: x1, Y: y1, W: x2 - x1, H: y2 - y1}
}
