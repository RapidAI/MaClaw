package eventnotify

import (
	"encoding/json"
	"testing"
)

type captureBroadcaster struct {
	frames [][]byte
}

func (c *captureBroadcaster) BroadcastAllOnlineRaw(rawJSON []byte) int {
	cp := make([]byte, len(rawJSON))
	copy(cp, rawJSON)
	c.frames = append(c.frames, cp)
	return 1
}

func TestPublisherEnvelopes(t *testing.T) {
	b := &captureBroadcaster{}
	p := NewPublisher(b)

	if got := p.PublishTenant(" tenant_a ", " tool_policies.updated "); got != 1 {
		t.Fatalf("expected delivered=1, got %d", got)
	}
	if got := p.PublishGlobal(""); got != 0 {
		t.Fatalf("empty topic should be ignored, got %d", got)
	}
	if len(b.frames) != 1 {
		t.Fatalf("expected 1 frame, got %d", len(b.frames))
	}

	var env struct {
		Type    string `json:"type"`
		TS      string `json:"ts"`
		Payload Event  `json:"payload"`
	}
	if err := json.Unmarshal(b.frames[0], &env); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	if env.Type != WireType {
		t.Fatalf("expected type %q, got %q", WireType, env.Type)
	}
	if env.TS == "" {
		t.Fatalf("expected non-empty ts")
	}
	if env.Payload.Topic != "tool_policies.updated" || env.Payload.Scope != ScopeTenant || env.Payload.TenantID != "tenant_a" {
		t.Fatalf("unexpected payload: %+v", env.Payload)
	}
}

func TestNilPublisherSafe(t *testing.T) {
	var p *Publisher
	if got := p.PublishTenant("t1", "topic"); got != 0 {
		t.Fatalf("nil publisher should return 0, got %d", got)
	}
	if got := NewPublisher(nil).PublishGlobal("topic"); got != 0 {
		t.Fatalf("nil broadcaster should return 0, got %d", got)
	}
}
