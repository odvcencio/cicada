//go:build !tinygo && !purego && !race

#include "textflag.h"

// Process four independent columns. Keep multiplies and additions
// separate, including addition of positive zero in the newest quarter.
TEXT ·overlap4(SB), NOSPLIT, $0-40
	MOVQ acc+0(FP), AX
	MOVQ input+8(FP), BX
	MOVQ window+16(FP), CX
	MOVQ hop+24(FP), DX
	MOVQ DX, DI
	ANDQ $-4, DI
	XORQ SI, SI
	VXORPD Y0, Y0, Y0
	VXORPD Y1, Y1, Y1
columns:
	LEAQ (SI)(DX*1), R8
	LEAQ (R8)(DX*1), R9
	LEAQ (R9)(DX*1), R10
	VCVTPS2PD (BX)(SI*4), Y2
	VCVTPS2PD (BX)(R8*4), Y3
	VCVTPS2PD (BX)(R9*4), Y4
	VCVTPS2PD (BX)(R10*4), Y5
	VMULPD (CX)(SI*8), Y2, Y2
	VMULPD (CX)(R8*8), Y3, Y3
	VMULPD (CX)(R9*8), Y4, Y4
	VMULPD (CX)(R10*8), Y5, Y5
	VADDPD (AX)(SI*8), Y2, Y6
	VADDPD (AX)(R8*8), Y3, Y7
	VADDPD (AX)(R9*8), Y4, Y8
	VADDPD Y5, Y0, Y9
	VMOVUPD Y6, (AX)(R10*8)
	VMOVUPD Y7, (AX)(SI*8)
	VMOVUPD Y8, (AX)(R8*8)
	VMOVUPD Y9, (AX)(R9*8)
	// This reduction checks finiteness only. It never enters the audio.
	VADDPD Y2, Y3, Y2
	VADDPD Y4, Y5, Y4
	VADDPD Y2, Y4, Y2
	VADDPD Y2, Y1, Y1
	ADDQ $4, SI
	CMPQ SI, DI
	JL columns
	VEXTRACTF128 $1, Y1, X2
	VADDPD X1, X2, X1
	VHADDPD X1, X1, X1
	VMOVSD X1, sum+32(FP)
	VZEROUPPER
	RET

// Divide at double precision before rounding once to each output sample.
// A reciprocal multiply can round differently near the midpoint.
TEXT ·normalize4(SB), NOSPLIT, $0-48
	MOVQ l+0(FP), AX
	MOVQ r+8(FP), BX
	MOVQ weight+16(FP), CX
	MOVQ left+24(FP), DX
	MOVQ right+32(FP), SI
	MOVQ n+40(FP), DI
	XORQ R8, R8
samples:
	VMOVUPD (AX)(R8*8), Y0
	VMOVUPD (BX)(R8*8), Y1
	VMOVUPD (CX)(R8*8), Y2
	VDIVPD Y2, Y0, Y0
	VDIVPD Y2, Y1, Y1
	VCVTPD2PSY Y0, X0
	VCVTPD2PSY Y1, X1
	VMOVUPS X0, (DX)(R8*4)
	VMOVUPS X1, (SI)(R8*4)
	ADDQ $4, R8
	CMPQ R8, DI
	JL samples
	VZEROUPPER
	RET
