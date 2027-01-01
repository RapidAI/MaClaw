package guiapp

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"github.com/RapidAI/CodeClaw/corelib/desktopenv"
)

// Hardware computer live screen streaming over WebSocket with low bandwidth.
//
// Bandwidth reduction techniques:
//   - Direct RGBA capture on Windows (no PNG encode/decode roundtrip)
//   - 64x64 tile diffing with 2D rectangle coalescing (horizontal + vertical
//     merge) so partial UI updates send 1-3 compact JPEG rects (1-4 KB) instead
//     of full frames (50-80 KB) or dozens of per-tile JPEG headers
//   - Zero bytes sent when the screen is static (adaptive poll backoff 50ms->350ms)
//   - Adaptive JPEG quality (46..66 during motion/congestion, 76 idle polish
//     once the screen settles) with frame_ack backpressure
//   - Resolution capped at 1280px by default (configurable via ?w=)
//   - Bidirectional low-latency mouse/keyboard input on the same WebSocket

const (
	hostStreamMinInterval   = 33 * time.Millisecond  // 30 FPS active
	hostStreamIdleStep1     = 80 * time.Millisecond  // ~12 FPS after 5 still frames
	hostStreamIdleStep2     = 160 * time.Millisecond // ~6 FPS after 15 still frames
	hostStreamIdleStep3     = 300 * time.Millisecond // ~3 FPS after 40 still frames
	hostStreamDefaultMaxW   = 1920
	hostStreamMinW          = 960
	hostStreamMaxW          = 2560
	hostStreamTileSize      = 64
	hostStreamFullThreshold = 45 // % of changed tiles above which full JPEG is cheaper
	hostStreamQualityRect   = 78
	hostStreamQualityFull   = 72
	hostStreamQualityLow    = 56
	hostStreamQualityPolish = 88
	hostStreamMaxInflight   = 3
	hostStreamWriteTimeout  = 10 * time.Second
	hostStreamTicketRefresh = 30 * time.Second
)

var (
	// hostStreamHumanIdleTimeout automatically revokes remote human control
	// after 3 minutes of zero mouse/keyboard input so forgotten tabs never
	// block bots from using the hardware computer.
	hostStreamHumanIdleTimeout    = 3 * time.Minute
	hostStreamHumanIdleWarnBefore = 30 * time.Second
	// hostStreamBotActiveWindow prevents remote humans from preempting a bot
	// that is actively driving the hardware desktop.
	hostStreamBotActiveWindow = 10 * time.Second
)

var hostStreamUpgrader = websocket.Upgrader{
	ReadBufferSize:  8 * 1024,
	WriteBufferSize: 64 * 1024,
	CheckOrigin:     func(r *http.Request) bool { return true },
}

// hostStreamHeader is the JSON header prefixed to every binary frame message:
// [4-byte BE headerLen][JSON header][payload bytes]
// For mode=="full", payload is one full-frame JPEG.
// For mode=="rects", Rects lists [x, y, w, h, byteLen] tuples matching the
// concatenated JPEG payloads that follow.
type hostStreamHeader struct {
	Seq   uint64   `json:"seq"`
	Mode  string   `json:"mode"`
	W     int      `json:"w"`
	H     int      `json:"h"`
	Scale float64  `json:"scale"`
	OX    int      `json:"ox"`
	OY    int      `json:"oy"`
	MIME  string   `json:"mime"`
	TS    int64    `json:"ts"`
	Rects [][5]int `json:"rects,omitempty"`
}

// hostStreamInputMsg is one viewer control message sent over the WebSocket.
type hostStreamInputMsg struct {
	Type    string  `json:"type"`
	Seq     uint64  `json:"seq"`
	W       int     `json:"w"`
	Paused  bool    `json:"paused"`
	Action  string  `json:"action"`
	Text    string  `json:"text"`
	Key     string  `json:"key"`
	X       int     `json:"x"`
	Y       int     `json:"y"`
	X2      int     `json:"x2"`
	Y2      int     `json:"y2"`
	DX      int     `json:"dx"`
	DY      int     `json:"dy"`
	Scale   float64 `json:"scale"`
	OriginX int     `json:"origin_x"`
	OriginY int     `json:"origin_y"`
}

type hostDirtyRect struct {
	x0, y0, x1, y1 int
}

