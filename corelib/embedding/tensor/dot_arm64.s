//go:build arm64

#include "textflag.h"

// ARM64 NEON encodings:
// FMLA  Vd.4S, Vn.4S, Vm.4S = 0x4E20CC00 | Rm<<16 | Rn<<5 | Rd
// FADDP Vd.4S, Vn.4S, Vm.4S = 0x6E20D400 | Rm<<16 | Rn<<5 | Rd
// FADDP Sd, Vn.2S           = 0x7E30D800 | Rn<<5 | Rd

// func dotF32NEON(a *float32, b *float32, n int) float32
//
// Sum a[i]*b[i] with four independent 4-lane FMLA chains over 16-float
// chunks, then a scalar tail for n%16. Frame: a+0, b+8, n+16, ret+24 → $0-28
TEXT ·dotF32NEON(SB), NOSPLIT, $0-28
	MOVD  a+0(FP), R0
	MOVD  b+8(FP), R1
	MOVD  n+16(FP), R2
	VEOR  V0.B16, V0.B16, V0.B16
	VEOR  V1.B16, V1.B16, V1.B16
	VEOR  V2.B16, V2.B16, V2.B16
	VEOR  V3.B16, V3.B16, V3.B16
	FMOVS ZR, F8                  // scalar tail sum

	LSR   $4, R2, R3
	CBZ   R3, dotf_hsum

dotf_loop:
	VLD1.P 16(R0), [V4.S4]
	VLD1.P 16(R1), [V5.S4]
	WORD  $0x4E25CC80            // FMLA V0.4S, V4.4S, V5.4S
	VLD1.P 16(R0), [V4.S4]
	VLD1.P 16(R1), [V5.S4]
	WORD  $0x4E25CC81            // FMLA V1
	VLD1.P 16(R0), [V4.S4]
	VLD1.P 16(R1), [V5.S4]
	WORD  $0x4E25CC82            // FMLA V2
	VLD1.P 16(R0), [V4.S4]
	VLD1.P 16(R1), [V5.S4]
	WORD  $0x4E25CC83            // FMLA V3
	SUB   $1, R3, R3
	CBNZ  R3, dotf_loop

dotf_hsum:
	WORD  $0x6E20D400            // FADDP V0.4S, V0.4S, V0.4S
	WORD  $0x7E30D800            // FADDP S0, V0.2S
	WORD  $0x6E21D421            // FADDP V1
	WORD  $0x7E30D821            // FADDP S1, V1.2S
	FADDS F1, F0, F0
	WORD  $0x6E22D442            // FADDP V2
	WORD  $0x7E30D842            // FADDP S2, V2.2S
	FADDS F2, F0, F0
	WORD  $0x6E23D463            // FADDP V3
	WORD  $0x7E30D863            // FADDP S3, V3.2S
	FADDS F3, F0, F0

	AND   $15, R2, R3
	CBZ   R3, dotf_tail_done
dotf_tail:
	FMOVS (R0), F4
	FMOVS (R1), F5
	FMULS F4, F5, F4
	FADDS F4, F8, F8
	ADD   $4, R0, R0
	ADD   $4, R1, R1
	SUB   $1, R3, R3
	CBNZ  R3, dotf_tail
dotf_tail_done:
	FADDS F8, F0, F0
	FMOVS F0, ret+24(FP)
	RET
