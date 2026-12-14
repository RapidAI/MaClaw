//go:build amd64

#include "textflag.h"

// func dotVNNI4x8(x *int8, posStride, tapStride int, w *int8, wStride int, taps, n int, dst *int32)
//
// Four positions by eight channels, int8 dot along n (multiple of 16).
// Position p starts at x+p*posStride. Each tap adds tapStride to every
// position and wStride to w. w holds eight channels packed per 4 input
// bytes: byte (k/4)*32 + c*4 + e is weight channel c, element k+e.
// dst[p*8+c] receives the int32 dot. VPDPBUSD multiplies unsigned weights
// by signed activations. Signed weights are stored as uint8(w+128); the
// caller then runs correctVNNISigned. This CPU has AVX-512 VNNI, not
// AVXVNNIINT8, so the signed×signed VPDPBSSD form is not available.
TEXT ·dotVNNI4x8(SB), NOSPLIT, $0-64
	MOVQ x+0(FP), SI
	MOVQ posStride+8(FP), AX
	MOVQ tapStride+16(FP), R12
	MOVQ w+24(FP), DI
	MOVQ wStride+32(FP), R13
	MOVQ taps+40(FP), R14
	MOVQ n+48(FP), CX
	SHRQ $4, CX

	LEAQ (SI)(AX*1), R11
	LEAQ (R11)(AX*1), DX
	LEAQ (DX)(AX*1), R15

	VPXOR Y4, Y4, Y4
	VPXOR Y5, Y5, Y5
	VPXOR Y6, Y6, Y6
	VPXOR Y7, Y7, Y7

	TESTQ R14, R14
	JZ    dsv_store
	TESTQ CX, CX
	JZ    dsv_store

dsv_tap:
	XORL BX, BX
	MOVQ CX, AX

dsv_chunk:
	VMOVDQU          (DI)(BX*8), Y8
	VPDPBUSD.BCST    (SI)(BX*1), Y8, Y4
	VPDPBUSD.BCST    (R11)(BX*1), Y8, Y5
	VPDPBUSD.BCST    (DX)(BX*1), Y8, Y6
	VPDPBUSD.BCST    (R15)(BX*1), Y8, Y7

	VMOVDQU          32(DI)(BX*8), Y8
	VPDPBUSD.BCST    4(SI)(BX*1), Y8, Y4
	VPDPBUSD.BCST    4(R11)(BX*1), Y8, Y5
	VPDPBUSD.BCST    4(DX)(BX*1), Y8, Y6
	VPDPBUSD.BCST    4(R15)(BX*1), Y8, Y7

	VMOVDQU          64(DI)(BX*8), Y8
	VPDPBUSD.BCST    8(SI)(BX*1), Y8, Y4
	VPDPBUSD.BCST    8(R11)(BX*1), Y8, Y5
	VPDPBUSD.BCST    8(DX)(BX*1), Y8, Y6
	VPDPBUSD.BCST    8(R15)(BX*1), Y8, Y7

	VMOVDQU          96(DI)(BX*8), Y8
	VPDPBUSD.BCST    12(SI)(BX*1), Y8, Y4
	VPDPBUSD.BCST    12(R11)(BX*1), Y8, Y5
	VPDPBUSD.BCST    12(DX)(BX*1), Y8, Y6
	VPDPBUSD.BCST    12(R15)(BX*1), Y8, Y7

	ADDQ $16, BX
	DECQ AX
	JNZ  dsv_chunk

	ADDQ R12, SI
	ADDQ R12, R11
	ADDQ R12, DX
	ADDQ R12, R15
	ADDQ R13, DI
	DECQ R14
	JNZ  dsv_tap

dsv_store:
	MOVQ    dst+56(FP), AX
	VMOVDQU Y4, (AX)
	VMOVDQU Y5, 32(AX)
	VMOVDQU Y6, 64(AX)
	VMOVDQU Y7, 96(AX)
	VZEROUPPER
	RET
