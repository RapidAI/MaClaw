package guiapp

import (
	"fmt"
	"strings"
)

const (
	hubEventPrefix       = "hub:event:"
	hubEventGenericTopic = "hub:event"
)

// handleHubEvent is the single unified dispatcher for lightweight Hub
// notification envelopes (`type: "hub.event"`). Future notification topics
// only need a Hub Publish call and a frontend EventsOn("hub:event:<topic>")
// listener — no further changes to remote_hub_message_type.go or readLoop.
func (c *RemoteHubClient) handleHubEvent(payload any) {
	if c == nil || c.app == nil || c.app.ctx == nil {
		return
	}
	m, ok := payload.(map[string]any)
	if !ok {
		return
	}
	topic := extractPayloadString(m, "topic")
	if topic == "" {
		return
	}
	scope := strings.ToLower(extractPayloadString(m, "scope"))
	eventTenantID := extractPayloadString(m, "tenant_id")
	eventUserID := extractPayloadString(m, "user_id")

	if eventTenantID != "" {
		if cfg, err := c.app.LoadConfig(); err == nil {
			localTenantID := strings.TrimSpace(cfg.RemoteTenantID)
			if localTenantID != "" && !strings.EqualFold(localTenantID, eventTenantID) {
				return
			}
		}
	}

	eventData := map[string]any{
		"topic":     topic,
		"scope":     scope,
		"tenant_id": eventTenantID,
		"user_id":   eventUserID,
	}
	c.app.emitEvent(hubEventPrefix+topic, eventData)
	c.app.emitEvent(hubEventGenericTopic, eventData)
}

func extractPayloadString(m map[string]any, key string) string {
	raw, exists := m[key]
	if !exists || raw == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(raw))
}
