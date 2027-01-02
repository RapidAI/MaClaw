package rdpd

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
	"github.com/pion/webrtc/v4"
)

// WebRTCPeerConfig configures an MRDP/3 dual-DataChannel WebRTC peer.
// Signaling (SDP Offer/Answer and ICE candidates) travels over HubBus using
// mrdp.WebRTCSignalEnvelope.
type WebRTCPeerConfig struct {
	SessionID   string
	TicketID    string
	ICEServers  []webrtc.ICEServer
	OnCtrlFrame func(raw []byte)
	OnVideo     func(raw []byte)
	OnCandidate func(env mrdp.WebRTCSignalEnvelope)
	OnState     func(state webrtc.PeerConnectionState)
}

// MRDP3WebRTCPeer manages one WebRTC PeerConnection with two isolated binary
// DataChannels carrying raw MRDP/3 16-byte framed packets:
//   - "mrdp-video": unordered, maxRetransmits=0 (zero head-of-line blocking)
//   - "mrdp-ctrl":  ordered, reliable (input, ack, cursor, polish, opus, control)
type MRDP3WebRTCPeer struct {
	cfg     WebRTCPeerConfig
	pc      *webrtc.PeerConnection
	mu      sync.RWMutex
	videoDC *webrtc.DataChannel
	ctrlDC  *webrtc.DataChannel
	closed  atomic.Bool
}

// NewMRDP3WebRTCPeer constructs a PeerConnection wired for MRDP/3 DataChannels.
func NewMRDP3WebRTCPeer(cfg WebRTCPeerConfig) (*MRDP3WebRTCPeer, error) {
	if cfg.SessionID == "" {
		return nil, errors.New("rdpd-webrtc: session_id is required")
	}
	wcfg := webrtc.Configuration{ICEServers: cfg.ICEServers}
	pc, err := webrtc.NewPeerConnection(wcfg)
	if err != nil {
		return nil, fmt.Errorf("rdpd-webrtc: NewPeerConnection: %w", err)
	}
	p := &MRDP3WebRTCPeer{cfg: cfg, pc: pc}

	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil || cfg.OnCandidate == nil || p.closed.Load() {
			return
		}
		init := c.ToJSON()
		cfg.OnCandidate(mrdp.WebRTCSignalEnvelope{
			Kind:       mrdp.WebRTCSignalCandidate,
			SessionID:  cfg.SessionID,
			TicketID:   cfg.TicketID,
			Candidate:  init.Candidate,
			SDPMid:     derefStr(init.SDPMid),
			SDPMLineIx: uint16PtrToIntPtr(init.SDPMLineIndex),
		})
	})
	pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
		if cfg.OnState != nil {
			cfg.OnState(st)
		}
	})
	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		p.attachDataChannel(dc)
	})
	return p, nil
}

func (p *MRDP3WebRTCPeer) attachDataChannel(dc *webrtc.DataChannel) {
	if dc == nil || p.closed.Load() {
		return
	}
	switch dc.Label() {
	case mrdp.WebRTCDataChannelVideo:
		p.mu.Lock()
		if p.videoDC != nil && p.videoDC != dc && p.videoDC.ReadyState() != webrtc.DataChannelStateClosed {
			p.mu.Unlock()
			return
		}
		p.videoDC = dc
		p.mu.Unlock()
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			if p.cfg.OnVideo != nil && len(msg.Data) > 0 {
				p.cfg.OnVideo(msg.Data)
			}
		})
	case mrdp.WebRTCDataChannelCtrl:
		p.mu.Lock()
		if p.ctrlDC != nil && p.ctrlDC != dc && p.ctrlDC.ReadyState() != webrtc.DataChannelStateClosed {
			p.mu.Unlock()
			return
		}
		p.ctrlDC = dc
		p.mu.Unlock()
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			if p.cfg.OnCtrlFrame != nil && len(msg.Data) > 0 {
				p.cfg.OnCtrlFrame(msg.Data)
			}
		})
	}
}

