package rdpd

import (
	"bytes"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

func TestMRDP3WebRTCPeerDualDataChannels(t *testing.T) {
	videoGot := make(chan []byte, 1)
	ctrlGot := make(chan []byte, 1)
	var host, client *MRDP3WebRTCPeer
	var err error

	host, err = NewMRDP3WebRTCPeer(WebRTCPeerConfig{
		SessionID: "sess-1",
		OnCtrlFrame: func(raw []byte) {
			cp := append([]byte(nil), raw...)
			select {
			case ctrlGot <- cp:
			default:
			}
		},
		OnCandidate: func(env mrdp.WebRTCSignalEnvelope) {
			if client != nil {
				_ = client.AddICECandidate(env)
			}
		},
	})
	if err != nil {
		t.Fatalf("NewMRDP3WebRTCPeer(host): %v", err)
	}
	defer host.Close()

	client, err = NewMRDP3WebRTCPeer(WebRTCPeerConfig{
		SessionID: "sess-1",
		OnVideo: func(raw []byte) {
			cp := append([]byte(nil), raw...)
			select {
			case videoGot <- cp:
			default:
			}
		},
		OnCandidate: func(env mrdp.WebRTCSignalEnvelope) {
			if host != nil {
				_ = host.AddICECandidate(env)
			}
		},
	})
	if err != nil {
		t.Fatalf("NewMRDP3WebRTCPeer(client): %v", err)
	}
	defer client.Close()

	offer, err := host.CreateOffer()
	if err != nil {
		t.Fatalf("CreateOffer: %v", err)
	}
	answer, err := client.AcceptOffer(offer.SDP)
	if err != nil {
		t.Fatalf("AcceptOffer: %v", err)
	}
	if err := host.AcceptAnswer(answer.SDP); err != nil {
		t.Fatalf("AcceptAnswer: %v", err)
	}

	videoPayload := mrdp.EncodeMRDP3Frame(mrdp.MRDP3MsgVideoChunk, mrdp.MRDP3FlagKeyframe, mrdp.MRDP3CodecH264, 1, 100, []byte{0, 0, 0, 1, 0x65, 0x88})
	ctrlPayload := mrdp.EncodeMRDP3FrameAck(1, 100)

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if host.SendVideo(videoPayload) == nil && client.SendCtrl(ctrlPayload) == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	select {
	case got := <-videoGot:
		if !bytes.Equal(got, videoPayload) {
			t.Fatalf("video payload mismatch: got %x want %x", got, videoPayload)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for mrdp-video frame")
	}

	select {
	case got := <-ctrlGot:
		if !bytes.Equal(got, ctrlPayload) {
			t.Fatalf("ctrl payload mismatch: got %x want %x", got, ctrlPayload)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for mrdp-ctrl frame")
	}
}
