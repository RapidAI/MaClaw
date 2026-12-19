//go:build arm64

#include "textflag.h"

// func wsumBatched8Add128DualNEON(o0, o1, o2, o3, o4, o5, o6, o7, va, vb, wa, wb *float32)
//
// For i in 0..127: o_t[i] += wa[t]*va[i] + wb[t]*vb[i] (t = 0..7).
// Frame: 12 pointers 鈫?$0-96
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

// ---------------------------------------------------------------------------
// Elementwise FSMN / residual kernels (NEON).
//
// Go on arm64 fuses "o += a*b" into FMADDS, "o += a*(b+1)" into FADDS + FMADDS,
// "o += a*b + a" into FMADDS(a*b+a) + FADDS, and "(x-mean)*invStd*w+b" into
// FSUBS + FMULS + FMADDS. The NEON kernels below use the matching
// FMLA/FADD/FMUL/FSUB sequence, so every lane is bit-identical to the scalar
// Go code. Callers pass a multiple-of-4 length as iters (= n4/4); the Go
// wrappers handle the 1..3 element tail.
// ---------------------------------------------------------------------------

// func fmaddNEON(out, a, b *float32, iters int): out[i] += a[i]*b[i]
TEXT ·fmaddNEON(SB), NOSPLIT, $0-32
	MOVD  out+0(FP), R0
	MOVD  a+8(FP), R4
	MOVD  b+16(FP), R8
	MOVD  iters+24(FP), R9
	CBZ   R9, fme1_done
fme1_loop:
	VLD1.P 16(R8), [V16.S4]
	VLD1.P 16(R4), [V17.S4]
	VLD1  (R0), [V18.S4]
	WORD  $0x4E30CE32
	VST1.P [V18.S4], 16(R0)
	SUB   $1, R9, R9
	CBNZ  R9, fme1_loop
fme1_done:
	RET

// func fmaddPlusOneNEON(out, a, b *float32, iters int): out[i] += a[i]*(b[i]+1)
TEXT ·fmaddPlusOneNEON(SB), NOSPLIT, $0-32
	MOVD  out+0(FP), R0
	MOVD  a+8(FP), R4
	MOVD  b+16(FP), R8
	MOVD  iters+24(FP), R9
	CBZ   R9, fme1p_done
	MOVWU $0x3f800000, R10
	FMOVS R10, F1
	WORD  $0x4E040421
fme1p_loop:
	VLD1.P 16(R8), [V16.S4]
	WORD  $0x4E21D60F
	VLD1.P 16(R4), [V17.S4]
	VMOV  V17.B16, V18.B16
	WORD  $0x4E31CDF2
	VLD1  (R0), [V19.S4]
	WORD  $0x4E32D673
	VST1.P [V19.S4], 16(R0)
	SUB   $1, R9, R9
	CBNZ  R9, fme1p_loop
fme1p_done:
	RET

// func mul2NEON(o0, o1, a0, a1, b *float32, iters int)
TEXT ·mul2NEON(SB), NOSPLIT, $0-48
	MOVD  o0+0(FP), R0
	MOVD  o1+8(FP), R1
	MOVD  a0+16(FP), R4
	MOVD  a1+24(FP), R5
	MOVD  b+32(FP), R8
	MOVD  iters+40(FP), R9
	CBZ   R9, m2_done
m2_loop:
	VLD1.P 16(R8), [V16.S4]
	VLD1.P 16(R4), [V17.S4]
	VLD1.P 16(R5), [V19.S4]
	WORD  $0x6E30DE32
	WORD  $0x6E30DE74
	VST1.P [V18.S4], 16(R0)
	VST1.P [V20.S4], 16(R1)
	SUB   $1, R9, R9
	CBNZ  R9, m2_loop
m2_done:
	RET

// func fmadd2NEON(o0, o1, a0, a1, b *float32, iters int)
TEXT ·fmadd2NEON(SB), NOSPLIT, $0-48
	MOVD  o0+0(FP), R0
	MOVD  o1+8(FP), R1
	MOVD  a0+16(FP), R4
	MOVD  a1+24(FP), R5
	MOVD  b+32(FP), R8
	MOVD  iters+40(FP), R9
	CBZ   R9, f2_done
