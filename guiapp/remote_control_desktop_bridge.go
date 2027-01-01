package guiapp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultLocalRDPDURL = "http://127.0.0.1:19100"
	rdpdProbeCacheTTL   = 10 * time.Second
)

type localRDPDBridge struct {
	mu            sync.Mutex
	client        *http.Client
	lastProbeAt   time.Time
	lastHealthy   bool
	activeLeaseID string
	overrideURL   string
	overrideTok   string
	overrideMode  bool
}

var defaultRDPDBridge = &localRDPDBridge{
	client: &http.Client{Timeout: 800 * time.Millisecond},
}

func (b *localRDPDBridge) endpoint() (baseURL, token string) {
	if b.overrideMode {
		return strings.TrimRight(strings.TrimSpace(b.overrideURL), "/"), strings.TrimSpace(b.overrideTok)
	}
	baseURL = strings.TrimRight(strings.TrimSpace(os.Getenv("MACLAW_MRDP_URL")), "/")
	if baseURL == "" {
		baseURL = strings.TrimRight(readMachineEnvFallback("MACLAW_MRDP_URL"), "/")
	}
	if baseURL == "" {
		baseURL = defaultLocalRDPDURL
	}
	token = strings.TrimSpace(os.Getenv("MACLAW_MRDP_TOKEN"))
	if token == "" {
		token = readMachineEnvFallback("MACLAW_MRDP_TOKEN")
	}
	return baseURL, token
}

