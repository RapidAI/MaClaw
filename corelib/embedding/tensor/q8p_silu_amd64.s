//go:build amd64

#include "textflag.h"

// func siluMulToAVX512(dst, gate, up *float32, n int)
// dst[i] = (gate[i] / (1 + fastExp(-gate[i]))) * up[i].
// Same arithmetic as siluMulAVX512, but writes to a separate buffer so the
// fused SiLU + two-pass quantize path never materializes the float gate.
// n must be a positive multiple of 16.
TEXT ·siluMulToAVX512(SB), NOSPLIT, $0-32
	MOVQ dst+0(FP), R12
	MOVQ gate+8(FP), SI
	MOVQ up+16(FP), DI
	MOVQ n+24(FP), CX
	SHRQ $4, CX
	TESTQ CX, CX
	JZ smt_done
	MOVL $0x4B38AA3B, AX
	MOVL AX, X4
	VBROADCASTSS X4, Z4
	MOVL $0x3F7F127F, AX
	MOVL AX, X5
	VPBROADCASTD X5, Z5
	MOVL $0xC2B00000, AX
	MOVL AX, X6
	VBROADCASTSS X6, Z6
	MOVL $0x42B00000, AX
	MOVL AX, X7
	VBROADCASTSS X7, Z7
	MOVL $0x3F800000, AX
	MOVL AX, X8
	VBROADCASTSS X8, Z8
	VXORPS Z9, Z9, Z9
smt_loop:
	VMOVUPS (SI), Z0
	VSUBPS Z0, Z9, Z1
	VMAXPS Z6, Z1, Z1
	VMINPS Z7, Z1, Z1
	VMULPS Z4, Z1, Z2
	VCVTTPS2DQ Z2, Z2
	VPADDD Z5, Z2, Z2
	VADDPS Z8, Z2, Z3
	VDIVPS Z3, Z0, Z0
	VMOVUPS (DI), Z1
	VMULPS Z1, Z0, Z0
	VMOVUPS Z0, (R12)
	ADDQ $64, SI
	ADDQ $64, DI
	ADDQ $64, R12
	DECQ CX
	JNZ smt_loop
smt_done:
	VZEROUPPER
	RET