// mergeDirtyTiles coalesces adjacent changed 64x64 tiles horizontally and
// vertically into a minimal set of non-overlapping rectangles. This avoids
// paying ~600 bytes of duplicate JPEG headers per tile when a contiguous
// region (e.g. a text line, toolbar, or dialog) updates.
func mergeDirtyTiles(dirty []bool, cols, rows, tile, imgW, imgH int) []hostDirtyRect {
	type hSpan struct {
		x0, x1 int
		y0, y1 int
	}
	var active []hSpan
	var finished []hostDirtyRect

	for ty := 0; ty < rows; ty++ {
		y0 := ty * tile
		y1 := y0 + tile
		if y1 > imgH {
			y1 = imgH
		}
		var rowSpans []hSpan
		for tx := 0; tx < cols; tx++ {
			if !dirty[ty*cols+tx] {
				continue
			}
			x0 := tx * tile
			for tx+1 < cols && dirty[ty*cols+tx+1] {
				tx++
			}
			x1 := (tx + 1) * tile
			if x1 > imgW {
				x1 = imgW
			}
			rowSpans = append(rowSpans, hSpan{x0: x0, x1: x1, y0: y0, y1: y1})
		}

		// Extend active spans that match a span in this row; flush the rest.
		nextActive := make([]hSpan, 0, len(rowSpans))
		usedRow := make([]bool, len(rowSpans))
		for _, a := range active {
			merged := false
			for i, rs := range rowSpans {
				if !usedRow[i] && rs.x0 == a.x0 && rs.x1 == a.x1 {
					nextActive = append(nextActive, hSpan{x0: a.x0, x1: a.x1, y0: a.y0, y1: rs.y1})
					usedRow[i] = true
					merged = true
					break
				}
			}
			if !merged {
				finished = append(finished, hostDirtyRect{x0: a.x0, y0: a.y0, x1: a.x1, y1: a.y1})
			}
		}
		for i, rs := range rowSpans {
			if !usedRow[i] {
				nextActive = append(nextActive, rs)
			}
		}
		active = nextActive
	}
	for _, a := range active {
		finished = append(finished, hostDirtyRect{x0: a.x0, y0: a.y0, x1: a.x1, y1: a.y1})
	}
	return finished
}

// hostStreamEncoder tracks the previous RGBA frame for one WebSocket viewer
// and encodes either a full JPEG or coalesced dirty-rectangle JPEGs.
// Scratch buffers are reused across frames to minimize GC pressure at 20 FPS.
type hostStreamEncoder struct {
	prev         []byte
	width, height int
	lastFullLowQ bool
	lastRegionX  int
	lastRegionY  int
	lastScale    float64
	dirty        []bool
	frameBuf     bytes.Buffer
	payloadBuf   bytes.Buffer
	tileBuf      bytes.Buffer
}

func (e *hostStreamEncoder) remember(f desktopEnvViewerFrame) {
	if cap(e.prev) < len(f.pixels) {
		e.prev = make([]byte, len(f.pixels))
	}
	e.prev = e.prev[:len(f.pixels)]
	copy(e.prev, f.pixels)
	e.width, e.height = f.width, f.height
	e.lastRegionX, e.lastRegionY = f.region.X, f.region.Y
	e.lastScale = f.scale
}

