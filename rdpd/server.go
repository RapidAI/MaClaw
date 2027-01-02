package rdpd

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"math"
	"net/http"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

// Server exposes maclaw-rdpd's multiplexed control & Bot RPC HTTP API.
// Inside cloud containers it listens on internal port 19100 (separate from
// VNC websockify 6081+ and CDP/file proxy 19020+); on physical hosts it listens
// on a user-exclusive Unix socket (0600) or SID-scoped named pipe.
type Server struct {
	tokenDigest string
	version     string
	executorID  string
	factory     func(DisplayContext) (*DisplayWorker, error)

	mu           sync.Mutex
	workers      map[string]*DisplayWorker
	audios       map[string]AudioBackend
	controlGate  *DesktopControlGate
	ticketSecret  []byte
	metrics       *MetricsStore
	webrtcPeers   map[string]*MRDP3WebRTCPeer
	mrdp3Sessions map[string]*mrdp3SessionBridge
}

type mrdp3SessionBridge struct {
	attachPeer func(peer *MRDP3WebRTCPeer)
	onCtrl     func(raw []byte)
}

// NewServer constructs a maclaw-rdpd HTTP server authenticated by a bearer token
// whose SHA-256 digest is compared in constant time.
func NewServer(token, version, executorID string, factory func(DisplayContext) (*DisplayWorker, error)) *Server {
	return &Server{
		tokenDigest: mrdp.TokenDigest(token),
		version:     version,
		executorID:  executorID,
		factory:     factory,
		workers:     map[string]*DisplayWorker{},
		audios:      map[string]AudioBackend{},
		controlGate: NewDesktopControlGate(),
	}
}

// ControlGate returns the shared human/MBot single-writer input gate.
func (s *Server) ControlGate() *DesktopControlGate {
	return s.controlGate
}

// SetTicketSecret configures the HMAC secret used to verify short-lived
// HubBus DataGrantTicket tokens on /v1/mrdp/h264 and /v1/mrdp3/stream.
func (s *Server) SetTicketSecret(secret []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ticketSecret = append([]byte(nil), secret...)
}

// SetMetricsStore attaches an optional SQLite MetricsStore for MRDP/3 telemetry.
func (s *Server) SetMetricsStore(ms *MetricsStore) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.metrics = ms
}

// RegisterWorker attaches a pre-built worker (used in tests and embedded mode).
func (s *Server) RegisterWorker(displayID string, w *DisplayWorker) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.workers[displayID] = w
}

// RegisterAudio attaches an AudioBackend for a display.
func (s *Server) RegisterAudio(displayID string, a AudioBackend) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.audios == nil {
		s.audios = map[string]AudioBackend{}
	}
	s.audios[displayID] = a
}

