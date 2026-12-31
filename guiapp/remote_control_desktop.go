package guiapp

import (
	"encoding/json"
	"errors"
)

type desktopFrameRequest struct {
	MaxWidth int `json:"max_width,omitempty"`
	Quality  int `json:"quality,omitempty"`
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
		req.MaxWidth = 1280
	}
	if req.MaxWidth < 320 {
		req.MaxWidth = 320
	}
	if req.MaxWidth > 1920 {
		req.MaxWidth = 1920
	}
	if req.Quality <= 0 {
		req.Quality = 62
	}
	if req.Quality < 30 {
		req.Quality = 30
	}
	if req.Quality > 90 {
		req.Quality = 90
	}
	return captureDesktopFrameJPEG(req.MaxWidth, req.Quality)
}

func (a *App) remoteControlDesktopInput(body json.RawMessage) (any, error) {
	var ev desktopInputEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		return nil, errors.New("远控输入事件无效")
	}
	if err := applyRemoteDesktopInput(ev); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}
