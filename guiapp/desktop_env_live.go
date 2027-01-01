package guiapp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/jpeg"
	"math"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/remote"
	xdraw "golang.org/x/image/draw"
)

// Viewer live frames
//
// The picture page used to pull a full 4K PNG every tick: ~0.7 MB through
// the Hub, seconds per frame on a slow uplink, and a screen that only
// refreshed when the whole image arrived. The live endpoint sends one JPEG
// sized to the page on the first request (and whenever the size changes or
// the page's generation is stale), then only the 64 px tiles whose pixels
// changed since that client's previous frame. A still screen answers with a
// small header alone.

const (
	desktopEnvViewerDefaultWidth = 1920
	desktopEnvViewerMinWidth     = 960
	desktopEnvViewerMaxWidth     = 4096
	desktopEnvViewerQuality      = 70
	desktopEnvViewerTile         = 64
	// desktopEnvViewerFullPercent is the share of changed tiles that makes a
	// whole JPEG cheaper to encode and decode than per-tile pictures.
	desktopEnvViewerFullPercent = 55
	// liveFrameMagic is "MBF1" read as a little-endian uint32.
	liveFrameMagic = 0x3146424D
	// liveFrameHeader is magic(4) mode(1) pad(1) width(2) height(2)
	// tile(2) pad(2) gen(4) screenW(4) screenH(4) regionX(4) regionY(4)
	// regionW(4) regionH(4) scale(8) count(4).
	liveFrameHeader = 54
)

var errDesktopEnvViewerFrame = errors.New("the viewer frame is not a readable picture")

const (
	liveFrameNop   = 0
	liveFrameFull  = 1
	liveFrameDelta = 2
)

// desktopEnvViewerFrame is one captured screen scaled to the size the page
// asked for. pixels is top-down RGBA, the layout a JPEG encode and the tile
// compare both read directly.
type desktopEnvViewerFrame struct {
	pixels           []byte
	width, height    int
	screenW, screenH int
	region           desktop.ShotRegion
	scale            float64
}

func downsampleViewer2xRGBA(src []byte, srcW int, dst []byte, dstW, dstH int) {
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	runRange := func(y0, y1 int) {
		srcStride := srcW * 4
		dstStride := dstW * 4
		for y := y0; y < y1; y++ {
			sRow0 := src[y*2*srcStride : y*2*srcStride+srcStride]
			sRow1 := src[(y*2+1)*srcStride : (y*2+1)*srcStride+srcStride]
			dRow := dst[y*dstStride : y*dstStride+dstStride]
			for x := 0; x < dstW; x++ {
				sx := x * 8
				dx := x * 4
				dRow[dx+0] = byte((uint32(sRow0[sx+0]) + uint32(sRow0[sx+4]) + uint32(sRow1[sx+0]) + uint32(sRow1[sx+4]) + 2) >> 2)
				dRow[dx+1] = byte((uint32(sRow0[sx+1]) + uint32(sRow0[sx+5]) + uint32(sRow1[sx+1]) + uint32(sRow1[sx+5]) + 2) >> 2)
				dRow[dx+2] = byte((uint32(sRow0[sx+2]) + uint32(sRow0[sx+6]) + uint32(sRow1[sx+2]) + uint32(sRow1[sx+6]) + 2) >> 2)
				dRow[dx+3] = 255
			}
		}
	}
	if workers <= 1 || dstH < 64 {
		runRange(0, dstH)
		return
	}
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		y0 := i * dstH / workers
		y1 := (i + 1) * dstH / workers
		go func(a, b int) {
			defer wg.Done()
			runRange(a, b)
		}(y0, y1)
	}
	wg.Wait()
}