// Handler returns the authenticated HTTP mux for maclaw-rdpd.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	auth := func(r *http.Request) bool {
		if s.tokenDigest == "" {
			return false
		}
		tok := strings.TrimPrefix(strings.TrimSpace(r.Header.Get("Authorization")), "Bearer ")
		return mrdp.EqualTokenDigest(tok, s.tokenDigest)
	}

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			writeJSON(w, http.StatusUnauthorized, mrdp.ErrorPayload{Code: mrdp.ErrUnauthorized})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":           true,
			"mrdp_version": 2,
			"version":      s.version,
			"executor_id":  s.executorID,
		})
	})

	mux.HandleFunc("POST /v1/mrdp/observe", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			writeJSON(w, http.StatusUnauthorized, mrdp.ErrorPayload{Code: mrdp.ErrUnauthorized})
			return
		}
		var body struct {
			DisplayID string              `json:"display_id"`
			Request   mrdp.ObserveRequest `json:"request"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, mrdp.ErrorPayload{Code: mrdp.ErrDisplayUnavailable, Detail: err.Error()})
			return
		}
		wk, err := s.worker(body.DisplayID)
		if err != nil {
			writeJSON(w, http.StatusNotFound, mrdp.ErrorPayload{Code: mrdp.ErrDisplayUnavailable, Detail: err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, wk.Observe(r.Context(), body.Request))
	})

	mux.HandleFunc("POST /v1/mrdp/act", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			writeJSON(w, http.StatusUnauthorized, mrdp.ErrorPayload{Code: mrdp.ErrUnauthorized})
			return
		}
		var body struct {
			DisplayID string                   `json:"display_id"`
			Role      string                   `json:"role,omitempty"`
			SessionID string                   `json:"session_id,omitempty"`
			Request   mrdp.ActAndSettleRequest `json:"request"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, mrdp.ErrorPayload{Code: mrdp.ErrPreconditionFailed, Detail: err.Error()})
			return
		}
		// Enforce unified single-writer & permission gate for BOTH human remote control
		// and MBot automation agents. Empty role defaults to mbot_agent for backward
		// compatibility with existing MBot callers.
		role := DesktopSessionRole(strings.TrimSpace(body.Role))
		if role == "" {
			role = RoleMBotAgent
		}
		authz := s.controlGate.AuthorizeInput(role, strings.TrimSpace(body.SessionID), true)
		if !authz.Allowed {
			writeJSON(w, http.StatusForbidden, mrdp.ErrorPayload{Code: authz.Code, Detail: authz.Message})
			return
		}
		wk, err := s.worker(body.DisplayID)
		if err != nil {
			writeJSON(w, http.StatusNotFound, mrdp.ErrorPayload{Code: mrdp.ErrDisplayUnavailable, Detail: err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, wk.ActAndSettle(r.Context(), body.Request))
	})

	mux.HandleFunc("POST /v1/mrdp/input", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			writeJSON(w, http.StatusUnauthorized, mrdp.ErrorPayload{Code: mrdp.ErrUnauthorized})
			return
		}
		var body struct {
			DisplayID string         `json:"display_id"`
			Role      string         `json:"role,omitempty"`
			SessionID string         `json:"session_id,omitempty"`
			Action    mrdp.BotAction `json:"action"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, mrdp.ErrorPayload{Code: mrdp.ErrPreconditionFailed, Detail: err.Error()})
			return
		}
		role := DesktopSessionRole(strings.TrimSpace(body.Role))
		if role == "" {
			role = RoleHumanTakeover
		}
		authz := s.controlGate.AuthorizeInput(role, strings.TrimSpace(body.SessionID), true)
		if !authz.Allowed {
			writeJSON(w, http.StatusForbidden, mrdp.ErrorPayload{Code: authz.Code, Detail: authz.Message})
			return
		}
		wk, err := s.worker(body.DisplayID)
		if err != nil {
			writeJSON(w, http.StatusNotFound, mrdp.ErrorPayload{Code: mrdp.ErrDisplayUnavailable, Detail: err.Error()})
			return
		}
		if wk.input == nil {
			writeJSON(w, http.StatusServiceUnavailable, mrdp.ErrorPayload{Code: mrdp.ErrDisplayUnavailable, Detail: "input backend unavailable"})
			return
		}
		if err := wk.input.ExecuteAction(r.Context(), body.Action, nil); err != nil {
			writeJSON(w, http.StatusInternalServerError, mrdp.ErrorPayload{Code: "INPUT_FAILED", Detail: err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("GET /v1/mrdp/h264/probe", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			writeJSON(w, http.StatusUnauthorized, mrdp.ErrorPayload{Code: mrdp.ErrUnauthorized})
			return
		}
		_, codec, err := ProbeH264Encoder()
		vdd := IsParsecVDDInstalled()
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"available":     false,
				"vdd_installed": vdd,
				"reason":        err.Error(),
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"available":     true,
			"codec":         codec,
			"vdd_installed": vdd,
		})
	})

	mux.HandleFunc("GET /v1/mrdp/h264", func(w http.ResponseWriter, r *http.Request) {
		s.handleH264WS(w, r, auth)
	})

	mux.HandleFunc("GET /v1/mrdp3/probe", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			writeJSON(w, http.StatusUnauthorized, mrdp.ErrorPayload{Code: mrdp.ErrUnauthorized})
			return
		}
		_, codec, err := ProbeH264Encoder()
		vdd := IsParsecVDDInstalled()
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"available":     false,
				"proto":         "mrdp/3",
				"vdd_installed": vdd,
				"reason":        err.Error(),
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"available":     true,
			"proto":         "mrdp/3",
			"codec":         codec,
			"vdd_installed": vdd,
			"caps":          []string{"h264", "abr", "polish_rect", "cursor_shape", "inband_resize", "text_commit", "webrtc", "opus"},
		})
	})

	mux.HandleFunc("GET /v1/mrdp3/stream", func(w http.ResponseWriter, r *http.Request) {
		s.handleMRDP3WS(w, r, auth)
	})

	mux.HandleFunc("POST /v1/mrdp3/webrtc/signal", func(w http.ResponseWriter, r *http.Request) {
		s.handleMRDP3WebRTCSignal(w, r, auth)
	})

	mux.HandleFunc("DELETE /v1/mrdp3/webrtc/session", func(w http.ResponseWriter, r *http.Request) {
		s.handleMRDP3WebRTCSessionDelete(w, r, auth)
	})

	mux.HandleFunc("POST /v1/mrdp/lease/acquire", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			writeJSON(w, http.StatusUnauthorized, mrdp.ErrorPayload{Code: mrdp.ErrUnauthorized})
			return
		}
		var body struct {
			SessionID string `json:"session_id"`
			CanInput  bool   `json:"can_input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, mrdp.ErrorPayload{Code: mrdp.ErrPreconditionFailed, Detail: err.Error()})
			return
		}
		sid := strings.TrimSpace(body.SessionID)
		if sid == "" {
			sid = "guiapp-rc"
		}
		authz := s.controlGate.AcquireHumanTakeover(sid, body.CanInput)
		if !authz.Allowed {
			writeJSON(w, http.StatusForbidden, mrdp.ErrorPayload{Code: authz.Code, Detail: authz.Message})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "session_id": sid})
	})

	mux.HandleFunc("POST /v1/mrdp/lease/release", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			writeJSON(w, http.StatusUnauthorized, mrdp.ErrorPayload{Code: mrdp.ErrUnauthorized})
			return
		}
		var body struct {
			SessionID string `json:"session_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		sid := strings.TrimSpace(body.SessionID)
		if sid == "" {
			sid = "guiapp-rc"
		}
		s.controlGate.ReleaseHumanTakeover(sid)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "session_id": sid})
	})

	mux.HandleFunc("POST /v1/mrdp/resize", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			writeJSON(w, http.StatusUnauthorized, mrdp.ErrorPayload{Code: mrdp.ErrUnauthorized})
			return
		}
		var body struct {
			DisplayID string             `json:"display_id"`
			Request   mrdp.ResizeDisplay `json:"request"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, mrdp.ErrorPayload{Code: mrdp.ErrResizeRejected, Detail: err.Error()})
			return
		}
		wk, err := s.worker(body.DisplayID)
		if err != nil {
			writeJSON(w, http.StatusNotFound, mrdp.ErrorPayload{Code: mrdp.ErrDisplayUnavailable})
			return
		}
		epoch, code := wk.Resize(body.Request)
		if code != "" {
			writeJSON(w, http.StatusBadRequest, mrdp.ErrorPayload{Code: code})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "display_epoch": epoch})
	})

	mux.HandleFunc("POST /v1/mrdp/lease", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			writeJSON(w, http.StatusUnauthorized, mrdp.ErrorPayload{Code: mrdp.ErrUnauthorized})
			return
		}
		var body struct {
			DisplayID string `json:"display_id"`
			State     string `json:"state"`
			Holder    string `json:"holder"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, mrdp.ErrorPayload{Code: mrdp.ErrScopeDenied})
			return
		}
		wk, err := s.worker(body.DisplayID)
		if err != nil {
			writeJSON(w, http.StatusNotFound, mrdp.ErrorPayload{Code: mrdp.ErrDisplayUnavailable})
			return
		}
		wk.SyncLease(body.State, body.Holder)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": body.State})
	})

	mux.HandleFunc("POST /v1/mrdp/handoff", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			writeJSON(w, http.StatusUnauthorized, mrdp.ErrorPayload{Code: mrdp.ErrUnauthorized})
			return
		}
		var body struct {
			DisplayID string `json:"display_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, mrdp.ErrorPayload{Code: mrdp.ErrDisplayUnavailable})
			return
		}
		wk, err := s.worker(body.DisplayID)
		if err != nil {
			writeJSON(w, http.StatusNotFound, mrdp.ErrorPayload{Code: mrdp.ErrDisplayUnavailable})
			return
		}
		writeJSON(w, http.StatusOK, wk.HandoffSummary(r.Context()))
	})

	mux.HandleFunc("POST /v1/mrdp/frame", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			writeJSON(w, http.StatusUnauthorized, mrdp.ErrorPayload{Code: mrdp.ErrUnauthorized})
			return
		}
		var body struct {
			DisplayID string  `json:"display_id"`
			MaxWidth  int     `json:"max_width,omitempty"`
			Quality   int     `json:"quality,omitempty"`
			Format    string  `json:"format,omitempty"`
			CropX     float64 `json:"crop_x,omitempty"`
			CropY     float64 `json:"crop_y,omitempty"`
			CropW     float64 `json:"crop_w,omitempty"`
			CropH     float64 `json:"crop_h,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, mrdp.ErrorPayload{Code: mrdp.ErrDisplayUnavailable, Detail: err.Error()})
			return
		}
		wk, err := s.worker(body.DisplayID)
		if err != nil {
			writeJSON(w, http.StatusNotFound, mrdp.ErrorPayload{Code: mrdp.ErrDisplayUnavailable, Detail: err.Error()})
			return
		}
		if wk.capture == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		snap := wk.capture.LatestFrame()
		if snap == nil || (len(snap.PNG) == 0 && len(snap.RGBA) == 0) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		// Direct lossless ROI crop from live DXGI/GDI RGBA buffer (zero double-JPEG roundtrip).
		hasCrop := body.CropW > 0 && body.CropH > 0 && (body.CropW < 0.999 || body.CropH < 0.999)
		if hasCrop && snap.Width > 0 && snap.Height > 0 && len(snap.RGBA) >= snap.Width*snap.Height*4 {
			src := &image.RGBA{
				Pix:    snap.RGBA[:snap.Width*snap.Height*4],
				Stride: snap.Width * 4,
				Rect:   image.Rect(0, 0, snap.Width, snap.Height),
			}
			if res, ok := encodeRGBAROIFrame(src, snap.Seq, body.MaxWidth, body.Quality, body.Format, body.CropX, body.CropY, body.CropW, body.CropH); ok {
				writeJSON(w, http.StatusOK, res)
				return
			}
		}
		// Direct RGBA -> JPEG fast path (avoids PNG encode + decode roundtrip).
		if strings.EqualFold(strings.TrimSpace(body.Format), "jpeg") && len(snap.PNG) == 0 && snap.Width > 0 && snap.Height > 0 && len(snap.RGBA) >= snap.Width*snap.Height*4 {
			src := &image.RGBA{
				Pix:    snap.RGBA[:snap.Width*snap.Height*4],
				Stride: snap.Width * 4,
				Rect:   image.Rect(0, 0, snap.Width, snap.Height),
			}
			jpegBytes, dw, dh, jErr := encodeRGBAJPEG(src, body.MaxWidth, body.Quality)
			if jErr == nil && len(jpegBytes) > 0 {
				writeJSON(w, http.StatusOK, map[string]any{
					"seq":        snap.Seq,
					"width":      dw,
					"height":     dh,
					"src_width":  snap.Width,
					"src_height": snap.Height,
					"jpeg_b64":   base64.StdEncoding.EncodeToString(jpegBytes),
					"mime":       "image/jpeg",
				})
				return
			}
		}
		pngBytes := snap.PNG
		if len(pngBytes) == 0 && snap.Width > 0 && snap.Height > 0 && len(snap.RGBA) >= snap.Width*snap.Height*4 {
			img := &image.RGBA{
				Pix:    snap.RGBA[:snap.Width*snap.Height*4],
				Stride: snap.Width * 4,
				Rect:   image.Rect(0, 0, snap.Width, snap.Height),
			}
			var buf bytes.Buffer
			if err := png.Encode(&buf, img); err == nil {
				pngBytes = buf.Bytes()
			}
		}
		if len(pngBytes) == 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if strings.EqualFold(strings.TrimSpace(body.Format), "jpeg") {
			jpegBytes, dw, dh, jErr := transcodePNGToJPEG(pngBytes, body.MaxWidth, body.Quality)
			if jErr == nil && len(jpegBytes) > 0 {
				writeJSON(w, http.StatusOK, map[string]any{
					"seq":        snap.Seq,
					"width":      dw,
					"height":     dh,
					"src_width":  snap.Width,
					"src_height": snap.Height,
					"jpeg_b64":   base64.StdEncoding.EncodeToString(jpegBytes),
					"mime":       "image/jpeg",
				})
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"seq":     snap.Seq,
			"width":   snap.Width,
			"height":  snap.Height,
			"png_b64": base64.StdEncoding.EncodeToString(pngBytes),
			"mime":    "image/png",
		})
	})

	mux.HandleFunc("POST /v1/mrdp/audio", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			writeJSON(w, http.StatusUnauthorized, mrdp.ErrorPayload{Code: mrdp.ErrUnauthorized})
			return
		}
		var body struct {
			DisplayID string `json:"display_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, mrdp.ErrorPayload{Code: mrdp.ErrDisplayUnavailable, Detail: err.Error()})
			return
		}
		s.mu.Lock()
		audio := s.audios[body.DisplayID]
		s.mu.Unlock()
		if audio == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		chunk := audio.LatestAudio()
		if chunk == nil || len(chunk.WAV) == 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"seq":         chunk.Seq,
			"sample_rate": chunk.SampleRate,
			"channels":    chunk.Channels,
			"wav_b64":     base64.StdEncoding.EncodeToString(chunk.WAV),
			"mime":        "audio/wav",
		})
	})

	return mux
}

