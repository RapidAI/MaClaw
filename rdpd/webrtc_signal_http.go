package rdpd

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
	"github.com/pion/webrtc/v4"
)

const (
	maxMRDP3WebRTCSessions = 16
	maxMRDP3SignalSIDLen   = 128
	maxMRDP3SignalSDPLen   = 64 * 1024
	maxMRDP3SignalCandLen  = 4096
)

// handleMRDP3WebRTCSignal exposes the control-plane SDP/ICE signaling endpoint
// (POST /v1/mrdp3/webrtc/signal) using mrdp.WebRTCSignalEnvelope so HubBus
// (or a direct LAN controller) can establish dual DataChannels (mrdp-video /
// mrdp-ctrl) carrying raw MRDP/3 16-byte binary frames.
func (s *Server) handleMRDP3WebRTCSignal(w http.ResponseWriter, r *http.Request, auth func(*http.Request) bool) {
	if !auth(r) {
		writeJSON(w, http.StatusUnauthorized, mrdp.ErrorPayload{Code: mrdp.ErrUnauthorized})
		return
	}
	var env mrdp.WebRTCSignalEnvelope
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&env); err != nil {
		writeJSON(w, http.StatusBadRequest, mrdp.ErrorPayload{Code: mrdp.ErrPreconditionFailed, Detail: err.Error()})
		return
	}
	sid := strings.TrimSpace(env.SessionID)
	if sid == "" || len(sid) > maxMRDP3SignalSIDLen {
		writeJSON(w, http.StatusBadRequest, mrdp.ErrorPayload{Code: mrdp.ErrPreconditionFailed, Detail: "invalid session_id"})
		return
	}

	switch env.Kind {
	case mrdp.WebRTCSignalOffer:
		if strings.TrimSpace(env.SDP) == "" || len(env.SDP) > maxMRDP3SignalSDPLen {
			writeJSON(w, http.StatusBadRequest, mrdp.ErrorPayload{Code: mrdp.ErrPreconditionFailed, Detail: "invalid sdp for offer"})
			return
		}
		s.mu.Lock()
		_, exists := s.webrtcPeers[sid]
		full := !exists && len(s.webrtcPeers) >= maxMRDP3WebRTCSessions
		s.mu.Unlock()
		if full {
			writeJSON(w, http.StatusTooManyRequests, mrdp.ErrorPayload{Code: "ERR_TOO_MANY_SESSIONS", Detail: "webrtc session limit reached"})
			return
		}
		var peer *MRDP3WebRTCPeer
		var err error
		peer, err = NewMRDP3WebRTCPeer(WebRTCPeerConfig{
			SessionID: sid,
			TicketID:  env.TicketID,
			ICEServers: []webrtc.ICEServer{
				{URLs: []string{"stun:stun.miwifi.com:3478", "stun:stun.cloudflare.com:3478", "stun:stun.l.google.com:19302"}},
			},
			OnCtrlFrame: func(raw []byte) {
				s.mu.Lock()
				b := s.mrdp3Sessions[sid]
				s.mu.Unlock()
				if b != nil && b.onCtrl != nil {
					b.onCtrl(raw)
				}
			},
			OnState: func(st webrtc.PeerConnectionState) {
				s.mu.Lock()
				b := s.mrdp3Sessions[sid]
				s.mu.Unlock()
				switch st {
				case webrtc.PeerConnectionStateConnected:
					if b != nil && b.attachPeer != nil {
						b.attachPeer(peer)
					}
				case webrtc.PeerConnectionStateDisconnected, webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
					if b != nil && b.attachPeer != nil {
						b.attachPeer(nil)
					}
					if st == webrtc.PeerConnectionStateFailed || st == webrtc.PeerConnectionStateClosed {
						s.removeWebRTCPeerIfMatch(sid, peer)
					}
				}
			},
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, mrdp.ErrorPayload{Code: "ERR_INTERNAL", Detail: err.Error()})
			return
		}
		ans, err := peer.AcceptOffer(env.SDP)
		if err != nil {
			_ = peer.Close()
			writeJSON(w, http.StatusBadRequest, mrdp.ErrorPayload{Code: mrdp.ErrPreconditionFailed, Detail: err.Error()})
			return
		}
		s.mu.Lock()
		if s.webrtcPeers == nil {
			s.webrtcPeers = map[string]*MRDP3WebRTCPeer{}
		}
		old := s.webrtcPeers[sid]
		s.webrtcPeers[sid] = peer
		s.mu.Unlock()
		if old != nil {
			_ = old.Close()
		}
		writeJSON(w, http.StatusOK, ans)

	case mrdp.WebRTCSignalCandidate:
		if len(env.Candidate) > maxMRDP3SignalCandLen {
			writeJSON(w, http.StatusBadRequest, mrdp.ErrorPayload{Code: mrdp.ErrPreconditionFailed, Detail: "candidate too large"})
			return
		}
		s.mu.Lock()
		peer := s.webrtcPeers[sid]
		s.mu.Unlock()
		if peer == nil {
			writeJSON(w, http.StatusNotFound, mrdp.ErrorPayload{Code: "ERR_SESSION_NOT_FOUND", Detail: "webrtc session not found"})
			return
		}
		if err := peer.AddICECandidate(env); err != nil {
			writeJSON(w, http.StatusBadRequest, mrdp.ErrorPayload{Code: mrdp.ErrPreconditionFailed, Detail: err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "session_id": sid})

	default:
		writeJSON(w, http.StatusBadRequest, mrdp.ErrorPayload{Code: mrdp.ErrPreconditionFailed, Detail: "unsupported signal kind"})
	}
}

func (s *Server) handleMRDP3WebRTCSessionDelete(w http.ResponseWriter, r *http.Request, auth func(*http.Request) bool) {
	if !auth(r) {
		writeJSON(w, http.StatusUnauthorized, mrdp.ErrorPayload{Code: mrdp.ErrUnauthorized})
		return
	}
	sid := strings.TrimSpace(r.URL.Query().Get("session_id"))
	if sid == "" {
		writeJSON(w, http.StatusBadRequest, mrdp.ErrorPayload{Code: mrdp.ErrPreconditionFailed, Detail: "session_id is required"})
		return
	}
	s.removeWebRTCPeer(sid)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "session_id": sid})
}

func (s *Server) removeWebRTCPeer(sessionID string) {
	s.mu.Lock()
	peer := s.webrtcPeers[sessionID]
	delete(s.webrtcPeers, sessionID)
	s.mu.Unlock()
	if peer != nil {
		_ = peer.Close()
	}
}

func (s *Server) removeWebRTCPeerIfMatch(sessionID string, expected *MRDP3WebRTCPeer) {
	if expected == nil {
		return
	}
	s.mu.Lock()
	if s.webrtcPeers[sessionID] != expected {
		s.mu.Unlock()
		return
	}
	delete(s.webrtcPeers, sessionID)
	s.mu.Unlock()
	_ = expected.Close()
}
