package notification

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/remote"
)

// CascadeRequest is the payload sent to a Hub's /api/v1/notifications/cascade endpoint.
type CascadeRequest struct {
	Notification *Notification `json:"notification"`
}

// CascadeRevokeRequest is the payload sent to revoke a notification via cascade.
type CascadeRevokeRequest struct {
	NotificationID string `json:"notification_id"`
	Action         string `json:"action"` // "revoke"
}

// CascadeService handles HTTP POST cascade pushes to target Hub instances.
type CascadeService struct {
	httpClient *http.Client
	store      Store
}

// NewCascadeService creates a CascadeService with a 30-second timeout HTTP client.
func NewCascadeService(store Store) *CascadeService {
	client := remote.NewHubHTTPClient()
	client.Timeout = 30 * time.Second
	return &CascadeService{
		httpClient: client,
		store:      store,
	}
}

// DispatchToHubs concurrently pushes a notification to all target Hub instances.
// Each Hub's push result is recorded via store.RecordCascadeResult.
// Concurrency is bounded to 10 goroutines to avoid resource exhaustion.
// When the payload is identical across hubs (AudienceAll / AudienceHub), JSON is
// serialized once up front rather than once per target Hub.
func (c *CascadeService) DispatchToHubs(ctx context.Context, notif *Notification, targetHubs []HubEndpoint) error {
	if len(targetHubs) == 0 {
		return nil
	}

	var sharedBody []byte
	if notif != nil && (notif.AudienceType == AudienceAll || notif.AudienceType == AudienceHub) {
		if payloadNotif, err := cascadeNotificationForHub(notif, ""); err == nil {
			if body, merr := json.Marshal(CascadeRequest{Notification: payloadNotif}); merr == nil {
				sharedBody = body
			}
		}
	}

	const maxConcurrency = 10
	sem := make(chan struct{}, maxConcurrency)

	var wg sync.WaitGroup
	for _, hub := range targetHubs {
		wg.Add(1)
		sem <- struct{}{} // acquire semaphore
		go func(h HubEndpoint) {
			defer wg.Done()
			defer func() { <-sem }() // release semaphore
			var err error
			if sharedBody != nil {
				err = c.postCascadeBody(ctx, h, sharedBody)
			} else {
				err = c.pushToHub(ctx, h, notif)
			}
			now := time.Now().UTC()
			result := &CascadeResult{
				NotificationID: notif.ID,
				HubID:          h.ID,
				Status:         classifyCascadeStatus(err),
				PushedAt:       &now,
			}
			if err != nil {
				result.ErrorMessage = err.Error()
				log.Printf("[cascade] push to hub %s (%s) failed: status=%s err=%v", h.ID, h.URL, result.Status, err)
			}
			if c.store != nil {
				_ = c.store.RecordCascadeResult(ctx, result)
			}
		}(hub)
	}
	wg.Wait()
	return nil
}

// DispatchRevoke concurrently sends a revoke message to all target Hub instances.
// Concurrency is bounded to 10 goroutines to avoid resource exhaustion.
// The revoke JSON body is marshaled once and shared across all target Hubs.
func (c *CascadeService) DispatchRevoke(ctx context.Context, notifID string, targetHubs []HubEndpoint) error {
	if len(targetHubs) == 0 {
		return nil
	}

	revokeBody, err := json.Marshal(CascadeRevokeRequest{
		NotificationID: notifID,
		Action:         "revoke",
	})
	if err != nil {
		return fmt.Errorf("marshal revoke request: %w", err)
	}

	const maxConcurrency = 10
	sem := make(chan struct{}, maxConcurrency)

	var wg sync.WaitGroup
	for _, hub := range targetHubs {
		wg.Add(1)
		sem <- struct{}{} // acquire semaphore
		go func(h HubEndpoint) {
			defer wg.Done()
			defer func() { <-sem }() // release semaphore
			err := c.postCascadeBody(ctx, h, revokeBody)
			now := time.Now().UTC()
			result := &CascadeResult{
				NotificationID: notifID,
				HubID:          h.ID,
				Status:         classifyCascadeStatus(err),
				PushedAt:       &now,
			}
			if err != nil {
				result.ErrorMessage = err.Error()
				log.Printf("[cascade] revoke to hub %s (%s) failed: status=%s err=%v", h.ID, h.URL, result.Status, err)
			}
			if c.store != nil {
				_ = c.store.RecordCascadeResult(ctx, result)
			}
		}(hub)
	}
	wg.Wait()
	return nil
}

