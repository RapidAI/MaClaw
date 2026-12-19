//go:build arm64

#include "textflag.h"

// func dequantRowScaledNEON(dst []float32, data []byte, scales *float32, rowOff, nBlocks int)
//
// NEON dequant of one Q8_0 row using the prepared float32 block scales
// (same arithmetic as dequantRowScaledScalar: f32(int8) * scale).
// Frame: dst slice 24, data slice 24, scales 8, rowOff 8, nBlocks 8 → $0-72
TEXT ·dequantRowScaledNEON(SB), NOSPLIT, $0-72
	MOVD  dst+0(FP), R0
	MOVD  data+24(FP), R1
	MOVD  scales+48(FP), R2
	MOVD  rowOff+56(FP), R3
	MOVD  nBlocks+64(FP), R4
	ADD   R3, R1, R1
	ADD   $2, R1, R1              // skip each block's fp16 scale; use prepared f32 scales

	CBZ   R4, qsd_done

qsd_loop:
	FMOVS (R2), F1
	WORD  $0x4E040421            // DUP V1.4S, V1.S[0]
	VLD1  (R1), [V2.B16, V3.B16]
	// Widen the 32 int8 bytes into four int16 vectors (V4..V7).
	WORD  $0x0F08A444            // SSHLL  V4.8H, V2.8B, #0
	WORD  $0x4F08A445            // SSHLL2 V5.8H, V2.16B, #0
	WORD  $0x0F08A466            // SSHLL  V6.8H, V3.8B, #0
	WORD  $0x4F08A467            // SSHLL2 V7.8H, V3.16B, #0
	// Widen to eight int32 vectors in distinct registers (V8..V15): reusing one
	// destination serialised the eight conversion chains (~1 elem/cycle).
	WORD  $0x0F10A488            // SSHLL  V8.4S, V4.4H, #0
	WORD  $0x4F10A489            // SSHLL2 V9.4S, V4.8H, #0
	WORD  $0x0F10A4AA            // SSHLL  V10.4S, V5.4H, #0
	WORD  $0x4F10A4AB            // SSHLL2 V11.4S, V5.8H, #0
	WORD  $0x0F10A4CC            // SSHLL  V12.4S, V6.4H, #0
	WORD  $0x4F10A4CD            // SSHLL2 V13.4S, V6.8H, #0
	WORD  $0x0F10A4EE            // SSHLL  V14.4S, V7.4H, #0
	WORD  $0x4F10A4EF            // SSHLL2 V15.4S, V7.8H, #0
	// Convert to float32 and scale.
	WORD  $0x4E21D908            // SCVTF V8.4S, V8.4S
	WORD  $0x4E21D929            // SCVTF V9.4S, V9.4S
	WORD  $0x4E21D94A            // SCVTF V10.4S, V10.4S
	WORD  $0x4E21D96B            // SCVTF V11.4S, V11.4S
	WORD  $0x4E21D98C            // SCVTF V12.4S, V12.4S
	WORD  $0x4E21D9AD            // SCVTF V13.4S, V13.4S
	WORD  $0x4E21D9CE            // SCVTF V14.4S, V14.4S
	WORD  $0x4E21D9EF            // SCVTF V15.4S, V15.4S
	WORD  $0x6E28DC28            // FMUL V8.4S, V1.4S, V8.4S
	WORD  $0x6E29DC29            // FMUL V9.4S, V1.4S, V9.4S
	WORD  $0x6E2ADC2A            // FMUL V10.4S, V1.4S, V10.4S
	WORD  $0x6E2BDC2B            // FMUL V11.4S, V1.4S, V11.4S
	WORD  $0x6E2CDC2C            // FMUL V12.4S, V1.4S, V12.4S
	WORD  $0x6E2DDC2D            // FMUL V13.4S, V1.4S, V13.4S
	WORD  $0x6E2EDC2E            // FMUL V14.4S, V1.4S, V14.4S
	WORD  $0x6E2FDC2F            // FMUL V15.4S, V1.4S, V15.4S
	VST1.P [V8.S4, V9.S4, V10.S4, V11.S4], 64(R0)
	VST1.P [V12.S4, V13.S4, V14.S4, V15.S4], 64(R0)

	ADD   $34, R1, R1
	ADD   $4, R2, R2
	SUB   $1, R4, R4
	CBNZ  R4, qsd_loop

qsd_done:
	RET