func (s *Server) worker(displayID string) (*DisplayWorker, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if wk, ok := s.workers[displayID]; ok {
		return wk, nil
	}
	if s.factory == nil {
		return nil, http.ErrServerClosed
	}
	wk, err := s.factory(DisplayContext{DisplayID: displayID, ExecutorID: s.executorID})
	if err != nil {
		return nil, err
	}
	s.workers[displayID] = wk
	return wk, nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func transcodePNGToJPEG(pngBytes []byte, maxWidth, quality int) ([]byte, int, int, error) {
	src, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return nil, 0, 0, err
	}
	return encodeRGBAJPEG(src, maxWidth, quality)
}

func encodeRGBAJPEG(src image.Image, maxWidth, quality int) ([]byte, int, int, error) {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return nil, 0, 0, errors.New("empty frame")
	}
	if quality <= 0 {
		quality = 82
	} else if quality < 30 {
		quality = 30
	} else if quality > 98 {
		quality = 98
	}
	dw, dh := sw, sh
	if maxWidth > 0 && sw > maxWidth {
		dw = maxWidth
		dh = int(math.Round(float64(sh) * float64(maxWidth) / float64(sw)))
		if dh < 1 {
			dh = 1
		}
	}
	var target image.Image = src
	if dw != sw || dh != sh {
		dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
		if rgbaSrc, ok := src.(*image.RGBA); ok {
			scaleRGBAParallel(rgbaSrc, dst)
		} else {
			for dy := 0; dy < dh; dy++ {
				sy := b.Min.Y + dy*sh/dh
				for dx := 0; dx < dw; dx++ {
					sx := b.Min.X + dx*sw/dw
					dst.Set(dx, dy, src.At(sx, sy))
				}
			}
		}
		target = dst
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, target, &jpeg.Options{Quality: quality}); err != nil {
		return nil, 0, 0, err
	}
	return out.Bytes(), dw, dh, nil
}