// pushToHub sends a single notification to one Hub via HTTP POST.
func (c *CascadeService) pushToHub(ctx context.Context, hub HubEndpoint, notif *Notification) error {
	payloadNotification, err := cascadeNotificationForHub(notif, hub.ID)
	if err != nil {
		return err
	}
	payload := CascadeRequest{Notification: payloadNotification}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal cascade request: %w", err)
	}
	return c.postCascadeBody(ctx, hub, body)
}

func (c *CascadeService) postCascadeBody(ctx context.Context, hub HubEndpoint, body []byte) error {
	endpoint := trimTrailingSlash(hub.URL) + "/api/v1/notifications/cascade"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+hub.CascadeAuthToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return &CascadeError{StatusCode: 0, Category: "timeout", Cause: err}
		}
		return &CascadeError{StatusCode: 0, Category: "error", Cause: err}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}

	return classifyHTTPError(resp.StatusCode)
}

// HubCenter selects destination Hubs before dispatch; each Hub accepts only its local audience enum.
func cascadeNotificationForHub(notif *Notification, hubID string) (*Notification, error) {
	if notif == nil {
		return nil, fmt.Errorf("cascade notification is required")
	}
	payload := *notif
	switch notif.AudienceType {
	case AudienceAll:
	case AudienceHub:
		payload.AudienceType = AudienceType("all")
		payload.AudienceIDs = []string{}
	case AudienceHubTenant:
		seen := make(map[string]struct{})
		tenantIDs := make([]string, 0, len(notif.AudienceIDs))
		for _, pair := range notif.AudienceIDs {
			parts := strings.SplitN(pair, ":", 2)
			if len(parts) != 2 || strings.TrimSpace(parts[0]) != strings.TrimSpace(hubID) {
				continue
			}
			tenantID := strings.TrimSpace(parts[1])
			if tenantID == "" {
				continue
			}
			if _, ok := seen[tenantID]; ok {
				continue
			}
			seen[tenantID] = struct{}{}
			tenantIDs = append(tenantIDs, tenantID)
		}
		if len(tenantIDs) == 0 {
			return nil, fmt.Errorf("no tenant audience for hub %s", hubID)
		}
		payload.AudienceType = AudienceType("tenant")
		payload.AudienceIDs = tenantIDs
	default:
		return nil, fmt.Errorf("unsupported cascade audience_type %q", notif.AudienceType)
	}
	return &payload, nil
}

// pushRevokeToHub sends a revoke request to one Hub via HTTP POST.
func (c *CascadeService) pushRevokeToHub(ctx context.Context, hub HubEndpoint, notifID string) error {
	payload := CascadeRevokeRequest{
		NotificationID: notifID,
		Action:         "revoke",
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal revoke request: %w", err)
	}
	return c.postCascadeBody(ctx, hub, body)
}

// CascadeError represents a classified cascade push failure.
type CascadeError struct {
	StatusCode int
	Category   string // "auth_failed", "server_error", "timeout", "error"
	Cause      error
}

func (e *CascadeError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("cascade %s (HTTP %d): %v", e.Category, e.StatusCode, e.Cause)
	}
	return fmt.Sprintf("cascade %s (HTTP %d)", e.Category, e.StatusCode)
}

func (e *CascadeError) Unwrap() error {
	return e.Cause
}

// classifyHTTPError maps an HTTP status code to a CascadeError.
func classifyHTTPError(statusCode int) *CascadeError {
	switch {
	case statusCode == 401 || statusCode == 403:
		return &CascadeError{StatusCode: statusCode, Category: "auth_failed"}
	case statusCode >= 500:
		return &CascadeError{StatusCode: statusCode, Category: "server_error"}
	default:
		return &CascadeError{StatusCode: statusCode, Category: "error"}
	}
}

// classifyCascadeStatus determines the CascadeStatus from a push error.
func classifyCascadeStatus(err error) CascadeStatus {
	if err == nil {
		return CascadeStatusSuccess
	}
	if ce, ok := err.(*CascadeError); ok {
		switch ce.Category {
		case "auth_failed":
			return CascadeStatusAuthFailed
		case "timeout":
			return CascadeStatusTimeout
		case "server_error":
			return CascadeStatusFailed
		}
	}
	return CascadeStatusFailed
}

// trimTrailingSlash removes trailing slashes from a URL.
func trimTrailingSlash(s string) string {
	for len(s) > 0 && s[len(s)-1] == '/' {
		s = s[:len(s)-1]
	}
	return s
}
