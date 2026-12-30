package hubbus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
	"github.com/RapidAI/CodeClaw/corelib/remote"
)

// DataClient downloads authorized payloads using a Direct-First strategy:
// 1. Try direct_urls with 3s connect timeout (zero HubCenter bandwidth).
// 2. On missing direct_urls, timeout, or 5xx, fall back seamlessly to HubCenter relay.
// 3. Enforce sha256 and size_bytes integrity verification.
type DataClient struct {
	creds    CenterCreds
	direct   *http.Client
	relay    *http.Client
	mu       sync.Mutex
	cooldown map[string]time.Time // srcHubID -> retry direct after
	nowFn    func() time.Time
}

// NewDataClient constructs a Direct-First data-plane client.
// Direct uses a 3s dial/TLS/header timeout (so unreachable peers fail fast)
// while allowing up to 5 minutes for transferring large file bodies.
func NewDataClient(creds CenterCreds) *DataClient {
	direct := remote.NewHubHTTPClient()
	direct.Timeout = 5 * time.Minute
	if base, ok := direct.Transport.(*http.Transport); ok && base != nil {
		tr := base.Clone()
		tr.TLSHandshakeTimeout = cb.DefaultDirectTimeout
		tr.ResponseHeaderTimeout = cb.DefaultDirectTimeout
		dialer := &net.Dialer{Timeout: cb.DefaultDirectTimeout, KeepAlive: 30 * time.Second}
		tr.DialContext = dialer.DialContext
		direct.Transport = tr
	} else {
		dialer := &net.Dialer{Timeout: cb.DefaultDirectTimeout, KeepAlive: 30 * time.Second}
		direct.Transport = &http.Transport{
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   cb.DefaultDirectTimeout,
			ResponseHeaderTimeout: cb.DefaultDirectTimeout,
		}
	}
	relay := remote.NewHubHTTPClient()
	relay.Timeout = 5 * time.Minute
	return &DataClient{
		creds:    creds,
		direct:   direct,
		relay:    relay,
		cooldown: map[string]time.Time{},
		nowFn:    func() time.Time { return time.Now().UTC() },
	}
}

func (c *DataClient) inCooldown(srcHubID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	until, ok := c.cooldown[srcHubID]
	return ok && c.nowFn().Before(until)
}

func (c *DataClient) markCooldown(srcHubID string) {
	c.mu.Lock()
	c.cooldown[srcHubID] = c.nowFn().Add(cb.DefaultDirectCooldown)
	c.mu.Unlock()
}

// Fetch downloads the resource described by ticket into dst, returning which path was used ("direct" or "relay").
func (c *DataClient) Fetch(ctx context.Context, ticket cb.DataGrantTicket, dst io.Writer) (string, error) {
	return c.FetchRange(ctx, ticket, "", dst)
}

// FetchRange downloads the resource (or a byte range when rangeHeader is set,
// e.g. "bytes=1024-") using Direct-First with automatic HubCenter relay fallback.
// When rangeHeader is non-empty, full-file SHA-256 / size checks are skipped
// because only a slice is transferred.
func (c *DataClient) FetchRange(ctx context.Context, ticket cb.DataGrantTicket, rangeHeader string, dst io.Writer) (string, error) {
	wantSHA, wantSize := ticket.SHA256, ticket.SizeBytes
	if strings.TrimSpace(rangeHeader) != "" {
		wantSHA, wantSize = "", 0
	}
	// 1. Direct-First attempt (zero HubCenter bandwidth overhead).
	if len(ticket.DirectURLs) > 0 && !c.inCooldown(ticket.SrcHubID) {
		for _, u := range ticket.DirectURLs {
			u = strings.TrimSpace(u)
			if u == "" {
				continue
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
			if err != nil {
				continue
			}
			req.Header.Set("X-Hub-ID", c.creds.HubID())
			req.Header.Set("X-Data-Ticket", ticket.TicketToken)
			if strings.TrimSpace(rangeHeader) != "" {
				req.Header.Set("Range", strings.TrimSpace(rangeHeader))
			}
			resp, err := c.direct.Do(req)
			if err != nil {
				c.markCooldown(ticket.SrcHubID)
				continue
			}
			if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusGone {
				_ = resp.Body.Close()
				return "direct", cb.NewBusError(cb.ErrCodeScopeRevoked, "data grant denied or expired")
			}
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				_ = resp.Body.Close()
				c.markCooldown(ticket.SrcHubID)
				continue
			}
			err = copyAndVerify(dst, resp.Body, wantSHA, wantSize)
			_ = resp.Body.Close()
			if err == nil {
				return "direct", nil
			}
			return "direct", err
		}
	}

	// 2. Fallback to HubCenter streaming relay.
	relayURL := strings.TrimSpace(ticket.RelayURL)
	if relayURL == "" {
		base := strings.TrimRight(strings.TrimSpace(c.creds.ActiveCenterURL()), "/")
		if base == "" {
			return "relay", errors.New("no direct or relay URL available")
		}
		relayURL = base + "/api/v1/hub-bus/data/" + ticket.GrantID + "?src_hub_id=" + ticket.SrcHubID
	} else if strings.HasPrefix(relayURL, "/") {
		relayURL = strings.TrimRight(strings.TrimSpace(c.creds.ActiveCenterURL()), "/") + relayURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, relayURL, nil)
	if err != nil {
		return "relay", err
	}
	req.Header.Set("X-Hub-ID", c.creds.HubID())
	req.Header.Set("Authorization", "Bearer "+c.creds.HubSecret())
	req.Header.Set("X-Data-Ticket", ticket.TicketToken)
	if strings.TrimSpace(rangeHeader) != "" {
		req.Header.Set("Range", strings.TrimSpace(rangeHeader))
	}
	resp, err := c.relay.Do(req)
	if err != nil {
		return "relay", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusGone {
		return "relay", cb.NewBusError(cb.ErrCodeScopeRevoked, "relay grant denied or expired")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "relay", fmt.Errorf("relay download status %d", resp.StatusCode)
	}
	return "relay", copyAndVerify(dst, resp.Body, wantSHA, wantSize)
}

func copyAndVerify(dst io.Writer, src io.Reader, wantSHA string, wantSize int64) error {
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, h), src)
	if err != nil {
		return err
	}
	if wantSize > 0 && n != wantSize {
		return fmt.Errorf("size mismatch: got %d want %d", n, wantSize)
	}
	if wantSHA = strings.TrimSpace(strings.ToLower(wantSHA)); wantSHA != "" {
		got := hex.EncodeToString(h.Sum(nil))
		if got != wantSHA {
			return fmt.Errorf("sha256 mismatch: got %s want %s", got, wantSHA)
		}
	}
	return nil
}
