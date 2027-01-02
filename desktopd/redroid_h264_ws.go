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

// redroidH264Page is the standalone interactive player document for
// redroid H.264 streams. Both mobile WebView and direct browser windows
// load this page and connect to the sibling /h264 WebSocket.
const redroidH264Page = `<!doctype html><meta charset=utf-8>` +
	`<meta name=viewport content="width=device-width,initial-scale=1,maximum-scale=1,user-scalable=no">` +
	`<title>android screen</title>` +
	`<style>html,body{margin:0;height:100%;background:#111;overflow:hidden}` +
	`#s{position:absolute;inset:0;width:100%;height:100%;object-fit:contain;outline:none;touch-action:none;cursor:default}` +
	`#m{position:absolute;inset:0;display:flex;align-items:center;justify-content:center;color:#ddd;background:#111;font:14px/1.6 system-ui,sans-serif;text-align:center;padding:0 24px;z-index:1}</style>` +
	`<canvas id=s tabindex=0></canvas><div id=m>正在连接设备画面…</div>` +
	`<script>"use strict";` +
	`const Q=new URLSearchParams(location.search),WANT_INPUT=Q.get("view_only")!=="1"&&(Q.get("view_only")==="0"||Q.get("input")==="1");` +
	`const canvas=document.getElementById("s"),ctx=canvas.getContext("2d"),msg=document.getElementById("m"),td=new TextDecoder();` +
	`let ws=null,dec=null,needKey=true,seq=1,inputOn=false,fails=0,gotFrame=false,stopped=false,lastPaint=0,lastKeyReq=0,wheelAcc=[0,0];` +
	`function showMsg(t){msg.textContent=t;msg.style.display=t?"flex":"none"}` +
	`function send(type,extra){if(ws&&ws.readyState===1)ws.send(JSON.stringify(Object.assign({type},extra||{})))}` +
	`function reqKey(){const now=performance.now();if(now-lastKeyReq<500)return;lastKeyReq=now;send("request_keyframe")}` +
	`function sendEvents(events){if(!inputOn||!events.length)return;send("input",{seq:seq++,events})}` +
	`function resetDec(){try{dec&&dec.state!=="closed"&&dec.close()}catch(_){}dec=null;needKey=true}` +
	`function pt(e){const r=canvas.getBoundingClientRect(),w=canvas.width||1,h=canvas.height||1,sc=Math.min(r.width/w,r.height/h)||1,ox=(r.width-w*sc)/2,oy=(r.height-h*sc)/2;return{x:Math.min(1,Math.max(0,(e.clientX-r.left-ox)/(w*sc))),y:Math.min(1,Math.max(0,(e.clientY-r.top-oy)/(h*sc)))}}` +
	`function onVideo(buf){if(typeof VideoDecoder==="undefined"){showMsg("当前浏览器不支持 H.264 画面解码");return}` +
	`const dv=new DataView(buf),hl=dv.getUint32(0),pl=dv.getUint32(4);const h=JSON.parse(td.decode(new Uint8Array(buf,8,hl)));const data=new Uint8Array(buf,8+hl,pl);` +
	`if(!dec||dec.state==="closed"){if(!h.key){reqKey();return}` +
	`dec=new VideoDecoder({output:f=>{try{if(canvas.width!==f.displayWidth)canvas.width=f.displayWidth;if(canvas.height!==f.displayHeight)canvas.height=f.displayHeight;ctx.drawImage(f,0,0);gotFrame=true;fails=0;lastPaint=performance.now();showMsg("")}finally{f.close()}},error:()=>{resetDec();reqKey()}});` +
	`dec.configure({codec:h.codec||"avc1.42C029",optimizeForLatency:true});needKey=true}` +
	`if(needKey&&!h.key){reqKey();return}if(dec.decodeQueueSize>4&&!h.key){needKey=true;reqKey();return}if(h.key)needKey=false;` +
	`try{dec.decode(new EncodedVideoChunk({type:h.key?"key":"delta",timestamp:h.ts||0,data}))}catch(_){resetDec();reqKey()}}` +
	`function connect(){stopped=false;const url=location.href.split("#")[0].replace(/^http/,"ws").replace(/h264\.html.*$/,"h264")+(WANT_INPUT?"?input=1":"");` +
	`ws=new WebSocket(url);ws.binaryType="arraybuffer";` +
	`ws.onmessage=e=>{if(e.data instanceof ArrayBuffer){onVideo(e.data);return}try{const m=JSON.parse(e.data);if(m.type==="hello"){inputOn=WANT_INPUT&&!!m.input;send("request_keyframe");if(m.display_state&&m.display_state!=="running"){stopped=true;showMsg("设备画面未运行")}}else if(m.type==="display_state"&&m.state!=="running"){stopped=true;showMsg("设备画面未运行")}}catch(_){}};` +
	`ws.onclose=()=>{ws=null;inputOn=false;resetDec();if(stopped){setTimeout(connect,5000);return}fails++;showMsg("画面连接中断，正在重连…");setTimeout(connect,Math.min(5000,500*fails))}}` +
	`canvas.addEventListener("pointerdown",e=>{if(!inputOn)return;canvas.focus();try{canvas.setPointerCapture(e.pointerId)}catch(_){}sendEvents([Object.assign({t:"down",b:1},pt(e))]);e.preventDefault()});` +
	`canvas.addEventListener("pointerup",e=>{if(!inputOn)return;sendEvents([Object.assign({t:"up",b:1},pt(e))]);e.preventDefault()});` +
	`canvas.addEventListener("pointercancel",()=>{if(inputOn)send("release")});` +
	`window.addEventListener("blur",()=>{if(inputOn)send("release")});` +
	`canvas.addEventListener("contextmenu",e=>e.preventDefault());` +
	`canvas.addEventListener("wheel",e=>{if(!inputOn)return;e.preventDefault();const k=e.deltaMode===1?33:e.deltaMode===2?400:1;wheelAcc[0]+=e.deltaX*k;wheelAcc[1]+=e.deltaY*k;const dx=Math.trunc(wheelAcc[0]/100),dy=Math.trunc(wheelAcc[1]/100);if(dx||dy){wheelAcc[0]-=dx*100;wheelAcc[1]-=dy*100;sendEvents([Object.assign({t:"wheel",dx,dy},pt(e))])}},{passive:false});` +
	`window.addEventListener("keydown",e=>{if(!inputOn)return;if(e.key==="Backspace"||e.key==="Enter"||e.key==="Escape"||e.key==="Tab"||e.key==="Delete"||e.key==="Home"||e.key.startsWith("Arrow")){e.preventDefault();sendEvents([{t:"key",code:e.code,down:true}]);return}if(!e.ctrlKey&&!e.metaKey&&!e.altKey&&e.key&&e.key.length===1){e.preventDefault();sendEvents([{t:"text",text:e.key}])}});` +
	`connect();</script>`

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
	viewer := &redroidH264Viewer{conn: conn, viewOnly: !wantInput}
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
			// One line, then the socket is done. A slow viewer used to
			// leave this loop with no record of why the picture stopped.
			v.noteOnce("write", "desktopd: h264 write failed: %v", err)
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
			// A binary frame on the control socket is not a pointer. The
			// picture still has to keep flowing, and one bad client must
			// not print a line for every frame it sends.
			v.noteOnce("frame", "desktopd: h264 dropped a control frame that was not text")
			continue
		}
		var message struct {
			Type   string               `json:"type"`
			Reason string               `json:"reason"`
			Seq    uint64               `json:"seq"`
			Events []redroidH264Pointer `json:"events"`
		}
		if err := json.Unmarshal(data, &message); err != nil {
			// A bad payload is one viewer's mistake. The picture and the
			// next control message still matter, so the read continues.
			// The first failure is enough: a stuck client must not fill
			// the log one line per frame.
			v.noteOnce("json", "desktopd: h264 dropped a control message that was not JSON: %v", err)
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
			if v.viewOnly {
				continue
			}
			v.handleInput(message.Events)
		case "release":
			if v.viewOnly {
				continue
			}
			v.mu.Lock()
			v.pointerSet = false
			v.mu.Unlock()
		}
	}
}

