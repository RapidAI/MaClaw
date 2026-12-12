//go:build amd64

package kokoro

import "golang.org/x/sys/cpu"

func cpuSupportsKokoroSIMD() bool {
	return cpu.X86.HasAVX2
}

func cpuSupportsKokoroFMA() bool {
	return cpu.X86.HasAVX2 && cpu.X86.HasFMA
}

// cpuSupportsKokoroAVX512VL is the 256-bit EVEX gate (extra YMM16–YMM31).
// It is not a 512-bit ZMM gate: those ops run at half rate on Zen 4.
func cpuSupportsKokoroAVX512VL() bool {
	return cpu.X86.HasAVX512F && cpu.X86.HasAVX512VL
}

// cpuSupportsKokoroVNNI256 is EVEX 256-bit VPDPBUSD. This Zen 4 part has
// AVX-512 VNNI and not the separate VEX AVX-VNNI bit. 256-bit EVEX stays
// at full rate; a 512-bit VNNI op is double-pumped and no faster.
func cpuSupportsKokoroVNNI256() bool {
	return cpu.X86.HasAVX512F && cpu.X86.HasAVX512VL && cpu.X86.HasAVX512VNNI
}

// A 16-wide ZMM port of dotStridedFMA4x2, and an 8-channel ZMM variant,
// were measured on Zen 4 (Ryzen 7 8745HS). Both lost to the AVX2 kernel:
// Zen 4 double-pumps 512-bit ops. The 4-position kernel keeps 256-bit
// ops and only uses the extra YMM16-YMM31 registers.
