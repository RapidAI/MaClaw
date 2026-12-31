package rdpd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

// CDPTarget is a minimal representation of one target returned by /json/list.
type CDPTarget struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

// FetchCDPTargets queries http://127.0.0.1:<port>/json/list for open page targets.
func FetchCDPTargets(ctx context.Context, baseURL string) ([]CDPTarget, error) {
	u := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/json/list"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("cdp /json/list status %d", resp.StatusCode)
	}
	var list []CDPTarget
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return nil, err
	}
	return list, nil
}

// CDPPerceptionBackend implements PerceptionBackend over Chromium's local
// HTTP/CDP discovery endpoints without disturbing loginsync or DevTools sessions.
type CDPPerceptionBackend struct {
	BaseURL string
	Width   int
	Height  int
}

// Windows returns page targets mapped as top-level browser WindowInfo entries.
func (c *CDPPerceptionBackend) Windows(ctx context.Context) ([]mrdp.WindowInfo, *mrdp.WindowInfo, error) {
	targets, err := FetchCDPTargets(ctx, c.BaseURL)
	if err != nil {
		return nil, nil, err
	}
	wins := make([]mrdp.WindowInfo, 0, len(targets))
	var active *mrdp.WindowInfo
	for _, tgt := range targets {
		if tgt.Type != "page" {
			continue
		}
		w := mrdp.WindowInfo{
			ID:     tgt.ID,
			Title:  tgt.Title,
			App:    "chromium",
			Active: active == nil,
			Bounds: mrdp.Rect{X: 0, Y: 0, W: c.Width, H: c.Height},
		}
		if active == nil {
			cp := w
			active = &cp
		}
		wins = append(wins, w)
	}
	return wins, active, nil
}

// UINodes returns the active browser URL and an empty redacted node slice
// (full DOM/AX fusion attaches over Browser-level WS using AttachFlattenCommand).
func (c *CDPPerceptionBackend) UINodes(ctx context.Context, _, includeCDP bool, _ int) ([]mrdp.UINode, string, error) {
	if !includeCDP {
		return nil, "", nil
	}
	targets, err := FetchCDPTargets(ctx, c.BaseURL)
	if err != nil {
		return nil, "", err
	}
	for _, tgt := range targets {
		if tgt.Type == "page" {
			return nil, tgt.URL, nil
		}
	}
	return nil, "", nil
}

// CDPNetworkIdle reports whether Chromium answered the CDP health endpoint.
func (c *CDPPerceptionBackend) CDPNetworkIdle(ctx context.Context) bool {
	_, err := FetchBrowserCDPWSURL(ctx, c.BaseURL)
	return err == nil
}

// Close satisfies PerceptionBackend (stateless HTTP discovery needs no teardown).
func (c *CDPPerceptionBackend) Close() error { return nil }
