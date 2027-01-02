package guiapp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"log"
	"math"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
	"github.com/RapidAI/CodeClaw/rdpd"
	xdraw "golang.org/x/image/draw"
)

var (
	rcDiagMu        sync.Mutex
	rcDiagLastFrame time.Time
	rcDiagLastAudio time.Time
	rcDiagLastCap   time.Time
	rcDiagLastInput time.Time
)

func rcDiagAllow(slot *time.Time, interval time.Duration) bool {
	now := time.Now()
	rcDiagMu.Lock()
	defer rcDiagMu.Unlock()
	if slot.IsZero() || now.Sub(*slot) >= interval {
		*slot = now
		return true
	}
	return false
}

type desktopFrameRequest struct {
	DisplayID  string  `json:"display_id,omitempty"`
	MaxWidth   int     `json:"max_width,omitempty"`
	Quality    int     `json:"quality,omitempty"`
	Mode       string  `json:"mode,omitempty"`        // "" (legacy full JPEG) | "tiles"
	Format     string  `json:"format,omitempty"`      // "" / "jpeg" | "png" | "auto_roi"
	SinceSeq   uint64  `json:"since_seq,omitempty"`   // 0 forces a full tile frame
	ShowCursor *bool   `json:"show_cursor,omitempty"` // nil/false in operate mode (controller uses native 0ms cursor)
	CropX      float64 `json:"crop_x,omitempty"`      // normalized [0..1] ROI left
	CropY      float64 `json:"crop_y,omitempty"`      // normalized [0..1] ROI top
	CropW      float64 `json:"crop_w,omitempty"`      // normalized (0..1] ROI width
	CropH      float64 `json:"crop_h,omitempty"`      // normalized (0..1] ROI height
}

func (r desktopFrameRequest) hasCrop() bool {
	if math.IsNaN(r.CropX) || math.IsInf(r.CropX, 0) ||
		math.IsNaN(r.CropY) || math.IsInf(r.CropY, 0) ||
		math.IsNaN(r.CropW) || math.IsInf(r.CropW, 0) ||
		math.IsNaN(r.CropH) || math.IsInf(r.CropH, 0) {
		return false
	}
	return r.CropW > 0 && r.CropH > 0 && (r.CropW < 0.999 || r.CropH < 0.999)
}

type desktopFrameResult struct {
	JPEGBase64 string         `json:"jpeg_b64"`
	Width      int            `json:"width"`
	Height     int            `json:"height"`
	SrcWidth   int            `json:"src_width"`
	SrcHeight  int            `json:"src_height"`
	MIME       string         `json:"mime"`
	DisplayID  string         `json:"display_id,omitempty"`
	Monitors   []mrdp.Monitor `json:"monitors,omitempty"`
	CropX      float64        `json:"crop_x,omitempty"`
	CropY      float64        `json:"crop_y,omitempty"`
	CropW      float64        `json:"crop_w,omitempty"`
	CropH      float64        `json:"crop_h,omitempty"`
}

// cropPrimaryMonitorRect locates the primary monitor (0,0,priW,priH) inside a
// multi-monitor virtual desktop image starting at (vLeft, vTop).
func cropPrimaryMonitorRect(srcW, srcH, priW, priH, vLeft, vTop int) (image.Rectangle, bool) {
	if priW <= 0 || priH <= 0 || srcW <= 0 || srcH <= 0 {
		return image.Rectangle{}, false
	}
	if srcW <= priW && srcH <= priH {
		return image.Rectangle{}, false
	}
	px0 := -vLeft
	py0 := -vTop
	if px0 < 0 {
		px0 = 0
	}
	if py0 < 0 {
		py0 = 0
	}
	if px0+priW > srcW {
		if srcW >= priW {
			px0 = srcW - priW
		} else {
			return image.Rectangle{}, false
		}
	}
	if py0+priH > srcH {
		if srcH >= priH {
			py0 = srcH - priH
		} else {
			return image.Rectangle{}, false
		}
	}
	return image.Rect(px0, py0, px0+priW, py0+priH), true
}

