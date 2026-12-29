package hostabi

import (
	"os"
	"strings"
	"sync/atomic"
	"unsafe"
)

// Direct calls: functions the engine calls so often (hundreds of thousands of
// times a second) that the way through a Go thunk is a real part of a frame.
//
// Two kinds are bound straight into the engine's GOT instead, like the gl*
// functions: plain functions whose bionic and glibc versions agree on every
// argument and result, which go to the PC's own vectorised C library, and
// short machine code for the thread-local lookups (fastCode below).
//
// Not here: anything that reports errors through errno (the guest reads its
// own errno, not glibc's), long double functions (128-bit on Android), and
// anything using a structure that differs between the two libraries.

// directLibc maps a bionic name to the glibc function behind it. The bionic
// memcpy tolerates overlap in practice, so it gets memmove.
var directLibc = map[string]string{
	"memcpy": "memmove", "__memcpy_chk": "__memmove_chk",
	// bionic's own fortified names: the extra size argument is ignored
	"__strlen_chk": "strlen", "__strchr_chk": "strchr",
	// CLOCK_* ids are the kernel's in both; glibc answers from the vDSO
	// without entering the kernel
	"clock_gettime": "clock_gettime",
}

const directLibcSame = `memmove memset memcmp memchr memrchr strlen strnlen strcpy strncpy
	strcat strncat strcmp strncmp strcasecmp strncasecmp strchr strrchr strstr strcspn strspn
	strpbrk __memmove_chk __memset_chk __strcpy_chk __strncpy_chk __strcat_chk wcslen wmemchr
	wmemcmp gettimeofday time sched_yield sched_getcpu`

const directLibm = `sin cos tan asin acos atan atan2 sinh cosh tanh exp exp2 expm1 log log2 log10
	log1p cbrt pow hypot floor ceil round trunc rint nearbyint sqrt fabs fmod remainder copysign fma
	erf erfc sinf cosf tanf asinf acosf atanf atan2f sinhf coshf tanhf expf exp2f logf log2f log10f
	powf hypotf cbrtf floorf ceilf roundf truncf rintf nearbyintf sqrtf fabsf fmodf remainderf
	copysignf fmaf erff erfcf nextafterf ldexp ldexpf modf modff frexp frexpf sincos sincosf
	lround lroundf llround llroundf`

// UseDirectCalls binds them. Call it before the engine is loaded, and only for
// x86-64 engines: the ARM64 mode's emulator has its own versions.
// RBXRT_NO_DIRECT=1 leaves everything on the Go versions, to compare.
func UseDirectCalls() {
	if os.Getenv("RBXRT_NO_DIRECT") != "" || debugTLS || debugClock {
		return
	}
	bind := func(lib uintptr, guest, host string) {
		if _, ours := hostFuncs[guest]; !ours || lib == 0 {
			return
		}
		// dlsym, not the symbol table: glibc picks the version for this CPU
		if a := hostDlsym(lib, host); a != 0 {
			delete(hostFuncs, guest)
			RegisterRawSymbol(guest, a)
		}
	}
	libc := hostDlopen("libc.so.6", rtldNow)
	for guest, host := range directLibc {
		bind(libc, guest, host)
	}
	for _, n := range strings.Fields(directLibcSame) {
		bind(libc, n, n)
	}
	libm := hostDlopen("libm.so.6", rtldNow)
	for _, n := range strings.Fields(directLibm) {
		bind(libm, n, n)
	}

	fastTLS = true
	for _, n := range []string{"pthread_getspecific", "pthread_self", "__errno", "pthread_once"} {
		fn, ok := hostFuncs[n]
		if !ok {
			continue
		}
		a := fastCode(n, mkThunk(funcAddr(fn)))
		delete(hostFuncs, n)
		RegisterRawSymbol(n, a)
	}
	arenaMakeExec()
}

// Thread-local fast path. Every guest stack's mapping starts with an array of
// the thread's pthread_setspecific values, at a fixed distance below the
// stack's base, which guest code finds through g.stack.lo as the thunks do.
// The table in sys.go stays the complete record (destructors, later keys).
const (
	fastTLSKeys   = 4096
	fastTLSSize   = fastTLSKeys * 8
	fastTLSOffset = guestGuardSize + fastTLSSize // base - this: the array

	guestSelfSlot = 48 // base - 48: the thread's pthread_self(), 0 until asked
)

