package mrdp

import "testing"

func TestNegotiateMRDP3CodecPriority(t *testing.T) {
	// AV1 wins over HEVC and H.264 when both ends support it.
	c := NegotiateMRDP3Codec([]string{"h264_hw", "hevc", "av1"}, []string{"h264_hw", "hevc", "av1"}, false, false)
	if c.CodecID != MRDP3CodecAV1 || c.Name != "av1" {
		t.Fatalf("expected AV1, got %+v", c)
	}
	// HEVC wins when AV1 is absent.
	c = NegotiateMRDP3Codec([]string{"h264_hw", "hevc"}, []string{"h264_hw", "hevc"}, false, false)
	if c.CodecID != MRDP3CodecHEVC || c.Name != "hevc" {
		t.Fatalf("expected HEVC, got %+v", c)
	}
	// TrueColor 4:4:4 wins when explicitly requested and supported by both ends.
	c = NegotiateMRDP3Codec([]string{"av1", "h264_444"}, []string{"av1", "h264_444"}, true, false)
	if c.CodecID != MRDP3CodecH264444 || !c.TrueColor {
		t.Fatalf("expected h264_444 true color, got %+v", c)
	}
	// RDP client always forces safe software H.264 decode path.
	c = NegotiateMRDP3Codec([]string{"av1", "hevc", "h264_hw"}, []string{"av1", "hevc", "h264_hw"}, true, true)
	if c.CodecID != MRDP3CodecH264 || c.Hardware {
		t.Fatalf("expected safe SW H.264 for RDP, got %+v", c)
	}
}
