#include "textflag.h"

// Guest signal delivery (signals.go).

// sigKickHandler is the host handler of kickSignal, entered by the kernel
// with the C ABI (DI = signal, SI = siginfo, DX = ucontext) on the thread's
// signal stack. If the interrupted instruction is in guest code it makes the
// thread resume in sigDivertTramp instead, with the interrupted RIP pushed on
// the guest stack below the red zone. Otherwise it does nothing: an
// interrupted wait returns EINTR, and Go code is left alone.
TEXT sigKickHandler<>(SB), NOSPLIT|NOFRAME, $0
	MOVQ 168(DX), AX // uc_mcontext.gregs[REG_RIP]
	MOVQ ·guestCodeN(SB), CX
	LEAQ ·guestCodeRanges(SB), R8
kh_loop:
	TESTQ CX, CX
	JZ kh_out
	CMPQ AX, 0(R8)
	JCS kh_next
	CMPQ AX, 8(R8)
	JCS kh_divert
kh_next:
	ADDQ $16, R8
	DECQ CX
	JMP kh_loop
kh_divert:
	MOVQ 160(DX), R9 // REG_RSP
	SUBQ $136, R9    // red zone (128) and the return slot
	MOVQ AX, 0(R9)
	MOVQ R9, 160(DX)
	MOVQ ·sigDivertPC(SB), AX
	MOVQ AX, 168(DX)
kh_out:
	RET

TEXT sigRestorer<>(SB), NOSPLIT|NOFRAME, $0
	MOVQ $15, AX // rt_sigreturn
	SYSCALL
	RET

TEXT ·sigKickHandlerAddr(SB), NOSPLIT, $0-8
	LEAQ sigKickHandler<>(SB), AX
	MOVQ AX, ret+0(FP)
	RET

TEXT ·sigRestorerAddr(SB), NOSPLIT, $0-8
	LEAQ sigRestorer<>(SB), AX
	MOVQ AX, ret+0(FP)
	RET

TEXT ·sigDivertTrampAddr(SB), NOSPLIT, $0-8
	LEAQ ·sigDivertTramp(SB), AX
	MOVQ AX, ret+0(FP)
	RET
