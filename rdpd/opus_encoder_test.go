package rdpd

import (
	"math"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

func TestMRDP3OpusEncoder20msFrame(t *testing.T) {
	enc, err := NewMRDP3OpusEncoder(48000, 2, 64_000)
	if err != nil {
		t.Fatalf("NewMRDP3OpusEncoder: %v", err)
	}
	if got := enc.FrameSamples(); got != 960 {
		t.Fatalf("FrameSamples=%d, want 960", got)
	}
	pcm := make([]int16, 960*2)
	for i := 0; i < 960; i++ {
		s := int16(math.Sin(2*math.Pi*440*float64(i)/48000.0) * 16000)
		pcm[i*2] = s
		pcm[i*2+1] = s
	}
	frame, raw, err := enc.EncodePCM16Frame(pcm, 7, 140)
	if err != nil {
		t.Fatalf("EncodePCM16Frame: %v", err)
	}
	if len(raw) == 0 || len(raw) >= len(pcm)*2 {
		t.Fatalf("unexpected opus packet size: %d bytes (raw pcm=%d bytes)", len(raw), len(pcm)*2)
	}
	h, payload, err := mrdp.DecodeMRDP3Frame(frame)
	if err != nil {
		t.Fatalf("DecodeMRDP3Frame: %v", err)
	}
	if h.MsgType != mrdp.MRDP3MsgAudioOpus || h.Seq != 7 || h.Aux != 140 {
		t.Fatalf("unexpected header: %+v", h)
	}
	if len(payload) != len(raw) {
		t.Fatalf("payload len mismatch: got %d want %d", len(payload), len(raw))
	}
	t.Logf("20ms 48kHz stereo PCM (%dB) -> Opus (%dB, %.1fx compression)", len(pcm)*2, len(raw), float64(len(pcm)*2)/float64(len(raw)))

	// Verify short frame rejection and online bitrate/reset controls.
	if _, _, err := enc.EncodePCM16Frame(pcm[:100], 8, 160); err == nil {
		t.Fatalf("expected error on short PCM frame")
	}
	if err := enc.SetBitrate(32_000); err != nil {
		t.Fatalf("SetBitrate: %v", err)
	}
	if err := enc.Reset(); err != nil {
		t.Fatalf("Reset: %v", err)
	}
}