// CreateOffer creates the mrdp-video and mrdp-ctrl DataChannels and returns an
// SDP Offer envelope ready to send over HubBus.
func (p *MRDP3WebRTCPeer) CreateOffer() (mrdp.WebRTCSignalEnvelope, error) {
	if p.closed.Load() {
		return mrdp.WebRTCSignalEnvelope{}, errors.New("rdpd-webrtc: peer closed")
	}
	orderedFalse := false
	maxRetransmits := uint16(0)
	vdc, err := p.pc.CreateDataChannel(mrdp.WebRTCDataChannelVideo, &webrtc.DataChannelInit{
		Ordered:        &orderedFalse,
		MaxRetransmits: &maxRetransmits,
	})
	if err != nil {
		return mrdp.WebRTCSignalEnvelope{}, fmt.Errorf("rdpd-webrtc: create %s: %w", mrdp.WebRTCDataChannelVideo, err)
	}
	p.attachDataChannel(vdc)

	orderedTrue := true
	cdc, err := p.pc.CreateDataChannel(mrdp.WebRTCDataChannelCtrl, &webrtc.DataChannelInit{
		Ordered: &orderedTrue,
	})
	if err != nil {
		return mrdp.WebRTCSignalEnvelope{}, fmt.Errorf("rdpd-webrtc: create %s: %w", mrdp.WebRTCDataChannelCtrl, err)
	}
	p.attachDataChannel(cdc)

	offer, err := p.pc.CreateOffer(nil)
	if err != nil {
		return mrdp.WebRTCSignalEnvelope{}, fmt.Errorf("rdpd-webrtc: CreateOffer: %w", err)
	}
	if err := p.pc.SetLocalDescription(offer); err != nil {
		return mrdp.WebRTCSignalEnvelope{}, fmt.Errorf("rdpd-webrtc: SetLocalDescription: %w", err)
	}
	return mrdp.WebRTCSignalEnvelope{
		Kind:      mrdp.WebRTCSignalOffer,
		SessionID: p.cfg.SessionID,
		TicketID:  p.cfg.TicketID,
		SDP:       offer.SDP,
	}, nil
}

// AcceptOffer applies a remote SDP Offer and returns an SDP Answer envelope.
func (p *MRDP3WebRTCPeer) AcceptOffer(sdp string) (mrdp.WebRTCSignalEnvelope, error) {
	if p.closed.Load() {
		return mrdp.WebRTCSignalEnvelope{}, errors.New("rdpd-webrtc: peer closed")
	}
	if err := p.pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  sdp,
	}); err != nil {
		return mrdp.WebRTCSignalEnvelope{}, fmt.Errorf("rdpd-webrtc: SetRemoteDescription(offer): %w", err)
	}
	answer, err := p.pc.CreateAnswer(nil)
	if err != nil {
		return mrdp.WebRTCSignalEnvelope{}, fmt.Errorf("rdpd-webrtc: CreateAnswer: %w", err)
	}
	if err := p.pc.SetLocalDescription(answer); err != nil {
		return mrdp.WebRTCSignalEnvelope{}, fmt.Errorf("rdpd-webrtc: SetLocalDescription(answer): %w", err)
	}
	// Wait briefly for ICE host + STUN srflx candidate gathering so the HTTP
	// Answer SDP carries usable a=candidate lines in a single round-trip.
	gatherDone := webrtc.GatheringCompletePromise(p.pc)
	select {
	case <-gatherDone:
	case <-time.After(500 * time.Millisecond):
	}
	sdpOut := answer.SDP
	if ld := p.pc.LocalDescription(); ld != nil && ld.SDP != "" {
		sdpOut = ld.SDP
	}
	return mrdp.WebRTCSignalEnvelope{
		Kind:      mrdp.WebRTCSignalAnswer,
		SessionID: p.cfg.SessionID,
		TicketID:  p.cfg.TicketID,
		SDP:       sdpOut,
	}, nil
}

