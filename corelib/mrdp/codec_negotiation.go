package mrdp

import "strings"

// CodecPreference describes a negotiated video codec + chroma format.
type CodecPreference struct {
	CodecID   byte
	Name      string
	WebCodec  string
	TrueColor bool // 4:4:4 chroma preserved
	Hardware  bool
}

// NegotiateMRDP3Codec picks the optimal mutually-supported codec following:
// AV1 HW -> HEVC HW -> H.264 High 4:4:4 (if requested) -> H.264 High HW -> H.264 High SW.
// If clientIsRDP is true, software H.264 is forced to prevent black WebView2 frames.
func NegotiateMRDP3Codec(clientCodecs []string, hostCodecs []string, preferTrueColor bool, clientIsRDP bool) CodecPreference {
	if clientIsRDP {
		return CodecPreference{
			CodecID:  MRDP3CodecH264,
			Name:     "h264",
			WebCodec: "avc1.64002A",
			Hardware: false,
		}
	}
	has := func(list []string, target string) bool {
		t := strings.ToLower(strings.TrimSpace(target))
		for _, item := range list {
			if strings.ToLower(strings.TrimSpace(item)) == t {
				return true
			}
		}
		return false
	}

	if preferTrueColor && has(clientCodecs, "h264_444") && has(hostCodecs, "h264_444") {
		return CodecPreference{CodecID: MRDP3CodecH264444, Name: "h264_444", WebCodec: "avc1.F4002A", TrueColor: true, Hardware: true}
	}
	if has(clientCodecs, "av1") && has(hostCodecs, "av1") {
		return CodecPreference{CodecID: MRDP3CodecAV1, Name: "av1", WebCodec: "av01.0.08M.08", Hardware: true}
	}
	if has(clientCodecs, "hevc") && has(hostCodecs, "hevc") {
		return CodecPreference{CodecID: MRDP3CodecHEVC, Name: "hevc", WebCodec: "hvc1.1.6.L123.B0", Hardware: true}
	}
	if has(clientCodecs, "h264_hw") && has(hostCodecs, "h264_hw") {
		return CodecPreference{CodecID: MRDP3CodecH264, Name: "h264", WebCodec: "avc1.64002A", Hardware: true}
	}
	return CodecPreference{CodecID: MRDP3CodecH264, Name: "h264", WebCodec: "avc1.64002A", Hardware: false}
}