// redroidH264Pointer is one player control event. X and Y are pointers so
// a real top-left coordinate (0, 0) is not the same as a wheel that omitted
// both fields. A missing pair falls back; a present zero does not.
type redroidH264Pointer struct {
	T    string   `json:"t"`
	X    *float64 `json:"x"`
	Y    *float64 `json:"y"`
	DX   float64  `json:"dx"`
	DY   float64  `json:"dy"`
	Down bool     `json:"down"`
	Code string   `json:"code"`
	Text string   `json:"text"`
}

// redroidAndroidKeyCode maps common DOM KeyboardEvent.code names to
// Android KeyEvent keycodes for redroid H.264 keyboard input.
func redroidAndroidKeyCode(code string) (int, bool) {
	switch code {
	case "Backspace":
		return 67, true
	case "Enter", "NumpadEnter":
		return 66, true
	case "Escape":
		return 4, true // KEYCODE_BACK
	case "Tab":
		return 61, true
	case "Space":
		return 62, true
	case "ArrowUp":
		return 19, true
	case "ArrowDown":
		return 20, true
	case "ArrowLeft":
		return 21, true
	case "ArrowRight":
		return 22, true
	case "Home":
		return 3, true // KEYCODE_HOME
	case "Delete":
		return 112, true
	default:
		return 0, false
	}
}

