package rdpd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// DisplayCDPPort returns Chromium's deterministic CDP port for a display
// (matches desktop_supervisor.py chrome_cdp_port: 18000 + displayNumber).
func DisplayCDPPort(displayNum int) int {
	if displayNum <= 0 {
		return 0
	}
	return 18000 + displayNum
}

// FetchBrowserCDPWSURL queries http://127.0.0.1:<port>/json/version for the
// Browser-level webSocketDebuggerUrl so maclaw-rdpd can attach with
// Target.attachToTarget(flatten=true) without displacing loginsync or DevTools.
func FetchBrowserCDPWSURL(ctx context.Context, baseURL string) (string, error) {
	u := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/json/version"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("cdp /json/version status %d", resp.StatusCode)
	}
	var doc struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return "", err
	}
	ws := strings.TrimSpace(doc.WebSocketDebuggerURL)
	if !strings.HasPrefix(ws, "ws://") && !strings.HasPrefix(ws, "wss://") {
		return "", fmt.Errorf("cdp returned invalid websocket url %q", ws)
	}
	return ws, nil
}

// AttachFlattenCommand builds the CDP Target.attachToTarget payload with flatten=true.
func AttachFlattenCommand(id int, targetID string) map[string]any {
	return map[string]any{
		"id":     id,
		"method": "Target.attachToTarget",
		"params": map[string]any{
			"targetId": targetID,
			"flatten":  true,
		},
	}
}
