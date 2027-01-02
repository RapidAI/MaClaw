package rdpd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	_ "image/png"
	"log"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
	"github.com/gorilla/websocket"
	xdraw "golang.org/x/image/draw"
)

var h264WSUpgrader = websocket.Upgrader{
	ReadBufferSize:  8192,
	WriteBufferSize: 64 * 1024,
	CheckOrigin:     func(r *http.Request) bool { return true },
}

func (s *Server) handleH264WS(w http.ResponseWriter, r *http.Request, authBearer func(*http.Request) bool) {
	q := r.URL.Query()
	displayID := strings.TrimSpace(q.Get("display_id"))
	if displayID == "" {
		displayID = "primary"
	}
	wantInput := q.Get("input") == "1"
	role := RoleObserver
	canInput := false
	sessionID := strings.TrimSpace(q.Get("session_id"))
	if sessionID == "" {
		sessionID = fmt.Sprintf("ws-%d", time.Now().UnixNano())
	}

	// Authenticate via either signed DataGrantTicket (?ticket=...) or Bearer token.
	if rawTicket := strings.TrimSpace(q.Get("ticket")); rawTicket != "" {
		s.mu.Lock()
		secret := s.ticketSecret
		s.mu.Unlock()
		if len(secret) == 0 {
			writeJSON(w, http.StatusUnauthorized, mrdp.ErrorPayload{Code: mrdp.ErrUnauthorized, Detail: "ticket verification not configured"})
			return
		}
		ticket, err := mrdp.VerifyTicket(secret, rawTicket, time.Now())
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, mrdp.ErrorPayload{Code: mrdp.ErrUnauthorized, Detail: err.Error()})
			return
		}
		if ticket.TicketID != "" {
			sessionID = ticket.TicketID
		}
		if ticket.DisplayID != "" {
			displayID = ticket.DisplayID
		}
		switch ticket.Role {
		case "human", string(RoleHumanTakeover):
			if wantInput {
				role = RoleHumanTakeover
				canInput = true
			}
		case "bot", string(RoleMBotAgent):
			if wantInput {
				role = RoleMBotAgent
				canInput = true
			}
		default:
			role = RoleObserver
			canInput = false
		}
	} else {
		ok := authBearer(r)
		if !ok {
			if tok := strings.TrimSpace(q.Get("token")); tok != "" && mrdp.EqualTokenDigest(tok, s.tokenDigest) {
				ok = true
			}
		}
		if !ok {
			writeJSON(w, http.StatusUnauthorized, mrdp.ErrorPayload{Code: mrdp.ErrUnauthorized})
			return
		}
		if wantInput {
			role = RoleHumanTakeover
			canInput = true
		}
	}

	wk, err := s.worker(displayID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, mrdp.ErrorPayload{Code: mrdp.ErrDisplayUnavailable, Detail: err.Error()})
		return
	}

	_, detectedCodec, probeErr := ProbeH264Encoder()
	if probeErr != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"code":   "H264_ENCODER_UNAVAILABLE",
			"detail": probeErr.Error(),
		})
		return
	}

	// Determine target width / fps (always even for H.264 yuv420p).
	// Prefer monitor size, then latest captured frame size, before 1280x720 fallback
	// so click coordinate scaling matches the real desktop resolution.
	srcW, srcH := 1280, 720
	if monitors := wk.capture.Monitors(); len(monitors) > 0 && monitors[0].Width > 0 && monitors[0].Height > 0 {
		srcW, srcH = monitors[0].Width, monitors[0].Height
	} else if snap := wk.capture.LatestFrame(); snap != nil && snap.Width > 0 && snap.Height > 0 {
		srcW, srcH = snap.Width, snap.Height
	}
	targetW := srcW
	if rawW, err := strconv.Atoi(strings.TrimSpace(q.Get("w"))); err == nil && rawW >= 320 {
		targetW = rawW
	}
	if targetW > 3840 {
		targetW = 3840
	}
	if targetW > srcW {
		targetW = srcW
	}
	targetH := srcH * targetW / srcW
	if targetH < 240 {
		targetH = 240
	}
	targetW -= targetW % 2
	targetH -= targetH % 2

	fps := 30
	if rawFPS, err := strconv.Atoi(strings.TrimSpace(q.Get("fps"))); err == nil && rawFPS >= 5 && rawFPS <= 60 {
		fps = rawFPS
	}

	conn, err := h264WSUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	// Acquire human takeover lease when allowed (pauses MBot input until disconnect).
	if role == RoleHumanTakeover && canInput {
		authz := s.controlGate.AcquireHumanTakeover(sessionID, true)
		if !authz.Allowed {
			role = RoleObserver
			canInput = false
		} else {
			defer s.controlGate.ReleaseHumanTakeover(sessionID)
		}
	}

	var writeMu sync.Mutex
	writeJSONMsg := func(v any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return conn.WriteJSON(v)
	}
	writeBinMsg := func(data []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return conn.WriteMessage(websocket.BinaryMessage, data)
	}

	vddInstalled := IsParsecVDDInstalled()
	isRelay := q.Get("relay") == "1"
	explicitBR := strings.TrimSpace(q.Get("bitrate"))
	bitrateFor := func(w int) string {
		if isRelay {
			return h264RelayBitrateForWidth(w)
		}
		if explicitBR != "" {
			return explicitBR
		}
		return h264BitrateForWidth(w)
	}

	enc, err := StartH264Encoder(H264EncoderConfig{
		Width:   targetW,
		Height:  targetH,
		FPS:     fps,
		Bitrate: bitrateFor(targetW),
		Codec:   detectedCodec,
	})
	if err != nil {
		log.Printf("[rdpd-h264] encoder start failed display=%s codec=%s size=%dx%d fps=%d err=%v",
			displayID, detectedCodec, targetW, targetH, fps, err)
		_ = writeJSONMsg(map[string]any{"type": "error", "code": "H264_START_FAILED", "message": err.Error()})
		return
	}

	_ = writeJSONMsg(map[string]any{
		"type":          "hello",
		"proto":         "mrdp/2",
		"width":         targetW,
		"height":        targetH,
		"device_width":  srcW,
		"device_height": srcH,
		"device_name":   s.executorID,
		"role":          string(role),
		"input":         canInput,
		"can_input":     canInput,
		"codec":         detectedCodec,
		"hw":            enc.IsHardware(),
		"encoder":       enc.EncoderName(),
		"vdd_installed": vddInstalled,
	})
	log.Printf("[rdpd-h264] ws open display=%s role=%s can_input=%v src=%dx%d target=%dx%d fps=%d codec=%s hw=%v encoder=%q vdd=%v",
		displayID, role, canInput, srcW, srcH, targetW, targetH, fps, detectedCodec, enc.IsHardware(), enc.EncoderName(), vddInstalled)
	if role == RoleHumanTakeover && canInput {
		_ = writeJSONMsg(map[string]any{
			"type":   "lease",
			"holder": "you",
			"input":  true,
		})
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	var gotFirstOutput atomic.Bool
	var lastInputNano atomic.Int64
	var activeGen atomic.Uint64
	var sentUnits atomic.Int64
	var sentBytes atomic.Int64
	var encCalls atomic.Int64
	var encTotalUS atomic.Int64
	activeGen.Store(1)

	// Push encoded Annex B H.264 envelopes from the active encoder to WebSocket.
	// Using a generation counter allows seamless in-band resolution swaps without
	// closing the WebSocket or flashing a black frame on the client.
	pumpOutput := func(e *H264Encoder, gen uint64) {
		for {
			select {
			case <-ctx.Done():
				return
			case u, ok := <-e.Output():
				if !ok {
					return
				}
				if activeGen.Load() != gen {
					continue
				}
				gotFirstOutput.Store(true)
				env, err := EncodeH264Envelope(e.NextHeader(u), u.Data)
				if err != nil {
					continue
				}
				if err := writeBinMsg(env); err != nil {
					log.Printf("[rdpd-h264] ws close display=%s reason=video_write_err err=%v", displayID, err)
					cancel()
					return
				}
				sentUnits.Add(1)
				sentBytes.Add(int64(len(env)))
			}
		}
	}
	go pumpOutput(enc, 1)

	var liveSrcW, liveSrcH atomic.Int64
	liveSrcW.Store(int64(srcW))
	liveSrcH.Store(int64(srcH))
	var liveTargetW, liveTargetH atomic.Int64
	liveTargetW.Store(int64(targetW))
	liveTargetH.Store(int64(targetH))
	reconfigCh := make(chan int, 1)
	keyReqCh := make(chan struct{}, 1)

	// Push lightweight local cursor position updates (~30Hz, only on change)
	// for observer/view sessions; operate sessions use the controller's 0ms native cursor.
	if !(role == RoleHumanTakeover && canInput) {
		go func() {
			ticker := time.NewTicker(33 * time.Millisecond)
			defer ticker.Stop()
			var lastX, lastY float64
			var lastVis bool
			hasSent := false
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					nx, ny, vis := CurrentCursorNormalized(int(liveSrcW.Load()), int(liveSrcH.Load()))
					if hasSent && vis == lastVis && (!vis || (nx == lastX && ny == lastY)) {
						continue
					}
					hasSent = true
					lastX, lastY, lastVis = nx, ny, vis
					if err := writeJSONMsg(map[string]any{
						"type":    "cursor_pos",
						"x":       nx,
						"y":       ny,
						"visible": vis,
					}); err != nil {
						log.Printf("[rdpd-h264] ws close display=%s reason=cursor_write_err err=%v", displayID, err)
						cancel()
						return
					}
				}
			}
		}()
	}

	// Feed captured desktop frames into the encoder immediately when a new
	// frame arrives (0ms polling beat delay via FrameNotify when available),
	// never throttling before the first keyframe is emitted and dropping truly
	// static desktops to ~2fps keepalive.
	go func() {
		defer func() {
			if enc != nil {
				_ = enc.Close()
			}
		}()
		type frameNotifier interface {
			FrameNotify() <-chan struct{}
		}
		type captureStatsProvider interface {
			CaptureStats() (method string, capMS int64)
		}
		notifier, hasNotifier := wk.capture.(frameNotifier)
		statsProv, hasStatsProv := wk.capture.(captureStatsProvider)
		minInterval := time.Second / time.Duration(fps)
		ticker := time.NewTicker(minInterval)
		defer ticker.Stop()
		statsTicker := time.NewTicker(5 * time.Second)
		defer statsTicker.Stop()
		curTargetW, curTargetH := targetW, targetH
		scaled := image.NewRGBA(image.Rect(0, 0, curTargetW, curTargetH))
		var lastSnap *FrameSnapshot
		var lastSentAt time.Time
		hasFrame := false
		pushFrame := func(force bool) bool {
			snap := wk.capture.LatestFrame()
			if snap == nil || (len(snap.RGBA) == 0 && len(snap.PNG) == 0) {
				return true
			}
			now := time.Now()
			if !force && hasFrame && gotFirstOutput.Load() && snap == lastSnap && now.Sub(lastSentAt) < 500*time.Millisecond {
				return true
			}
			// Pace back-to-back new frames to target fps (or 2x speed during active input).
			pace := minInterval
			if now.UnixNano()-lastInputNano.Load() < int64(1500*time.Millisecond) && pace > 16*time.Millisecond {
				pace = 16 * time.Millisecond
			}
			if !force && hasFrame && gotFirstOutput.Load() && snap != lastSnap && now.Sub(lastSentAt) < pace {
				return true
			}
			framePix := scaled.Pix
			if snap != lastSnap || !hasFrame {
				if snap.Width > 0 && snap.Height > 0 && len(snap.RGBA) >= snap.Width*snap.Height*4 {
					liveSrcW.Store(int64(snap.Width))
					liveSrcH.Store(int64(snap.Height))
					rawPix := snap.RGBA[:snap.Width*snap.Height*4]
					if snap.Width == curTargetW && snap.Height == curTargetH {
						framePix = rawPix
					} else if snap.Width == curTargetW*2 && snap.Height == curTargetH*2 {
						// Parallel 2x2 integer box downsample (e.g. 4K -> 1080p).
						downsample2xRGBA(rawPix, snap.Width, scaled.Pix, curTargetW, curTargetH)
					} else {
						src := &image.RGBA{
							Pix:    rawPix,
							Stride: snap.Width * 4,
							Rect:   image.Rect(0, 0, snap.Width, snap.Height),
						}
						scaleRGBAParallel(src, scaled)
					}
				} else {
					img, _, decErr := image.Decode(bytes.NewReader(snap.PNG))
					if decErr != nil {
						return true
					}
					b := img.Bounds()
					if b.Dx() > 0 && b.Dy() > 0 {
						liveSrcW.Store(int64(b.Dx()))
						liveSrcH.Store(int64(b.Dy()))
					}
					if b.Dx() == curTargetW && b.Dy() == curTargetH {
						draw.Draw(scaled, scaled.Bounds(), img, b.Min, draw.Src)
					} else {
						xdraw.ApproxBiLinear.Scale(scaled, scaled.Bounds(), img, b, draw.Src, nil)
					}
				}
				lastSnap = snap
				hasFrame = true
			} else if snap.Width == curTargetW && snap.Height == curTargetH && len(snap.RGBA) >= snap.Width*snap.Height*4 {
				framePix = snap.RGBA[:snap.Width*snap.Height*4]
			}
			encStart := time.Now()
			if err := enc.WriteRGBA(framePix); err != nil {
				log.Printf("[rdpd-h264] ws close display=%s reason=encoder_write_err err=%v", displayID, err)
				cancel()
				return false
			}
			encCalls.Add(1)
			encTotalUS.Add(time.Since(encStart).Microseconds())
			lastSentAt = now
			return true
		}

		// Push initial frame immediately without waiting for the first tick.
		if !pushFrame(true) {
			return
		}
		for {
			var notifyCh <-chan struct{}
			if hasNotifier {
				notifyCh = notifier.FrameNotify()
			}
			select {
			case <-ctx.Done():
				return
			case <-keyReqCh:
				if enc != nil {
					enc.RequestKeyFrame()
				}
				if !pushFrame(true) {
					return
				}
			case reqW := <-reconfigCh:
				sw, sh := int(liveSrcW.Load()), int(liveSrcH.Load())
				if sw <= 0 || sh <= 0 {
					sw, sh = srcW, srcH
				}
				newW := reqW
				if newW < 320 {
					newW = 320
				}
				if newW > 3840 {
					newW = 3840
				}
				if newW > sw {
					newW = sw
				}
				newH := sh * newW / sw
				if newH < 240 {
					newH = 240
				}
				newW -= newW % 2
				newH -= newH % 2
				if newW == curTargetW && newH == curTargetH {
					continue
				}
				newEnc, startErr := StartH264Encoder(H264EncoderConfig{
					Width:   newW,
					Height:  newH,
					FPS:     fps,
					Bitrate: bitrateFor(newW),
					Codec:   detectedCodec,
				})
				if startErr != nil {
					log.Printf("[rdpd-h264] in-band reconfig %dx%d failed: %v (keeping %dx%d)", newW, newH, startErr, curTargetW, curTargetH)
					continue
				}
				gen := activeGen.Add(1)
				go pumpOutput(newEnc, gen)
				oldEnc := enc
				enc = newEnc
				go oldEnc.Close()
				curTargetW, curTargetH = newW, newH
				liveTargetW.Store(int64(curTargetW))
				liveTargetH.Store(int64(curTargetH))
				scaled = image.NewRGBA(image.Rect(0, 0, curTargetW, curTargetH))
				hasFrame = false
				lastSnap = nil
				gotFirstOutput.Store(false)
				log.Printf("[rdpd-h264] in-band reconfig display=%s target=%dx%d bitrate=%s", displayID, curTargetW, curTargetH, bitrateFor(curTargetW))
				_ = writeJSONMsg(map[string]any{
					"type":          "hello",
					"proto":         "mrdp/2",
					"width":         curTargetW,
					"height":        curTargetH,
					"device_width":  sw,
					"device_height": sh,
					"device_name":   s.executorID,
					"role":          string(role),
					"input":         canInput,
					"can_input":     canInput,
					"codec":         detectedCodec,
					"hw":            enc.IsHardware(),
					"encoder":       enc.EncoderName(),
					"vdd_installed": vddInstalled,
				})
				if !pushFrame(true) {
					return
				}
			case <-statsTicker.C:
				units := sentUnits.Swap(0)
				nBytes := sentBytes.Swap(0)
				calls := encCalls.Swap(0)
				totUS := encTotalUS.Swap(0)
				avgEncMS := 0.0
				if calls > 0 {
					avgEncMS = float64(totUS) / float64(calls) / 1000.0
				}
				capMethod := "unknown"
				var capMS int64
				if hasStatsProv {
					capMethod, capMS = statsProv.CaptureStats()
				}
				log.Printf("[rdpd-h264] stats display=%s target=%dx%d fps=%.1f cap_ms=%d enc_ms=%.1f kb/s=%.0f method=%s hw=%v",
					displayID, curTargetW, curTargetH, float64(units)/5.0, capMS, avgEncMS, float64(nBytes)*8.0/5000.0, capMethod, enc.IsHardware())
			case <-notifyCh:
				if !pushFrame(false) {
					return
				}
			case <-ticker.C:
				if !pushFrame(false) {
					return
				}
			}
		}
	}()

	// Read control / input messages from client, gated by DesktopControlGate.
	for {
		_, payload, err := conn.ReadMessage()
		if err != nil {
			log.Printf("[rdpd-h264] ws close display=%s reason=client_disconnect err=%v", displayID, err)
			cancel()
			return
		}
		var msg struct {
			Type    string  `json:"type"`
			Kind    string  `json:"kind"`
			Width   int     `json:"width"`
			X       float64 `json:"x"`
			Y       float64 `json:"y"`
			DeltaY  float64 `json:"delta_y"`
			Button  int     `json:"button"`
			Code    string  `json:"code"`
			Text    string  `json:"text"`
			TextUTF string  `json:"text_utf8"`
			Events  []struct {
				T    string  `json:"t"`
				B    any     `json:"b"`
				X    float64 `json:"x"`
				Y    float64 `json:"y"`
				DX   float64 `json:"dx"`
				DY   float64 `json:"dy"`
				Code string  `json:"code"`
				Down *bool   `json:"down"`
				Text string  `json:"text"`
			} `json:"events"`
		}
		if err := json.Unmarshal(payload, &msg); err != nil {
			continue
		}
		if msg.Type == "ping" {
			_ = writeJSONMsg(map[string]any{"type": "pong"})
			continue
		}
		if msg.Type == "request_keyframe" {
			select {
			case keyReqCh <- struct{}{}:
			default:
			}
			continue
		}
		if msg.Type == "set_resolution" && msg.Width >= 320 {
			// Replace any pending target width so rapid preset clicks jump directly to latest.
			select {
			case <-reconfigCh:
			default:
			}
			reconfigCh <- msg.Width
			continue
		}
		// Handle batched DesktopBotH264Player input messages: {type:"input", seq, events:[{t,b,x,y,dx,dy,code,down}]}.
		if msg.Type == "input" && len(msg.Events) > 0 {
			lastInputNano.Store(time.Now().UnixNano())
			authz := s.controlGate.AuthorizeInput(role, sessionID, canInput)
			if !authz.Allowed {
				_ = writeJSONMsg(map[string]any{
					"type":    "error",
					"code":    authz.Code,
					"message": authz.Message,
				})
				continue
			}
			scaleXY := func(rawX, rawY float64) (float64, float64) {
				sw, sh := int(liveSrcW.Load()), int(liveSrcH.Load())
				if rawX >= 0 && rawX <= 1 && rawY >= 0 && rawY <= 1 && sw > 1 && sh > 1 {
					return rawX * float64(sw-1), rawY * float64(sh-1)
				}
				tw, th := int(liveTargetW.Load()), int(liveTargetH.Load())
				if tw > 0 && th > 0 && (tw != sw || th != sh) {
					return rawX * float64(sw) / float64(tw), rawY * float64(sh) / float64(th)
				}
				return rawX, rawY
			}
			for _, ev := range msg.Events {
				if wk.input == nil {
					break
				}
				x, y := scaleXY(ev.X, ev.Y)
				btn := parseH264MouseButton(ev.B)
				switch strings.ToLower(strings.TrimSpace(ev.T)) {
				case "move", "down", "up":
					_ = wk.input.ExecuteAction(ctx, mrdp.BotAction{
						Kind:   strings.ToLower(strings.TrimSpace(ev.T)),
						X:      x,
						Y:      y,
						Button: btn,
					}, nil)
				case "wheel":
					_ = wk.input.ExecuteAction(ctx, mrdp.BotAction{
						Kind:   "wheel",
						X:      x,
						Y:      y,
						DeltaY: ev.DY,
					}, nil)
				case "key":
					// Skip key-up duplicates when backend sends press+release on "key".
					if ev.Down != nil && !*ev.Down {
						continue
					}
					_ = wk.input.ExecuteAction(ctx, mrdp.BotAction{
						Kind: "key",
						Code: ev.Code,
					}, nil)
				case "text", "text_commit":
					if ev.Text != "" {
						_ = wk.input.TextCommit(ctx, mrdp.TextCommit{TextUTF8: ev.Text})
					}
				}
			}
			continue
		}
		kind := strings.TrimSpace(msg.Kind)
		if kind == "" {
			kind = strings.TrimSpace(msg.Type)
		}
		if kind == "" {
			continue
		}
		lastInputNano.Store(time.Now().UnixNano())
		authz := s.controlGate.AuthorizeInput(role, sessionID, canInput)
		if !authz.Allowed {
			_ = writeJSONMsg(map[string]any{
				"type":    "error",
				"code":    authz.Code,
				"message": authz.Message,
			})
			continue
		}
		// Scale normalized [0..1] coords to native screen pixels when needed.
		x, y := msg.X, msg.Y
		if x >= 0 && x <= 1 && y >= 0 && y <= 1 && srcW > 1 && srcH > 1 {
			x = x * float64(srcW-1)
			y = y * float64(srcH-1)
		}
		if kind == "text_commit" || kind == "text" {
			text := msg.TextUTF
			if text == "" {
				text = msg.Text
			}
			if wk.input != nil {
				_ = wk.input.TextCommit(ctx, mrdp.TextCommit{TextUTF8: text})
			}
			continue
		}
		if wk.input != nil {
			_ = wk.input.ExecuteAction(ctx, mrdp.BotAction{
				Kind:   kind,
				X:      x,
				Y:      y,
				DeltaY: msg.DeltaY,
				Button: msg.Button,
				Code:   msg.Code,
				Text:   msg.Text,
			}, nil)
		}
	}
}