// cropAndEncodeDesktopImage extracts a normalized ROI rectangle from a full-res
// desktop image, scales down only if wider than maxWidth, and encodes to JPEG/PNG.
func cropAndEncodeDesktopImage(full image.Image, srcW, srcH int, req desktopFrameRequest) (desktopFrameResult, error) {
	b := full.Bounds()
	fw, fh := b.Dx(), b.Dy()
	if fw <= 0 || fh <= 0 {
		return desktopFrameResult{}, errors.New("empty desktop image")
	}
	if srcW <= 0 {
		srcW = fw
	}
	if srcH <= 0 {
		srcH = fh
	}
	if math.IsNaN(req.CropX) || math.IsInf(req.CropX, 0) ||
		math.IsNaN(req.CropY) || math.IsInf(req.CropY, 0) ||
		math.IsNaN(req.CropW) || math.IsInf(req.CropW, 0) ||
		math.IsNaN(req.CropH) || math.IsInf(req.CropH, 0) {
		return desktopFrameResult{}, errors.New("invalid crop coordinates")
	}
	cx := math.Max(0, math.Min(1, req.CropX))
	cy := math.Max(0, math.Min(1, req.CropY))
	cw := math.Max(0.05, math.Min(1-cx, req.CropW))
	ch := math.Max(0.05, math.Min(1-cy, req.CropH))

	x0 := int(math.Floor(cx * float64(fw)))
	y0 := int(math.Floor(cy * float64(fh)))
	x1 := int(math.Ceil((cx + cw) * float64(fw)))
	y1 := int(math.Ceil((cy + ch) * float64(fh)))
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > fw {
		x1 = fw
	}
	if y1 > fh {
		y1 = fh
	}
	if x1-x0 < 16 {
		x1 = x0 + 16
		if x1 > fw {
			x1 = fw
			x0 = max(0, fw-16)
		}
	}
	if y1-y0 < 16 {
		y1 = y0 + 16
		if y1 > fh {
			y1 = fh
			y0 = max(0, fh-16)
		}
	}

	cropW, cropH := x1-x0, y1-y0
	dstW, dstH := cropW, cropH
	if req.MaxWidth > 0 && cropW > req.MaxWidth {
		dstW = req.MaxWidth
		dstH = int(math.Round(float64(cropH) * float64(req.MaxWidth) / float64(cropW)))
		if dstH < 1 {
			dstH = 1
		}
	}
	outImg := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	srcRect := image.Rect(b.Min.X+x0, b.Min.Y+y0, b.Min.X+x1, b.Min.Y+y1)
	if dstW == cropW && dstH == cropH {
		draw.Draw(outImg, outImg.Bounds(), full, srcRect.Min, draw.Src)
	} else {
		xdraw.ApproxBiLinear.Scale(outImg, outImg.Bounds(), full, srcRect, draw.Src, nil)
	}

	var buf bytes.Buffer
	mime := "image/jpeg"
	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format == "png" {
		mime = "image/png"
		enc := png.Encoder{CompressionLevel: png.BestSpeed}
		if err := enc.Encode(&buf, outImg); err != nil {
			return desktopFrameResult{}, fmt.Errorf("png encode: %w", err)
		}
	} else if format == "auto_roi" {
		// Try lossless RGB 4:4:4 PNG first for razor-sharp ClearType text on
		// zoomed UI/code/documents; fall back to high-quality JPEG if the ROI is
		// a dense photo/video exceeding 450KB.
		const maxAutoROIPNGBytes = 450 * 1024
		enc := png.Encoder{CompressionLevel: png.BestSpeed}
		if err := enc.Encode(&buf, outImg); err == nil && buf.Len() <= maxAutoROIPNGBytes {
			mime = "image/png"
		} else {
			buf.Reset()
			if err := jpeg.Encode(&buf, outImg, &jpeg.Options{Quality: req.Quality}); err != nil {
				return desktopFrameResult{}, fmt.Errorf("jpeg encode: %w", err)
			}
		}
	} else {
		if err := jpeg.Encode(&buf, outImg, &jpeg.Options{Quality: req.Quality}); err != nil {
			return desktopFrameResult{}, fmt.Errorf("jpeg encode: %w", err)
		}
	}
	return desktopFrameResult{
		JPEGBase64: base64.StdEncoding.EncodeToString(buf.Bytes()),
		Width:      dstW,
		Height:     dstH,
		SrcWidth:   srcW,
		SrcHeight:  srcH,
		MIME:       mime,
		CropX:      float64(x0) / float64(fw),
		CropY:      float64(y0) / float64(fh),
		CropW:      float64(cropW) / float64(fw),
		CropH:      float64(cropH) / float64(fh),
	}, nil
}

