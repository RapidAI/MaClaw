package guiapp

import (
	"encoding/binary"
	"fmt"
	"image"
	"io"
	"math"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/edgelink"
)

type liveFrameView struct {
	mode  int
	gen   uint32
	width uint16
	height uint16
	tile  uint16
	count uint32
	scale float64
	body  []byte
}

func parseLiveFrame(t *testing.T, body []byte) liveFrameView {
	t.Helper()
	if len(body) < liveFrameHeader {
		t.Fatalf("live frame is too short: %d bytes", len(body))
	}
	if got := binary.LittleEndian.Uint32(body[0:4]); got != liveFrameMagic {
		t.Fatalf("live frame magic %x", got)
	}
	return liveFrameView{
		mode:   int(body[4]),
		width:  binary.LittleEndian.Uint16(body[6:8]),
		height: binary.LittleEndian.Uint16(body[8:10]),
		tile:   binary.LittleEndian.Uint16(body[10:12]),
		gen:    binary.LittleEndian.Uint32(body[14:18]),
		scale:  math.Float64frombits(binary.LittleEndian.Uint64(body[42:50])),
		count:  binary.LittleEndian.Uint32(body[50:54]),
		body:   body,
	}
}

func TestDesktopEnvScaledViewerKeepsClickMapping(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 320, 200))
	f := scaleViewerFrame(src, desktop.ShotRegion{Width: 320, Height: 200}, 320, 200, 1, 160)
	if f.width != 160 || f.height != 100 {
		t.Fatalf("scaled frame %dx%d", f.width, f.height)
	}
	if math.Abs(f.scale-0.5) > 1e-9 {
		t.Fatalf("scaled frame scale %v, want 0.5", f.scale)
	}
	x, y := desktopEnvViewerPoint(40, 20, f.scale, 0, 0)
	if x != 80 || y != 40 {
		t.Fatalf("click mapped to %d,%d, want 80,40", x, y)
	}
}

