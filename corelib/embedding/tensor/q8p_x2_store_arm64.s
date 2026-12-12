//go:build arm64

#include "textflag.h"

// ZIP1/ZIP2 Vd.2D, Vn.2D, Vm.2D. Encoding 0x4ec03800 / 0x4ec07800 | Rm<<16 | Rn<<5 | Rd.

// func q8pStoreX2(out, buf *float32)
//
// buf holds two 64-float SMMLA halves. Each 32-float block (h, r) is eight
// groups of (r0c0, r0c1, r1c0, r1c1). ZIP1/ZIP2 on .2D pull those apart into
// 16 contiguous floats for row 2r and row 2r+1, at column 16*h.
// out index (2r)*32 + 16*h is byte offset 256*r + 64*h; the next row is +128.
TEXT ·q8pStoreX2(SB), NOSPLIT, $0-16
	MOVD out+0(FP), R0
	MOVD buf+8(FP), R1
	MOVD $0, R2
q8px2_h:
	MOVD $0, R3
q8px2_r:
	MOVD R2, R4
	LSL  $6, R4, R4 // h*64 floats
	MOVD R3, R5
	LSL  $5, R5, R5 // r*32 floats
	ADD  R4, R5, R5
	LSL  $2, R5, R5 // bytes
	ADD  R1, R5, R6

	VLD1.P 64(R6), [V0.S4, V1.S4, V2.S4, V3.S4]
	VLD1.P 64(R6), [V4.S4, V5.S4, V6.S4, V7.S4]

	WORD $0x4ec13810 // ZIP1 V16.2D, V0.2D, V1.2D
	WORD $0x4ec33851 // ZIP1 V17.2D, V2.2D, V3.2D
	WORD $0x4ec53892 // ZIP1 V18.2D, V4.2D, V5.2D
	WORD $0x4ec738d3 // ZIP1 V19.2D, V6.2D, V7.2D
	WORD $0x4ec17814 // ZIP2 V20.2D, V0.2D, V1.2D
	WORD $0x4ec37855 // ZIP2 V21.2D, V2.2D, V3.2D
	WORD $0x4ec57896 // ZIP2 V22.2D, V4.2D, V5.2D
	WORD $0x4ec778d7 // ZIP2 V23.2D, V6.2D, V7.2D

	MOVD R3, R4
	LSL  $8, R4, R4 // r*256 bytes
	MOVD R2, R5
	LSL  $6, R5, R5 // h*64 bytes
	ADD  R4, R5, R4
	ADD  R0, R4, R7
	VST1 [V16.S4, V17.S4, V18.S4, V19.S4], (R7)
	ADD  $128, R7, R7
	VST1 [V20.S4, V21.S4, V22.S4, V23.S4], (R7)

	ADD $1, R3, R3
	CMP $2, R3
	BLT q8px2_r
	ADD $1, R2, R2
	CMP $2, R2
	BLT q8px2_h
	RET