// parseH264MouseButton maps both X11 button numbers sent by DesktopBotH264Player
// (1=left, 2=middle, 3=right) and legacy string names ("left"|"middle"|"right")
// into WindowsInputBackend's 0=left, 1=middle, 2=right convention.
func parseH264MouseButton(raw any) int {
	switch v := raw.(type) {
	case float64:
		switch int(v) {
		case 2:
			return 1 // middle
		case 3:
			return 2 // right
		default:
			return 0 // left (1)
		}
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "middle", "2":
			return 1
		case "right", "3":
			return 2
		default:
			return 0
		}
	default:
		return 0
	}
}

// scaleRGBAParallel scales src into dst across horizontal strips in parallel
// so non-2x ratios (e.g. 4K -> 2560x1440 or 4K -> 1280x720) stay fast and crisp.
func scaleRGBAParallel(src, dst *image.RGBA) {
	sb, db := src.Bounds(), dst.Bounds()
	srcW, srcH := sb.Dx(), sb.Dy()
	dstW, dstH := db.Dx(), db.Dy()
	if srcW <= 0 || srcH <= 0 || dstW <= 0 || dstH <= 0 {
		return
	}
	// Dedicated exact 3:2 integer bilinear fast path (e.g. 3840x2160 -> 2560x1440):
	// maps each 3x3 source block to a 2x2 destination block with fixed /16 weights
	// and zero lookup tables, ~4x faster than generic bilinear.
	if sb.Min.X == 0 && sb.Min.Y == 0 && db.Min.X == 0 && db.Min.Y == 0 &&
		srcW*2 == dstW*3 && srcH*2 == dstH*3 && dstW%2 == 0 && dstH%2 == 0 &&
		len(src.Pix) >= srcH*src.Stride && len(dst.Pix) >= dstH*dst.Stride {
		downsample3to2RGBA(src.Pix, src.Stride, dst.Pix, dst.Stride, dstW, dstH)
		return
	}
	// Fast 8-bit integer bilinear (zero float) so non-integer ratios keep
	// even, sharp text strokes without nearest-neighbor aliasing.
	x0s := make([]int, dstW)
	x1s := make([]int, dstW)
	xws := make([]int, dstW)
	for x := 0; x < dstW; x++ {
		fx := ((x*2 + 1) * srcW * 128) / dstW - 128
		if fx < 0 {
			fx = 0
		}
		x0 := fx >> 8
		if x0 >= srcW-1 {
			x0 = srcW - 1
			x0s[x], x1s[x], xws[x] = x0*4, x0*4, 0
		} else {
			x0s[x], x1s[x], xws[x] = x0*4, (x0+1)*4, fx&0xff
		}
	}
	scaleRows := func(dy0, dy1 int) {
		for dy := dy0; dy < dy1; dy++ {
			fy := ((dy*2 + 1) * srcH * 128) / dstH - 128
			if fy < 0 {
				fy = 0
			}
			y0 := fy >> 8
			y1 := y0 + 1
			wy := fy & 0xff
			if y0 >= srcH-1 {
				y0, y1, wy = srcH-1, srcH-1, 0
			}
			wy0 := 256 - wy
			r0 := src.Pix[y0*src.Stride : y0*src.Stride+srcW*4]
			r1 := src.Pix[y1*src.Stride : y1*src.Stride+srcW*4]
			dRow := dst.Pix[dy*dst.Stride : dy*dst.Stride+dstW*4]
			for x := 0; x < dstW; x++ {
				sp0, sp1, wx := x0s[x], x1s[x], xws[x]
				wx0 := 256 - wx
				w00 := wx0 * wy0
				w10 := wx * wy0
				w01 := wx0 * wy
				w11 := wx * wy
				dp := x * 4
				dRow[dp] = byte((int(r0[sp0])*w00 + int(r0[sp1])*w10 + int(r1[sp0])*w01 + int(r1[sp1])*w11 + 32768) >> 16)
				dRow[dp+1] = byte((int(r0[sp0+1])*w00 + int(r0[sp1+1])*w10 + int(r1[sp0+1])*w01 + int(r1[sp1+1])*w11 + 32768) >> 16)
				dRow[dp+2] = byte((int(r0[sp0+2])*w00 + int(r0[sp1+2])*w10 + int(r1[sp0+2])*w01 + int(r1[sp1+2])*w11 + 32768) >> 16)
				dRow[dp+3] = 255
			}
		}
	}
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	if workers <= 1 || dstH < 64 {
		scaleRows(0, dstH)
		return
	}
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		dy0 := i * dstH / workers
		dy1 := (i + 1) * dstH / workers
		go func(y0, y1 int) {
			defer wg.Done()
			scaleRows(y0, y1)
		}(dy0, dy1)
	}
	wg.Wait()
}