f2_loop:
	VLD1.P 16(R8), [V16.S4]
	VLD1.P 16(R4), [V17.S4]
	VLD1  (R0), [V18.S4]
	VLD1.P 16(R5), [V19.S4]
	VLD1  (R1), [V20.S4]
	WORD  $0x4E30CE32
	WORD  $0x4E30CE74
	VST1.P [V18.S4], 16(R0)
	VST1.P [V20.S4], 16(R1)
	SUB   $1, R9, R9
	CBNZ  R9, f2_loop
f2_done:
	RET

// func fmaddPlusOne2NEON(o0, o1, a0, a1, b *float32, iters int)
TEXT ·fmaddPlusOne2NEON(SB), NOSPLIT, $0-48
	MOVD  o0+0(FP), R0
	MOVD  o1+8(FP), R1
	MOVD  a0+16(FP), R4
	MOVD  a1+24(FP), R5
	MOVD  b+32(FP), R8
	MOVD  iters+40(FP), R9
	CBZ   R9, f2p_done
	MOVWU $0x3f800000, R10
	FMOVS R10, F1
	WORD  $0x4E040421
f2p_loop:
	VLD1.P 16(R8), [V16.S4]
	WORD  $0x4E21D60F
	VLD1.P 16(R4), [V17.S4]
	VLD1  (R0), [V18.S4]
	VLD1.P 16(R5), [V19.S4]
	VLD1  (R1), [V20.S4]
	WORD  $0x4E2FCE32
	WORD  $0x4E2FCE74
	VST1.P [V18.S4], 16(R0)
	VST1.P [V20.S4], 16(R1)
	SUB   $1, R9, R9
	CBNZ  R9, f2p_loop
f2p_done:
	RET

// func mul4NEON(o0, o1, o2, o3, a0, a1, a2, a3, b *float32, iters int)
TEXT ·mul4NEON(SB), NOSPLIT, $0-80
	MOVD  o0+0(FP), R0
	MOVD  o1+8(FP), R1
	MOVD  o2+16(FP), R2
	MOVD  o3+24(FP), R3
	MOVD  a0+32(FP), R4
	MOVD  a1+40(FP), R5
	MOVD  a2+48(FP), R6
	MOVD  a3+56(FP), R7
	MOVD  b+64(FP), R8
	MOVD  iters+72(FP), R9
	CBZ   R9, m4_done
m4_loop:
	VLD1.P 16(R8), [V16.S4]
	VLD1.P 16(R4), [V17.S4]
	VLD1.P 16(R5), [V19.S4]
	VLD1.P 16(R6), [V21.S4]
	VLD1.P 16(R7), [V23.S4]
	WORD  $0x6E30DE32
	WORD  $0x6E30DE74
	WORD  $0x6E30DEB6
	WORD  $0x6E30DEF8
	VST1.P [V18.S4], 16(R0)
	VST1.P [V20.S4], 16(R1)
	VST1.P [V22.S4], 16(R2)
	VST1.P [V24.S4], 16(R3)
	SUB   $1, R9, R9
	CBNZ  R9, m4_loop
m4_done:
	RET

// func fmadd4NEON(o0, o1, o2, o3, a0, a1, a2, a3, b *float32, iters int)
TEXT ·fmadd4NEON(SB), NOSPLIT, $0-80
	MOVD  o0+0(FP), R0
	MOVD  o1+8(FP), R1
	MOVD  o2+16(FP), R2
	MOVD  o3+24(FP), R3
	MOVD  a0+32(FP), R4
	MOVD  a1+40(FP), R5
	MOVD  a2+48(FP), R6
	MOVD  a3+56(FP), R7
	MOVD  b+64(FP), R8
	MOVD  iters+72(FP), R9
	CBZ   R9, f4_done
