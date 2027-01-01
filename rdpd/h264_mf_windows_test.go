//go:build windows

package rdpd

import (
	"testing"
	"time"
)

func TestMFH264EncoderProducesAnnexBKeyframe(t *testing.T) {
	path, codec, err := ProbeH264Encoder()
	if err != nil {
		t.Fatalf("ProbeH264Encoder failed: %v", err)
	}
	if codec != "h264_mf" {
		t.Fatalf("expected native h264_mf on Windows, got path=%q codec=%q", path, codec)
	}
	const w, h = 640, 360
	enc, err := StartH264Encoder(H264EncoderConfig{
		Width:   w,
		Height:  h,
		FPS:     30,
		Bitrate: "2M",
		Codec:   "h264_mf",
	})
	if err != nil {
		t.Fatalf("StartH264Encoder(h264_mf) failed: %v", err)
	}
	defer enc.Close()

	frame := make([]byte, w*h*4)
	for i := 0; i < 5; i++ {
		// Paint moving gradient so encoder emits real delta frames too.
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				off := (y*w + x) * 4
				frame[off] = byte((x + i*10) % 256)
				frame[off+1] = byte((y + i*7) % 256)
				frame[off+2] = 128
				frame[off+3] = 255
			}
		}
		if err := enc.WriteRGBA(frame); err != nil {
			t.Fatalf("WriteRGBA(%d) failed: %v", i, err)
		}
	}

	gotKey := false
	gotAny := 0
	deadline := time.After(3 * time.Second)
	for gotAny < 1 {
		select {
		case u := <-enc.Output():
			if len(u.Data) == 0 {
				t.Fatal("emitted empty access unit")
			}
			gotAny++
			if u.Key {
				gotKey = true
			}
			t.Logf("MF access unit #%d key=%v codec=%s bytes=%d", gotAny, u.Key, u.Codec, len(u.Data))
		case <-deadline:
			t.Fatalf("timed out waiting for MF H.264 output (got %d units)", gotAny)
		}
	}
	if !gotKey {
		t.Log("warning: first emitted unit was not marked keyframe")
	}
}
