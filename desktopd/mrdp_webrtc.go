package desktopd

import (
	"context"
	"fmt"
	"net"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
	"github.com/pion/webrtc/v4"
)

// MRDPWebRTCGateway terminates all MRDP/2 WebRTC sessions on a single host UDP
// port via UDPMux so cloud containers remain inside the maclaw-desktops bridge
// with zero exposed public UDP ports.
type MRDPWebRTCGateway struct {
	udpConn *net.UDPConn
	api     *webrtc.API
	port    int

	mu       sync.Mutex
	peers    map[string]*webrtc.PeerConnection
	channels map[*webrtc.PeerConnection]map[string]*webrtc.DataChannel
}

// NewMRDPWebRTCGateway binds a single UDP socket (port=0 picks an ephemeral port
// for tests) and configures a shared pion/webrtc/v4 SettingEngine UDP mux.
func NewMRDPWebRTCGateway(listenIP string, port int) (*MRDPWebRTCGateway, error) {
	ip := net.ParseIP(listenIP)
	if ip == nil {
		ip = net.IPv4zero
	}
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: ip, Port: port})
	if err != nil {
		return nil, fmt.Errorf("mrdp webrtc listen udp: %w", err)
	}
	se := webrtc.SettingEngine{}
	se.SetICEUDPMux(webrtc.NewICEUDPMux(nil, conn))
	api := webrtc.NewAPI(webrtc.WithSettingEngine(se))
	return &MRDPWebRTCGateway{
		udpConn: conn,
		api:     api,
		port:    conn.LocalAddr().(*net.UDPAddr).Port,
		peers:    map[string]*webrtc.PeerConnection{},
		channels: map[*webrtc.PeerConnection]map[string]*webrtc.DataChannel{},
	}, nil
}

// Port returns the single host UDP port serving all multiplexed WebRTC peers.
func (g *MRDPWebRTCGateway) Port() int {
	return g.port
}

// HandleOffer processes an MRDP/2 HubBus SignalMessage{Kind:"offer"}, creates a
// PeerConnection, gathers ICE candidates on the shared single UDP port, and
// returns a SignalMessage{Kind:"answer"}.
func (g *MRDPWebRTCGateway) HandleOffer(ctx context.Context, offer mrdp.SignalMessage, onChannel func(label string, dc *webrtc.DataChannel)) (mrdp.SignalMessage, error) {
	if offer.SessionID == "" || offer.Kind != "offer" || offer.SDP == "" {
		return mrdp.SignalMessage{}, fmt.Errorf("mrdp webrtc: invalid offer signal")
	}
	pc, err := g.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return mrdp.SignalMessage{}, err
	}
	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		g.mu.Lock()
		chMap := g.channels[pc]
		if chMap == nil {
			chMap = map[string]*webrtc.DataChannel{}
			g.channels[pc] = chMap
		}
		chMap[dc.Label()] = dc
		g.mu.Unlock()
		if onChannel != nil {
			onChannel(dc.Label(), dc)
		}
	})
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  offer.SDP,
	}); err != nil {
		_ = pc.Close()
		return mrdp.SignalMessage{}, err
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		_ = pc.Close()
		return mrdp.SignalMessage{}, err
	}
	gatherDone := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(answer); err != nil {
		_ = pc.Close()
		return mrdp.SignalMessage{}, err
	}
	select {
	case <-gatherDone:
	case <-ctx.Done():
		_ = pc.Close()
		return mrdp.SignalMessage{}, ctx.Err()
	}

	g.mu.Lock()
	old := g.peers[offer.SessionID]
	if old != nil {
		delete(g.channels, old)
	}
	g.peers[offer.SessionID] = pc
	g.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}

	local := pc.LocalDescription()
	return mrdp.SignalMessage{
		SessionID: offer.SessionID,
		Kind:      "answer",
		SDP:       local.SDP,
	}, nil
}

// SendChannel sends raw bytes over an open DataChannel belonging to sessionID.
func (g *MRDPWebRTCGateway) SendChannel(sessionID, label string, data []byte) error {
	g.mu.Lock()
	pc := g.peers[sessionID]
	var dc *webrtc.DataChannel
	if pc != nil {
		if chMap := g.channels[pc]; chMap != nil {
			dc = chMap[label]
		}
	}
	g.mu.Unlock()
	if dc == nil {
		return fmt.Errorf("mrdp webrtc: channel %q not open for session %q", label, sessionID)
	}
	return dc.Send(data)
}

// CloseSession terminates one active WebRTC PeerConnection (e.g. on HubBus revoke).
func (g *MRDPWebRTCGateway) CloseSession(sessionID string) {
	g.mu.Lock()
	pc := g.peers[sessionID]
	delete(g.peers, sessionID)
	if pc != nil {
		delete(g.channels, pc)
	}
	g.mu.Unlock()
	if pc != nil {
		_ = pc.Close()
	}
}

// Close tears down all active PeerConnections and releases the shared UDP port.
func (g *MRDPWebRTCGateway) Close() error {
	g.mu.Lock()
	peers := g.peers
	g.peers = map[string]*webrtc.PeerConnection{}
	g.channels = map[*webrtc.PeerConnection]map[string]*webrtc.DataChannel{}
	g.mu.Unlock()
	for _, pc := range peers {
		_ = pc.Close()
	}
	if g.udpConn != nil {
		return g.udpConn.Close()
	}
	return nil
}