// handleInput turns the player's normalized pointer events into the
// android input the device understands.
func (v *redroidH264Viewer) handleInput(events []redroidH264Pointer) {
	if v.enc == nil || v.enc.view.ADBPort <= 0 {
		return
	}
	for _, event := range events {
		switch event.T {
		case "down":
			x, y := pointerNorm(event.X, event.Y)
			v.mu.Lock()
			v.pointer = v.devicePoint(x, y)
			v.pointerSet = true
			v.pointerDownAt = time.Now()
			v.mu.Unlock()
		case "up":
			x, y := pointerNorm(event.X, event.Y)
			v.mu.Lock()
			start, had, downAt := v.pointer, v.pointerSet, v.pointerDownAt
			end := v.devicePoint(x, y)
			v.pointerSet = false
			v.mu.Unlock()
			if !had {
				continue
			}
			dx, dy := end[0]-start[0], end[1]-start[1]
			heldMS := int(time.Since(downAt).Milliseconds())
			if dx*dx+dy*dy <= redroidH264TapSlop*redroidH264TapSlop {
				if !downAt.IsZero() && heldMS >= 500 {
					dur := heldMS
					if dur > 2000 {
						dur = 2000
					}
					v.input(map[string]any{
						"action": "swipe", "x1": float64(end[0]), "y1": float64(end[1]),
						"x2": float64(end[0]), "y2": float64(end[1]), "duration_ms": float64(dur),
					})
					continue
				}
				v.input(map[string]any{"action": "tap", "x": float64(end[0]), "y": float64(end[1])})
				continue
			}
			dur := 300
			if !downAt.IsZero() && heldMS > 0 {
				dur = heldMS
				if dur < 80 {
					dur = 80
				} else if dur > 1500 {
					dur = 1500
				}
			}
			v.input(map[string]any{
				"action": "swipe", "x1": float64(start[0]), "y1": float64(start[1]),
				"x2": float64(end[0]), "y2": float64(end[1]), "duration_ms": float64(dur),
			})
		case "wheel":
			// The player sends one integer notch per 100 normalized
			// pixels, not a device-pixel travel. A phone has no wheel, so
			// the finger moves the other way: dy > 0 ends above the start
			// (content moves up, revealing what is below) and dx > 0 ends
			// left of the start. Either axis is enough; a wheel before the
			// first press uses the coordinates on the event.
			//
			// The swipe itself leaves this loop. adb shell input swipe
			// does not return until the finger has travelled, and a
			// blocked read drops the next frame and the next click.
			v.enqueueWheelSwipe(event.X, event.Y, event.DX, event.DY)
		case "key":
			if !event.Down {
				continue
			}
			if code, ok := redroidAndroidKeyCode(event.Code); ok {
				v.input(map[string]any{"action": "key", "code": float64(code)})
			}
		case "text":
			if event.Text != "" {
				v.input(map[string]any{"action": "text", "text": event.Text})
			}
		}
	}
}

// redroidH264TapSlop is how far a touch may travel and still be a tap, in
// device pixels.
const redroidH264TapSlop = 24