func scaleViewerRGBAParallel(src, dst *image.RGBA) {
	sb, db := src.Bounds(), dst.Bounds()
	dstH := db.Dy()
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	if workers <= 1 || dstH < 64 {
		xdraw.ApproxBiLinear.Scale(dst, db, src, sb, xdraw.Src, nil)
		return
	}
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		dy0 := db.Min.Y + i*dstH/workers
		dy1 := db.Min.Y + (i+1)*dstH/workers
		sy0 := sb.Min.Y + (dy0-db.Min.Y)*sb.Dy()/dstH
		sy1 := sb.Min.Y + (dy1-db.Min.Y)*sb.Dy()/dstH
		if sy1 <= sy0 {
			sy1 = sy0 + 1
		}
		if sy1 > sb.Max.Y {
			sy1 = sb.Max.Y
		}
		dr := image.Rect(db.Min.X, dy0, db.Max.X, dy1)
		sr := image.Rect(sb.Min.X, sy0, sb.Max.X, sy1)
		go func(dRect, sRect image.Rectangle) {
			defer wg.Done()
			xdraw.ApproxBiLinear.Scale(dst, dRect, src, sRect, xdraw.Src, nil)
		}(dr, sr)
	}
	wg.Wait()
}

// desktopEnvCaptureViewerFrame takes the screen at most maxWidth pixels wide.
// Tests swap it to serve a controlled picture instead of the real screen.
var desktopEnvCaptureViewerFrame = func(s *desktopEnvService, maxWidth int) (desktopEnvViewerFrame, error) {
	return s.captureViewerFrame(maxWidth)
}

func desktopEnvViewerWidth(raw string) int {
	w, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || w <= 0 {
		w = desktopEnvViewerDefaultWidth
	}
	if w < desktopEnvViewerMinWidth {
		w = desktopEnvViewerMinWidth
	}
	if w > desktopEnvViewerMaxWidth {
		w = desktopEnvViewerMaxWidth
	}
	if w%2 != 0 {
		w--
	}
	return w
}

func (s *desktopEnvService) captureViewerFrame(maxWidth int) (desktopEnvViewerFrame, error) {
	if maxWidth <= 0 {
		maxWidth = desktopEnvViewerDefaultWidth
	}
	if runtime.GOOS == "windows" {
		if display, ok := desktopEnvPrimaryDisplay(); ok && display.Width > 0 && display.Height > 0 {
			pix, w, h, err := remote.NativeScreenshotRGBA(display.X, display.Y, display.Width, display.Height)
			if err == nil && w > 0 && h > 0 && len(pix) >= w*h*4 {
				region, screenW, screenH, scale := desktopEnvShotGeometry(w, h)
				src := &image.RGBA{Pix: pix, Stride: w * 4, Rect: image.Rect(0, 0, w, h)}
				return scaleViewerFrame(src, region, screenW, screenH, scale, maxWidth), nil
			}
		}
	}
	shot, err := desktopEnvCaptureShot(s)
	if err != nil {
		return desktopEnvViewerFrame{}, err
	}
	img, err := decodeDesktopEnvImage(shot.Data)
	if err != nil {
		return desktopEnvViewerFrame{}, err
	}
	src := image.NewRGBA(image.Rect(0, 0, img.Bounds().Dx(), img.Bounds().Dy()))
	xdraw.Draw(src, src.Bounds(), img, img.Bounds().Min, xdraw.Src)
	return scaleViewerFrame(src, shot.Region, shot.ScreenWidth, shot.ScreenHeight, shot.Scale, maxWidth), nil
}

func scaleViewerFrame(src *image.RGBA, region desktop.ShotRegion, screenW, screenH int, scale float64, maxWidth int) desktopEnvViewerFrame {
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	tw, th := sw, sh
	if maxWidth > 0 && sw > maxWidth {
		tw = maxWidth
		th = int(math.Round(float64(sh) * float64(tw) / float64(sw)))
		if th < 1 {
			th = 1
		}
	}
	out := src
	if tw != sw || th != sh {
		out = image.NewRGBA(image.Rect(0, 0, tw, th))
		if sw == tw*2 && sh == th*2 {
			// Parallel 2x2 integer box downsample (e.g. 4K -> 1080p in ~5ms instead of ~200ms CatmullRom).
			downsampleViewer2xRGBA(src.Pix, sw, out.Pix, tw, th)
		} else {
			scaleViewerRGBAParallel(src, out)
		}
	}
	picScale := scale
	if region.Width > 0 {
		picScale = float64(tw) / float64(region.Width)
	}
	if picScale <= 0 {
		picScale = 1
	}
	return desktopEnvViewerFrame{
		pixels:  out.Pix,
		width:   tw,
		height:  th,
		screenW: screenW,
		screenH: screenH,
		region:  region,
		scale:   picScale,
	}
}

