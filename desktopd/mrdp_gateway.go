package desktopd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

// MRDPEnabled reports whether MRDP/2 routing is enabled via MACLAW_MRDP_ENABLED.
// Defaults to true unless explicitly set to "off"/"0"/"false"/"no".
func MRDPEnabled(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "off", "0", "false", "no":
		return false
	default:
		return true
	}
}

// MRDPCapabilitiesSummary reports desktopd's MRDP/2 gateway status for /v1/health.
func MRDPCapabilitiesSummary() map[string]any {
	return map[string]any{
		"mrdp_version":   2,
		"enabled":        MRDPEnabled(os.Getenv("MACLAW_MRDP_ENABLED")),
		"container_port": mrdp.DefaultContainerPort,
		"query_param":    mrdp.QueryParam + "=" + mrdp.QueryValue,
	}
}

// MRDPClient talks to a single running container's maclaw-rdpd over a persistent
// HTTP keep-alive connection pool on internal port 19100 (never wakes stopped containers).
type MRDPClient struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

// NewMRDPClient builds a pooled client for a running container IP/host.
func NewMRDPClient(host string, token string) *MRDPClient {
	tr := &http.Transport{
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     90 * time.Second,
	}
	return &MRDPClient{
		BaseURL: fmt.Sprintf("http://%s:%d", strings.TrimSpace(host), mrdp.DefaultContainerPort),
		Token:   strings.TrimSpace(token),
		HTTP:    &http.Client{Transport: tr, Timeout: 10 * time.Second},
	}
}

// Health checks whether the running container serves maclaw-rdpd on port 19100.
// Callers must verify container.Running before calling (sleep invariant).
func (c *MRDPClient) Health(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/healthz", nil)
	if err != nil {
		return err
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("mrdp health status %d", resp.StatusCode)
	}
	return nil
}

// Observe invokes POST /v1/mrdp/observe on the container daemon.
func (c *MRDPClient) Observe(ctx context.Context, displayID string, in mrdp.ObserveRequest) (mrdp.ObserveResponse, error) {
	var out mrdp.ObserveResponse
	err := c.postJSON(ctx, "/v1/mrdp/observe", map[string]any{
		"display_id": displayID,
		"request":    in,
	}, &out)
	return out, err
}

// ActAndSettle invokes POST /v1/mrdp/act on the container daemon.
func (c *MRDPClient) ActAndSettle(ctx context.Context, displayID string, in mrdp.ActAndSettleRequest) (mrdp.ActAndSettleResponse, error) {
	var out mrdp.ActAndSettleResponse
	err := c.postJSON(ctx, "/v1/mrdp/act", map[string]any{
		"display_id": displayID,
		"request":    in,
	}, &out)
	return out, err
}

// SyncLease pushes an authoritative lease update to the container guard.
func (c *MRDPClient) SyncLease(ctx context.Context, displayID, state, holder string) error {
	var out map[string]any
	return c.postJSON(ctx, "/v1/mrdp/lease", map[string]any{
		"display_id": displayID,
		"state":      state,
		"holder":     holder,
	}, &out)
}

// Resize invokes POST /v1/mrdp/resize on the container daemon.
func (c *MRDPClient) Resize(ctx context.Context, displayID string, in mrdp.ResizeDisplay) (uint64, error) {
	var out struct {
		OK           bool   `json:"ok"`
		DisplayEpoch uint64 `json:"display_epoch"`
	}
	err := c.postJSON(ctx, "/v1/mrdp/resize", map[string]any{
		"display_id": displayID,
		"request":    in,
	}, &out)
	return out.DisplayEpoch, err
}

// HandoffSummary invokes POST /v1/mrdp/handoff on the container daemon.
func (c *MRDPClient) HandoffSummary(ctx context.Context, displayID string) (mrdp.TakeoverHandoffSummary, error) {
	var out mrdp.TakeoverHandoffSummary
	err := c.postJSON(ctx, "/v1/mrdp/handoff", map[string]any{
		"display_id": displayID,
	}, &out)
	return out, err
}

func (c *MRDPClient) postJSON(ctx context.Context, path string, in, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("mrdp %s status %d", path, resp.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}