type desktopInputEvent struct {
	DisplayID string  `json:"display_id,omitempty"`
	Kind      string  `json:"kind"`             // move | down | up | click | dblclick | wheel | keydown | keyup | text
	X         float64 `json:"x,omitempty"`      // normalized [0..1]
	Y         float64 `json:"y,omitempty"`      // normalized [0..1]
	Button    string  `json:"button,omitempty"` // left | middle | right
	DeltaY    float64 `json:"delta_y,omitempty"`
	Code      string  `json:"code,omitempty"` // W3C KeyboardEvent.code
	Key       string  `json:"key,omitempty"`  // W3C KeyboardEvent.key
	Text      string  `json:"text,omitempty"` // UTF-8 text commit
}

func (a *App) remoteControlDesktopFrame(body json.RawMessage) (any, error) {
	var req desktopFrameRequest
	if len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}
	if req.MaxWidth <= 0 {
		req.MaxWidth = 1920
	}
	if req.MaxWidth < 320 {
		req.MaxWidth = 320
	}
	if req.MaxWidth > 3840 {
		req.MaxWidth = 3840
	}
	if req.Quality <= 0 {
		req.Quality = 82
	}
	if req.Quality < 30 {
		req.Quality = 30
	}
	if req.Quality > 98 {
		req.Quality = 98
	}
	showCursor := req.ShowCursor != nil && *req.ShowCursor
	start := time.Now()
	monitors := enumLocalMonitors()
	attachMonitors := func(res desktopFrameResult) desktopFrameResult {
		if len(monitors) > 0 {
			res.Monitors = monitors
			if res.DisplayID == "" {
				if mon, ok := rdpd.ResolveMonitor(monitors, req.DisplayID); ok {
					res.DisplayID = mon.ID
				}
			}
		}
		return res
	}
	if req.Mode == "tiles" {
		res, err := captureDesktopTileFrame(req.MaxWidth, req.Quality, req.SinceSeq == 0, showCursor)
		if err == nil {
			if len(monitors) > 0 {
				primaryID := monitors[0].ID
				if mon, ok := rdpd.ResolveMonitor(monitors, req.DisplayID); ok {
					primaryID = mon.ID
				}
				switch tf := res.(type) {
				case *rdpd.TileFrame:
					tf.Monitors = monitors
					if tf.DisplayID == "" {
						tf.DisplayID = primaryID
					}
				case rdpd.TileFrame:
					tf.Monitors = monitors
					if tf.DisplayID == "" {
						tf.DisplayID = primaryID
					}
					res = tf
				}
			}
			if rcDiagAllow(&rcDiagLastFrame, 10*time.Second) {
				log.Printf("[rc-desktop] frame source=builtin_tiles since_seq=%d dur_ms=%d ok=true", req.SinceSeq, time.Since(start).Milliseconds())
			}
			return res, nil
		}
		if runtime.GOOS == "windows" {
			if frame, ok := defaultRDPDBridge.tryFrame(req.MaxWidth, req.Quality); ok {
				if rcDiagAllow(&rcDiagLastFrame, 10*time.Second) {
					log.Printf("[rc-desktop] frame source=rdpd_fallback mode=%s mime=%s size=%dx%d b64_len=%d dur_ms=%d",
						req.Mode, frame.MIME, frame.Width, frame.Height, len(frame.JPEGBase64), time.Since(start).Milliseconds())
				}
				return attachMonitors(frame), nil
			}
		}
		log.Printf("[rc-desktop] frame source=builtin_tiles since_seq=%d dur_ms=%d err=%v", req.SinceSeq, time.Since(start).Milliseconds(), err)
		return nil, err
	}
	if req.hasCrop() {
		// Fast path: if maclaw-rdpd is healthy and no cursor overlay is needed,
		// crop directly from rdpd's live DXGI/GDI RGBA buffer (~25ms vs ~1500ms PrintWindow).
		// Only use rdpd fast path for primary monitor unless rdpd supports the target display.
		isPrimaryReq := strings.TrimSpace(req.DisplayID) == "" || strings.EqualFold(strings.TrimSpace(req.DisplayID), "primary") || strings.TrimSpace(req.DisplayID) == "0"
		if runtime.GOOS == "windows" && !showCursor && isPrimaryReq {
			if frame, ok := defaultRDPDBridge.tryFrameWithReq(req); ok && frame.CropW > 0 && frame.CropH > 0 {
				if rcDiagAllow(&rcDiagLastFrame, 10*time.Second) {
					log.Printf("[rc-desktop] frame source=rdpd_roi crop=(%.2f,%.2f,%.2f,%.2f) mime=%s size=%dx%d b64_len=%d dur_ms=%d",
						frame.CropX, frame.CropY, frame.CropW, frame.CropH, frame.MIME, frame.Width, frame.Height, len(frame.JPEGBase64), time.Since(start).Milliseconds())
				}
				return attachMonitors(frame), nil
			}
		}
		res, err := captureDesktopFrameROICrop(req, showCursor)
		if err == nil {
			if rcDiagAllow(&rcDiagLastFrame, 10*time.Second) {
				log.Printf("[rc-desktop] frame source=builtin_roi display=%s crop=(%.2f,%.2f,%.2f,%.2f) mime=%s size=%dx%d b64_len=%d dur_ms=%d",
					res.DisplayID, res.CropX, res.CropY, res.CropW, res.CropH, res.MIME, res.Width, res.Height, len(res.JPEGBase64), time.Since(start).Milliseconds())
			}
			return attachMonitors(res), nil
		}
		if runtime.GOOS == "windows" {
			if frame, ok := defaultRDPDBridge.tryFrame(3840, 95); ok {
				if raw, decErr := base64.StdEncoding.DecodeString(frame.JPEGBase64); decErr == nil {
					if img, _, imgErr := image.Decode(bytes.NewReader(raw)); imgErr == nil {
						subReq := req
						// Don't re-encode an already-lossy JPEG source as PNG.
						if strings.EqualFold(strings.TrimSpace(subReq.Format), "auto_roi") && frame.MIME == "image/jpeg" {
							subReq.Format = "jpeg"
						}
						if cropped, cErr := cropAndEncodeDesktopImage(img, frame.SrcWidth, frame.SrcHeight, subReq); cErr == nil {
							return attachMonitors(cropped), nil
						}
					}
				}
			}
		}
		log.Printf("[rc-desktop] frame source=builtin_roi dur_ms=%d err=%v", time.Since(start).Milliseconds(), err)
		return nil, err
	}
	res, err := captureDesktopFrameJPEG(req.MaxWidth, req.Quality, showCursor, req.DisplayID)
	if err == nil {
		if rcDiagAllow(&rcDiagLastFrame, 10*time.Second) {
			log.Printf("[rc-desktop] frame source=builtin_jpeg display=%s size=%dx%d b64_len=%d dur_ms=%d", res.DisplayID, res.Width, res.Height, len(res.JPEGBase64), time.Since(start).Milliseconds())
		}
		return attachMonitors(res), nil
	}
	if runtime.GOOS == "windows" {
		if frame, ok := defaultRDPDBridge.tryFrame(req.MaxWidth, req.Quality); ok {
			if rcDiagAllow(&rcDiagLastFrame, 10*time.Second) {
				log.Printf("[rc-desktop] frame source=rdpd_fallback mode=%s mime=%s size=%dx%d b64_len=%d dur_ms=%d",
					req.Mode, frame.MIME, frame.Width, frame.Height, len(frame.JPEGBase64), time.Since(start).Milliseconds())
			}
			return attachMonitors(frame), nil
		}
	}
	log.Printf("[rc-desktop] frame source=builtin_jpeg dur_ms=%d err=%v", time.Since(start).Milliseconds(), err)
	return nil, err
}