func encodeRGBAROIFrame(src *image.RGBA, seq uint64, maxWidth, quality int, format string, cropX, cropY, cropW, cropH float64) (map[string]any, bool) {
	if math.IsNaN(cropX) || math.IsInf(cropX, 0) ||
		math.IsNaN(cropY) || math.IsInf(cropY, 0) ||
		math.IsNaN(cropW) || math.IsInf(cropW, 0) ||
		math.IsNaN(cropH) || math.IsInf(cropH, 0) {
		return nil, false
	}
	b := src.Bounds()
	fw, fh := b.Dx(), b.Dy()
	if fw <= 0 || fh <= 0 {
		return nil, false
	}
	cx := math.Max(0, math.Min(1, cropX))
	cy := math.Max(0, math.Min(1, cropY))
	cw := math.Max(0.05, math.Min(1-cx, cropW))
	ch := math.Max(0.05, math.Min(1-cy, cropH))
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
	rw, rh := x1-x0, y1-y0
	if rw < 16 || rh < 16 {
		return nil, false
	}
	dw, dh := rw, rh
	if maxWidth > 0 && rw > maxWidth {
		dw = maxWidth
		dh = int(math.Round(float64(rh) * float64(maxWidth) / float64(rw)))
		if dh < 1 {
			dh = 1
		}
	}
	if quality <= 0 {
		quality = 92
	} else if quality < 30 {
		quality = 30
	} else if quality > 98 {
		quality = 98
	}
	roi := image.NewRGBA(image.Rect(0, 0, rw, rh))
	for y := 0; y < rh; y++ {
		copy(roi.Pix[y*roi.Stride:y*roi.Stride+rw*4], src.Pix[(y0+y)*src.Stride+x0*4:(y0+y)*src.Stride+x1*4])
	}
	outImg := roi
	if dw != rw || dh != rh {
		outImg = image.NewRGBA(image.Rect(0, 0, dw, dh))
		scaleRGBAParallel(roi, outImg)
	}
	var buf bytes.Buffer
	mime := "image/jpeg"
	f := strings.ToLower(strings.TrimSpace(format))
	if f == "png" {
		mime = "image/png"
		if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&buf, outImg); err != nil {
			return nil, false
		}
	} else if f == "auto_roi" {
		const maxAutoROIPNGBytes = 450 * 1024
		if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&buf, outImg); err == nil && buf.Len() <= maxAutoROIPNGBytes {
			mime = "image/png"
		} else {
			buf.Reset()
			if err := jpeg.Encode(&buf, outImg, &jpeg.Options{Quality: quality}); err != nil {
				return nil, false
			}
		}
	} else {
		if err := jpeg.Encode(&buf, outImg, &jpeg.Options{Quality: quality}); err != nil {
			return nil, false
		}
	}
	b64 := base64.StdEncoding.EncodeToString(buf.Bytes())
	res := map[string]any{
		"seq":        seq,
		"width":      dw,
		"height":     dh,
		"src_width":  fw,
		"src_height": fh,
		"mime":       mime,
		"crop_x":     float64(x0) / float64(fw),
		"crop_y":     float64(y0) / float64(fh),
		"crop_w":     float64(rw) / float64(fw),
		"crop_h":     float64(rh) / float64(fh),
	}
	if mime == "image/png" {
		res["png_b64"] = b64
	} else {
		res["jpeg_b64"] = b64
	}
	return res, true
}
