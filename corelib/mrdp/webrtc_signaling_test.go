package mrdp

import (
	"bytes"
	"testing"
)

func TestOpus20msFrameEncoding(t *testing.T) {
	if OpusFrameSamples20ms != 960 {
		t.Fatalf("expected 960 samples for 20ms@48kHz, got %d", OpusFrameSamples20ms)
	}
	pkt := []byte{0xFC, 0x01, 0x02, 0x03}
	raw := EncodeMRDP3AudioOpus(12, 240, pkt)
	h, payload, err := DecodeMRDP3Frame(raw)
	if err != nil {
		t.Fatalf("DecodeMRDP3Frame: %v", err)
	}
	if h.MsgType != MRDP3MsgAudioOpus || h.Seq != 12 || h.Aux != 240 || !bytes.Equal(payload, pkt) {
		t.Fatalf("unexpected opus frame: %+v payload=%x", h, payload)
	}
}
