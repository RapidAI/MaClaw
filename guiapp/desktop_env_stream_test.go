package guiapp

import (
	"encoding/binary"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/edgelink"
)

type hostStreamRecordingInput struct {
	desktopEnvRecordingInput
	rightClicks  [][2]int
	doubleClicks [][2]int
	drags        [][4]int
	moves        [][2]int
	scrolls      [][4]int
}

func (r *hostStreamRecordingInput) RightClick(x, y int) error {
	r.rightClicks = append(r.rightClicks, [2]int{x, y})
	return nil
}
func (r *hostStreamRecordingInput) DoubleClick(x, y int) error {
	r.doubleClicks = append(r.doubleClicks, [2]int{x, y})
	return nil
}
func (r *hostStreamRecordingInput) DragDrop(x1, y1, x2, y2 int) error {
	r.drags = append(r.drags, [4]int{x1, y1, x2, y2})
	return nil
}
func (r *hostStreamRecordingInput) Move(x, y int) error {
	r.moves = append(r.moves, [2]int{x, y})
	return nil
}
func (r *hostStreamRecordingInput) Scroll(x, y, dx, dy int) error {
	r.scrolls = append(r.scrolls, [4]int{x, y, dx, dy})
	return nil
}

func TestMergeDirtyTilesCoalescesAdjacentRegions(t *testing.T) {
	// 4x4 grid of 64px tiles (256x256): mark a 2x2 block at (1,1)..(2,2) dirty.
	dirty := make([]bool, 16)
	dirty[1*4+1] = true
	dirty[1*4+2] = true
	dirty[2*4+1] = true
	dirty[2*4+2] = true
	rects := mergeDirtyTiles(dirty, 4, 4, 64, 256, 256)
	if len(rects) != 1 {
		t.Fatalf("expected 1 merged rect, got %d: %+v", len(rects), rects)
	}
	want := hostDirtyRect{x0: 64, y0: 64, x1: 192, y1: 192}
	if rects[0] != want {
		t.Fatalf("got %+v, want %+v", rects[0], want)
	}
}