f4_loop:
	VLD1.P 16(R8), [V16.S4]
	VLD1.P 16(R4), [V17.S4]
	VLD1  (R0), [V18.S4]
	VLD1.P 16(R5), [V19.S4]
	VLD1  (R1), [V20.S4]
	VLD1.P 16(R6), [V21.S4]
	VLD1  (R2), [V22.S4]
	VLD1.P 16(R7), [V23.S4]
	VLD1  (R3), [V24.S4]
	WORD  $0x4E30CE32
	WORD  $0x4E30CE74
	WORD  $0x4E30CEB6
	WORD  $0x4E30CEF8
	VST1.P [V18.S4], 16(R0)
	VST1.P [V20.S4], 16(R1)
	VST1.P [V22.S4], 16(R2)
	VST1.P [V24.S4], 16(R3)
	SUB   $1, R9, R9
	CBNZ  R9, f4_loop
f4_done:
	RET

// func fmaddPlusOne4NEON(o0, o1, o2, o3, a0, a1, a2, a3, b *float32, iters int)
TEXT ·fmaddPlusOne4NEON(SB), NOSPLIT, $0-80
	MOVD  o0+0(FP), R0
	MOVD  o1+8(FP), R1
	MOVD  o2+16(FP), R2
	MOVD  o3+24(FP), R3
	MOVD  a0+32(FP), R4
	MOVD  a1+40(FP), R5
	MOVD  a2+48(FP), R6
	MOVD  a3+56(FP), R7
	MOVD  b+64(FP), R8
	MOVD  iters+72(FP), R9
	CBZ   R9, f4p_done
	MOVWU $0x3f800000, R10
	FMOVS R10, F1
	WORD  $0x4E040421
f4p_loop:
	VLD1.P 16(R8), [V16.S4]
	WORD  $0x4E21D60F
	VLD1.P 16(R4), [V17.S4]
	VLD1  (R0), [V18.S4]
	VLD1.P 16(R5), [V19.S4]
	VLD1  (R1), [V20.S4]
	VLD1.P 16(R6), [V21.S4]
	VLD1  (R2), [V22.S4]
	VLD1.P 16(R7), [V23.S4]
	VLD1  (R3), [V24.S4]
	WORD  $0x4E2FCE32
	WORD  $0x4E2FCE74
	WORD  $0x4E2FCEB6
	WORD  $0x4E2FCEF8
	VST1.P [V18.S4], 16(R0)
	VST1.P [V20.S4], 16(R1)
	VST1.P [V22.S4], 16(R2)
	VST1.P [V24.S4], 16(R3)
	SUB   $1, R9, R9
	CBNZ  R9, f4p_loop
f4p_done:
	RET

// func addNEON(out, a *float32, iters int): out[i] += a[i]
TEXT ·addNEON(SB), NOSPLIT, $0-24
	MOVD  out+0(FP), R0
	MOVD  a+8(FP), R4
	MOVD  iters+16(FP), R9
	CBZ   R9, ad1_done
ad1_loop:
	VLD1.P 16(R4), [V16.S4]
	VLD1  (R0), [V17.S4]
	WORD  $0x4E30D631
	VST1.P [V17.S4], 16(R0)
	SUB   $1, R9, R9
	CBNZ  R9, ad1_loop
ad1_done:
	RET

// func add2NEON(out, a, b *float32, iters int): out[i] += a[i] + b[i]
TEXT ·add2NEON(SB), NOSPLIT, $0-32
	MOVD  out+0(FP), R0
	MOVD  a+8(FP), R4
	MOVD  b+16(FP), R8
	MOVD  iters+24(FP), R9
	CBZ   R9, ad2_done
ad2_loop:
	VLD1.P 16(R4), [V16.S4]
	VLD1.P 16(R8), [V17.S4]
	WORD  $0x4E31D612
	VLD1  (R0), [V19.S4]
	WORD  $0x4E32D673
	VST1.P [V19.S4], 16(R0)
	SUB   $1, R9, R9
	CBNZ  R9, ad2_loop
ad2_done:
	RET