// downsample3to2RGBA performs a parallel exact 3:2 integer bilinear downscale
// (e.g. 3840x2160 -> 2560x1440), mapping each 3x3 source block to 2x2 dst pixels.
func downsample3to2RGBA(src []byte, srcStride int, dst []byte, dstStride, dstW, dstH int) {
	blocksY := dstH / 2
	blocksX := dstW / 2
	runBlocks := func(by0, by1 int) {
		for by := by0; by < by1; by++ {
			sy := by * 3
			dy := by * 2
			r0 := src[sy*srcStride : sy*srcStride+blocksX*12]
			r1 := src[(sy+1)*srcStride : (sy+1)*srcStride+blocksX*12]
			r2 := src[(sy+2)*srcStride : (sy+2)*srcStride+blocksX*12]
			d0 := dst[dy*dstStride : dy*dstStride+dstW*4]
			d1 := dst[(dy+1)*dstStride : (dy+1)*dstStride+dstW*4]
			for bx := 0; bx < blocksX; bx++ {
				sp := bx * 12
				dp := bx * 8
				// BCE hints: prove slice bounds once per 3x3 -> 2x2 block.
				_ = r0[sp+10]
				_ = r1[sp+10]
				_ = r2[sp+10]
				_ = d0[dp+7]
				_ = d1[dp+7]
				// Pre-load 3x3 R,G,B (offset +0,+1,+2) and combine with fixed /16 weights:
				// (0,0) = (9*s00 + 3*s01 + 3*s10 + 1*s11 + 8) >> 4
				// (0,1) = (3*s01 + 9*s02 + 1*s11 + 3*s12 + 8) >> 4
				// (1,0) = (3*s10 + 1*s11 + 9*s20 + 3*s21 + 8) >> 4
				// (1,1) = (1*s11 + 3*s12 + 3*s21 + 9*s22 + 8) >> 4
				for c := 0; c < 3; c++ {
					s00 := uint32(r0[sp+c])
					s01 := uint32(r0[sp+4+c])
					s02 := uint32(r0[sp+8+c])
					s10 := uint32(r1[sp+c])
					s11 := uint32(r1[sp+4+c])
					s12 := uint32(r1[sp+8+c])
					s20 := uint32(r2[sp+c])
					s21 := uint32(r2[sp+4+c])
					s22 := uint32(r2[sp+8+c])
					d0[dp+c] = byte((9*s00 + 3*s01 + 3*s10 + s11 + 8) >> 4)
					d0[dp+4+c] = byte((3*s01 + 9*s02 + s11 + 3*s12 + 8) >> 4)
					d1[dp+c] = byte((3*s10 + s11 + 9*s20 + 3*s21 + 8) >> 4)
					d1[dp+4+c] = byte((s11 + 3*s12 + 3*s21 + 9*s22 + 8) >> 4)
				}
				d0[dp+3] = 255
				d0[dp+7] = 255
				d1[dp+3] = 255
				d1[dp+7] = 255
			}
		}
	}
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	if workers <= 1 || blocksY < 32 {
		runBlocks(0, blocksY)
		return
	}
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		by0 := i * blocksY / workers
		by1 := (i + 1) * blocksY / workers
		go func(a, b int) {
			defer wg.Done()
			runBlocks(a, b)
		}(by0, by1)
	}
	wg.Wait()
}

