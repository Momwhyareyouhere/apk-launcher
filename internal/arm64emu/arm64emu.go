//go:build arm64emu

// Package arm64emu connects rbxrt to the ARM64 emulator in ~/arm64emu (built
// there as libarm64emu.a by `make libarm64emu.a`). It only wraps the C
// interface (arm64emu.h); what the imports and callbacks mean is decided by
// the package that sets Resolve and Callback (hostabi, file arm64emu.go).
//
// It is a package of its own because Go does not allow cgo in a package that
// has Go assembly files, which hostabi has.
package arm64emu

/*
#include <stdlib.h>
#include "arm64emu.h"
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// What an imported name is (A64_* in arm64emu.h)
const (
	None     = 0
	Callback = 1 // value: a callback id
	Native   = 2 // value: address of a native x86-64 function
	Data     = 3 // value: address of a variable
)

// Regs is the start of the emulator's Cpu struct (cpu.h): the registers a
// bridge reads and writes. Init checks that the layout matches the C one.
type Regs struct {
	X          [31]uint64 // x0..x30
	SP, PC     uint64
	N, Z, C, V int32
	VR         [32][16]byte // v0..v31
}

var (
	// ResolveFunc answers where an imported name comes from.
	ResolveFunc func(name string) (kind int, value uint64)
	// CallbackFunc runs callback id with the arguments in r (and writes the result there).
	CallbackFunc func(r *Regs, id int64)
)

// Init checks the register layout and connects the emulator to ResolveFunc and CallbackFunc.
func Init() {
	sp, vr := cOffsets()
	if sp != unsafe.Offsetof(Regs{}.SP) || vr != unsafe.Offsetof(Regs{}.VR) {
		panic(fmt.Sprintf("arm64emu: register layout differs from cpu.h (sp %d/%d, vr %d/%d)",
			sp, unsafe.Offsetof(Regs{}.SP), vr, unsafe.Offsetof(Regs{}.VR)))
	}
	setup()
}

func cpu(r *Regs) *C.Cpu { return (*C.Cpu)(unsafe.Pointer(r)) }

// NewThread returns registers and a stack (stackSize bytes, 0 = 1 MB) for one caller.
func NewThread(stackSize int) *Regs {
	return (*Regs)(unsafe.Pointer(C.a64_new_thread(C.size_t(stackSize))))
}

// Load loads an ARM64 shared library and runs its constructors.
func Load(r *Regs, path string) error {
	cs := C.CString(path)
	defer C.free(unsafe.Pointer(cs))
	if C.a64_load(cpu(r), cs) != 0 {
		return fmt.Errorf("arm64emu: cannot load %s", path)
	}
	return nil
}

// Symbol returns an export of a loaded library, or 0.
func Symbol(name string) uintptr {
	cs := C.CString(name)
	defer C.free(unsafe.Pointer(cs))
	return uintptr(C.a64_symbol(cs))
}

// LibrarySymbol returns an export of one library (loaded already, or loaded
// now), not of those it depends on, or 0.
func LibrarySymbol(r *Regs, path, name string) uintptr {
	cp, cn := C.CString(path), C.CString(name)
	defer C.free(unsafe.Pointer(cp))
	defer C.free(unsafe.Pointer(cn))
	lib := C.a64_open(cpu(r), cp)
	if lib == nil {
		return 0
	}
	return uintptr(C.a64_library_symbol(lib, cn))
}

// Run runs the ARM64 function fn on r until it returns. Its arguments are in
// r's registers already. (Passing an array to C instead would allocate it.)
func Run(r *Regs, fn uintptr) uint64 {
	return uint64(C.a64_call(cpu(r), C.uint64_t(fn), nil, 0))
}

var exportsSeen map[string]uintptr

// Exports returns every export of the loaded libraries, by name.
func Exports() map[string]uintptr {
	exportsSeen = map[string]uintptr{}
	listExports()
	m := exportsSeen
	exportsSeen = nil
	return m
}

//export rbxrtArm64Export
func rbxrtArm64Export(name *C.char, address C.uint64_t, _ unsafe.Pointer) {
	n := C.GoString(name)
	if _, dup := exportsSeen[n]; !dup { // the first library wins, as in the lookup
		exportsSeen[n] = uintptr(address)
	}
}

// JITFlush forgets all translated code, after code was changed.
func JITFlush() { C.a64_jit_flush() }

// DumpThreads prints where every emulated thread is (to stderr): its PC, its
// return address and the host function it is in. For finding hangs.
func DumpThreads() { C.a64_dump_threads() }

// Errno returns where the ARM64 code's errno is for the thread with registers r.
func Errno(r *Regs) *int32 { return (*int32)(unsafe.Pointer(C.a64_errno(cpu(r)))) }

// NativeStub returns an ARM64 address that, when called, calls the native
// (x86-64) function fn with the ARM64 call's arguments.
func NativeStub(fn uintptr, name string) uintptr {
	cs := C.CString(name)
	defer C.free(unsafe.Pointer(cs))
	return uintptr(C.a64_native_stub(C.uint64_t(fn), cs))
}

// Instructions returns how many ARM64 instructions all threads ran so far.
func Instructions() uint64 { return uint64(C.a64_instructions()) }

// CallbackStub returns an ARM64 address that, when called, runs callback id.
func CallbackStub(id int64, name string) uintptr {
	cs := C.CString(name)
	defer C.free(unsafe.Pointer(cs))
	return uintptr(C.a64_callback_stub(C.int64_t(id), cs))
}

//export rbxrtArm64Resolve
func rbxrtArm64Resolve(name *C.char, value *C.uint64_t) C.int {
	if ResolveFunc == nil {
		return None
	}
	kind, v := ResolveFunc(C.GoString(name))
	*value = C.uint64_t(v)
	return C.int(kind)
}

//export rbxrtArm64Callback
func rbxrtArm64Callback(c *C.Cpu, id C.int64_t) {
	CallbackFunc((*Regs)(unsafe.Pointer(c)), int64(id))
}