var fastTLS bool

func fastTLSSlot(base uintptr, key uint32) *uintptr {
	return (*uintptr)(unsafe.Pointer(base - fastTLSOffset + uintptr(key)*8))
}

// fastTLSSet stores a value for the calling guest thread.
func fastTLSSet(g uintptr, key uint32, val uintptr) {
	if fastTLS && key < fastTLSKeys {
		atomic.StoreUintptr(fastTLSSlot(*(*uintptr)(unsafe.Pointer(g)), key), val)
	}
}

// fastTLSDrop clears a deleted key in every thread.
func fastTLSDrop(key uint32) {
	if !fastTLS || key >= fastTLSKeys {
		return
	}
	gsMu.Lock()
	defer gsMu.Unlock()
	for _, gs := range gsMap {
		if gs.base != 0 {
			atomic.StoreUintptr(fastTLSSlot(gs.base, key), 0)
		}
	}
}

// fastTLSClear empties a finished thread's array, with its stack's lock held.
func fastTLSClear(gs *guestStack) {
	if !fastTLS || gs == nil || gs.base == 0 {
		return
	}
	for k := uint32(0); k < fastTLSKeys; k++ {
		if p := fastTLSSlot(gs.base, k); *p != 0 {
			atomic.StoreUintptr(p, 0)
		}
	}
}

// fastCode writes the machine code for name; what it cannot answer it passes
// to slow, the function's ordinary thunk.
func fastCode(name string, slow uintptr) uintptr {
	loadG := func(reg byte) []byte { // movq %fs:-8, reg (0 rax, 3 r11)
		if reg == 0 {
			return []byte{0x64, 0x48, 0x8B, 0x04, 0x25, 0xF8, 0xFF, 0xFF, 0xFF}
		}
		return []byte{0x64, 0x4C, 0x8B, 0x1C, 0x25, 0xF8, 0xFF, 0xFF, 0xFF}
	}
	var c []byte
	switch name {
	case "pthread_getspecific":
		c = append(c, loadG(3)...)
		c = append(c, 0x4D, 0x8B, 0x1B) // movq (%r11), %r11      g.stack.lo
		c = append(c, 0x89, 0xF8)       // movl %edi, %eax
		c = append(c, 0x3D, 0, 0, 0, 0) // cmpl $fastTLSKeys, %eax
		put32(c[len(c)-4:], fastTLSKeys)
		c = append(c, 0x73, 0x09)                         // jae slow
		c = append(c, 0x49, 0x8B, 0x84, 0xC3, 0, 0, 0, 0) // movq -off(%r11,%rax,8), %rax
		off := int32(-fastTLSOffset)
		put32(c[len(c)-4:], uint32(off))
		c = append(c, 0xC3) // ret
	case "pthread_self":
		c = append(c, loadG(0)...)
		c = append(c, 0x48, 0x8B, 0x00)                      // movq (%rax), %rax
		c = append(c, 0x48, 0x8B, 0x40, 0x100-guestSelfSlot) // movq -48(%rax), %rax
		c = append(c, 0x48, 0x85, 0xC0)                      // testq %rax, %rax
		c = append(c, 0x74, 0x01)                            // jz slow
		c = append(c, 0xC3)
	case "__errno":
		c = append(c, loadG(0)...)
		c = append(c, 0x48, 0x8B, 0x00)                 // movq (%rax), %rax
		c = append(c, 0x48, 0x83, 0xE8, guestErrnoSlot) // subq $32, %rax
		c = append(c, 0xC3)
	case "pthread_once":
		c = append(c, 0x83, 0x3F, 0x02) // cmpl $2, (%rdi)
		c = append(c, 0x75, 0x03)       // jne slow
		c = append(c, 0x31, 0xC0, 0xC3) // xorl %eax, %eax; ret
	default:
		return slow
	}
	c = append(c, movR11Prefix...)
	c = append(c, make([]byte, 8)...)
	put64(c[len(c)-8:], slow)
	c = append(c, 0x41, 0xFF, 0xE3) // jmpq *%r11
	b := codeArena((len(c) + 15) &^ 15)
	copy(b, c)
	return uintptr(unsafe.Pointer(&b[0]))
}
