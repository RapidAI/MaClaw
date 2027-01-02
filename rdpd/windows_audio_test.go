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

func TestWindowsAudioBackendSubscribeOpus(t *testing.T) {
	var _ OpusSubscriber = (*WindowsAudioBackend)(nil)
	var b WindowsAudioBackend
	if b.hasOpusSubscribers() {
		t.Fatalf("expected no subscribers initially")
	}
	ch1, unsub1 := b.SubscribeOpus()
	ch2, unsub2 := b.SubscribeOpus()
	defer unsub2()
	if !b.hasOpusSubscribers() {
		t.Fatalf("expected subscribers to be active")
	}

	b.publishOpus([]byte{0x03, 0x07})
	if len(<-ch1) != 2 || len(<-ch2) != 2 {
		t.Fatalf("expected fan-out packet on both subscribers")
	}

	// Double unsubscribe must be safe and close the channel.
	unsub1()
	unsub1()
	if _, ok := <-ch1; ok {
		t.Fatalf("expected ch1 to be closed after unsubscribe")
	}

	// Full subscriber channel must never block publishOpus.
	for i := 0; i < 40; i++ {
		b.publishOpus([]byte{0x03, 0x07})
	}
	unsub2()
	if b.hasOpusSubscribers() {
		t.Fatalf("expected no subscribers after all unsubscribed")
	}
}
