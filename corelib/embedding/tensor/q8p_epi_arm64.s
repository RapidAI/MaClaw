//go:build arm64

#include "textflag.h"

// FADD  Vd.4S, Vn.4S, Vm.4S  = 0x4E20D400 | Rm<<16 | Rn<<5 | Rd
// FCMGT Vd.4S, Vn.4S, Vm.4S  = 0x6EA0E400 | Rm<<16 | Rn<<5 | Rd
// FMAX would map -0 to +0 on arm64, so ReLU is v & ~(0 > v) (FCMGT + BIC):
// bit-exact NaN passthrough and -0 preserved, matching Go's "if v < 0 { v = 0 }".

// func q8pEpi32NEON(dst, src, bias *float32, mode int)
// 32-float tile epilogue (2 x 16 floats): mode bit0 = relu, bit1 = accum
// (dst+src), bias always present. Same arithmetic order as q8pWrite32's Go
// reference: (dst+src)+bias, then relu.
TEXT ·q8pEpi32NEON(SB), NOSPLIT, $0-32
	MOVD dst+0(FP), R0
	MOVD src+8(FP), R1
	MOVD bias+16(FP), R2
	MOVD mode+24(FP), R3
	VEOR V16.B16, V16.B16, V16.B16
	MOVD $2, R6
epi_neon_loop:
	VLD1 (R1), [V0.S4, V1.S4, V2.S4, V3.S4]
	VLD1 (R2), [V4.S4, V5.S4, V6.S4, V7.S4]
	AND $2, R3, R4
	CBZ R4, epi_neon_noacc
	VLD1 (R0), [V8.S4, V9.S4, V10.S4, V11.S4]
	WORD $0x4E28D400 // FADD V0.4S, V0.4S, V8.4S   (src + dst)
	WORD $0x4E29D421 // FADD V1.4S, V1.4S, V9.4S
	WORD $0x4E2AD442 // FADD V2.4S, V2.4S, V10.4S
	WORD $0x4E2BD463 // FADD V3.4S, V3.4S, V11.4S
epi_neon_noacc:
	WORD $0x4E24D400 // FADD V0.4S, V0.4S, V4.4S   (+ bias)
	WORD $0x4E25D421 // FADD V1.4S, V1.4S, V5.4S
	WORD $0x4E26D442 // FADD V2.4S, V2.4S, V6.4S
	WORD $0x4E27D463 // FADD V3.4S, V3.4S, V7.4S
	AND $1, R3, R4
	CBZ R4, epi_neon_norel
	WORD $0x6EA0E614 // FCMGT V20.4S, V16.4S, V0.4S (0 > v)
	WORD $0x6EA1E615 // FCMGT V21.4S, V16.4S, V1.4S
	WORD $0x6EA2E616 // FCMGT V22.4S, V16.4S, V2.4S
	WORD $0x6EA3E617 // FCMGT V23.4S, V16.4S, V3.4S
	WORD $0x4E741C00 // BIC V0.16B, V0.16B, V20.16B
	WORD $0x4E751C21 // BIC V1.16B, V1.16B, V21.16B
	WORD $0x4E761C42 // BIC V2.16B, V2.16B, V22.16B
	WORD $0x4E771C63 // BIC V3.16B, V3.16B, V23.16B
epi_neon_norel:
	VST1 [V0.S4, V1.S4, V2.S4, V3.S4], (R0)
	ADD $64, R0, R0
	ADD $64, R1, R1
	ADD $64, R2, R2
	SUB $1, R6, R6
	CBNZ R6, epi_neon_loop
	RET
