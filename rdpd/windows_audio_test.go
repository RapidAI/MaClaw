//go:build windows

package rdpd

import (
	"encoding/binary"
	"math"
	"testing"
)

func TestAppendConvertedPCM16(t *testing.T) {
	// Test IEEE float32 conversion with clamping.
	src := make([]byte, 12)
	binary.LittleEndian.PutUint32(src[0:4], math.Float32bits(0.5))
	binary.LittleEndian.PutUint32(src[4:8], math.Float32bits(2.0))  // clamps to +32767
	binary.LittleEndian.PutUint32(src[8:12], math.Float32bits(-2.0)) // clamps to -32767

	got := appendConvertedPCM16(nil, src, true, 32)
	if len(got) != 6 {
		t.Fatalf("expected 6 bytes, got %d", len(got))
	}
	s0 := int16(binary.LittleEndian.Uint16(got[0:2]))
	s1 := int16(binary.LittleEndian.Uint16(got[2:4]))
	s2 := int16(binary.LittleEndian.Uint16(got[4:6]))
	if s0 < 16380 || s0 > 16390 {
		t.Fatalf("unexpected 0.5 sample: %d", s0)
	}
	if s1 != 32767 || s2 != -32767 {
		t.Fatalf("unexpected clamp samples: %d %d", s1, s2)
	}

	// Test int16 passthrough.
	pcm := []byte{0x01, 0x02, 0x03, 0x04}
	pass := appendConvertedPCM16(nil, pcm, false, 16)
	if string(pass) != string(pcm) {
		t.Fatalf("expected exact int16 passthrough, got %x", pass)
	}
}