// desktopEnvLiveState is one viewer page's previous frame, so the next
// response can carry only the tiles that changed.
type desktopEnvLiveState struct {
	mu       sync.Mutex
	usedNano int64
	gen      uint32
	width    int
	height   int
	tile     int
	prev     []byte
	region   desktop.ShotRegion
	scale    float64
	screenW  int
	screenH  int
}

func (s *desktopEnvService) viewerLiveState(key string) *desktopEnvLiveState {
	now := time.Now().UnixNano()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.liveFrames == nil {
		s.liveFrames = map[string]*desktopEnvLiveState{}
	}
	for k, st := range s.liveFrames {
		if last := atomic.LoadInt64(&st.usedNano); last > 0 && now-last > int64(frameTicketTTL) {
			delete(s.liveFrames, k)
		}
	}
	st := s.liveFrames[key]
	if st == nil {
		st = &desktopEnvLiveState{usedNano: now}
		s.liveFrames[key] = st
	}
	return st
}

func frameTicketFromRequest(r *http.Request) string {
	if r == nil || r.URL == nil {
		return ""
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) < 4 {
		return ""
	}
	return parts[3]
}

// handleViewerLive serves one refresh of the picture page. The first answer
// (or a size change, or a page that missed a frame) is a full JPEG; a page
// that still holds the previous generation gets only the changed tiles, or
// an empty frame when the screen did not move.
func (s *desktopEnvService) handleViewerLive(w http.ResponseWriter, r *http.Request) {
	dev := s.deviceOf(r)
	if err := dev.refuses(desktopEnvRequestTarget(desktopEnvTarget(r.URL.Query().Get("target"), r))); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if dev.serves() == iosSimTargetKind {
		http.NotFound(w, r)
		return
	}
	if !s.screenshotAllowedFor(r, r.URL.Query().Get("user_id"), r.URL.Query().Get("bot_id")) {
		http.Error(w, "interactive session is not held by this bot", http.StatusConflict)
		return
	}
	ticket := frameTicketFromRequest(r)
	if ticket == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	cid := strings.TrimSpace(r.URL.Query().Get("cid"))
	if len(cid) > 64 {
		cid = cid[:64]
	}
	st := s.viewerLiveState(ticket + "|" + cid)
	st.mu.Lock()
	defer st.mu.Unlock()
	want := desktopEnvViewerWidth(r.URL.Query().Get("w"))
	clientGen, _ := strconv.ParseUint(r.URL.Query().Get("v"), 10, 32)
	frame, err := desktopEnvCaptureViewerFrame(s, want)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	body, err := encodeViewerFrame(st, frame, uint32(clientGen))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	atomic.StoreInt64(&st.usedNano, time.Now().UnixNano())
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
	s.slideFrameTicket(r)
}

func liveFrameHeaderBytes(mode int, w, h, tile int, gen uint32, f desktopEnvViewerFrame, count uint32) []byte {
	hdr := make([]byte, liveFrameHeader)
	binary.LittleEndian.PutUint32(hdr[0:4], liveFrameMagic)
	hdr[4] = byte(mode)
	binary.LittleEndian.PutUint16(hdr[6:8], uint16(w))
	binary.LittleEndian.PutUint16(hdr[8:10], uint16(h))
	binary.LittleEndian.PutUint16(hdr[10:12], uint16(tile))
	binary.LittleEndian.PutUint32(hdr[14:18], gen)
	binary.LittleEndian.PutUint32(hdr[18:22], uint32(f.screenW))
	binary.LittleEndian.PutUint32(hdr[22:26], uint32(f.screenH))
	binary.LittleEndian.PutUint32(hdr[26:30], uint32(int32(f.region.X)))
	binary.LittleEndian.PutUint32(hdr[30:34], uint32(int32(f.region.Y)))
	binary.LittleEndian.PutUint32(hdr[34:38], uint32(int32(f.region.Width)))
	binary.LittleEndian.PutUint32(hdr[38:42], uint32(int32(f.region.Height)))
	binary.LittleEndian.PutUint64(hdr[42:50], math.Float64bits(f.scale))
	binary.LittleEndian.PutUint32(hdr[50:54], count)
	return hdr
}

