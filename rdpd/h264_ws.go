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
	targetH := srcH * targetW / srcW
	if targetH < 240 {
		targetH = 240
	}
	targetW -= targetW % 2
	targetH -= targetH % 2

	fps := 20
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
		"vdd_installed": vddInstalled,
	})
	log.Printf("[rdpd-h264] ws open display=%s role=%s can_input=%v src=%dx%d target=%dx%d fps=%d codec=%s vdd=%v",
		displayID, role, canInput, srcW, srcH, targetW, targetH, fps, detectedCodec, vddInstalled)
	if role == RoleHumanTakeover && canInput {
		_ = writeJSONMsg(map[string]any{
			"type":   "lease",
			"holder": "you",
			"input":  true,
		})
	}

	bitrate := h264BitrateForWidth(targetW)
	if rawBR := strings.TrimSpace(q.Get("bitrate")); rawBR != "" {
		bitrate = rawBR
	}
	if q.Get("relay") == "1" {
		bitrate = h264RelayBitrateForWidth(targetW)
	}
	enc, err := StartH264Encoder(H264EncoderConfig{
		Width:   targetW,
		Height:  targetH,
		FPS:     fps,
		Bitrate: bitrate,
		Codec:   detectedCodec,
	})
	if err != nil {
		log.Printf("[rdpd-h264] encoder start failed display=%s codec=%s size=%dx%d fps=%d err=%v",
			displayID, detectedCodec, targetW, targetH, fps, err)
		_ = writeJSONMsg(map[string]any{"type": "error", "code": "H264_START_FAILED", "message": err.Error()})
		return
	}
	defer enc.Close()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	// Push encoded Annex B H.264 envelopes to WebSocket client.
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case u, ok := <-enc.Output():
				if !ok {
					return
				}
				env, err := EncodeH264Envelope(enc.NextHeader(u), u.Data)
				if err != nil {
					continue
				}
				if err := writeBinMsg(env); err != nil {
					log.Printf("[rdpd-h264] ws close display=%s reason=video_write_err err=%v", displayID, err)
					cancel()
					return
				}
			}
		}
	}()

	var liveSrcW, liveSrcH atomic.Int64
	liveSrcW.Store(int64(srcW))
	liveSrcH.Store(int64(srcH))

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

	// Feed captured desktop frames into the encoder at target fps.
	// Uses FrameSnapshot.RGBA directly when available (zero PNG decode) and
	// drops static desktops down to ~2fps to save Hub and CPU bandwidth.
	go func() {
		interval := time.Second / time.Duration(fps)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		scaled := image.NewRGBA(image.Rect(0, 0, targetW, targetH))
		var lastSnap *FrameSnapshot
		var lastSentAt time.Time
		hasFrame := false
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				snap := wk.capture.LatestFrame()
				if snap == nil || (len(snap.RGBA) == 0 && len(snap.PNG) == 0) {
					continue
				}
				now := time.Now()
				if hasFrame && snap == lastSnap && now.Sub(lastSentAt) < 500*time.Millisecond {
					continue
				}
				if snap != lastSnap || !hasFrame {
					var src image.Image
					if snap.Width > 0 && snap.Height > 0 && len(snap.RGBA) >= snap.Width*snap.Height*4 {
						// Zero-PNG fast path straight from raw RGBA pixels.
						src = &image.RGBA{
							Pix:    snap.RGBA[:snap.Width*snap.Height*4],
							Stride: snap.Width * 4,
							Rect:   image.Rect(0, 0, snap.Width, snap.Height),
						}
					} else {
						img, _, decErr := image.Decode(bytes.NewReader(snap.PNG))
						if decErr != nil {
							continue
						}
						src = img
					}
					b := src.Bounds()
					if b.Dx() > 0 && b.Dy() > 0 {
						liveSrcW.Store(int64(b.Dx()))
						liveSrcH.Store(int64(b.Dy()))
					}
					if b.Dx() == targetW && b.Dy() == targetH {
						draw.Draw(scaled, scaled.Bounds(), src, b.Min, draw.Src)
					} else {
						xdraw.ApproxBiLinear.Scale(scaled, scaled.Bounds(), src, b, draw.Src, nil)
					}
					lastSnap = snap
					hasFrame = true
				}
				if err := enc.WriteRGBA(scaled.Pix); err != nil {
					log.Printf("[rdpd-h264] ws close display=%s reason=encoder_write_err err=%v", displayID, err)
					cancel()
					return
				}
				lastSentAt = now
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
			X       float64 `json:"x"`
			Y       float64 `json:"y"`
			DeltaY  float64 `json:"delta_y"`
			Button  int     `json:"button"`
			Code    string  `json:"code"`
			Text    string  `json:"text"`
			TextUTF string  `json:"text_utf8"`
			Events  []struct {
				T    string  `json:"t"`
				B    string  `json:"b"`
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
			continue
		}
		// Handle batched DesktopBotH264Player input messages: {type:"input", seq, events:[{t,b,x,y,dx,dy,code,down}]}.
		if msg.Type == "input" && len(msg.Events) > 0 {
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
				if targetW > 0 && targetH > 0 && (targetW != sw || targetH != sh) {
					return rawX * float64(sw) / float64(targetW), rawY * float64(sh) / float64(targetH)
				}
				return rawX, rawY
			}
			for _, ev := range msg.Events {
				if wk.input == nil {
					break
				}
				x, y := scaleXY(ev.X, ev.Y)
				btn := 0
				switch strings.ToLower(strings.TrimSpace(ev.B)) {
				case "middle":
					btn = 1
				case "right":
					btn = 2
				}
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

func h264BitrateForWidth(w int) string {
	switch {
	case w >= 3840:
		return "10M"
	case w >= 2560:
		return "6M"
	case w >= 1920:
		return "3M"
	case w >= 1280:
		return "1500k"
	default:
		return "900k"
	}
}

// h264RelayBitrateForWidth applies a tighter bitrate cap when streaming via Hub relay.
func h264RelayBitrateForWidth(w int) string {
	switch {
	case w >= 3840:
		return "5M"
	case w >= 2560:
		return "3500k"
	case w >= 1920:
		return "2M"
	case w >= 1280:
		return "1M"
	default:
		return "600k"
	}
}
