#include "textflag.h"

// Called as a C function with DI pointing at a frame: loads the registers and the stack as the frame says, calls the
// function, and stores what came back.
TEXT callFrame<>(SB),NOSPLIT|NOFRAME,$0-0
	PUSHQ	BP
	MOVQ	SP, BP
	PUSHQ	BX
	PUSHQ	R12
	SUBQ	$64, SP
	MOVQ	DI, BX
	MOVQ	136(BX), AX
	MOVQ	AX, 0(SP)
	MOVQ	144(BX), AX
	MOVQ	AX, 8(SP)
	MOVQ	152(BX), AX
	MOVQ	AX, 16(SP)
	MOVQ	160(BX), AX
	MOVQ	AX, 24(SP)
	MOVQ	168(BX), AX
	MOVQ	AX, 32(SP)
	MOVQ	176(BX), AX
	MOVQ	AX, 40(SP)
	MOVQ	184(BX), AX
	MOVQ	AX, 48(SP)
	MOVQ	192(BX), AX
	MOVQ	AX, 56(SP)
	MOVQ	72(BX), X0
	MOVQ	80(BX), X1
	MOVQ	88(BX), X2
	MOVQ	96(BX), X3
	MOVQ	104(BX), X4
	MOVQ	112(BX), X5
	MOVQ	120(BX), X6
	MOVQ	128(BX), X7
	MOVQ	0(BX), R11
	MOVQ	8(BX), DI
	MOVQ	16(BX), SI
	MOVQ	24(BX), DX
	MOVQ	32(BX), CX
	MOVQ	40(BX), R8
	MOVQ	48(BX), R9
	MOVL	$8, AX
	CALL	R11
	MOVQ	AX, 200(BX)
	MOVQ	DX, 208(BX)
	MOVQ	X0, 216(BX)
	MOVQ	X1, 224(BX)
	ADDQ	$64, SP
	POPQ	R12
	POPQ	BX
	POPQ	BP
	RET

GLOBL	·callFrameAddr(SB), RODATA, $8
DATA	·callFrameAddr+0(SB)/8, $callFrame<>(SB)
