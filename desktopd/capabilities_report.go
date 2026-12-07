package desktopd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

// capabilitiesReportInterval is how often a service tells the Hub what this
// machine can do. The picture of a desktop changes slowly - an image is
// pulled, binderfs is mounted - so a report every few minutes is enough.
const capabilitiesReportInterval = 5 * time.Minute

// ReportCapabilities sends this service's capability report to the Hub, so
// an operator sees what this machine can do even while the service is not
// answering. The node secret opens the route: the Hub knows this node and
// the desktop services that run on it.
//
// A desktop without a Hub link has nothing to report to and says nothing.
func (h *HubLink) ReportCapabilities(ctx context.Context, caps Capabilities) error {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	creds := h.creds
	client := h.Client
	h.mu.Unlock()
	if creds.NodeID == "" || creds.NodeSecret == "" || creds.HubURL == "" {
		return nil
	}
	body, err := json.Marshal(map[string]any{"capabilities": caps})
	if err != nil {
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, strings.TrimRight(creds.HubURL, "/")+"/api/v1/edge/capabilities", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+creds.NodeSecret)
	req.Header.Set("X-Node-Id", creds.NodeID)
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("hub has no capability route yet")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("hub did not store the capability report (%d)", resp.StatusCode)
	}
	return nil
}

// reportCapabilities takes the snapshot and sends it. A failure is logged
// once per distinct error: the report repeats every few minutes, and the
// same failure would otherwise fill the journal.
func (h *HubLink) reportCapabilities(ctx context.Context) {
	if h == nil || h.CapabilitySnapshot == nil {
		return
	}
	err := h.ReportCapabilities(ctx, h.CapabilitySnapshot(ctx))
	h.mu.Lock()
	previous := h.lastReportErr
	if err == nil {
		h.lastReportErr = ""
	} else {
		h.lastReportErr = err.Error()
	}
	h.mu.Unlock()
	if err != nil && err.Error() != previous {
		log.Printf("[desktopd] capability report was not sent err=%v", err)
	}
}

// ReportCapabilitiesLoop tells the Hub what this machine can do, now and
// every few minutes after that. It stops with the process.
func (s *Service) ReportCapabilitiesLoop(ctx context.Context) {
	if s == nil || s.HubLink == nil {
		return
	}
	ticker := time.NewTicker(capabilitiesReportInterval)
	defer ticker.Stop()
	for {
		s.HubLink.reportCapabilities(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