func TestDesktopEnvHostStreamFramesDeltaAndInput(t *testing.T) {
	const imgW, imgH = 256, 256
	var mu sync.Mutex
	pixels := make([]byte, imgW*imgH*4)
	fill := func(x0, y0, x1, y1 int, r, g, b byte) {
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				off := (y*imgW + x) * 4
				pixels[off], pixels[off+1], pixels[off+2], pixels[off+3] = r, g, b, 255
			}
		}
	}
	fill(0, 0, imgW, imgH, 40, 120, 200)

	oldCapture := desktopEnvCaptureViewerFrame
	desktopEnvCaptureViewerFrame = func(*desktopEnvService, int) (desktopEnvViewerFrame, error) {
		mu.Lock()
		defer mu.Unlock()
		return desktopEnvViewerFrame{
			pixels:  append([]byte(nil), pixels...),
			width:   imgW,
			height:  imgH,
			screenW: 512,
			screenH: 512,
			region:  desktop.ShotRegion{Width: 512, Height: 512},
			scale:   0.5,
		}, nil
	}
	t.Cleanup(func() { desktopEnvCaptureViewerFrame = oldCapture })

	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{RemoteUserID: "alice"}}
	svc := app.desktopEnv()
	svc.sessions.setHost(&fakeSessionHost{
		can:   true,
		seats: []osSession{{ID: "7", User: "alice", State: "active", Graphical: true, Current: true}},
	})
	rec := &hostStreamRecordingInput{}
	svc.input = rec
	host := desktopEnvTestDevice(t, svc, desktopEnvDeviceMacOS, "desk-token", edgelink.Credentials{})
	if err := svc.listenDevice(host); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.stopDeviceListen(host) })

	out := postDesktopJSON(t, host.addr(), "/v1/desktops/session", map[string]string{"user_id": "alice", "bot_id": "bot-stream"})
	t.Cleanup(func() { svc.releaseBot("bot-stream") })
	page, _ := out["novnc_url"].(string)
	wsURL := strings.Replace(strings.Replace(page, "http://", "ws://", 1), "/view.html", "/stream", 1)

	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial stream: %v", err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))

	// 1. Expect hello text message.
	msgType, raw, err := conn.ReadMessage()
	if err != nil || msgType != websocket.TextMessage {
		t.Fatalf("hello read type=%d err=%v", msgType, err)
	}
	var hello map[string]any
	if err := json.Unmarshal(raw, &hello); err != nil || hello["type"] != "hello" || hello["proto"] != "maclaw-frame/1" {
		t.Fatalf("unexpected hello: %s", string(raw))
	}

	// 2. Expect first full JPEG frame.
	msgType, raw, err = conn.ReadMessage()
	if err != nil || msgType != websocket.BinaryMessage || len(raw) < 8 {
		t.Fatalf("frame read type=%d len=%d err=%v", msgType, len(raw), err)
	}
	hl := binary.BigEndian.Uint32(raw[:4])
	var hdr hostStreamHeader
	if err := json.Unmarshal(raw[4:4+hl], &hdr); err != nil {
		t.Fatalf("frame header: %v", err)
	}
	if hdr.Seq != 1 || hdr.Mode != "full" || hdr.MIME != "image/jpeg" || hdr.W != 256 || hdr.H != 256 {
		t.Fatalf("unexpected first header: %+v", hdr)
	}
	_ = conn.WriteJSON(map[string]any{"type": "frame_ack", "seq": hdr.Seq})

	// 3. Mutate a small 2x1 tile region (128x64) and verify a compact "rects" delta arrives.
	mu.Lock()
	fill(64, 64, 192, 128, 250, 20, 20)
	mu.Unlock()

	msgType, raw, err = conn.ReadMessage()
	if err != nil || msgType != websocket.BinaryMessage || len(raw) < 8 {
		t.Fatalf("delta read type=%d len=%d err=%v", msgType, len(raw), err)
	}
	hl = binary.BigEndian.Uint32(raw[:4])
	var deltaHdr hostStreamHeader
	if err := json.Unmarshal(raw[4:4+hl], &deltaHdr); err != nil {
		t.Fatalf("delta header: %v", err)
	}
	if deltaHdr.Mode != "rects" || len(deltaHdr.Rects) != 1 {
		t.Fatalf("expected 1 coalesced dirty rect, got mode=%q rects=%v", deltaHdr.Mode, deltaHdr.Rects)
	}
	if deltaHdr.Rects[0][0] != 64 || deltaHdr.Rects[0][1] != 64 || deltaHdr.Rects[0][2] != 128 || deltaHdr.Rects[0][3] != 64 {
		t.Fatalf("unexpected rect geometry: %v", deltaHdr.Rects[0])
	}
	_ = conn.WriteJSON(map[string]any{"type": "frame_ack", "seq": deltaHdr.Seq})

	// 4. Send rich inputs over the same WebSocket.
	_ = conn.WriteJSON(map[string]any{"type": "input", "action": "click", "x": 10, "y": 20, "scale": 0.5})
	_ = conn.WriteJSON(map[string]any{"type": "input", "action": "right_click", "x": 30, "y": 40, "scale": 0.5})
	_ = conn.WriteJSON(map[string]any{"type": "input", "action": "double_click", "x": 50, "y": 60, "scale": 0.5})
	_ = conn.WriteJSON(map[string]any{"type": "input", "action": "drag", "x": 10, "y": 10, "x2": 40, "y2": 50, "scale": 0.5})
	_ = conn.WriteJSON(map[string]any{"type": "input", "action": "scroll", "x": 20, "y": 20, "dx": 5, "dy": -10, "scale": 0.5})
	_ = conn.WriteJSON(map[string]any{"type": "input", "action": "move", "x": 15, "y": 25, "scale": 0.5})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(rec.moves) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(rec.clicks) != 1 || rec.clicks[0] != [2]int{20, 40} {
		t.Fatalf("clicks=%v", rec.clicks)
	}
	if len(rec.rightClicks) != 1 || rec.rightClicks[0] != [2]int{60, 80} {
		t.Fatalf("rightClicks=%v", rec.rightClicks)
	}
	if len(rec.doubleClicks) != 1 || rec.doubleClicks[0] != [2]int{100, 120} {
		t.Fatalf("doubleClicks=%v", rec.doubleClicks)
	}
	if len(rec.drags) != 1 || rec.drags[0] != [4]int{20, 20, 80, 100} {
		t.Fatalf("drags=%v", rec.drags)
	}
	if len(rec.scrolls) != 1 || rec.scrolls[0] != [4]int{40, 40, 10, -20} {
		t.Fatalf("scrolls=%v", rec.scrolls)
	}
	if len(rec.moves) != 1 || rec.moves[0] != [2]int{30, 50} {
		t.Fatalf("moves=%v", rec.moves)
	}
}
