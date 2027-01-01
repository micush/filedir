#include "textflag.h"

TEXT dlopenTrampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_dlopen(SB)
TEXT dlsymTrampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_dlsym(SB)

GLOBL	·dlopenAddr(SB), RODATA, $8
DATA	·dlopenAddr+0(SB)/8, $dlopenTrampoline<>(SB)
GLOBL	·dlsymAddr(SB), RODATA, $8
DATA	·dlsymAddr+0(SB)/8, $dlsymTrampoline<>(SB)
