package mrdp

// WebRTC DataChannel signaling message payloads carried over HubBus control plane
// (TopicRemoteControl). Data plane uses two isolated SCTP DataChannels reusing
// MRDP/3 16-byte binary frames with zero protocol translation:
//   - "mrdp-video": ordered=false, maxRetransmits=0 (12 KiB VideoChunk MTU)
//   - "mrdp-ctrl":  ordered=true (InputBatch, FrameAck, CursorShape, PolishRect, ControlJSON)
const (
	WebRTCDataChannelVideo = "mrdp-video"
	WebRTCDataChannelCtrl  = "mrdp-ctrl"

	WebRTCSignalOffer     = "webrtc_offer"
	WebRTCSignalAnswer    = "webrtc_answer"
	WebRTCSignalCandidate = "webrtc_ice_candidate"
)

// WebRTCSignalEnvelope carries SDP Offer/Answer or ICE candidates over HubBus.
type WebRTCSignalEnvelope struct {
	Kind       string `json:"kind"` // webrtc_offer | webrtc_answer | webrtc_ice_candidate
	SessionID  string `json:"session_id"`
	TicketID   string `json:"ticket_id,omitempty"`
	SDP        string `json:"sdp,omitempty"`
	Candidate  string `json:"candidate,omitempty"`
	SDPMid     string `json:"sdp_mid,omitempty"`
	SDPMLineIx *int   `json:"sdp_mline_index,omitempty"`
}

// OpusFrameSamples20ms is the standard 48 kHz Opus 20 ms frame sample count.
const (
	OpusSampleRateHz     = 48000
	OpusFrameDurationMS  = 20
	OpusFrameSamples20ms = (OpusSampleRateHz * OpusFrameDurationMS) / 1000 // 960
)

// EncodeMRDP3AudioOpus wraps one 20 ms Opus packet into an MRDP/3 binary frame.
func EncodeMRDP3AudioOpus(seq, tsMS uint32, opusPacket []byte) []byte {
	return EncodeMRDP3Frame(MRDP3MsgAudioOpus, MRDP3FlagUrgent, MRDP3CodecNone, seq, tsMS, opusPacket)
}
