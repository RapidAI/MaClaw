package rdpd

import (
	"encoding/binary"
	"encoding/json"
	"testing"
)

func TestEncodeH264EnvelopeMatchesDesktopPlayerFormat(t *testing.T) {
	payload := []byte{0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84}
	hdr := H264FrameHeader{
		Key:   true,
		Codec: "avc1.42E029",
		TS:    123456789,
		Seq:   7,
	}
	env, err := EncodeH264Envelope(hdr, payload)
	if err != nil {
		t.Fatalf("EncodeH264Envelope: %v", err)
	}
	hl := binary.BigEndian.Uint32(env[0:4])
	pl := binary.BigEndian.Uint32(env[4:8])
	if int(pl) != len(payload) {
		t.Fatalf("payload len mismatch: got %d want %d", pl, len(payload))
	}
	var got H264FrameHeader
	if err := json.Unmarshal(env[8:8+hl], &got); err != nil {
		t.Fatalf("unmarshal header: %v", err)
	}
	if !got.Key || got.Codec != hdr.Codec || got.Seq != hdr.Seq || got.TS != hdr.TS {
		t.Fatalf("header mismatch: got %+v want %+v", got, hdr)
	}
}

func TestH264StreamAssemblerPrependsSPSPPSOnKeyframe(t *testing.T) {
	a := NewH264StreamAssembler()
	sps := []byte{0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0xE0, 0x29, 0xAA}
	pps := []byte{0x00, 0x00, 0x00, 0x01, 0x68, 0xCE, 0x3C, 0x80}
	idr := []byte{0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84}
	// Trailing sentinel start code triggers flush of previous IDR unit.
	pframe := []byte{0x00, 0x00, 0x00, 0x01, 0x41, 0x9A}

	var stream []byte
	stream = append(stream, sps...)
	stream = append(stream, pps...)
	stream = append(stream, idr...)
	stream = append(stream, pframe...)

	units := a.Push(stream)
	if len(units) != 1 {
		t.Fatalf("expected 1 completed access unit, got %d", len(units))
	}
	if !units[0].Key {
		t.Fatalf("expected keyframe=true")
	}
	if units[0].Codec != "avc1.42E029" {
		t.Fatalf("unexpected codec: %q", units[0].Codec)
	}
	if len(units[0].Data) != len(sps)+len(pps)+len(idr) {
		t.Fatalf("expected SPS+PPS+IDR length %d, got %d", len(sps)+len(pps)+len(idr), len(units[0].Data))
	}
}