func TestDesktopEnvViewerLiveFullThenChangedTiles(t *testing.T) {
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{RemoteUserID: "alice"}}
	svc := app.desktopEnv()
	svc.sessions.setHost(&fakeSessionHost{
		can:   true,
		seats: []osSession{{ID: "7", User: "alice", State: "active", Graphical: true, Current: true}},
	})
	svc.input = &desktopEnvRecordingInput{}
	host := desktopEnvTestDevice(t, svc, desktopEnvDeviceMacOS, "desk-token", edgelink.Credentials{})
	if err := svc.listenDevice(host); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.stopDeviceListen(host) })

	const imgW, imgH = 160, 128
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
	fill(0, 0, imgW, imgH, 10, 20, 30)
	oldCapture := desktopEnvCaptureViewerFrame
	desktopEnvCaptureViewerFrame = func(*desktopEnvService, int) (desktopEnvViewerFrame, error) {
		mu.Lock()
		defer mu.Unlock()
		return desktopEnvViewerFrame{
			pixels:  append([]byte(nil), pixels...),
			width:   imgW,
			height:  imgH,
			screenW: imgW,
			screenH: imgH,
			region:  desktop.ShotRegion{Width: imgW, Height: imgH},
			scale:   1,
		}, nil
	}
	t.Cleanup(func() { desktopEnvCaptureViewerFrame = oldCapture })

	out := postDesktopJSON(t, host.addr(), "/v1/desktops/session", map[string]string{"user_id": "alice", "bot_id": "bot-a"})
	page, _ := out["novnc_url"].(string)
	if page == "" {
		t.Fatal("no viewer page")
	}
	ticket := frameTicketOf(page)
	base := strings.TrimSuffix(page, "view.html")
	liveURL := func(v uint32) string {
		return fmt.Sprintf("%slive?cid=page1&w=160&v=%d", base, v)
	}
	fetch := func(v uint32) (int, []byte) {
		resp, err := http.Get(liveURL(v))
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp.StatusCode, body
	}

	// First request: a full JPEG sized to the page.
	status, body := fetch(0)
	if status != http.StatusOK {
		t.Fatalf("first live status %d body %q", status, body)
	}
	first := parseLiveFrame(t, body)
	if first.mode != liveFrameFull || first.gen != 1 || first.width != imgW || first.height != imgH || first.tile != desktopEnvViewerTile {
		t.Fatalf("first frame %+v", first)
	}
	payload := first.body[liveFrameHeader:]
	if len(payload) < 4 || payload[0] != 0xFF || payload[1] != 0xD8 {
		t.Fatalf("full frame is not a JPEG: %v", payload[:min(4, len(payload))])
	}

	// Nothing moved: header only, same generation.
	status, body = fetch(first.gen)
	if status != http.StatusOK {
		t.Fatalf("static live status %d", status)
	}
	nop := parseLiveFrame(t, body)
	if nop.mode != liveFrameNop || nop.gen != first.gen || len(body) != liveFrameHeader {
		t.Fatalf("static frame %+v bytes=%d", nop, len(body))
	}

	// One tile changed: only that tile travels.
	mu.Lock()
	fill(70, 10, 90, 30, 220, 40, 50)
	mu.Unlock()
	status, body = fetch(first.gen)
	if status != http.StatusOK {
		t.Fatalf("delta live status %d", status)
	}
	delta := parseLiveFrame(t, body)
	if delta.mode != liveFrameDelta || delta.gen != first.gen+1 || delta.count != 1 {
		t.Fatalf("delta frame %+v", delta)
	}
	off := liveFrameHeader
	tx := binary.LittleEndian.Uint16(body[off : off+2])
	ty := binary.LittleEndian.Uint16(body[off+2 : off+4])
	tileLen := binary.LittleEndian.Uint32(body[off+4 : off+8])
	if tx != 1 || ty != 0 || tileLen == 0 {
		t.Fatalf("delta tile tx=%d ty=%d len=%d", tx, ty, tileLen)
	}
	data := body[off+8 : off+8+int(tileLen)]
	if data[0] != 0xFF || data[1] != 0xD8 {
		t.Fatalf("delta tile is not a JPEG: %x", data[:2])
	}
	if len(body) >= len(first.body) {
		t.Fatalf("delta %d bytes is not smaller than the full frame %d", len(body), len(first.body))
	}

	// A stale generation falls back to a full picture instead of applying a
	// delta the page never saw.
	status, body = fetch(first.gen)
	if status != http.StatusOK {
		t.Fatalf("stale live status %d", status)
	}
	stale := parseLiveFrame(t, body)
	if stale.mode != liveFrameFull || stale.gen != delta.gen+1 {
		t.Fatalf("stale frame %+v", stale)
	}

	// A whole-screen change is cheaper as one JPEG than hundreds of tiles.
	mu.Lock()
	fill(0, 0, imgW, imgH, 200, 210, 220)
	mu.Unlock()
	status, body = fetch(stale.gen)
	if status != http.StatusOK {
		t.Fatalf("full-change live status %d", status)
	}
	big := parseLiveFrame(t, body)
	if big.mode != liveFrameFull {
		t.Fatalf("whole-screen change came as mode %d", big.mode)
	}

	// A live frame keeps the ticket alive and the bot's hold gates it.
	svc.mu.Lock()
	item := svc.tickets[ticket]
	item.Until = time.Now().Add(2 * time.Second)
	svc.tickets[ticket] = item
	svc.mu.Unlock()
	kept := frameTicketDeadline(svc, ticket)
	status, _ = fetch(big.gen)
	if status != http.StatusOK {
		t.Fatalf("live frame status %d", status)
	}
	if got := frameTicketDeadline(svc, ticket); !got.After(kept.Add(30 * time.Second)) {
		t.Fatalf("an open live page let the ticket die at %s (was %s)", got, kept)
	}
	svc.releaseBot("bot-a")
	status, _ = fetch(big.gen)
	if status != http.StatusConflict {
		t.Fatalf("released bot live status %d, want 409", status)
	}
}
