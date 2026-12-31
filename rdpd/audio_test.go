package rdpd

import (
	"encoding/binary"
	"testing"
)

func TestEncodeWAVPCM16(t *testing.T) {
	pcm := make([]byte, 320) // 10ms @ 16kHz mono s16le
	wav := EncodeWAVPCM16(pcm, 16000, 1)
	if len(wav) != 44+len(pcm) {
		t.Fatalf("unexpected wav length: got %d want %d", len(wav), 44+len(pcm))
	}
	if string(wav[0:4]) != "RIFF" || string(wav[8:12]) != "WAVE" || string(wav[36:40]) != "data" {
		t.Fatalf("invalid RIFF/WAVE header")
	}
	if sr := binary.LittleEndian.Uint32(wav[24:28]); sr != 16000 {
		t.Fatalf("unexpected sample rate: %d", sr)
	}
	if ch := binary.LittleEndian.Uint16(wav[22:24]); ch != 1 {
		t.Fatalf("unexpected channels: %d", ch)
	}
	if dl := binary.LittleEndian.Uint32(wav[40:44]); dl != uint32(len(pcm)) {
		t.Fatalf("unexpected data length: %d", dl)
	}
}