// downsample2xRGBA performs a parallel 2x2 integer box filter (e.g. 3840x2160 -> 1920x1080).
func downsample2xRGBA(src []byte, srcW int, dst []byte, dstW, dstH int) {
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	if workers <= 1 || dstH < 64 {
		downsample2xRGBARange(src, srcW, dst, dstW, 0, dstH)
		return
	}
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		y0 := i * dstH / workers
		y1 := (i + 1) * dstH / workers
		go func(startY, endY int) {
			defer wg.Done()
			downsample2xRGBARange(src, srcW, dst, dstW, startY, endY)
		}(y0, y1)
	}
	wg.Wait()
}

func downsample2xRGBARange(src []byte, srcW int, dst []byte, dstW, y0, y1 int) {
	srcStride := srcW * 4
	dstStride := dstW * 4
	for y := y0; y < y1; y++ {
		sRow0 := src[y*2*srcStride : y*2*srcStride+srcStride]
		sRow1 := src[(y*2+1)*srcStride : (y*2+1)*srcStride+srcStride]
		dRow := dst[y*dstStride : y*dstStride+dstStride]
		for x := 0; x < dstW; x++ {
			sx := x * 8
			dx := x * 4
			_ = sRow0[sx+6]
			_ = sRow1[sx+6]
			_ = dRow[dx+3]
			dRow[dx+0] = byte((uint32(sRow0[sx+0]) + uint32(sRow0[sx+4]) + uint32(sRow1[sx+0]) + uint32(sRow1[sx+4]) + 2) >> 2)
			dRow[dx+1] = byte((uint32(sRow0[sx+1]) + uint32(sRow0[sx+5]) + uint32(sRow1[sx+1]) + uint32(sRow1[sx+5]) + 2) >> 2)
			dRow[dx+2] = byte((uint32(sRow0[sx+2]) + uint32(sRow0[sx+6]) + uint32(sRow1[sx+2]) + uint32(sRow1[sx+6]) + 2) >> 2)
			dRow[dx+3] = 255
		}
	}
}

func h264BitrateForWidth(w int) string {
	switch {
	case w >= 3840:
		return "28M"
	case w >= 2560:
		return "14M"
	case w >= 1920:
		return "8M"
	case w >= 1280:
		return "4M"
	default:
		return "1500k"
	}
}

// h264RelayBitrateForWidth applies a tighter bitrate cap when streaming via Hub relay.
func h264RelayBitrateForWidth(w int) string {
	switch {
	case w >= 3840:
		return "3500k"
	case w >= 2560:
		return "2500k"
	case w >= 1920:
		return "1600k"
	case w >= 1280:
		return "900k"
	default:
		return "500k"
	}
}
