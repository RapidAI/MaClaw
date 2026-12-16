package desktopd

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// The browser-facing half of the redroid H.264 stream: the player page and
// the video socket beside it.
//
// The route is the noVNC tunnel route with a second kind, so the Hub
// handoff proxy carries it with the path shape it already uses for the
// Linux desktop:
//
//	GET /v1/desktops/tunnel/<userKey>/h264/h264.html   the player page
//	GET /v1/desktops/tunnel/<userKey>/h264/h264        the video socket
//
// The credential is the gate token in the published URL's userinfo: the Hub
// proxy hands it back as the Authorization bearer. It is derived from the
// desktopd key and this display only.

// redroidH264Conn is the socket of one viewer. It is an interface so a
// test can drive a viewer without a network.
type redroidH264Conn interface {
	WriteMessage(messageType int, data []byte) error
	ReadMessage() (messageType int, data []byte, err error)
	SetWriteDeadline(t time.Time) error
	Close() error
}

// redroidH264Upgrader accepts the stream socket. The bearer is the
// credential, so the origin does not have to match.
var redroidH264Upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 64 * 1024,
	CheckOrigin:     func(r *http.Request) bool { return true },
}

// redroidH264Page is the player document. The app's own player derives the
// socket from this URL and never loads the page; a browser that opens it
// directly gets the same URL and a note.
const redroidH264Page = `<!doctype html><meta charset=utf-8>` +
	`<meta name=viewport content="width=device-width,initial-scale=1">` +
	`<title>android screen</title>` +
	`<body style="font:14px system-ui;margin:2rem;color:#333">` +
	`<p>这个地址是 MaClaw 桌面端的 H.264 画面流。桌面端会自己连接它。</p>` +
	`<p>The app player connects to this stream itself.</p></body>`

// serveRedroidH264 serves one display's H.264 stream.
func (s *Service) serveRedroidH264(w http.ResponseWriter, r *http.Request, userKey, rest string) {
	if s == nil || r == nil || r.URL == nil {
		http.NotFound(w, r)
		return
	}
	userKey = strings.TrimSpace(userKey)
	if userKey == "" || !desktop.ValidUserKey(userKey) {
		http.NotFound(w, r)
		return
	}
	view, ok := s.redroidDisplayByUserKey(userKey)
	if !ok {
		http.NotFound(w, r)
		return
	}
	want := s.redroidH264Token(userKey)
	got := bearerToken(r)
	if want == "" || len(got) != len(want) || subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	switch strings.TrimPrefix(rest, "/") {
	case "h264.html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "ALLOWALL")
		w.Header().Set("Content-Security-Policy", "frame-ancestors *")
		_, _ = w.Write([]byte(redroidH264Page))
	case "h264":
		s.streamRedroidH264(w, r, view)
	default:
		http.NotFound(w, r)
	}
}

// streamRedroidH264 upgrades one viewer and streams the display to it.
func (s *Service) streamRedroidH264(w http.ResponseWriter, r *http.Request, view redroidDisplay) {
	query := r.URL.Query()
	wantInput := query.Get("input") == "1" && query.Get("view_only") != "1"
	conn, err := redroidH264Upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	viewer := &redroidH264Viewer{conn: conn}
	viewer.cond = sync.NewCond(&viewer.mu)
	key := redroidH264EncoderKey(view.TenantID, view.DesktopUser)
	enc := s.redroidH264EncoderFor(view, key)
	viewer.enc = enc
	enc.subscribe(viewer)
	defer func() {
		enc.unsubscribe(viewer)
		viewer.close()
		_ = conn.Close()
	}()

	width, height := redroidH264Scale(view.Width, view.Height, 0)
	hello := map[string]any{
		"type":          "hello",
		"proto":         "maclaw-h264/1",
		"width":         width,
		"height":        height,
		"fps":           redroidH264FPS,
		"mode":          "annexb",
		"input":         wantInput,
		"clipboard":     false,
		"display_state": "running",
		// The device size is the adb coordinate space. The encoded
		// picture is smaller, so a viewer that maps a touch needs this.
		"device_width":  view.Width,
		"device_height": view.Height,
		"device_name":   desktop.BotDesktopTypeName(view.DesktopType),
	}
	if !view.ADBReady {
		hello["display_state"] = "display_stopped"
	}
	if err := conn.WriteMessage(websocket.TextMessage, mustJSON(hello)); err != nil {
		return
	}
	if !view.ADBReady {
		// A stopped device is not a broken stream: the player shows the
		// asleep state and stops instead of retrying a black channel.
		_ = conn.WriteMessage(websocket.TextMessage, mustJSON(map[string]any{
			"type":  "display_state",
			"state": "display_stopped",
		}))
		return
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		viewer.readLoop()
	}()
	viewer.sendLoop()
	viewer.close()
	wg.Wait()
}

// sendLoop writes the queued access units to the viewer.
func (v *redroidH264Viewer) sendLoop() {
	for {
		frame, ok := v.next()
		if !ok {
			return
		}
		header := redroidH264Header{
			Seq:   frame.Seq,
			Key:   frame.Key,
			TS:    frame.TS,
			Codec: frame.Codec,
			W:     v.width(),
			H:     v.height(),
		}
		payload, err := redroidH264Message(header, frame.Data)
		if err != nil {
			return
		}
		_ = v.conn.SetWriteDeadline(time.Now().Add(redroidH264WriteTimeout))
		if err := v.conn.WriteMessage(websocket.BinaryMessage, payload); err != nil {
			return
		}
	}
}

