package rdpd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

func TestMRDP3WebRTCSignalHTTPFlow(t *testing.T) {
	srv := NewServer("secret-tok", "test", "exec-1", nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Unauthorized rejected with 401.
	resp, err := http.Post(ts.URL+"/v1/mrdp3/webrtc/signal", "application/json", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		t.Fatalf("POST unauthorized: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}

	// 2. ICE candidate for unknown session returns 404.
	candBody, _ := json.Marshal(mrdp.WebRTCSignalEnvelope{
		Kind:      mrdp.WebRTCSignalCandidate,
		SessionID: "missing-sess",
		Candidate: "candidate:1 1 UDP 2122252543 127.0.0.1 9999 typ host",
	})
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/mrdp3/webrtc/signal", bytes.NewReader(candBody))
	req.Header.Set("Authorization", "Bearer secret-tok")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST unknown cand: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", resp.StatusCode)
	}

	// 3. Real offer returns SDP answer envelope.
	client, err := NewMRDP3WebRTCPeer(WebRTCPeerConfig{SessionID: "sig-sess-1"})
	if err != nil {
		t.Fatalf("NewMRDP3WebRTCPeer: %v", err)
	}
	defer client.Close()
	offer, err := client.CreateOffer()
	if err != nil {
		t.Fatalf("CreateOffer: %v", err)
	}
	offerBody, _ := json.Marshal(offer)
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/v1/mrdp3/webrtc/signal", bytes.NewReader(offerBody))
	req.Header.Set("Authorization", "Bearer secret-tok")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST offer: %v", err)
	}
	var ans mrdp.WebRTCSignalEnvelope
	_ = json.NewDecoder(resp.Body).Decode(&ans)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || ans.Kind != mrdp.WebRTCSignalAnswer || ans.SDP == "" {
		t.Fatalf("unexpected answer response: status=%d env=%+v", resp.StatusCode, ans)
	}
	if err := client.AcceptAnswer(ans.SDP); err != nil {
		t.Fatalf("client.AcceptAnswer: %v", err)
	}

	// 4. Replacing same session_id keeps the new peer alive even after old.Close().
	client2, err := NewMRDP3WebRTCPeer(WebRTCPeerConfig{SessionID: "sig-sess-1"})
	if err != nil {
		t.Fatalf("NewMRDP3WebRTCPeer(2): %v", err)
	}
	defer client2.Close()
	offer2, err := client2.CreateOffer()
	if err != nil {
		t.Fatalf("CreateOffer(2): %v", err)
	}
	offerBody2, _ := json.Marshal(offer2)
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/v1/mrdp3/webrtc/signal", bytes.NewReader(offerBody2))
	req.Header.Set("Authorization", "Bearer secret-tok")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST offer2: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on offer2 replacement, got %d", resp.StatusCode)
	}
	srv.mu.Lock()
	stillPresent := srv.webrtcPeers["sig-sess-1"] != nil
	srv.mu.Unlock()
	if !stillPresent {
		t.Fatalf("replacement peer was unexpectedly evicted by old peer close")
	}

	// 5. DELETE cleanly removes session.
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/v1/mrdp3/webrtc/session?session_id=sig-sess-1", nil)
	delReq.Header.Set("Authorization", "Bearer secret-tok")
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatalf("DELETE session: %v", err)
	}
	_ = delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on delete, got %d", delResp.StatusCode)
	}
}
