//go:build !tinygo && !purego && !race

#include "textflag.h"

// Compute four coefficient interpolations and products together, but add
// the resulting stereo pairs to the accumulator in original sample order.
// Keep every multiply separate from its add, including on FMA hardware.
TEXT ·interpolateStereo4(SB), NOSPLIT, $0-64
	MOVQ l+0(FP), AX
	MOVQ r+8(FP), BX
	MOVQ row+16(FP), CX
	MOVQ next+24(FP), DX
	MOVQ taps+32(FP), SI
	VBROADCASTSD fraction+40(FP), Y0
	VXORPD X1, X1, X1
	XORQ DI, DI
loop:
	VCVTPS2PD (CX)(DI*4), Y2
	VCVTPS2PD (DX)(DI*4), Y3
	VSUBPD Y2, Y3, Y3
	VMULPD Y0, Y3, Y3
	VADDPD Y2, Y3, Y3
	VCVTPS2PD (AX)(DI*4), Y4
	VCVTPS2PD (BX)(DI*4), Y5
	VMULPD Y3, Y4, Y4
	VMULPD Y3, Y5, Y5
	VUNPCKLPD Y5, Y4, Y6
	VUNPCKHPD Y5, Y4, Y7
	VADDPD X6, X1, X1
	VADDPD X7, X1, X1
	VEXTRACTF128 $1, Y6, X6
	VEXTRACTF128 $1, Y7, X7
	VADDPD X6, X1, X1
	VADDPD X7, X1, X1
	ADDQ $4, DI
	CMPQ DI, SI
	JL loop
	VMOVSD X1, left+48(FP)
	VMOVHPD X1, right+56(FP)
	VZEROUPPER
	RET
