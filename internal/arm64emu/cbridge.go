//go:build arm64emu

package arm64emu

// The emulator's folder comes from build-arm64.sh, in CGO_CFLAGS (-I<dir>)
// and CGO_LDFLAGS (<dir>/libarm64emu.a): ../arm64emu, or $ARM64EMU.
//
// C helpers (cgo forbids C definitions in the file that exports Go functions,
// so they live here; arm64emu.go has the exports).

/*
#cgo LDFLAGS: -lm -lpthread
#include <stddef.h>
#include <stdlib.h>
#include "arm64emu.h"

extern int rbxrtArm64Resolve(char* name, uint64_t* value);
extern void rbxrtArm64Callback(Cpu* cpu, int64_t id);
extern void rbxrtArm64Export(char* name, uint64_t address, void* ctx);

static void listExports(void) { a64_exports((void (*)(const char*, uint64_t, void*))rbxrtArm64Export, NULL); }

static void setup(void) { a64_set_resolver((A64Resolver)rbxrtArm64Resolve, (A64Callback)rbxrtArm64Callback); a64_catch_crashes(); }
static size_t offsetSP(void) { return offsetof(Cpu, sp); }
static size_t offsetVR(void) { return offsetof(Cpu, vr); }
*/
import "C"

func setup()                     { C.setup() }
func listExports()               { C.listExports() }
func cOffsets() (sp, vr uintptr) { return uintptr(C.offsetSP()), uintptr(C.offsetVR()) }