// encode produces a binary WebSocket message or returns (nil, true, nil) when
// nothing changed. forceFullQ > 0 forces a full-frame encode at that quality
// (used for idle sharpness polish after low-quality motion).
func (e *hostStreamEncoder) encode(seq uint64, f desktopEnvViewerFrame, inflight int64, forceFullQ int) ([]byte, bool, error) {
	w, h := f.width, f.height
	if w <= 0 || h <= 0 || len(f.pixels) < w*h*4 {
		return nil, false, errDesktopEnvViewerFrame
	}
	img := &image.RGBA{Pix: f.pixels, Stride: w * 4, Rect: image.Rect(0, 0, w, h)}
	tile := hostStreamTileSize
	cols := (w + tile - 1) / tile
	rows := (h + tile - 1) / tile
	total := cols * rows

	canDiff := forceFullQ == 0 && len(e.prev) == len(f.pixels) && e.width == w && e.height == h
	changedCount := 0
	if canDiff {
		if cap(e.dirty) < total {
			e.dirty = make([]bool, total)
		} else {
			e.dirty = e.dirty[:total]
			for i := range e.dirty {
				e.dirty[i] = false
			}
		}
		stride := w * 4
		for ty := 0; ty < rows; ty++ {
			y0 := ty * tile
			y1 := y0 + tile
			if y1 > h {
				y1 = h
			}
			for tx := 0; tx < cols; tx++ {
				x0 := tx * tile
				x1 := x0 + tile
				if x1 > w {
					x1 = w
				}
				if viewerTileChanged(e.prev, f.pixels, stride, x0, y0, x1, y1) {
					e.dirty[ty*cols+tx] = true
					changedCount++
				}
			}
		}
		if changedCount == 0 {
			return nil, true, nil
		}
	}

	useFull := !canDiff || total == 0 || changedCount*100 >= total*hostStreamFullThreshold
	if useFull {
		if forceFullQ > 0 {
			// Idle polish frame: send lossless PNG (BestSpeed) to eliminate
			// JPEG 4:2:0 chroma subsampling blur on ClearType text & 1px UI lines.
			e.frameBuf.Reset()
			pngEnc := png.Encoder{CompressionLevel: png.BestSpeed}
			if err := pngEnc.Encode(&e.frameBuf, img); err != nil {
				return nil, false, err
			}
			e.remember(f)
			e.lastFullLowQ = false
			payload, err := packHostStreamMessage(hostStreamHeader{
				Seq:   seq,
				Mode:  "full",
				W:     w,
				H:     h,
				Scale: f.scale,
				OX:    f.region.X,
				OY:    f.region.Y,
				MIME:  "image/png",
				TS:    time.Now().UnixMilli(),
			}, e.frameBuf.Bytes())
			return payload, false, err
		}
		q := hostStreamQualityFull
		if inflight >= 2 {
			q = hostStreamQualityLow
		}
		e.frameBuf.Reset()
		if err := jpeg.Encode(&e.frameBuf, img, &jpeg.Options{Quality: q}); err != nil {
			return nil, false, err
		}
		e.remember(f)
		e.lastFullLowQ = true
		payload, err := packHostStreamMessage(hostStreamHeader{
			Seq:   seq,
			Mode:  "full",
			W:     w,
			H:     h,
			Scale: f.scale,
			OX:    f.region.X,
			OY:    f.region.Y,
			MIME:  "image/jpeg",
			TS:    time.Now().UnixMilli(),
		}, e.frameBuf.Bytes())
		return payload, false, err
	}

	rects := mergeDirtyTiles(e.dirty, cols, rows, tile, w, h)
	// Small dirty updates (typing, cursor blink, hover highlights) when the
	// link is uncongested are sent directly as lossless PNG so text stays
	// razor-sharp without triggering a full-screen PNG polish afterwards.
	useRectPNG := inflight == 0 && changedCount <= 12
	rectMIME := "image/jpeg"
	q := hostStreamQualityRect
	if inflight >= 2 {
		q = hostStreamQualityLow
	}
	e.payloadBuf.Reset()
	rectMeta := make([][5]int, 0, len(rects))
	pngEnc := png.Encoder{CompressionLevel: png.BestSpeed}
	for _, rc := range rects {
		sub := img.SubImage(image.Rect(rc.x0, rc.y0, rc.x1, rc.y1)).(*image.RGBA)
		e.tileBuf.Reset()
		if useRectPNG {
			rectMIME = "image/png"
			if err := pngEnc.Encode(&e.tileBuf, sub); err != nil {
				return nil, false, err
			}
		} else {
			if err := jpeg.Encode(&e.tileBuf, sub, &jpeg.Options{Quality: q}); err != nil {
				return nil, false, err
			}
		}
		b := e.tileBuf.Bytes()
		rectMeta = append(rectMeta, [5]int{rc.x0, rc.y0, rc.x1 - rc.x0, rc.y1 - rc.y0, len(b)})
		e.payloadBuf.Write(b)
	}
	e.remember(f)
	if !useRectPNG {
		e.lastFullLowQ = true
	}
	payload, err := packHostStreamMessage(hostStreamHeader{
		Seq:   seq,
		Mode:  "rects",
		W:     w,
		H:     h,
		Scale: f.scale,
		OX:    f.region.X,
		OY:    f.region.Y,
		MIME:  rectMIME,
		TS:    time.Now().UnixMilli(),
		Rects: rectMeta,
	}, e.payloadBuf.Bytes())
	return payload, false, err
}

