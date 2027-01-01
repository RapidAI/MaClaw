package eventnotify

import (
	"encoding/json"
	"strings"
	"time"
)

// WireType is the single unified WebSocket envelope type for lightweight
// Hub -> client state-change and invalidation notifications.
// Payload intentionally carries only topic + scope metadata (never sensitive
// business data); matching clients pull fresh state over authenticated APIs.
const WireType = "hub.event"

const (
	ScopeGlobal = "global"
	ScopeTenant = "tenant"
	ScopeUser   = "user"
)

// Broadcaster is satisfied by *device.Service via BroadcastAllOnlineRaw.
type Broadcaster interface {
	BroadcastAllOnlineRaw(rawJSON []byte) int
}

// Event describes one lightweight notification broadcast.
type Event struct {
	Topic    string `json:"topic"`
	Scope    string `json:"scope"`
	TenantID string `json:"tenant_id,omitempty"`
	UserID   string `json:"user_id,omitempty"`
}

// Publisher encodes and fans out unified hub.event frames over existing open
// WebSocket connections using a single shared prepared frame per publish.
type Publisher struct {
	broadcaster Broadcaster
	now         func() time.Time
}

// NewPublisher creates a Publisher backed by broadcaster. A nil broadcaster
// produces a safe no-op publisher.
func NewPublisher(broadcaster Broadcaster) *Publisher {
	return &Publisher{
		broadcaster: broadcaster,
		now:         time.Now,
	}
}

// PublishGlobal notifies all online clients about a global topic change.
func (p *Publisher) PublishGlobal(topic string) int {
	return p.Publish(Event{
		Topic: topic,
		Scope: ScopeGlobal,
	})
}

// PublishTenant notifies online clients belonging to tenantID about a topic change.
func (p *Publisher) PublishTenant(tenantID, topic string) int {
	return p.Publish(Event{
		Topic:    topic,
		Scope:    ScopeTenant,
		TenantID: tenantID,
	})
}

// PublishUser notifies online clients belonging to userID in tenantID about a topic change.
func (p *Publisher) PublishUser(tenantID, userID, topic string) int {
	return p.Publish(Event{
		Topic:    topic,
		Scope:    ScopeUser,
		TenantID: tenantID,
		UserID:   userID,
	})
}

// Publish serializes evt into a single hub.event envelope and broadcasts it.
func (p *Publisher) Publish(evt Event) int {
	if p == nil || p.broadcaster == nil {
		return 0
	}
	topic := strings.TrimSpace(evt.Topic)
	if topic == "" {
		return 0
	}
	scope := strings.TrimSpace(evt.Scope)
	if scope == "" {
		scope = ScopeGlobal
	}
	now := time.Now
	if p.now != nil {
		now = p.now
	}
	raw, err := json.Marshal(struct {
		Type    string `json:"type"`
		TS      string `json:"ts"`
		Payload Event  `json:"payload"`
	}{
		Type: WireType,
		TS:   now().UTC().Format(time.RFC3339),
		Payload: Event{
			Topic:    topic,
			Scope:    scope,
			TenantID: strings.TrimSpace(evt.TenantID),
			UserID:   strings.TrimSpace(evt.UserID),
		},
	})
	if err != nil {
		return 0
	}
	return p.broadcaster.BroadcastAllOnlineRaw(raw)
}
