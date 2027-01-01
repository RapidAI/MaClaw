package rdpd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	_ "image/png"
	"net/http"
	"strconv"
	"strings"
	"sync"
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
	sessionID := fmt.Sprintf("ws-%d", time.Now().UnixNano())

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
	srcW, srcH := 1280, 720
	if monitors := wk.capture.Monitors(); len(monitors) > 0 && monitors[0].Width > 0 && monitors[0].Height > 0 {
		srcW, srcH = monitors[0].Width, monitors[0].Height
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

	_ = writeJSONMsg(map[string]any{
		"type":          "hello",
		"proto":         "mrdp/2",
		"width":         targetW,
		"height":        targetH,
		"device_width":  srcW,
		"device_height": srcH,
		"device_name":   s.executorID,
		"role":          string(role),
		"can_input":     canInput,
		"codec":         detectedCodec,
	})

	enc, err := StartH264Encoder(H264EncoderConfig{
		Width:   targetW,
		Height:  targetH,
		FPS:     fps,
		Bitrate: h264BitrateForWidth(targetW),
		Codec:   detectedCodec,
	})
	if err != nil {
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
					cancel()
					return
				}
			}
		}
	}()

	// Feed captured desktop frames into ffmpeg at target fps.
	go func() {
		interval := time.Second / time.Duration(fps)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		scaled := image.NewRGBA(image.Rect(0, 0, targetW, targetH))
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				snap := wk.capture.LatestFrame()
				if snap == nil || len(snap.PNG) == 0 {
					continue
				}
				img, _, decErr := image.Decode(bytes.NewReader(snap.PNG))
				if decErr != nil {
					continue
				}
				b := img.Bounds()
				if b.Dx() == targetW && b.Dy() == targetH {
					if r, ok := img.(*image.RGBA); ok {
						if err := enc.WriteRGBA(r.Pix); err != nil {
							return
						}
						continue
					}
					draw.Draw(scaled, scaled.Bounds(), img, b.Min, draw.Src)
				} else {
					xdraw.ApproxBiLinear.Scale(scaled, scaled.Bounds(), img, b, draw.Src, nil)
				}
				if err := enc.WriteRGBA(scaled.Pix); err != nil {
					return
				}
			}
		}
	}()

	// Read control / input messages from client, gated by DesktopControlGate.
	for {
		_, payload, err := conn.ReadMessage()
		if err != nil {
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
		return "20M"
	case w >= 2560:
		return "12M"
	case w >= 1920:
		return "6M"
	case w >= 1280:
		return "3M"
	default:
		return "1500k"
	}
}