func packHostStreamMessage(hdr hostStreamHeader, payload []byte) ([]byte, error) {
	head, err := json.Marshal(hdr)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 4+len(head)+len(payload))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(head)))
	copy(out[4:], head)
	copy(out[4+len(head):], payload)
	return out, nil
}

func clampHostStreamWidth(w int) int {
	if w <= 0 {
		return hostStreamDefaultMaxW
	}
	if w < hostStreamMinW {
		return hostStreamMinW
	}
	if w > hostStreamMaxW {
		return hostStreamMaxW
	}
	return w - w%2
}

// serveHostTicketStream upgrades the viewer to a low-latency, low-bandwidth
// binary WebSocket stream carrying coalesced dirty-rect JPEG deltas +
// bidirectional mouse/keyboard input.
func (s *desktopEnvService) serveHostTicketStream(w http.ResponseWriter, r *http.Request, item frameTicket) {
	if !s.frameTicketHolds(r) {
		log.Printf("[desktop-env] stream rejected (session not held): ticket_bot=%q remote=%s", item.BotID, r.RemoteAddr)
		http.Error(w, "interactive session is not held by this bot", http.StatusConflict)
		return
	}
	q := r.URL.Query()
	wantInput := q.Get("view_only") != "1"
	log.Printf("[desktop-env] stream open: ticket_bot=%q want_input=%t view_only=%q remote=%s", item.BotID, wantInput, q.Get("view_only"), r.RemoteAddr)
	reqW, _ := strconv.Atoi(strings.TrimSpace(q.Get("w")))
	var targetW atomic.Int32
	targetW.Store(int32(clampHostStreamWidth(reqW)))

	conn, err := hostStreamUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	var writeMu sync.Mutex
	writeText := func(v any) error {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(hostStreamWriteTimeout))
		return conn.WriteMessage(websocket.TextMessage, raw)
	}
	writeBinary := func(data []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(hostStreamWriteTimeout))
		return conn.WriteMessage(websocket.BinaryMessage, data)
	}

	if err := writeText(map[string]any{
		"type":  "hello",
		"proto": "maclaw-frame/1",
		"input": wantInput,
	}); err != nil {
		return
	}

	var (
		sentSeq            atomic.Uint64
		ackedSeq           atomic.Uint64
		paused             atomic.Bool
		humanControlActive atomic.Bool
		lastInputNano      atomic.Int64
		lastMoveErrLogNano atomic.Int64
		done               = make(chan struct{})
		wakeCh             = make(chan struct{}, 1)
	)
	humanControlActive.Store(wantInput)
	lastInputNano.Store(time.Now().UnixNano())
	wake := func() {
		select {
		case wakeCh <- struct{}{}:
		default:
		}
	}

	// Reader goroutine: handles frame_ack, resize, and low-latency input.
	go func() {
		defer close(done)
		for {
			msgType, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if msgType != websocket.TextMessage {
				continue
			}
			var msg hostStreamInputMsg
			if json.Unmarshal(raw, &msg) != nil {
				continue
			}
			switch msg.Type {
			case "frame_ack":
				prevAck := ackedSeq.Load()
				for {
					cur := ackedSeq.Load()
					if msg.Seq <= cur || ackedSeq.CompareAndSwap(cur, msg.Seq) {
						break
					}
				}
				// Only wake immediately if the capture loop was stalled on
				// backpressure; otherwise let the 50ms timer pace 20 FPS cleanly.
				if int64(sentSeq.Load())-int64(prevAck) >= hostStreamMaxInflight {
					wake()
				}
			case "resize":
				if msg.W > 0 {
					targetW.Store(int32(clampHostStreamWidth(msg.W)))
					wake()
				}
			case "pause":
				paused.Store(msg.Paused)
				if !msg.Paused {
					wake()
				}
			case "input":
				if !humanControlActive.Load() {
					log.Printf("[desktop-env] stream input denied (view_only): ticket_bot=%q action=%q", item.BotID, msg.Action)
					_ = writeText(map[string]any{"type": "control_revoked", "reason": "view_only"})
					continue
				}
				if s.botActivelyDriving(item.BotID) {
					log.Printf("[desktop-env] stream input denied (bot_active): ticket_bot=%q action=%q", item.BotID, msg.Action)
					_ = writeText(map[string]any{"type": "input_denied", "reason": "bot_active"})
					continue
				}
				lastInputNano.Store(time.Now().UnixNano())
				if err := s.applyHostStreamInput(r, item, msg); err == nil {
					s.slideFrameTicket(r)
					// Wake the capture loop immediately so the user sees the
					// effect of their click/keystroke on the very next tick.
					wake()
				} else {
					if msg.Action != "move" {
						log.Printf("[desktop-env] stream input failed: ticket_bot=%q action=%q pt=(%d,%d) scale=%.3f origin=(%d,%d) err=%v",
							item.BotID, msg.Action, msg.X, msg.Y, msg.Scale, msg.OriginX, msg.OriginY, err)
						_ = writeText(map[string]any{"type": "input_denied", "reason": err.Error()})
					} else {
						nowNano := time.Now().UnixNano()
						if nowNano-lastMoveErrLogNano.Load() >= int64(5*time.Second) {
							lastMoveErrLogNano.Store(nowNano)
							log.Printf("[desktop-env] stream move failed: ticket_bot=%q pt=(%d,%d) scale=%.3f origin=(%d,%d) err=%v",
								item.BotID, msg.X, msg.Y, msg.Scale, msg.OriginX, msg.OriginY, err)
						}
					}
				}
			}
		}
	}()

	var (
		enc            hostStreamEncoder
		stillCount     int
		idleWarned     bool
		lastTicketTick = time.Now()
		lastStreamErr  string
		lastErrSentAt  time.Time
	)
	reportStreamErr := func(err error) {
		if err == nil {
			return
		}
		msg := err.Error()
		if msg == "" {
			msg = "capture failed"
		}
		if msg != lastStreamErr || time.Since(lastErrSentAt) >= 5*time.Second {
			lastStreamErr = msg
			lastErrSentAt = time.Now()
			log.Printf("[desktop-env] stream capture error: ticket_bot=%q err=%q", item.BotID, msg)
			_ = writeText(map[string]any{"type": "stream_error", "reason": msg})
		}
	}
	timer := time.NewTimer(0)
	defer timer.Stop()

	for {
		select {
		case <-done:
			return
		case <-wakeCh:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			stillCount = 0
		case <-timer.C:
		}

		// Human idle auto-revoke (3 min default, 30s advance warning).
		if humanControlActive.Load() && hostStreamHumanIdleTimeout > 0 {
			idle := time.Since(time.Unix(0, lastInputNano.Load()))
			if idle >= hostStreamHumanIdleTimeout {
				humanControlActive.Store(false)
				log.Printf("[desktop-env] stream control revoked (idle_timeout): ticket_bot=%q idle=%s", item.BotID, idle.Round(time.Second))
				_ = writeText(map[string]any{"type": "control_revoked", "reason": "idle_timeout"})
			} else if !idleWarned && hostStreamHumanIdleWarnBefore > 0 && idle >= hostStreamHumanIdleTimeout-hostStreamHumanIdleWarnBefore {
				idleWarned = true
				rem := int((hostStreamHumanIdleTimeout - idle).Seconds())
				if rem < 1 {
					rem = 1
				}
				_ = writeText(map[string]any{"type": "idle_warning", "seconds": rem})
			} else if idleWarned && idle < hostStreamHumanIdleTimeout-hostStreamHumanIdleWarnBefore {
				idleWarned = false
			}
		}

		// Verify the bot still holds the session, slide the ticket, and send
		// a lightweight keepalive so proxies/tunnels never drop idle streams.
		if time.Since(lastTicketTick) >= hostStreamTicketRefresh {
			if !s.frameTicketHolds(r) {
				log.Printf("[desktop-env] stream closed (session_released): ticket_bot=%q", item.BotID)
				_ = writeText(map[string]any{"type": "closed", "reason": "session_released"})
				return
			}
			s.slideFrameTicket(r)
			if err := writeText(map[string]any{"type": "ping"}); err != nil {
				return
			}
			lastTicketTick = time.Now()
		}

		// Pause capture completely while the viewer tab is hidden (0 CPU, 0 bytes).
		if paused.Load() {
			timer.Reset(hostStreamIdleStep3)
			continue
		}

		// Backpressure: don't build up a queue of stale frames on slow links.
		sent := sentSeq.Load()
		acked := ackedSeq.Load()
		inflight := int64(sent) - int64(acked)
		if inflight >= hostStreamMaxInflight {
			timer.Reset(hostStreamMinInterval)
			continue
		}

		frame, err := desktopEnvCaptureViewerFrame(s, int(targetW.Load()))
		if err != nil {
			reportStreamErr(err)
			timer.Reset(hostStreamIdleStep2)
			continue
		}

		// If the last full frame was sent at lower motion quality and the
		// screen has now been still for ~250ms, send one sharp polish frame.
		polishQ := 0
		if enc.lastFullLowQ && stillCount >= 4 && inflight == 0 {
			polishQ = hostStreamQualityPolish
		}

		nextSeq := sent + 1
		payload, unchanged, err := enc.encode(nextSeq, frame, inflight, polishQ)
		if err != nil {
			reportStreamErr(err)
			timer.Reset(hostStreamIdleStep1)
			continue
		}
		lastStreamErr = ""
		if unchanged {
			stillCount++
			interval := hostStreamMinInterval
			switch {
			case stillCount >= 40:
				interval = hostStreamIdleStep3
			case stillCount >= 15:
				interval = hostStreamIdleStep2
			case stillCount >= 5:
				interval = hostStreamIdleStep1
			}
			timer.Reset(interval)
			continue
		}

		if polishQ == 0 {
			stillCount = 0
		} else {
			stillCount++
		}
		sentSeq.Store(nextSeq)
		if err := writeBinary(payload); err != nil {
			return
		}
		timer.Reset(hostStreamMinInterval)
	}
}

