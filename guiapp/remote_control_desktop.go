package guiapp

import (
	"encoding/json"
	"errors"
	"log"
	"strings"
	"sync"
	"time"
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
	MaxWidth   int    `json:"max_width,omitempty"`
	Quality    int    `json:"quality,omitempty"`
	Mode       string `json:"mode,omitempty"`        // "" (legacy full JPEG) | "tiles"
	SinceSeq   uint64 `json:"since_seq,omitempty"`   // 0 forces a full tile frame
	ShowCursor *bool  `json:"show_cursor,omitempty"` // nil/false in operate mode (controller uses native 0ms cursor)
}

type desktopFrameResult struct {
	JPEGBase64 string `json:"jpeg_b64"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	SrcWidth   int    `json:"src_width"`
	SrcHeight  int    `json:"src_height"`
	MIME       string `json:"mime"`
}

type desktopInputEvent struct {
	Kind   string  `json:"kind"`             // move | down | up | click | dblclick | wheel | keydown | keyup | text
	X      float64 `json:"x,omitempty"`      // normalized [0..1]
	Y      float64 `json:"y,omitempty"`      // normalized [0..1]
	Button string  `json:"button,omitempty"` // left | middle | right
	DeltaY float64 `json:"delta_y,omitempty"`
	Code   string  `json:"code,omitempty"` // W3C KeyboardEvent.code
	Key    string  `json:"key,omitempty"`  // W3C KeyboardEvent.key
	Text   string  `json:"text,omitempty"` // UTF-8 text commit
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
	if req.Mode == "tiles" {
		res, err := captureDesktopTileFrame(req.MaxWidth, req.Quality, req.SinceSeq == 0, showCursor)
		if err == nil {
			if rcDiagAllow(&rcDiagLastFrame, 10*time.Second) {
				log.Printf("[rc-desktop] frame source=builtin_tiles since_seq=%d dur_ms=%d ok=true", req.SinceSeq, time.Since(start).Milliseconds())
			}
			return res, nil
		}
		if frame, ok := defaultRDPDBridge.tryFrame(req.MaxWidth, req.Quality); ok {
			if rcDiagAllow(&rcDiagLastFrame, 10*time.Second) {
				log.Printf("[rc-desktop] frame source=rdpd_fallback mode=%s mime=%s size=%dx%d b64_len=%d dur_ms=%d",
					req.Mode, frame.MIME, frame.Width, frame.Height, len(frame.JPEGBase64), time.Since(start).Milliseconds())
			}
			return frame, nil
		}
		log.Printf("[rc-desktop] frame source=builtin_tiles since_seq=%d dur_ms=%d err=%v", req.SinceSeq, time.Since(start).Milliseconds(), err)
		return nil, err
	}
	res, err := captureDesktopFrameJPEG(req.MaxWidth, req.Quality, showCursor)
	if err == nil {
		if rcDiagAllow(&rcDiagLastFrame, 10*time.Second) {
			log.Printf("[rc-desktop] frame source=builtin_jpeg size=%dx%d b64_len=%d dur_ms=%d", res.Width, res.Height, len(res.JPEGBase64), time.Since(start).Milliseconds())
		}
		return res, nil
	}
	if frame, ok := defaultRDPDBridge.tryFrame(req.MaxWidth, req.Quality); ok {
		if rcDiagAllow(&rcDiagLastFrame, 10*time.Second) {
			log.Printf("[rc-desktop] frame source=rdpd_fallback mode=%s mime=%s size=%dx%d b64_len=%d dur_ms=%d",
				req.Mode, frame.MIME, frame.Width, frame.Height, len(frame.JPEGBase64), time.Since(start).Milliseconds())
		}
		return frame, nil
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
	if chunk, ok := defaultRDPDBridge.tryAudio(); ok {
		if rcDiagAllow(&rcDiagLastAudio, 10*time.Second) {
			log.Printf("[rc-desktop] audio source=rdpd seq=%d wav_b64_len=%d", chunk.Seq, len(chunk.WAVBase64))
		}
		return chunk, nil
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
	// Prefer MaClawRDPD (LocalSystem bound to the real WTSActive session via
	// <1ms POST /v1/mrdp/input), which works across elevated windows and RDP
	// sessions where non-elevated MaClaw.exe SendInput/mouse_event is denied.
	if defaultRDPDBridge.tryInput(ev) {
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
