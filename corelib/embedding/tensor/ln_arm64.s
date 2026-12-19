//go:build arm64

#include "textflag.h"

// func lnAffineNEON(dst, src, w, b *float32, n16 int, mean, invStd float32)
//
// dst[i] = (src[i]-mean)*invStd*w[i] + b[i] for n16*16 elements.
// Matches the Go arm64 scalar sequence (FSUBS, FMULS, FMADDS): the final
// "b + t*w" is one FMLA with b as the addend, i.e. single rounding.
// Frame: dst+0, src+8, w+16, b+24, n16+32, mean+40, invStd+44 -> $0-48
TEXT ·lnAffineNEON(SB), NOSPLIT, $0-48
	MOVD  dst+0(FP), R0
	MOVD  src+8(FP), R1
	MOVD  w+16(FP), R2
	MOVD  b+24(FP), R3
	MOVD  n16+32(FP), R4
	FMOVS mean+40(FP), F16
	WORD  $0x4E040610
	FMOVS invStd+44(FP), F17
	WORD  $0x4E040631
	CBZ   R4, la_done
la_loop:
	VLD1.P 64(R1), [V0.S4, V1.S4, V2.S4, V3.S4]
	VLD1.P 64(R2), [V4.S4, V5.S4, V6.S4, V7.S4]
	VLD1.P 64(R3), [V8.S4, V9.S4, V10.S4, V11.S4]
	WORD  $0x4EB0D400
	WORD  $0x4EB0D421
	WORD  $0x4EB0D442
	WORD  $0x4EB0D463
	WORD  $0x6E31DC00
	WORD  $0x6E31DC21
	WORD  $0x6E31DC42
	WORD  $0x6E31DC63
	WORD  $0x4E24CC08
	WORD  $0x4E25CC29
	WORD  $0x4E26CC4A
	WORD  $0x4E27CC6B
	VST1  [V8.S4, V9.S4, V10.S4, V11.S4], (R0)
	ADD   $64, R0, R0
	SUB   $1, R4, R4
	CBNZ  R4, la_loop
la_done:
	RET