// func dotQ8RowScaledNEON(a []float32, data []byte, scales *float32, rowOff, nBlocks int) float32
// Scaled Q8 row dot (prepared f32 block scales) with ARM64 NEON.
// Frame: a slice 24, data slice 24, scales 8, rowOff 8, nBlocks 8, ret 4 -> $0-76
TEXT ·dotQ8RowScaledNEON(SB), NOSPLIT, $0-76
	MOVD  a+0(FP), R0
	MOVD  data+24(FP), R1
	MOVD  rowOff+56(FP), R4
	ADD   R4, R1, R1
	MOVD  scales+48(FP), R2
	MOVD  nBlocks+64(FP), R3
	VEOR  V0.B16, V0.B16, V0.B16
	CBZ   R3, qss_done
qss_loop:
	MOVWU (R2), R4
	FMOVS R4, F1
	WORD  $0x4E040421            // DUP V1.4S, V1.S[0]
	ADD   $2, R1, R8
	VLD1  (R8), [V2.B16, V3.B16]
	WORD  $0x0F08A444   // SSHLL V4.8H, V2.8B, #0
	WORD  $0x0F10A485   // SSHLL V5.4S, V4.4H, #0
	WORD  $0x4E21D8A5   // SCVTF V5.4S, V5.4S
	WORD  $0x6E25DC25   // FMUL V5.4S, V1.4S, V5.4S
	VLD1.P 16(R0), [V6.S4]
	WORD  $0x4E25CCC0   // FMLA V0.4S, V6.4S, V5.4S
	WORD  $0x4F10A485   // SSHLL2 V5.4S, V4.8H, #0
	WORD  $0x4E21D8A5   // SCVTF V5.4S, V5.4S
	WORD  $0x6E25DC25   // FMUL V5.4S, V1.4S, V5.4S
	VLD1.P 16(R0), [V6.S4]
	WORD  $0x4E25CCC0   // FMLA V0.4S, V6.4S, V5.4S
	WORD  $0x4F08A444   // SSHLL2 V4.8H, V2.16B, #0
	WORD  $0x0F10A485   // SSHLL V5.4S, V4.4H, #0
	WORD  $0x4E21D8A5   // SCVTF V5.4S, V5.4S
	WORD  $0x6E25DC25   // FMUL V5.4S, V1.4S, V5.4S
	VLD1.P 16(R0), [V6.S4]
	WORD  $0x4E25CCC0   // FMLA V0.4S, V6.4S, V5.4S
	WORD  $0x4F10A485   // SSHLL2 V5.4S, V4.8H, #0
	WORD  $0x4E21D8A5   // SCVTF V5.4S, V5.4S
	WORD  $0x6E25DC25   // FMUL V5.4S, V1.4S, V5.4S
	VLD1.P 16(R0), [V6.S4]
	WORD  $0x4E25CCC0   // FMLA V0.4S, V6.4S, V5.4S
	WORD  $0x0F08A464   // SSHLL V4.8H, V3.8B, #0
	WORD  $0x0F10A485   // SSHLL V5.4S, V4.4H, #0
	WORD  $0x4E21D8A5   // SCVTF V5.4S, V5.4S
	WORD  $0x6E25DC25   // FMUL V5.4S, V1.4S, V5.4S
	VLD1.P 16(R0), [V6.S4]
	WORD  $0x4E25CCC0   // FMLA V0.4S, V6.4S, V5.4S
	WORD  $0x4F10A485   // SSHLL2 V5.4S, V4.8H, #0
	WORD  $0x4E21D8A5   // SCVTF V5.4S, V5.4S
	WORD  $0x6E25DC25   // FMUL V5.4S, V1.4S, V5.4S
	VLD1.P 16(R0), [V6.S4]
	WORD  $0x4E25CCC0   // FMLA V0.4S, V6.4S, V5.4S
	WORD  $0x4F08A464   // SSHLL2 V4.8H, V3.16B, #0
	WORD  $0x0F10A485   // SSHLL V5.4S, V4.4H, #0
	WORD  $0x4E21D8A5   // SCVTF V5.4S, V5.4S
	WORD  $0x6E25DC25   // FMUL V5.4S, V1.4S, V5.4S
	VLD1.P 16(R0), [V6.S4]
	WORD  $0x4E25CCC0   // FMLA V0.4S, V6.4S, V5.4S
	WORD  $0x4F10A485   // SSHLL2 V5.4S, V4.8H, #0
	WORD  $0x4E21D8A5   // SCVTF V5.4S, V5.4S
	WORD  $0x6E25DC25   // FMUL V5.4S, V1.4S, V5.4S
	VLD1.P 16(R0), [V6.S4]
	WORD  $0x4E25CCC0   // FMLA V0.4S, V6.4S, V5.4S
	ADD   $34, R1, R1
	ADD   $4, R2, R2
	SUB   $1, R3, R3
	CBNZ  R3, qss_loop
qss_done:
	WORD  $0x6E20D400
	WORD  $0x7E30D800
	FMOVS F0, ret+72(FP)
	RET