// redroidH264WheelNotch is how far one player wheel notch travels, as a
// fraction of the device edge. The player counts one notch per 100
// normalized pixels, so a bare notch is one device pixel and never moves
// a list. A fifth of the edge stays inside the picture and above the tap
// slop.
const redroidH264WheelNotch = 0.2

// redroidH264WheelMaxNotches caps one swipe so a burst cannot fling the
// finger off the far edge in a single gesture.
const redroidH264WheelMaxNotches = 8

// redroidH264WheelQueueCap is how many different-point swipes may wait
// behind the one in flight. A trackpad coast that jumps points would
// otherwise append forever, and adb would still be injecting after the
// finger stopped. Past the cap the newest gesture replaces the last
// waiting one: the queue cannot grow, and the latest flick still travels.
const redroidH264WheelQueueCap = 8

// redroidH264WheelSwipeMS is how long one wheel finger travels. The
// picture path uses the same 80ms: long enough that Android treats it as
// a scroll rather than a tap, short enough that the next coalesced swipe
// is not still travelling when it starts. A drag keeps the slower 300ms.
const redroidH264WheelSwipeMS = 80

// devicePoint maps a normalized player coordinate onto the device's own
// pixels. A non-finite coordinate is not a point: int(NaN) is the minimum
// int, which would survive the range checks below and inject an off-picture
// swipe.
func (v *redroidH264Viewer) devicePoint(x, y float64) [2]int {
	if v.enc == nil {
		return [2]int{}
	}
	width, height := v.enc.view.Width, v.enc.view.Height
	if width <= 0 || height <= 0 {
		return [2]int{}
	}
	if !finiteNorm(x) || !finiteNorm(y) {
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

// injectWheelSwipe turns one wheel event into a short swipe. dx and dy
// are player notches. The finger moves against the wheel, matching the
// viewer's own wheel-to-swipe gesture, and the end stays on the picture.
func (v *redroidH264Viewer) injectWheelSwipe(x, y *float64, dx, dy float64) {
	notchesX, notchesY := wheelNotches(dx), wheelNotches(dy)
	if notchesX == 0 && notchesY == 0 {
		return
	}
	width, height := 0, 0
	if v.enc != nil {
		width, height = v.enc.view.Width, v.enc.view.Height
	}
	start := v.wheelStart(x, y, width, height)
	// Positive notches are a downward or rightward wheel. The finger moves
	// up or left, so the content moves up or left and reveals what is
	// below or to the right, matching the viewer's own gesture.
	endX := clampPixel(start[0]-notchesX*wheelStep(width), width)
	endY := clampPixel(start[1]-notchesY*wheelStep(height), height)
	if endX == start[0] && endY == start[1] {
		return
	}
	// androidInputCoord accepts a JSON number, which arrives as float64.
	// An int is rejected before adb starts, so a wheel would count as
	// finished without ever moving the picture.
	v.input(map[string]any{
		"action":      "swipe",
		"x1":          float64(start[0]),
		"y1":          float64(start[1]),
		"x2":          float64(endX),
		"y2":          float64(endY),
		"duration_ms": float64(redroidH264WheelSwipeMS),
	})
}

// enqueueWheelSwipe injects one wheel swipe without holding the socket
// read. Two overlapping input swipe calls fight for the same pointer, so
// only one job is in flight. A later wheel at the same point folds into
// that job: a trackpad burst is one continued finger. A later wheel at a
// different point waits, then starts at its own event. Folding it into
// the travelling finger would walk that finger to the edge and stall.
//
// The point is a copy. The caller's pointer fields belong to the message
// that is about to be discarded.
func (v *redroidH264Viewer) enqueueWheelSwipe(x, y *float64, dx, dy float64) {
	nx, ny := wheelNotches(dx), wheelNotches(dy)
	if nx == 0 && ny == 0 {
		return
	}
	job := wheelJob{dx: float64(nx), dy: float64(ny)}
	if x != nil && y != nil {
		copiedX, copiedY := *x, *y
		job.x, job.y = &copiedX, &copiedY
	}
	v.wheelMu.Lock()
	defer v.wheelMu.Unlock()
	if v.wheelClosed {
		return
	}
	v.wheelGen++
	if v.wheelStop == nil {
		v.wheelKick = make(chan struct{}, 1)
		v.wheelStop = make(chan struct{})
		v.wheelDone = make(chan struct{})
		go v.wheelLoop()
	}
	// The job already taken by the injector is travelling. Folding more
	// notches into it would not change the swipe that adb is running, so
	// a burst that arrives mid-travel starts the next job instead.
	tail := (*wheelJob)(nil)
	if n := len(v.wheelRest); n > 0 {
		tail = v.wheelRest[n-1]
	} else if v.wheelNext != nil && !v.wheelBusy {
		tail = v.wheelNext
	}
	if tail != nil && sameWheelPoint(tail, &job) {
		// Each event is already capped. The sum is not: a trackpad burst
		// at one point would otherwise add past eight notches and fling
		// that finger to the edge in one swipe.
		tail.dx = float64(wheelNotches(tail.dx + job.dx))
		tail.dy = float64(wheelNotches(tail.dy + job.dy))
	} else if v.wheelNext == nil {
		v.wheelNext = &job
	} else if len(v.wheelRest) >= redroidH264WheelQueueCap {
		// The tail is a different point: the same point already folded
		// above. Replacing it keeps the newest flick and stops a coast
		// from stacking adb swipes the device is still draining.
		copied := job
		v.wheelRest[len(v.wheelRest)-1] = &copied
	} else {
		copied := job
		v.wheelRest = append(v.wheelRest, &copied)
	}
	select {
	case v.wheelKick <- struct{}{}:
	default:
	}
}

func sameWheelPoint(a, b *wheelJob) bool {
	if a == nil || b == nil || a.x == nil || a.y == nil || b.x == nil || b.y == nil {
		return false
	}
	return *a.x == *b.x && *a.y == *b.y
}

// wheelJob is one wheel the reader already accepted.
type wheelJob struct {
	x, y *float64
	dx   float64
	dy   float64
}

// wheelLoop is the only goroutine that turns a wheel into adb. It injects
// the newest pending job, then waits. A job that arrives during the inject
// is the next one, never a second adb process. Closing the viewer drops
// whatever has not started.
func (v *redroidH264Viewer) wheelLoop() {
	defer close(v.wheelDone)
	for {
		v.wheelMu.Lock()
		job := v.wheelNext
		stop := v.wheelStop
		closed := v.wheelClosed
		if job != nil && !closed {
			v.wheelBusy = true
		}
		v.wheelMu.Unlock()
		if job != nil {
			// A close that landed before this take drops the finger. The
			// one already inside adb is the only swipe that still runs.
			// Check again: stopWheel can clear the queue between the take
			// and this call, and that job must not start. wheelHold is
			// nil outside tests; it only pauses this window so a test can
			// close the viewer while the job is already in hand. A close
			// also ends the pause, so the loop cannot sit here after the
			// socket is gone.
			if v.wheelHold != nil {
				select {
				case <-v.wheelHold:
				case <-v.wheelStop:
				}
			}
			v.wheelMu.Lock()
			closed = closed || v.wheelClosed || v.wheelNext != job
			v.wheelMu.Unlock()
			if !closed {
				v.injectWheelSwipe(job.x, job.y, job.dx, job.dy)
			}
			v.wheelMu.Lock()
			v.wheelBusy = false
			if v.wheelNext == job {
				v.wheelNext = nil
				// Re-read under this lock. stopWheel can land while adb
				// is still travelling and clear the rest; promoting that
				// rest here would start a finger on a socket that is gone.
				if !v.wheelClosed && len(v.wheelRest) > 0 {
					v.wheelNext = v.wheelRest[0]
					v.wheelRest = v.wheelRest[1:]
				}
			}
			// Count the attempt, not the adb call. A finger already on the
			// edge has nothing to travel, and that is still a finished job.
			v.wheelDoneN++
			v.wheelMu.Unlock()
			continue
		}
		select {
		case <-v.wheelKick:
		case <-stop:
			return
		}
	}
}

// stopWheel ends the swipe goroutine. A finger already inside adb is left
// to finish; a job that has not started is dropped with the socket.
//
// The socket loop and the encoder can both call this. Closing the stop
// channel has to happen under the wheel lock: two callers that both saw
// it open would both close it, and the second close panics. The wait for
// the goroutine stays outside the lock so the loop can still finish.
func (v *redroidH264Viewer) stopWheel() {
	v.wheelMu.Lock()
	v.wheelClosed = true
	v.wheelNext = nil
	v.wheelRest = nil
	stop := v.wheelStop
	done := v.wheelDone
	if stop != nil {
		select {
		case <-stop:
		default:
			close(stop)
		}
	}
	v.wheelMu.Unlock()
	if done != nil {
		<-done
	}
}

func (v *redroidH264Viewer) input(request map[string]any) {
	if v.inject != nil {
		v.inject(request)
		return
	}
	v.sendInput(request)
}

// finiteNorm rejects NaN and the infinities. A JSON number can carry either
// when a client forwards a bad pointer.
func finiteNorm(v float64) bool {
	return v == v && v <= 1e6 && v >= -1e6
}

// pointerNorm reads a present pair. A missing field is not a coordinate;
// the caller that needs a fallback must not treat (0, 0) as absent.
func pointerNorm(x, y *float64) (float64, float64) {
	if x == nil || y == nil {
		return 0, 0
	}
	return *x, *y
}

// wheelStart prefers the coordinates on the wheel event. X and Y are
// pointers so JSON 0 is the top-left corner, not "no coordinate". A wheel
// that omitted both fields falls back to the last pointer and then the
// middle of the picture.
func (v *redroidH264Viewer) wheelStart(x, y *float64, width, height int) [2]int {
	if x != nil && y != nil {
		return v.devicePoint(*x, *y)
	}
	v.mu.Lock()
	start, pressed := v.pointer, v.pointerSet
	v.mu.Unlock()
	if pressed {
		return start
	}
	if width <= 0 || height <= 0 {
		return [2]int{}
	}
	return [2]int{width / 2, height / 2}
}

// wheelNotches keeps a fractional notch and caps a burst. A sub-notch
// from a truncated player message is not a scroll.
func wheelNotches(amount float64) int {
	if amount != amount || amount > 1e6 || amount < -1e6 {
		return 0
	}
	n := int(amount)
	if n > redroidH264WheelMaxNotches {
		return redroidH264WheelMaxNotches
	}
	if n < -redroidH264WheelMaxNotches {
		return -redroidH264WheelMaxNotches
	}
	return n
}

// wheelStep is one notch in device pixels. A missing size still moves
// past the tap slop, so a wheel is never a 1px swipe.
func wheelStep(edge int) int {
	if edge <= 1 {
		return redroidH264TapSlop * 4
	}
	step := int(float64(edge-1)*redroidH264WheelNotch + 0.5)
	if step < 1 {
		return 1
	}
	return step
}

// clampPixel keeps a swipe end on the picture. A missing size leaves the
// pixel alone: there is no edge to clamp against.
func clampPixel(value, edge int) int {
	if edge <= 0 {
		return value
	}
	if value < 0 {
		return 0
	}
	if value > edge-1 {
		return edge - 1
	}
	return value
}

// redroidH264InputTimeout bounds one adb injection. A swipe is 80ms on
// the device; ten seconds covers a slow adb shell and still returns the
// wheel loop to the next finger. The shared input route can spend minutes
// reconnecting a dead adb, which would freeze every later wheel, so the
// stream path injects against the display it already has.
var redroidH264InputTimeout = 10 * time.Second

// sendInput sends one android input to the device. The wait is bounded
// even when adb ignores the cancelled context: a stuck shell must not
// keep the wheel loop, or every later notch stays queued behind a finger
// that will never land. The late call is left to finish on its own.
func (v *redroidH264Viewer) sendInput(request map[string]any) {
	if v.enc == nil || v.enc.svc == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), redroidH264InputTimeout)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := v.enc.svc.redroidH264Inject(ctx, v.enc.view, request)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			// The finger already failed. The next wheel is a new attempt,
			// not a reason to print again or to stop the loop.
			v.noteOnce("adb", "desktopd: h264 %s input failed: %v", v.enc.key, err)
		}
	case <-ctx.Done():
		v.noteOnce("adb", "desktopd: h264 %s input timed out: %v", v.enc.key, ctx.Err())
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
