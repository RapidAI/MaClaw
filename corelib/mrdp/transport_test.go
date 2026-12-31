package mrdp

import "testing"

func TestTransportSelectorFallback(t *testing.T) {
	ts := NewTransportSelector(true, true)
	if cur, _ := ts.Current(); cur != TransportWebRTC {
		t.Fatalf("expected %s, got %s", TransportWebRTC, cur)
	}
	if cur := ts.Degrade("ice_timeout"); cur != TransportWSSDirect {
		t.Fatalf("expected %s after L1 degrade, got %s", TransportWSSDirect, cur)
	}
	if cur := ts.Degrade("nat_unreachable"); cur != TransportHubRelay {
		t.Fatalf("expected %s after L2 degrade, got %s", TransportHubRelay, cur)
	}
	if cur, reason := ts.Current(); cur != TransportHubRelay || reason != "nat_unreachable" {
		t.Fatalf("unexpected sticky L3 state: cur=%s reason=%s", cur, reason)
	}
}
