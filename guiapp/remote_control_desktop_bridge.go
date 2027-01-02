package guiapp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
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
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		if len(errBody) > 0 && rcDiagAllow(&rcDiagLastInput, 5*time.Second) {
			log.Printf("[rc-bridge] post %s status=%d body=%s", path, resp.StatusCode, strings.TrimSpace(string(errBody)))
		}
		// Only mark the service unhealthy on auth failure or transport error;
		// a single 500 from /v1/mrdp/input must NOT disable the whole bridge for 10s.
		if resp.StatusCode == http.StatusUnauthorized || (resp.StatusCode >= 500 && path != "/v1/mrdp/input") {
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
	return b.tryFrameWithReq(desktopFrameRequest{MaxWidth: maxWidth, Quality: quality, Format: "jpeg"})
}

func (b *localRDPDBridge) tryFrameWithReq(req desktopFrameRequest) (desktopFrameResult, bool) {
	if !b.isHealthy(time.Now()) {
		return desktopFrameResult{}, false
	}
	var res struct {
		Width     int     `json:"width"`
		Height    int     `json:"height"`
		SrcWidth  int     `json:"src_width"`
		SrcHeight int     `json:"src_height"`
		JPEGB64   string  `json:"jpeg_b64"`
		PNGB64    string  `json:"png_b64"`
		MIME      string  `json:"mime"`
		CropX     float64 `json:"crop_x"`
		CropY     float64 `json:"crop_y"`
		CropW     float64 `json:"crop_w"`
		CropH     float64 `json:"crop_h"`
	}
	format := strings.TrimSpace(req.Format)
	if format == "" {
		format = "jpeg"
	}
	payload := map[string]any{
		"display_id": "primary",
		"max_width":  req.MaxWidth,
		"quality":    req.Quality,
		"format":     format,
	}
	if req.hasCrop() {
		payload["crop_x"] = req.CropX
		payload["crop_y"] = req.CropY
		payload["crop_w"] = req.CropW
		payload["crop_h"] = req.CropH
	}
	status, err := b.postJSON("/v1/mrdp/frame", payload, &res)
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
	srcW, srcH := res.SrcWidth, res.SrcHeight
	if srcW <= 0 {
		srcW = res.Width
	}
	if srcH <= 0 {
		srcH = res.Height
	}
	return desktopFrameResult{
		JPEGBase64: data,
		Width:      res.Width,
		Height:     res.Height,
		SrcWidth:   srcW,
		SrcHeight:  srcH,
		MIME:       mime,
		CropX:      res.CropX,
		CropY:      res.CropY,
		CropW:      res.CropW,
		CropH:      res.CropH,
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

// tryPixelInput injects a mouse/keyboard action using native screen pixel
// coordinates via the local MaClawRDPD SYSTEM service (bypassing Windows UIPI
// for elevated windows and UAC prompts). Used by MBot physical-PC remote control.
func (b *localRDPDBridge) tryPixelInput(kind string, x, y, deltaY float64, button int, code, text string) bool {
	if b == nil || !b.isHealthy(time.Now()) {
		return false
	}
	act := map[string]any{
		"kind":    strings.ToLower(strings.TrimSpace(kind)),
		"x":       x,
		"y":       y,
		"delta_y": deltaY,
		"button":  button,
		"code":    code,
		"text":    text,
	}
	b.mu.Lock()
	sid := b.activeLeaseID
	b.mu.Unlock()
	if sid == "" {
		sid = "guiapp-mbot"
	}
	status, err := b.postJSON("/v1/mrdp/input", map[string]any{
		"display_id": "primary",
		"role":       "human_takeover",
		"session_id": sid,
		"action":     act,
	}, &map[string]any{})
	if status == http.StatusForbidden {
		if b.acquireTakeover(sid) {
			status, err = b.postJSON("/v1/mrdp/input", map[string]any{
				"display_id": "primary",
				"role":       "human_takeover",
				"session_id": sid,
				"action":     act,
			}, &map[string]any{})
		}
	}
	return err == nil && status == http.StatusOK
}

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
	status, err := b.postJSON("/v1/mrdp/input", map[string]any{
		"display_id": "primary",
		"role":       "human_takeover",
		"session_id": sid,
		"action":     act,
	}, &map[string]any{})
	if status == http.StatusForbidden {
		// If MaClawRDPD still holds a stale lease from a prior viewport/restart,
		// re-acquire under our current session_id and retry once (still keeps MBot paused).
		if b.acquireTakeover(sid) {
			status, err = b.postJSON("/v1/mrdp/input", map[string]any{
				"display_id": "primary",
				"role":       "human_takeover",
				"session_id": sid,
				"action":     act,
			}, &map[string]any{})
		}
	}
	if status == http.StatusNotFound {
		// Fallback for older maclaw-rdpd builds that only expose /v1/mrdp/act.
		status, err = b.postJSON("/v1/mrdp/act", map[string]any{
			"display_id": "primary",
			"role":       "human_takeover",
			"session_id": sid,
			"request": map[string]any{
				"idempotency_key": fmt.Sprintf("rc-%d-%d", time.Now().UnixNano(), rcBridgeInputSeq.Add(1)),
				"actions":         []any{act},
			},
		}, &map[string]any{})
	}
	if err != nil || status != http.StatusOK {
		if rcDiagAllow(&rcDiagLastInput, 5*time.Second) {
			log.Printf("[rc-bridge] input failed status=%d sid=%s err=%v", status, sid, err)
		}
		return false
	}
	return true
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
	Available    bool     `json:"available"`
	Proto        string   `json:"proto,omitempty"`
	Codec        string   `json:"codec,omitempty"`
	URL          string   `json:"url,omitempty"`
	DirectURLs   []string `json:"direct_urls,omitempty"`
	MRDP3URL     string   `json:"mrdp3_url,omitempty"`
	MRDP3URLs    []string `json:"mrdp3_direct_urls,omitempty"`
	Caps         []string `json:"caps,omitempty"`
	VDDInstalled bool     `json:"vdd_installed,omitempty"`
	Reason       string   `json:"reason,omitempty"`
}

func discoverLocalLANBaseURLs(baseURL string) []string {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil
	}
	port := u.Port()
	if port == "" {
		port = "19100"
	}
	var out []string
	seen := make(map[string]bool)
	addIP := func(ip net.IP) {
		ip4 := ip.To4()
		if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
			return
		}
		s := fmt.Sprintf("http://%s:%s", ip4.String(), port)
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	// Prefer the OS default-route IPv4 first (skips WSL/Docker/VMware virtual NICs).
	if conn, dErr := net.DialTimeout("udp4", "223.5.5.5:80", 150*time.Millisecond); dErr == nil {
		if la, ok := conn.LocalAddr().(*net.UDPAddr); ok && la.IP != nil {
			addIP(la.IP)
		}
		_ = conn.Close()
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, iface := range ifaces {
		if (iface.Flags&net.FlagUp) == 0 || (iface.Flags&net.FlagLoopback) != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipNet, ok := a.(*net.IPNet); ok && ipNet.IP != nil {
				addIP(ipNet.IP)
			}
		}
	}
	return out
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
	// Also probe MRDP/3 binary endpoint (/v1/mrdp3/probe) if supported by the daemon.
	hasMRDP3 := false
	if req3, err3 := http.NewRequest(http.MethodGet, baseURL+"/v1/mrdp3/probe", nil); err3 == nil {
		req3.Header.Set("Authorization", "Bearer "+token)
		if resp3, err3 := b.client.Do(req3); err3 == nil {
			var p3 struct {
				Available bool     `json:"available"`
				Caps      []string `json:"caps"`
			}
			_ = json.NewDecoder(resp3.Body).Decode(&p3)
			_ = resp3.Body.Close()
			if resp3.StatusCode == http.StatusOK && p3.Available {
				hasMRDP3 = true
				parsed.Proto = "mrdp/3"
				parsed.Caps = p3.Caps
			}
		}
	}

	q := "/v1/mrdp/h264.html?view_only=0&w=1920&fps=30&token=" + url.QueryEscape(token)
	q3 := "/v1/mrdp3/stream?input=1&w=1920&fps=30&proto=mrdp3&token=" + url.QueryEscape(token)
	directBase := strings.TrimRight(strings.TrimSpace(os.Getenv("MACLAW_MRDP_DIRECT_URL")), "/")
	if directBase != "" {
		if hasMRDP3 {
			parsed.MRDP3URL = directBase + q3
			parsed.MRDP3URLs = []string{parsed.MRDP3URL}
			parsed.URL = parsed.MRDP3URL
			parsed.DirectURLs = []string{parsed.MRDP3URL}
		} else {
			parsed.URL = directBase + q
			parsed.DirectURLs = []string{parsed.URL}
		}
		return parsed
	}
	// Auto-discover local LAN IPv4 addresses so same-LAN controllers connect
	// directly with zero manual configuration and zero Hub bandwidth.
	// Prefer MRDP/3 binary endpoint by default whenever the daemon supports it.
	lanBases := discoverLocalLANBaseURLs(baseURL)
	for _, lb := range lanBases {
		if hasMRDP3 {
			u3 := lb + q3
			parsed.MRDP3URLs = append(parsed.MRDP3URLs, u3)
			parsed.DirectURLs = append(parsed.DirectURLs, u3)
		} else {
			parsed.DirectURLs = append(parsed.DirectURLs, lb+q)
		}
	}
	if hasMRDP3 {
		if len(parsed.MRDP3URLs) > 0 {
			parsed.MRDP3URL = parsed.MRDP3URLs[0]
		} else {
			parsed.MRDP3URL = baseURL + q3
		}
		parsed.URL = parsed.MRDP3URL
		if len(parsed.DirectURLs) == 0 {
			parsed.DirectURLs = []string{parsed.MRDP3URL}
		}
		return parsed
	}
	if len(parsed.DirectURLs) > 0 {
		parsed.URL = parsed.DirectURLs[0]
	} else {
		parsed.URL = baseURL + q
	}
	return parsed
}