type desktopAudioResult struct {
	Seq        uint64 `json:"seq"`
	SampleRate int    `json:"sample_rate"`
	Channels   int    `json:"channels"`
	WAVBase64  string `json:"wav_b64"`
	MIME       string `json:"mime"`
}

func (a *App) remoteControlDesktopAudio(_ json.RawMessage) (any, error) {
	if runtime.GOOS == "windows" {
		if chunk, ok := defaultRDPDBridge.tryAudio(); ok {
			if rcDiagAllow(&rcDiagLastAudio, 10*time.Second) {
				log.Printf("[rc-desktop] audio source=rdpd seq=%d wav_b64_len=%d", chunk.Seq, len(chunk.WAVBase64))
			}
			return chunk, nil
		}
	}
	chunk := captureDesktopAudioChunk()
	if rcDiagAllow(&rcDiagLastAudio, 10*time.Second) {
		log.Printf("[rc-desktop] audio source=builtin seq=%d sr=%d ch=%d wav_b64_len=%d", chunk.Seq, chunk.SampleRate, chunk.Channels, len(chunk.WAVBase64))
	}
	return chunk, nil
}

func (a *App) remoteControlDesktopInput(body json.RawMessage) (any, error) {
	var ev desktopInputEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		log.Printf("[rc-desktop] input decode_err=%v", err)
		return nil, errors.New("远控输入事件无效")
	}
	// Prefer MaClawRDPD on Windows (LocalSystem bound to the real WTSActive
	// session via <1ms POST /v1/mrdp/input), which works across elevated windows
	// and RDP sessions where non-elevated MaClaw.exe SendInput/mouse_event is denied.
	isPrimaryInput := strings.TrimSpace(ev.DisplayID) == "" || strings.EqualFold(strings.TrimSpace(ev.DisplayID), "primary") || strings.TrimSpace(ev.DisplayID) == "0"
	if runtime.GOOS == "windows" && isPrimaryInput && defaultRDPDBridge.tryInput(ev) {
		if rcDiagAllow(&rcDiagLastInput, 10*time.Second) {
			log.Printf("[rc-desktop] input via=rdpd kind=%s ok=true", ev.Kind)
		}
		return map[string]any{"ok": true, "via": "rdpd"}, nil
	}
	if err := applyRemoteDesktopInput(ev); err != nil {
		log.Printf("[rc-desktop] input via=builtin kind=%s err=%v", ev.Kind, err)
		return nil, err
	}
	return map[string]any{"ok": true, "via": "builtin"}, nil
}