func (s *desktopEnvService) applyHostStreamInput(r *http.Request, item frameTicket, msg hostStreamInputMsg) error {
	hold, held := desktopenv.Hold{}, false
	if s != nil && s.lock != nil {
		hold, held = s.lock.BotHold(item.BotID)
	}
	if !held || hold.User == iosSimSessionUser {
		return fmt.Errorf("interactive session is not held by this bot")
	}
	args, err := buildHostViewerInputArgs(msg.Action, msg.Text, msg.Key, msg.X, msg.Y, msg.X2, msg.Y2, msg.DX, msg.DY, msg.Scale, msg.OriginX, msg.OriginY)
	if err != nil {
		return err
	}
	return applyDesktopInput(s.input, args)
}

func buildHostViewerInputArgs(action, text, key string, x, y, x2, y2, dx, dy int, scale float64, originX, originY int) ([]string, error) {
	switch strings.TrimSpace(action) {
	case "type":
		if text == "" {
			return nil, fmt.Errorf("invalid input")
		}
		return []string{"type", text}, nil
	case "key":
		keys := desktopEnvViewerKeys(key)
		if len(keys) == 0 {
			return nil, fmt.Errorf("invalid input")
		}
		return append([]string{"key"}, keys...), nil
	case "drag":
		sx, sy := desktopEnvViewerPoint(x, y, scale, originX, originY)
		ex, ey := desktopEnvViewerPoint(x2, y2, scale, originX, originY)
		return []string{"drag", fmt.Sprintf("%d", sx), fmt.Sprintf("%d", sy), fmt.Sprintf("%d", ex), fmt.Sprintf("%d", ey)}, nil
	case "scroll":
		sx, sy := desktopEnvViewerPoint(x, y, scale, originX, originY)
		sdx := desktopEnvViewerDelta(dx, scale)
		sdy := desktopEnvViewerDelta(dy, scale)
		return []string{"scroll", fmt.Sprintf("%d", sx), fmt.Sprintf("%d", sy), fmt.Sprintf("%d", sdy), fmt.Sprintf("%d", sdx)}, nil
	case "click", "right_click", "double_click", "move":
		sx, sy := desktopEnvViewerPoint(x, y, scale, originX, originY)
		return []string{action, fmt.Sprintf("%d", sx), fmt.Sprintf("%d", sy)}, nil
	default:
		sx, sy := desktopEnvViewerPoint(x, y, scale, originX, originY)
		return []string{action, fmt.Sprintf("%d", sx), fmt.Sprintf("%d", sy)}, nil
	}
}