// func dotQ8RowScaledDualNEON(out *[2]float32, a *float32, data *byte, scales0, scales1 *float32, rowOff0, rowOff1, nBlocks int)
// Dots one A vector against two scaled Q8 rows, loading A once per block.
// Frame: out+0, a+8, data+16, scales0+24, scales1+32, rowOff0+40, rowOff1+48, nBlocks+56 -> $0-64
TEXT ·dotQ8RowScaledDualNEON(SB), NOSPLIT, $0-64
	MOVD  out+0(FP), R0
	MOVD  a+8(FP), R1
	MOVD  data+16(FP), R2
	MOVD  rowOff0+40(FP), R8
	ADD   R2, R8, R8
	MOVD  rowOff1+48(FP), R9
	ADD   R2, R9, R9
	MOVD  scales0+24(FP), R3
	MOVD  scales1+32(FP), R4
	MOVD  nBlocks+56(FP), R7
	VEOR  V0.B16, V0.B16, V0.B16
	VEOR  V1.B16, V1.B16, V1.B16
	CBZ   R7, qsd2_done
qsd2_loop:
	MOVWU (R3), R10
	FMOVS R10, F8
	WORD  $0x4E040508            // DUP V8.4S, V8.S[0]
	MOVWU (R4), R10
	FMOVS R10, F9
	WORD  $0x4E040529            // DUP V9.4S, V9.S[0]
	ADD   $2, R8, R10
	VLD1  (R10), [V2.B16, V3.B16]
	ADD   $2, R9, R10
	VLD1  (R10), [V12.B16, V13.B16]
	// group 0: row0 V5, row1 V11
	WORD  $0x0F08A444   // SSHLL V4.8H, V2.8B, #0
	WORD  $0x0F10A485   // SSHLL V5.4S, V4.4H, #0
	WORD  $0x4E21D8A5   // SCVTF V5.4S, V5.4S
	WORD  $0x6E25DD05   // FMUL V5.4S, V8.4S, V5.4S
	WORD  $0x0F08A58A   // SSHLL V10.8H, V12.8B, #0
	WORD  $0x0F10A54B   // SSHLL V11.4S, V10.4H, #0
	WORD  $0x4E21D96B   // SCVTF V11.4S, V11.4S
	WORD  $0x6E2BDD2B   // FMUL V11.4S, V9.4S, V11.4S
	VLD1.P 16(R1), [V7.S4]
	WORD  $0x4E25CCE0   // FMLA V0.4S, V7.4S, V5.4S
	WORD  $0x4E2BCCE1   // FMLA V1.4S, V7.4S, V11.4S
	// group 1: row0 V5, row1 V11
	WORD  $0x4F10A485   // SSHLL2 V5.4S, V4.8H, #0
	WORD  $0x4E21D8A5   // SCVTF V5.4S, V5.4S
	WORD  $0x6E25DD05   // FMUL V5.4S, V8.4S, V5.4S
	WORD  $0x4F10A54B   // SSHLL2 V11.4S, V10.8H, #0
	WORD  $0x4E21D96B   // SCVTF V11.4S, V11.4S
	WORD  $0x6E2BDD2B   // FMUL V11.4S, V9.4S, V11.4S
	VLD1.P 16(R1), [V7.S4]
	WORD  $0x4E25CCE0   // FMLA V0.4S, V7.4S, V5.4S
	WORD  $0x4E2BCCE1   // FMLA V1.4S, V7.4S, V11.4S
	// group 2: row0 V5, row1 V11
	WORD  $0x4F08A444   // SSHLL2 V4.8H, V2.16B, #0
	WORD  $0x0F10A485   // SSHLL V5.4S, V4.4H, #0
	WORD  $0x4E21D8A5   // SCVTF V5.4S, V5.4S
	WORD  $0x6E25DD05   // FMUL V5.4S, V8.4S, V5.4S
	WORD  $0x4F08A58A   // SSHLL2 V10.8H, V12.16B, #0
	WORD  $0x0F10A54B   // SSHLL V11.4S, V10.4H, #0
	WORD  $0x4E21D96B   // SCVTF V11.4S, V11.4S
	WORD  $0x6E2BDD2B   // FMUL V11.4S, V9.4S, V11.4S
	VLD1.P 16(R1), [V7.S4]
	WORD  $0x4E25CCE0   // FMLA V0.4S, V7.4S, V5.4S
	WORD  $0x4E2BCCE1   // FMLA V1.4S, V7.4S, V11.4S
	// group 3: row0 V5, row1 V11
	WORD  $0x4F10A485   // SSHLL2 V5.4S, V4.8H, #0
	WORD  $0x4E21D8A5   // SCVTF V5.4S, V5.4S
	WORD  $0x6E25DD05   // FMUL V5.4S, V8.4S, V5.4S
	WORD  $0x4F10A54B   // SSHLL2 V11.4S, V10.8H, #0
	WORD  $0x4E21D96B   // SCVTF V11.4S, V11.4S
	WORD  $0x6E2BDD2B   // FMUL V11.4S, V9.4S, V11.4S
	VLD1.P 16(R1), [V7.S4]
	WORD  $0x4E25CCE0   // FMLA V0.4S, V7.4S, V5.4S
	WORD  $0x4E2BCCE1   // FMLA V1.4S, V7.4S, V11.4S
	// group 4: row0 V5, row1 V11
	WORD  $0x0F08A464   // SSHLL V4.8H, V3.8B, #0
	WORD  $0x0F10A485   // SSHLL V5.4S, V4.4H, #0
	WORD  $0x4E21D8A5   // SCVTF V5.4S, V5.4S
	WORD  $0x6E25DD05   // FMUL V5.4S, V8.4S, V5.4S
	WORD  $0x0F08A5AA   // SSHLL V10.8H, V13.8B, #0
	WORD  $0x0F10A54B   // SSHLL V11.4S, V10.4H, #0
	WORD  $0x4E21D96B   // SCVTF V11.4S, V11.4S
	WORD  $0x6E2BDD2B   // FMUL V11.4S, V9.4S, V11.4S
	VLD1.P 16(R1), [V7.S4]
	WORD  $0x4E25CCE0   // FMLA V0.4S, V7.4S, V5.4S
	WORD  $0x4E2BCCE1   // FMLA V1.4S, V7.4S, V11.4S
	// group 5: row0 V5, row1 V11
	WORD  $0x4F10A485   // SSHLL2 V5.4S, V4.8H, #0
	WORD  $0x4E21D8A5   // SCVTF V5.4S, V5.4S
	WORD  $0x6E25DD05   // FMUL V5.4S, V8.4S, V5.4S
	WORD  $0x4F10A54B   // SSHLL2 V11.4S, V10.8H, #0
	WORD  $0x4E21D96B   // SCVTF V11.4S, V11.4S
	WORD  $0x6E2BDD2B   // FMUL V11.4S, V9.4S, V11.4S
	VLD1.P 16(R1), [V7.S4]
	WORD  $0x4E25CCE0   // FMLA V0.4S, V7.4S, V5.4S
	WORD  $0x4E2BCCE1   // FMLA V1.4S, V7.4S, V11.4S
	// group 6: row0 V5, row1 V11
	WORD  $0x4F08A464   // SSHLL2 V4.8H, V3.16B, #0
	WORD  $0x0F10A485   // SSHLL V5.4S, V4.4H, #0
	WORD  $0x4E21D8A5   // SCVTF V5.4S, V5.4S
	WORD  $0x6E25DD05   // FMUL V5.4S, V8.4S, V5.4S
	WORD  $0x4F08A5AA   // SSHLL2 V10.8H, V13.16B, #0
	WORD  $0x0F10A54B   // SSHLL V11.4S, V10.4H, #0
	WORD  $0x4E21D96B   // SCVTF V11.4S, V11.4S
	WORD  $0x6E2BDD2B   // FMUL V11.4S, V9.4S, V11.4S
	VLD1.P 16(R1), [V7.S4]
	WORD  $0x4E25CCE0   // FMLA V0.4S, V7.4S, V5.4S
	WORD  $0x4E2BCCE1   // FMLA V1.4S, V7.4S, V11.4S
	// group 7: row0 V5, row1 V11
	WORD  $0x4F10A485   // SSHLL2 V5.4S, V4.8H, #0
	WORD  $0x4E21D8A5   // SCVTF V5.4S, V5.4S
	WORD  $0x6E25DD05   // FMUL V5.4S, V8.4S, V5.4S
	WORD  $0x4F10A54B   // SSHLL2 V11.4S, V10.8H, #0
	WORD  $0x4E21D96B   // SCVTF V11.4S, V11.4S
	WORD  $0x6E2BDD2B   // FMUL V11.4S, V9.4S, V11.4S
	VLD1.P 16(R1), [V7.S4]
	WORD  $0x4E25CCE0   // FMLA V0.4S, V7.4S, V5.4S
	WORD  $0x4E2BCCE1   // FMLA V1.4S, V7.4S, V11.4S
	ADD   $34, R8, R8
	ADD   $34, R9, R9
	ADD   $4, R3, R3
	ADD   $4, R4, R4
	SUB   $1, R7, R7
	CBNZ  R7, qsd2_loop
qsd2_done:
	WORD  $0x6E20D400
	WORD  $0x7E30D800
	FMOVS F0, 0(R0)
	WORD  $0x6E21D421
	WORD  $0x7E30D821
	FMOVS F1, 4(R0)
	RET