func (a *App) remoteControlDesktopLease(body json.RawMessage) (any, error) {
	var req struct {
		Action    string `json:"action"` // acquire | release
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, errors.New("远控租约请求无效")
	}
	sid := req.SessionID
	if sid == "" {
		sid = "guiapp-rc"
	}
	if runtime.GOOS != "windows" {
		switch req.Action {
		case "acquire":
			return map[string]any{"ok": true, "rdpd_paused_mbot": false}, nil
		case "release":
			return map[string]any{"ok": true, "rdpd_resumed_mbot": false}, nil
		default:
			return nil, errors.New("不支持的租约动作")
		}
	}
	switch req.Action {
	case "acquire":
		ok := defaultRDPDBridge.acquireTakeover(sid)
		log.Printf("[rc-desktop] lease acquire session=%s ok=%v", sid, ok)
		return map[string]any{"ok": true, "rdpd_paused_mbot": ok}, nil
	case "release":
		ok := defaultRDPDBridge.releaseTakeover(sid)
		log.Printf("[rc-desktop] lease release session=%s ok=%v", sid, ok)
		return map[string]any{"ok": true, "rdpd_resumed_mbot": ok}, nil
	default:
		return nil, errors.New("不支持的租约动作")
	}
}

func redactQueryToken(raw string) string {
	idx := strings.Index(raw, "token=")
	if idx < 0 {
		return raw
	}
	end := strings.IndexByte(raw[idx:], '&')
	if end < 0 {
		return raw[:idx] + "token=<redacted>"
	}
	return raw[:idx] + "token=<redacted>" + raw[idx+end:]
}

func (a *App) remoteControlDesktopH264Stream(_ json.RawMessage) (any, error) {
	res := defaultRDPDBridge.probeH264Stream()
	log.Printf("[rc-desktop] h264_probe available=%v codec=%s vdd_installed=%v url=%s reason=%s",
		res.Available, res.Codec, res.VDDInstalled, redactQueryToken(res.URL), res.Reason)
	return res, nil
}
