//go:build arm64

#include "textflag.h"

// func wsumBatched8Add128DualNEON(o0, o1, o2, o3, o4, o5, o6, o7, va, vb, wa, wb *float32)
//
// For i in 0..127: o_t[i] += wa[t]*va[i] + wb[t]*vb[i] (t = 0..7).
// Frame: 12 pointers → $0-96
TEXT ·wsumBatched8Add128DualNEON(SB), NOSPLIT, $0-96
	MOVD  o0+0(FP), R0
	MOVD  o1+8(FP), R1
	MOVD  o2+16(FP), R2
	MOVD  o3+24(FP), R3
	MOVD  o4+32(FP), R4
	MOVD  o5+40(FP), R5
	MOVD  o6+48(FP), R6
	MOVD  o7+56(FP), R7
	MOVD  va+64(FP), R8
	MOVD  vb+72(FP), R9
	MOVD  wa+80(FP), R10
	MOVD  wb+88(FP), R11
	FMOVS 0(R10), F0
	WORD  $0x4E040400            // DUP V0.4S, V0.S[0]
	FMOVS 4(R10), F1
	WORD  $0x4E040421            // DUP V1.4S, V1.S[0]
	FMOVS 8(R10), F2
	WORD  $0x4E040442            // DUP V2.4S, V2.S[0]
	FMOVS 12(R10), F3
	WORD  $0x4E040463            // DUP V3.4S, V3.S[0]
	FMOVS 16(R10), F4
	WORD  $0x4E040484            // DUP V4.4S, V4.S[0]
	FMOVS 20(R10), F5
	WORD  $0x4E0404A5            // DUP V5.4S, V5.S[0]
	FMOVS 24(R10), F6
	WORD  $0x4E0404C6            // DUP V6.4S, V6.S[0]
	FMOVS 28(R10), F7
	WORD  $0x4E0404E7            // DUP V7.4S, V7.S[0]
	FMOVS 0(R11), F8
	WORD  $0x4E040508            // DUP V8.4S, V8.S[0]
	FMOVS 4(R11), F9
	WORD  $0x4E040529            // DUP V9.4S, V9.S[0]
	FMOVS 8(R11), F10
	WORD  $0x4E04054A            // DUP V10.4S, V10.S[0]
	FMOVS 12(R11), F11
	WORD  $0x4E04056B            // DUP V11.4S, V11.S[0]
	FMOVS 16(R11), F12
	WORD  $0x4E04058C            // DUP V12.4S, V12.S[0]
	FMOVS 20(R11), F13
	WORD  $0x4E0405AD            // DUP V13.4S, V13.S[0]
	FMOVS 24(R11), F14
	WORD  $0x4E0405CE            // DUP V14.4S, V14.S[0]
	FMOVS 28(R11), F15
	WORD  $0x4E0405EF            // DUP V15.4S, V15.S[0]

	MOVD  $32, R12
ws_loop:
	VLD1.P 16(R8), [V24.S4]
	VLD1.P 16(R9), [V25.S4]
	VLD1  (R0), [V26.S4]
	WORD  $0x4E20CF1A            // FMLA V26, V24, V0 (wa)
	WORD  $0x4E28CF3A            // FMLA V26, V25, V8 (wb)
	VST1.P [V26.S4], 16(R0)
	VLD1  (R1), [V26.S4]
	WORD  $0x4E21CF1A            // FMLA V26, V24, V1 (wa)
	WORD  $0x4E29CF3A            // FMLA V26, V25, V9 (wb)
	VST1.P [V26.S4], 16(R1)
	VLD1  (R2), [V26.S4]
	WORD  $0x4E22CF1A            // FMLA V26, V24, V2 (wa)
	WORD  $0x4E2ACF3A            // FMLA V26, V25, V10 (wb)
	VST1.P [V26.S4], 16(R2)
	VLD1  (R3), [V26.S4]
	WORD  $0x4E23CF1A            // FMLA V26, V24, V3 (wa)
	WORD  $0x4E2BCF3A            // FMLA V26, V25, V11 (wb)
	VST1.P [V26.S4], 16(R3)
	VLD1  (R4), [V26.S4]
	WORD  $0x4E24CF1A            // FMLA V26, V24, V4 (wa)
	WORD  $0x4E2CCF3A            // FMLA V26, V25, V12 (wb)
	VST1.P [V26.S4], 16(R4)
	VLD1  (R5), [V26.S4]
	WORD  $0x4E25CF1A            // FMLA V26, V24, V5 (wa)
	WORD  $0x4E2DCF3A            // FMLA V26, V25, V13 (wb)
	VST1.P [V26.S4], 16(R5)
	VLD1  (R6), [V26.S4]
	WORD  $0x4E26CF1A            // FMLA V26, V24, V6 (wa)
	WORD  $0x4E2ECF3A            // FMLA V26, V25, V14 (wb)
	VST1.P [V26.S4], 16(R6)
	VLD1  (R7), [V26.S4]
	WORD  $0x4E27CF1A            // FMLA V26, V24, V7 (wa)
	WORD  $0x4E2FCF3A            // FMLA V26, V25, V15 (wb)
	VST1.P [V26.S4], 16(R7)

	SUB   $1, R12, R12
	CBNZ  R12, ws_loop
	RET
