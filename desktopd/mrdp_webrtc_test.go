package desktopd

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
	"github.com/pion/webrtc/v4"
)

func TestMRDPWebRTCGatewaySinglePortOfferAnswer(t *testing.T) {
	gw, err := NewMRDPWebRTCGateway("127.0.0.1", 0)
	if err != nil {
		t.Fatalf("NewMRDPWebRTCGateway: %v", err)
	}
	defer gw.Close()
	if gw.Port() <= 0 {
		t.Fatalf("expected bound UDP port, got %d", gw.Port())
	}

	// Build a client offer containing an unreliable DataChannel (ch_video Annex B path).
	clientPC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer clientPC.Close()
	ordered := false
	maxRetransmits := uint16(0)
	if _, err := clientPC.CreateDataChannel("ch_video", &webrtc.DataChannelInit{
		Ordered:        &ordered,
		MaxRetransmits: &maxRetransmits,
	}); err != nil {
		t.Fatal(err)
	}
	offer, err := clientPC.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gather := webrtc.GatheringCompletePromise(clientPC)
	if err := clientPC.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gather

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ans, err := gw.HandleOffer(ctx, mrdp.SignalMessage{
		SessionID: "sess-rtc-1",
		Kind:      "offer",
		SDP:       clientPC.LocalDescription().SDP,
	}, nil)
	if err != nil {
		t.Fatalf("HandleOffer: %v", err)
	}
	if ans.Kind != "answer" || !strings.Contains(ans.SDP, "v=0") {
		t.Fatalf("unexpected SDP answer: %+v", ans)
	}
	// Verify the answer can be applied on the client side and session closes cleanly.
	if err := clientPC.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: ans.SDP}); err != nil {
		t.Fatalf("client SetRemoteDescription: %v", err)
	}
	gw.CloseSession("sess-rtc-1")
}