func (b *localRDPDBridge) isHealthy(now time.Time) bool {
	baseURL, token := b.endpoint()
	if baseURL == "" || token == "" {
		return false
	}
	b.mu.Lock()
	if !b.lastProbeAt.IsZero() && now.Sub(b.lastProbeAt) < rdpdProbeCacheTTL {
		ok := b.lastHealthy
		b.mu.Unlock()
		return ok
	}
	b.mu.Unlock()

	req, err := http.NewRequest(http.MethodGet, baseURL+"/healthz", nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := b.client.Do(req)
	status := 0
	if resp != nil {
		status = resp.StatusCode
		_ = resp.Body.Close()
	}
	healthy := err == nil && status == http.StatusOK

	b.mu.Lock()
	changed := b.lastProbeAt.IsZero() || b.lastHealthy != healthy
	b.lastProbeAt = now
	b.lastHealthy = healthy
	b.mu.Unlock()
	if changed {
		log.Printf("[rc-bridge] probe url=%s healthy=%v status=%d err=%v", baseURL, healthy, status, err)
	}
	return healthy
}

func (b *localRDPDBridge) markUnhealthy() {
	b.mu.Lock()
	wasHealthy := b.lastHealthy
	b.lastHealthy = false
	b.lastProbeAt = time.Now()
	b.mu.Unlock()
	if wasHealthy {
		log.Printf("[rc-bridge] marked unhealthy, falling back to builtin capture")
	}
}

func (b *localRDPDBridge) postJSON(path string, body any, out any) (status int, err error) {
	baseURL, token := b.endpoint()
	if baseURL == "" || token == "" {
		return 0, nil
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequest(http.MethodPost, baseURL+path, bytes.NewReader(raw))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := b.client.Do(req)
	if err != nil {
		b.markUnhealthy()
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return http.StatusNoContent, nil
	}
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode >= 500 {
			b.markUnhealthy()
		}
		return resp.StatusCode, nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return resp.StatusCode, err
	}
	return http.StatusOK, nil
}

func (b *localRDPDBridge) tryFrame(maxWidth, quality int) (desktopFrameResult, bool) {
	if !b.isHealthy(time.Now()) {
		return desktopFrameResult{}, false
	}
	var res struct {
		Width   int    `json:"width"`
		Height  int    `json:"height"`
		JPEGB64 string `json:"jpeg_b64"`
		PNGB64  string `json:"png_b64"`
		MIME    string `json:"mime"`
	}
	status, err := b.postJSON("/v1/mrdp/frame", map[string]any{
		"display_id": "primary",
		"max_width":  maxWidth,
		"quality":    quality,
		"format":     "jpeg",
	}, &res)
	if err != nil || status != http.StatusOK {
		return desktopFrameResult{}, false
	}
	data := res.JPEGB64
	mime := res.MIME
	if data == "" {
		data = res.PNGB64
		if mime == "" {
			mime = "image/png"
		}
	} else if mime == "" {
		mime = "image/jpeg"
	}
	if data == "" {
		return desktopFrameResult{}, false
	}
	return desktopFrameResult{
		JPEGBase64: data,
		Width:      res.Width,
		Height:     res.Height,
		SrcWidth:   res.Width,
		SrcHeight:  res.Height,
		MIME:       mime,
	}, true
}

func (b *localRDPDBridge) tryAudio() (desktopAudioResult, bool) {
	if !b.isHealthy(time.Now()) {
		return desktopAudioResult{}, false
	}
	var res desktopAudioResult
	status, err := b.postJSON("/v1/mrdp/audio", map[string]string{"display_id": "primary"}, &res)
	if err != nil {
		return desktopAudioResult{}, false
	}
	// If the service is healthy but currently silent (204), do NOT fall back
	// and spawn a duplicate WASAPI loopback capture loop inside guiapp.
	if status == http.StatusNoContent {
		return desktopAudioResult{MIME: "audio/wav"}, true
	}
	if status != http.StatusOK || res.WAVBase64 == "" {
		return desktopAudioResult{}, false
	}
	if res.MIME == "" {
		res.MIME = "audio/wav"
	}
	return res, true
}

var rcBridgeInputSeq atomic.Uint64

func (b *localRDPDBridge) tryInput(ev desktopInputEvent) bool {
	if !b.isHealthy(time.Now()) {
		return false
	}
	btn := 0
	switch strings.ToLower(strings.TrimSpace(ev.Button)) {
	case "middle":
		btn = 1
	case "right":
		btn = 2
	}
	px, py := remoteDesktopNormalizedToPixels(ev.X, ev.Y)
	act := map[string]any{
		"kind":    strings.ToLower(strings.TrimSpace(ev.Kind)),
		"x":       px,
		"y":       py,
		"delta_y": ev.DeltaY,
		"button":  btn,
		"code":    ev.Code,
		"text":    ev.Text,
	}
	b.mu.Lock()
	sid := b.activeLeaseID
	b.mu.Unlock()
	if sid == "" {
		sid = "guiapp-rc"
	}
	status, err := b.postJSON("/v1/mrdp/act", map[string]any{
		"display_id": "primary",
		"role":       "human_takeover",
		"session_id": sid,
		"request": map[string]any{
			"idempotency_key": fmt.Sprintf("rc-%d-%d", time.Now().UnixNano(), rcBridgeInputSeq.Add(1)),
			"actions":         []any{act},
		},
	}, &map[string]any{})
	return err == nil && status == http.StatusOK
}

func (b *localRDPDBridge) acquireTakeover(sessionID string) bool {
	if !b.isHealthy(time.Now()) {
		return false
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = "guiapp-rc"
	}
	status, err := b.postJSON("/v1/mrdp/lease/acquire", map[string]any{
		"session_id": sid,
		"can_input":  true,
	}, &map[string]any{})
	if err == nil && status == http.StatusOK {
		b.mu.Lock()
		b.activeLeaseID = sid
		b.mu.Unlock()
		return true
	}
	return false
}

func (b *localRDPDBridge) releaseTakeover(sessionID string) bool {
	if !b.isHealthy(time.Now()) {
		return false
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = "guiapp-rc"
	}
	status, err := b.postJSON("/v1/mrdp/lease/release", map[string]any{
		"session_id": sid,
	}, &map[string]any{})
	b.mu.Lock()
	if b.activeLeaseID == sid {
		b.activeLeaseID = ""
	}
	b.mu.Unlock()
	return err == nil && status == http.StatusOK
}

type h264StreamProbeResult struct {
	Available bool   `json:"available"`
	Codec     string `json:"codec,omitempty"`
	URL       string `json:"url,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

func (b *localRDPDBridge) probeH264Stream() h264StreamProbeResult {
	baseURL, token := b.endpoint()
	if baseURL == "" || token == "" || !b.isHealthy(time.Now()) {
		return h264StreamProbeResult{Available: false, Reason: "rdpd_unavailable"}
	}
	req, err := http.NewRequest(http.MethodGet, baseURL+"/v1/mrdp/h264/probe", nil)
	if err != nil {
		return h264StreamProbeResult{Available: false, Reason: err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := b.client.Do(req)
	if err != nil {
		return h264StreamProbeResult{Available: false, Reason: err.Error()}
	}
	defer resp.Body.Close()
	var parsed h264StreamProbeResult
	_ = json.NewDecoder(resp.Body).Decode(&parsed)
	if resp.StatusCode != http.StatusOK || !parsed.Available {
		if parsed.Reason == "" {
			parsed.Reason = "h264_encoder_unavailable"
		}
		parsed.Available = false
		return parsed
	}
	// Derive the browser-friendly player URL (http(s) -> /v1/mrdp/h264.html semantics).
	directBase := strings.TrimRight(strings.TrimSpace(os.Getenv("MACLAW_MRDP_DIRECT_URL")), "/")
	if directBase == "" {
		directBase = baseURL
	}
	parsed.URL = directBase + "/v1/mrdp/h264.html"
	return parsed
}