// width is the encoded width of the stream.
func (v *redroidH264Viewer) width() int {
	if v.enc == nil {
		return 0
	}
	width, height := v.enc.size()
	w, _ := redroidH264Scale(width, height, 0)
	return w
}

// height is the encoded height of the stream.
func (v *redroidH264Viewer) height() int {
	if v.enc == nil {
		return 0
	}
	width, height := v.enc.size()
	_, h := redroidH264Scale(width, height, 0)
	return h
}

// readLoop reads the viewer's control messages.
func (v *redroidH264Viewer) readLoop() {
	for {
		kind, data, err := v.conn.ReadMessage()
		if err != nil {
			return
		}
		if kind != websocket.TextMessage {
			continue
		}
		var message struct {
			Type   string `json:"type"`
			Reason string `json:"reason"`
			Seq    uint64 `json:"seq"`
			Events []struct {
				T    string  `json:"t"`
				X    float64 `json:"x"`
				Y    float64 `json:"y"`
				DX   float64 `json:"dx"`
				DY   float64 `json:"dy"`
				Down bool    `json:"down"`
			} `json:"events"`
		}
		if err := json.Unmarshal(data, &message); err != nil {
			continue
		}
		switch message.Type {
		case "request_keyframe":
			// The encoder writes a key frame every GOP, so the request is
			// answered by the next one. Asking the encoder to restart
			// would cost more than it saves.
			v.mu.Lock()
			v.needKey = true
			v.mu.Unlock()
		case "input":
			v.handleInput(message.Events)
		case "release":
			v.mu.Lock()
			v.pointerSet = false
			v.mu.Unlock()
		}
	}
}

// handleInput turns the player's normalized pointer events into the
// android input the device understands.
func (v *redroidH264Viewer) handleInput(events []struct {
	T    string  `json:"t"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	DX   float64 `json:"dx"`
	DY   float64 `json:"dy"`
	Down bool    `json:"down"`
}) {
	if v.enc == nil || v.enc.view.ADBPort <= 0 {
		return
	}
	for _, event := range events {
		switch event.T {
		case "down":
			v.mu.Lock()
			v.pointer = v.devicePoint(event.X, event.Y)
			v.pointerSet = true
			v.mu.Unlock()
		case "up":
			v.mu.Lock()
			start, had := v.pointer, v.pointerSet
			end := v.devicePoint(event.X, event.Y)
			v.pointerSet = false
			v.mu.Unlock()
			if !had {
				continue
			}
			dx, dy := end[0]-start[0], end[1]-start[1]
			if dx*dx+dy*dy <= redroidH264TapSlop*redroidH264TapSlop {
				v.inject(map[string]any{"action": "tap", "x": end[0], "y": end[1]})
				continue
			}
			v.inject(map[string]any{
				"action": "swipe", "x1": start[0], "y1": start[1],
				"x2": end[0], "y2": end[1], "duration_ms": 300,
			})
		case "wheel":
			// A wheel is a scroll on a phone: one swipe in the direction
			// the wheel turned.
			dy := int(event.DY)
			if dy == 0 {
				continue
			}
			start := v.pointer
			if !v.pointerSet {
				continue
			}
			step := dy
			if step > 0 {
				step = -step
			}
			v.inject(map[string]any{
				"action": "swipe", "x1": start[0], "y1": start[1],
				"x2": start[0], "y2": start[1] + step, "duration_ms": 300,
			})
		}
	}
}

// redroidH264TapSlop is how far a touch may travel and still be a tap, in
// device pixels.
const redroidH264TapSlop = 24

// devicePoint maps a normalized player coordinate onto the device's own
// pixels.
func (v *redroidH264Viewer) devicePoint(x, y float64) [2]int {
	if v.enc == nil {
		return [2]int{}
	}
	width, height := v.enc.view.Width, v.enc.view.Height
	if width <= 0 || height <= 0 {
		return [2]int{}
	}
	px := int(x*float64(width-1) + 0.5)
	py := int(y*float64(height-1) + 0.5)
	if px < 0 {
		px = 0
	}
	if px > width-1 {
		px = width - 1
	}
	if py < 0 {
		py = 0
	}
	if py > height-1 {
		py = height - 1
	}
	return [2]int{px, py}
}

// inject sends one android input to the device.
func (v *redroidH264Viewer) inject(request map[string]any) {
	if v.enc == nil || v.enc.svc == nil {
		return
	}
	spec := redroidH264SpecOf(v.enc.view.TenantID, v.enc.view.DesktopUser)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, ok, err := v.enc.svc.redroidInputCtl(ctx, spec, request); err != nil || !ok {
		return
	}
}

// mustJSON encodes one control message.
func mustJSON(value any) []byte {
	raw, err := json.Marshal(value)
	if err != nil {
		return []byte("{}")
	}
	return raw
}

// redroidH264SpecName is the device name the hello reports.
func redroidH264SpecName(view redroidDisplay) string {
	if view.DesktopType == "" {
		return ""
	}
	return fmt.Sprintf("%s %dx%d", view.DesktopType, view.Width, view.Height)
}