// AcceptAnswer applies a remote SDP Answer.
func (p *MRDP3WebRTCPeer) AcceptAnswer(sdp string) error {
	if p.closed.Load() {
		return errors.New("rdpd-webrtc: peer closed")
	}
	return p.pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeAnswer,
		SDP:  sdp,
	})
}

// AddICECandidate adds a remote ICE candidate delivered via HubBus.
func (p *MRDP3WebRTCPeer) AddICECandidate(env mrdp.WebRTCSignalEnvelope) error {
	if p.closed.Load() {
		return errors.New("rdpd-webrtc: peer closed")
	}
	if env.Candidate == "" {
		return nil
	}
	init := webrtc.ICECandidateInit{Candidate: env.Candidate}
	if env.SDPMid != "" {
		mid := env.SDPMid
		init.SDPMid = &mid
	}
	if env.SDPMLineIx != nil && *env.SDPMLineIx >= 0 {
		idx := uint16(*env.SDPMLineIx)
		init.SDPMLineIndex = &idx
	}
	return p.pc.AddICECandidate(init)
}

const (
	mrdp3MaxSCTPPacketBytes   = 64 * 1024
	mrdp3MaxVideoBufferedSize = 512 * 1024
)

// IsReady reports whether both mrdp-video and mrdp-ctrl DataChannels are open.
func (p *MRDP3WebRTCPeer) IsReady() bool {
	if p == nil || p.closed.Load() {
		return false
	}
	p.mu.RLock()
	vdc, cdc := p.videoDC, p.ctrlDC
	p.mu.RUnlock()
	return vdc != nil && vdc.ReadyState() == webrtc.DataChannelStateOpen &&
		cdc != nil && cdc.ReadyState() == webrtc.DataChannelStateOpen
}

// SendVideo transmits one MRDP/3 binary frame on the unordered mrdp-video channel.
func (p *MRDP3WebRTCPeer) SendVideo(frame []byte) error {
	if p == nil || p.closed.Load() {
		return errors.New("rdpd-webrtc: peer closed")
	}
	if len(frame) == 0 {
		return nil
	}
	if len(frame) > mrdp3MaxSCTPPacketBytes {
		return fmt.Errorf("rdpd-webrtc: video frame exceeds SCTP limit (%d > %d)", len(frame), mrdp3MaxSCTPPacketBytes)
	}
	p.mu.RLock()
	dc := p.videoDC
	p.mu.RUnlock()
	if dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen {
		return errors.New("rdpd-webrtc: video channel not open")
	}
	// Drop unordered P-frame chunks under severe SCTP queue buildup (>512KB)
	// to avoid multi-second bufferbloat on congested public cellular/WAN links.
	if dc.BufferedAmount() > mrdp3MaxVideoBufferedSize {
		return nil
	}
	return dc.Send(frame)
}

// SendCtrl transmits one MRDP/3 binary frame on the reliable mrdp-ctrl channel.
func (p *MRDP3WebRTCPeer) SendCtrl(frame []byte) error {
	if p == nil || p.closed.Load() {
		return errors.New("rdpd-webrtc: peer closed")
	}
	if len(frame) == 0 {
		return nil
	}
	if len(frame) > mrdp3MaxSCTPPacketBytes {
		return fmt.Errorf("rdpd-webrtc: ctrl frame exceeds SCTP limit (%d > %d)", len(frame), mrdp3MaxSCTPPacketBytes)
	}
	p.mu.RLock()
	dc := p.ctrlDC
	p.mu.RUnlock()
	if dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen {
		return errors.New("rdpd-webrtc: ctrl channel not open")
	}
	return dc.Send(frame)
}

// Close terminates the PeerConnection and both DataChannels.
func (p *MRDP3WebRTCPeer) Close() error {
	if p == nil || p.closed.Swap(true) {
		return nil
	}
	err := p.pc.Close()
	p.mu.Lock()
	p.videoDC = nil
	p.ctrlDC = nil
	p.mu.Unlock()
	return err
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func uint16PtrToIntPtr(p *uint16) *int {
	if p == nil {
		return nil
	}
	v := int(*p)
	return &v
}
