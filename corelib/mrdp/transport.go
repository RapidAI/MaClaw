package mrdp

import (
	"sync"
	"time"
)

// Transport tiers defined by MRDP/2 §6.1.
const (
	TransportWebRTC   = "webrtc"     // L1: ICE/DTLS/SRTP + DataChannel
	TransportWSSDirect = "wss_direct" // L2: Direct WSS / QUIC binary frames
	TransportHubRelay = "hub_relay"  // L3: HubCenter relay WSS / legacy maclaw-h264/1
)

// DefaultWebRTCFallbackTimeout is the ICE establishment budget before degrading L1 -> L2.
const DefaultWebRTCFallbackTimeout = 3 * time.Second

// SignalMessage is carried exclusively over the HubBus control plane for L1
// WebRTC negotiation (offer / answer / ice_candidate / fallback).
type SignalMessage struct {
	SessionID string `json:"session_id"`
	Kind      string `json:"kind"` // offer | answer | ice_candidate | fallback
	SDP       string `json:"sdp,omitempty"`
	Candidate string `json:"candidate,omitempty"`
	Mid       string `json:"mid,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// TransportSelector manages deterministic L1 -> L2 -> L3 fallback.
type TransportSelector struct {
	mu      sync.Mutex
	current string
	reason  string
}

// NewTransportSelector starts at L1 (WebRTC) when webrtcEnabled is true,
// otherwise L2 (direct WSS) when directAllowed is true, else L3 (Hub relay).
func NewTransportSelector(webrtcEnabled, directAllowed bool) *TransportSelector {
	start := TransportHubRelay
	switch {
	case webrtcEnabled:
		start = TransportWebRTC
	case directAllowed:
		start = TransportWSSDirect
	}
	return &TransportSelector{current: start}
}

// Current returns the active transport tier and last fallback reason code.
func (ts *TransportSelector) Current() (string, string) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.current, ts.reason
}

// Degrade steps down one tier (L1 -> L2 -> L3) and returns the new tier.
func (ts *TransportSelector) Degrade(reasonCode string) string {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.reason = reasonCode
	switch ts.current {
	case TransportWebRTC:
		ts.current = TransportWSSDirect
	case TransportWSSDirect:
		ts.current = TransportHubRelay
	}
	return ts.current
}
