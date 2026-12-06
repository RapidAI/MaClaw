package guiapp

import (
	"encoding/json"
	"testing"
)

// The hello-ack correlation is what lets the client distinguish a
// pre-versioning hub from acks that simply carry no version field. These
// tests drive handleAck directly so the request-id matching itself is
// covered, not just the assessment helpers.
func TestHandleAckDetectsLegacyHubThroughHelloAck(t *testing.T) {
	withLinkedVersion(t, "8.5.1.12800")
	app := &App{}
	_, get := collectToasts(app)
	client := &RemoteHubClient{app: app}
	client.lastHelloRequestID.Store("hello-test-1")

	// An unrelated ack (no matter the payload) must not trigger detection.
	client.handleAck(inboundHubEnvelope{
		Type:      "ack",
		RequestID: "some-other-request",
		Payload:   json.RawMessage(`{"ok":true}`),
	})
	if got := len(get()); got != 0 {
		t.Fatalf("unrelated ack emitted %d toasts, want 0", got)
	}

	// The hello ack without hub_version is the deterministic legacy signal.
	client.handleAck(inboundHubEnvelope{
		Type:      "ack",
		RequestID: "hello-test-1",
		Payload:   json.RawMessage(`{"ok":true}`),
	})
	if got := len(get()); got != 1 {
		t.Fatalf("legacy hello ack emitted %d toasts, want 1", got)
	}
}

func TestHandleAckVersionedHelloAckSuppressesLegacyDetection(t *testing.T) {
	withLinkedVersion(t, "8.5.1.12800")
	app := &App{}
	_, get := collectToasts(app)
	client := &RemoteHubClient{app: app}
	client.lastHelloRequestID.Store("hello-test-2")

	// New hub, same release train: hub_version present and matched — no toast.
	client.handleAck(inboundHubEnvelope{
		Type:      "ack",
		RequestID: "hello-test-2",
		Payload:   hubAckPayload(t, "12800"),
	})
	if got := len(get()); got != 0 {
		t.Fatalf("matched hello ack emitted %d toasts, want 0", got)
	}

	// New hub but behind the client: the regular mismatch path warns.
	resetHubVersionCheckState()
	client.handleAck(inboundHubEnvelope{
		Type:      "ack",
		RequestID: "hello-test-2",
		Payload:   hubAckPayload(t, "12700"),
	})
	if got := len(get()); got != 1 {
		t.Fatalf("server-behind hello ack emitted %d toasts, want 1", got)
	}
}