func viewerTileChanged(prev, cur []byte, stride, x0, y0, x1, y1 int) bool {
	span := (x1 - x0) * 4
	for y := y0; y < y1; y++ {
		off := y*stride + x0*4
		if !bytes.Equal(prev[off:off+span], cur[off:off+span]) {
			return true
		}
	}
	return false
}

func (st *desktopEnvLiveState) remember(f desktopEnvViewerFrame) {
	if cap(st.prev) < len(f.pixels) {
		st.prev = make([]byte, len(f.pixels))
	}
	st.prev = st.prev[:len(f.pixels)]
	copy(st.prev, f.pixels)
	st.width, st.height = f.width, f.height
	st.tile = desktopEnvViewerTile
	st.region, st.scale, st.screenW, st.screenH = f.region, f.scale, f.screenW, f.screenH
}

func encodeViewerFrame(st *desktopEnvLiveState, f desktopEnvViewerFrame, clientGen uint32) ([]byte, error) {
	w, h := f.width, f.height
	if w <= 0 || h <= 0 || len(f.pixels) < w*h*4 {
		return nil, errDesktopEnvViewerFrame
	}
	tile := desktopEnvViewerTile
	img := &image.RGBA{Pix: f.pixels, Stride: w * 4, Rect: image.Rect(0, 0, w, h)}
	cols := (w + tile - 1) / tile
	rows := (h + tile - 1) / tile
	total := cols * rows
	deltaOK := clientGen == st.gen && st.gen > 0 && st.prev != nil && st.width == w && st.height == h && len(st.prev) == len(f.pixels)
	var changed []int
	if deltaOK {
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
				if viewerTileChanged(st.prev, f.pixels, stride, x0, y0, x1, y1) {
					changed = append(changed, ty*cols+tx)
				}
			}
		}
		if len(changed) == 0 {
			return liveFrameHeaderBytes(liveFrameNop, w, h, tile, st.gen, f, 0), nil
		}
	}
	encodeFull := !deltaOK || total == 0 || len(changed)*100 >= total*desktopEnvViewerFullPercent
	gen := st.gen + 1
	if gen == 0 {
		gen = 1
	}
	if encodeFull {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: desktopEnvViewerQuality}); err != nil {
			return nil, err
		}
		st.gen = gen
		st.remember(f)
		return append(liveFrameHeaderBytes(liveFrameFull, w, h, tile, gen, f, 0), buf.Bytes()...), nil
	}
	body := liveFrameHeaderBytes(liveFrameDelta, w, h, tile, gen, f, uint32(len(changed)))
	for _, idx := range changed {
		ty := idx / cols
		tx := idx % cols
		x0, y0 := tx*tile, ty*tile
		x1, y1 := x0+tile, y0+tile
		if x1 > w {
			x1 = w
		}
		if y1 > h {
			y1 = h
		}
		sub := img.SubImage(image.Rect(x0, y0, x1, y1)).(*image.RGBA)
		var tb bytes.Buffer
		if err := jpeg.Encode(&tb, sub, &jpeg.Options{Quality: desktopEnvViewerQuality}); err != nil {
			return nil, err
		}
		var entry [8]byte
		binary.LittleEndian.PutUint16(entry[0:2], uint16(tx))
		binary.LittleEndian.PutUint16(entry[2:4], uint16(ty))
		binary.LittleEndian.PutUint32(entry[4:8], uint32(tb.Len()))
		body = append(body, entry[:]...)
		body = append(body, tb.Bytes()...)
	}
	st.gen = gen
	st.remember(f)
	return body, nil
}
