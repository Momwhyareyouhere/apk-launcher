//go:build arm64emu

package hostabi

// The ARM64 mode: runs the arm64-v8a build of the Roblox engine in the
// ARM64 emulator (~/arm64emu) instead of the x86_64 build natively.
//
// The emulator runs the ARM64 instructions; everything the engine asks of
// "Android" still comes from rbxrt. Three bridges connect them:
//
//   - Imports. When the emulator loads the engine it asks rbxrtArm64Resolve
//     for each imported name. Go host functions (hostFuncs) become callback
//     stubs; native host functions (the GPU libraries) become native stubs,
//     which the emulator calls directly with the x86-64 calling convention;
//     data objects keep their address. A few functions whose arguments ARM64
//     passes differently (printf & co, see arm64emu/hostlib.c) stay with the
//     emulator's own C library.
//
//   - Calls into Go. A callback stub lands in rbxrtArm64Callback, which reads
//     the arguments from the ARM64 registers (x0..x7 for whole numbers and
//     pointers, v0..v7 for float/double, the rest on the stack) and calls the
//     Go function through reflect, then puts the result in x0 or v0.
//
//   - Calls into the guest. guestCall (stack.go) sends every CallGuest* to the
//     emulator. Each goroutine gets its own ARM64 registers and stack; a call
//     made from inside a callback continues on the calling thread's registers,
//     exactly as nested calls do natively.
//
// JNI gets its own interface tables made of callback stubs, so the guest's
// env->functions->X(...) lands in the same jniEnvFn/jniVMFn as on x86_64.

import (
	"fmt"
	"math"
	"os"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"apk-launcher/internal/arm64emu"
)

const (
	arm64JNIEnvBase = 1 << 20 // callback ids for the JNIEnv table: base + index
	arm64JNIVMBase  = 2 << 20 // ... and for the JavaVM table
	arm64RawBase    = 3 << 20 // ... and for arm64Raw functions
)

// arm64Raw are functions whose ARM64 arguments the generic bridge cannot read
// (variable argument lists): they get the registers themselves. rbxrt's scanf
// engine reads arguments through an x86-64 va_list; scanf's arguments are all
// pointers, so an x86-64-style list over the ARM64 registers and stack works.
var arm64RawNames = []string{"sscanf", "fscanf", "scanf", "vsscanf", "mallinfo", "mallinfo2"}

var arm64Raw = map[string]func(r *arm64emu.Regs){
	"sscanf": func(r *arm64emu.Regs) {
		if arm64Verbose {
			fmt.Fprintf(os.Stderr, "rbxrt: arm64: sscanf(%q, %q)\n", cstr(uintptr(r.X[0])), cstr(uintptr(r.X[1])))
		}
		v, keep := arm64ScanArgs(r, 2)
		r.X[0] = uint64(runSscanf(uintptr(r.X[0]), uintptr(r.X[1]), v))
		runtime.KeepAlive(keep)
	},
	"fscanf": func(r *arm64emu.Regs) {
		v, keep := arm64ScanArgs(r, 2)
		r.X[0] = uint64(runFscanf(uintptr(r.X[0]), uintptr(r.X[1]), v))
		runtime.KeepAlive(keep)
	},
	"scanf": func(r *arm64emu.Regs) {
		v, keep := arm64ScanArgs(r, 1)
		r.X[0] = uint64(runFscanf(stdinPtr, uintptr(r.X[0]), v))
		runtime.KeepAlive(keep)
	},
	"vsscanf": func(r *arm64emu.Regs) {
		r.X[0] = uint64(runSscanf(uintptr(r.X[0]), uintptr(r.X[1]), arm64VaList(uintptr(r.X[2]))))
	},
	// struct mallinfo is returned in memory. x86-64 passes that memory's
	// address as a hidden first argument (rdi, which goMallinfo expects);
	// ARM64 passes it in x8 and leaves x0 for the real arguments.
	"mallinfo":  func(r *arm64emu.Regs) { goMallinfo(uintptr(r.X[8])) },
	"mallinfo2": func(r *arm64emu.Regs) { goMallinfo(uintptr(r.X[8])) },
}

// arm64ScanArgs makes an x86-64 va_list over the integer arguments that follow
// the `fixed` named ones: the rest of x0..x7 first, then the ARM64 stack.
// scanf's arguments are all pointers, so only integer slots are needed.
//
// The va_list refers to its memory by address only (a uintptr), which the
// garbage collector does not see: the caller keeps the second result alive
// (runtime.KeepAlive) until scanf is done. Heap memory does not move in Go.
func arm64ScanArgs(r *arm64emu.Regs, fixed int) (*vaList, *arm64ScanBuf) {
	b := new(arm64ScanBuf)
	regs := r.X[fixed:8] // the variable arguments that came in registers
	n := copy(b.save[:], regs)
	v := &vaList{
		gpOffset: uint32(48 - 8*n), // the arguments fill the end of the 6 register slots
		fpOffset: 48,
		regSave:  uintptr(unsafe.Pointer(&b.save[0])) - uintptr(48-8*n),
		overflow: uintptr(r.SP), // the ARM64 stack arguments, 8 bytes each like x86-64's
	}
	if n < len(regs) {
		// One fixed argument (scanf): x7 is a 7th register argument, which
		// x86-64 would have put first on the stack. Copy it in front of the
		// stack arguments; the number of those comes from the format.
		count := arm64ScanCount(cstr(uintptr(r.X[fixed-1])))
		b.overflow = make([]uint64, 1+count)
		b.overflow[0] = regs[n]
		copy(b.overflow[1:], unsafe.Slice((*uint64)(unsafe.Pointer(uintptr(r.SP))), count))
		v.overflow = uintptr(unsafe.Pointer(&b.overflow[0]))
	}
	return v, b
}

type arm64ScanBuf struct {
	save     [6]uint64
	overflow []uint64
}

// arm64ScanCount counts the arguments a scanf format takes (an upper bound:
// every % that is not %% or a suppressed %*).
func arm64ScanCount(format string) int {
	n := 0
	for i := 0; i < len(format); i++ {
		if format[i] != '%' || i+1 >= len(format) {
			continue
		}
		switch format[i+1] {
		case '%':
			i++
		case '*':
		default:
			n++
		}
	}
	return n
}

// arm64VaList turns an ARM64 va_list { stack, grTop, vrTop, grOffs, vrOffs }
// into an x86-64 one for its integer arguments, without copying them.
func arm64VaList(p uintptr) *vaList {
	grTop := ld64(p + 8)
	grOffs := *(*int32)(unsafe.Pointer(p + 24))
	v := &vaList{gpOffset: 48, fpOffset: 48, overflow: ld64(p)}
	if grOffs < 0 {
		v.gpOffset = uint32(48 + grOffs)
		v.regSave = grTop - 48
	}
	return v
}

var (
	arm64Mu      sync.Mutex
	arm64Funcs   []reflect.Value                // callback id -> Go host function
	arm64Names   []string                       // callback id -> name, for messages
	arm64IDs     = map[string]int{}             // name -> callback id
	arm64CPUs    = map[uintptr]*arm64emu.Regs{} // goroutine -> its ARM64 registers when it calls the guest
	arm64Active  = map[uintptr]*arm64emu.Regs{} // goroutine -> registers of the guest call it is serving right now
	arm64EnvTab  []uintptr
	arm64VMTab   []uintptr
	arm64Verbose = os.Getenv("RBXRT_ARM64_VERBOSE") != ""
)

// Arm64Init switches the process to the ARM64 mode. Call it before loading.
func Arm64Init() {
	jniOnce.Do(jniInit)
	// JNI tables made of ARM64 callback stubs; the guest-visible JavaVM* and
	// JNIEnv* keep pointing at jniVMSlot / per-thread copies of jniEnvSlot.
	arm64EnvTab = make([]uintptr, jniEnvTableLen)
	arm64VMTab = make([]uintptr, jniVMTableLen)
	for i := range arm64EnvTab {
		arm64EnvTab[i] = arm64Stub(arm64JNIEnvBase+i, fmt.Sprintf("JNIEnv function %d", i))
	}
	for i := range arm64VMTab {
		arm64VMTab[i] = arm64Stub(arm64JNIVMBase+i, fmt.Sprintf("JavaVM function %d", i))
	}
	jniEnvSlot = uintptr(unsafe.Pointer(&arm64EnvTab[0]))
	jniVMSlot = uintptr(unsafe.Pointer(&arm64VMTab[0]))

	guestCall = arm64GuestCall
	vaListArgs = arm64VaListArgs
	arm64emu.ResolveFunc = arm64Resolve
	arm64emu.CallbackFunc = arm64Callback
	arm64emu.Init()
}

func arm64Stub(id int, name string) uintptr { return arm64emu.CallbackStub(int64(id), name) }

// Arm64Load loads an arm64-v8a shared library into the emulator and runs its
// constructors.
func Arm64Load(path string) error { return arm64emu.Load(arm64CPU(), path) }

// Arm64Symbol returns the address of an export of a loaded ARM64 library.
func Arm64Symbol(name string) uintptr { return arm64emu.Symbol(name) }

// Arm64LibrarySymbol returns an export of that library itself.
func Arm64LibrarySymbol(path, name string) uintptr {
	return arm64emu.LibrarySymbol(arm64CPU(), path, name)
}

func init() { librarySymbolArm64 = Arm64LibrarySymbol }

// Arm64Instructions returns how many ARM64 instructions ran so far.
func Arm64Instructions() uint64 { return arm64emu.Instructions() }

// Arm64DumpThreads prints where every emulated ARM64 thread is.
func Arm64DumpThreads() { arm64emu.DumpThreads() }

// Arm64LibStamp names the linked emulator build (checksum of libarm64emu.a).
func Arm64LibStamp() string { return arm64emu.LibStamp }

// Arm64Exports returns every export of the loaded ARM64 libraries.
func Arm64Exports() map[string]uintptr { return arm64emu.Exports() }

// arm64CPU returns the ARM64 registers for a guest call from this goroutine.
func arm64CPU() *arm64emu.Regs {
	g := getg()
	arm64Mu.Lock()
	defer arm64Mu.Unlock()
	if c := arm64Active[g]; c != nil {
		return c // a call from inside a callback: continue on that thread
	}
	c := arm64CPUs[g]
	if c == nil {
		c = arm64emu.NewThread(8 << 20)
		arm64CPUs[g] = c
	}
	return c
}

func arm64GuestCall(fn uintptr, ints []uintptr, floats []float32) uintptr {
	cpu := arm64CPU()
	args := make([]uint64, len(ints))
	for i, v := range ints {
		args[i] = uint64(v) // more than 8 would go on the stack; no caller needs it yet
	}
	for i, f := range floats {
		cpu.VR[i] = [16]byte{}
		*(*float32)(unsafe.Pointer(&cpu.VR[i][0])) = f
	}
	return uintptr(arm64emu.Call(cpu, fn, args))
}

// arm64VaListArgs reads the first three arguments from an ARM64 va_list
// { stack, grTop, vrTop, grOffs, vrOffs }: whole numbers and pointers from the
// saved x registers, then the stack; floats and doubles (kinds 'F', 'D') from
// the saved v registers (16 bytes each), then the stack. A float comes back as
// its 32 bits (a variadic float travels as a double), like in a jvalue.
// The va_list itself is not advanced.
func arm64VaListArgs(p uintptr, kinds []byte) []uintptr {
	stack, grTop, vrTop := ld64(p), ld64(p+8), ld64(p+16)
	grOffs := *(*int32)(unsafe.Pointer(p + 24))
	vrOffs := *(*int32)(unsafe.Pointer(p + 28))
	out := make([]uintptr, len(kinds))
	for i, k := range kinds {
		if k == 0 {
			break
		}
		if k == 'F' || k == 'D' {
			if vrOffs < 0 {
				out[i] = ld64(vrTop + uintptr(int64(vrOffs)))
				vrOffs += 16
			} else {
				out[i] = ld64(stack)
				stack += 8
			}
			if k == 'F' {
				out[i] = uintptr(math.Float32bits(float32(math.Float64frombits(uint64(out[i])))))
			}
			continue
		}
		if grOffs < 0 {
			out[i] = ld64(grTop + uintptr(int64(grOffs)))
			grOffs += 8
		} else {
			out[i] = ld64(stack)
			stack += 8
		}
	}
	return out
}

func arm64Resolve(n string) (kind int, value uint64) {
	if strings.HasPrefix(n, "lib:") { // dlopen of an Android library: does rbxrt provide it?
		if h := VirtualLibrary(n[4:]); h != 0 {
			return arm64emu.Data, uint64(h)
		}
		return arm64emu.None, 0
	}
	for i, raw := range arm64RawNames {
		if raw == n {
			return arm64emu.Callback, uint64(arm64RawBase + i)
		}
	}
	arm64Mu.Lock()
	defer arm64Mu.Unlock()
	if id, ok := arm64IDs[n]; ok {
		return arm64emu.Callback, uint64(id)
	}
	fn, ok := arm64Overrides[n] // layout conversions (arm64structs.go) first
	if !ok {
		fn, ok = hostFuncs[n]
	}
	if ok {
		if !arm64Callable(reflect.TypeOf(fn)) {
			if arm64Verbose {
				fmt.Fprintf(os.Stderr, "rbxrt: arm64: %s has a signature the bridge cannot call\n", n)
			}
			return arm64emu.None, 0
		}
		id := len(arm64Funcs)
		arm64Funcs = append(arm64Funcs, reflect.ValueOf(fn))
		arm64Names = append(arm64Names, n)
		arm64IDs[n] = id
		return arm64emu.Callback, uint64(id)
	}
	if _, ok := variadicID[n]; ok {
		return arm64emu.None, 0 // rbxrt's versions read x86-64 registers; the emulator has ARM64 ones
	}
	symMu.Lock()
	a, ok := rawSyms[n]
	symMu.Unlock()
	if !ok && rawResolver != nil {
		a, ok = rawResolver(n)
	}
	if !ok {
		a, ok = rawCodeSymbol(n)
	}
	if ok && a != 0 {
		return arm64emu.Native, uint64(a)
	}
	if d, ok := dataThunks()[n]; ok {
		return arm64emu.Data, uint64(d)
	}
	return arm64emu.None, 0
}

// arm64Callable reports whether the bridge can call a function of type t:
// whole-number, pointer and float parameters, and at most one result of those.
func arm64Callable(t reflect.Type) bool {
	if t.Kind() != reflect.Func || t.IsVariadic() || t.NumOut() > 1 {
		return false
	}
	ok := func(k reflect.Kind) bool {
		switch k {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
			reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
			reflect.UnsafePointer, reflect.Bool, reflect.Float32, reflect.Float64:
			return true
		}
		return false
	}
	for i := 0; i < t.NumIn(); i++ {
		if !ok(t.In(i).Kind()) {
			return false
		}
	}
	return t.NumOut() == 0 || ok(t.Out(0).Kind())
}

func init() {
	arm64ErrnoOf = func(g uintptr) *int32 {
		arm64Mu.Lock()
		cpu := arm64Active[g]
		arm64Mu.Unlock()
		if cpu == nil {
			return nil
		}
		return arm64emu.Errno(cpu)
	}
}

func arm64Callback(cpu *arm64emu.Regs, id int64) {
	// errno: while this goroutine serves cpu (arm64Active), errnoPtr gives
	// rbxrt's functions the emulated thread's own errno (arm64ErrnoOf).
	g := getg()
	arm64Mu.Lock()
	prev := arm64Active[g]
	arm64Active[g] = cpu
	arm64Mu.Unlock()
	defer func() {
		arm64Mu.Lock()
		if prev != nil {
			arm64Active[g] = prev
		} else {
			delete(arm64Active, g)
		}
		arm64Mu.Unlock()
	}()

	x := func(i int) uintptr { return uintptr(cpu.X[i]) }
	switch {
	case id >= arm64RawBase:
		arm64Raw[arm64RawNames[id-arm64RawBase]](cpu)
		return
	case id >= arm64JNIVMBase:
		cpu.X[0] = uint64(jniVMFn(uintptr(id-arm64JNIVMBase), x(0), x(1), x(2)))
		return
	case id >= arm64JNIEnvBase:
		v := uint64(jniEnvFn(uintptr(id-arm64JNIEnvBase), x(0), x(1), x(2), x(3), x(4), x(5)))
		cpu.X[0] = v
		// GetFloatField, CallDoubleMethod ...: the caller reads a float or
		// double result from v0. Callers of the other functions never read v0,
		// which a call may change anyway (the same as in abi_amd64.s).
		cpu.VR[0] = [16]byte{}
		*(*uint64)(unsafe.Pointer(&cpu.VR[0][0])) = v
		return
	}
	arm64Mu.Lock()
	fn, name := arm64Funcs[id], arm64Names[id]
	arm64Mu.Unlock()
	if arm64Verbose {
		fmt.Fprintf(os.Stderr, "rbxrt: arm64: -> %s\n", name)
	}

	t := fn.Type()
	in := make([]reflect.Value, t.NumIn())
	nextX, nextV, stack := 0, 0, uintptr(cpu.SP)
	nextInt := func() uint64 {
		if nextX < 8 {
			nextX++
			return cpu.X[nextX-1]
		}
		v := *(*uint64)(unsafe.Pointer(stack))
		stack += 8
		return v
	}
	nextFloat := func() (lo uint64) {
		if nextV < 8 {
			nextV++
			return *(*uint64)(unsafe.Pointer(&cpu.VR[nextV-1][0]))
		}
		v := *(*uint64)(unsafe.Pointer(stack))
		stack += 8
		return v
	}
	for i := range in {
		pt := t.In(i)
		v := reflect.New(pt).Elem()
		switch pt.Kind() {
		case reflect.Float32:
			v.SetFloat(float64(math.Float32frombits(uint32(nextFloat()))))
		case reflect.Float64:
			v.SetFloat(math.Float64frombits(nextFloat()))
		case reflect.Int, reflect.Int64:
			v.SetInt(int64(nextInt()))
		case reflect.Int32:
			v.SetInt(int64(int32(nextInt())))
		case reflect.Int16:
			v.SetInt(int64(int16(nextInt())))
		case reflect.Int8:
			v.SetInt(int64(int8(nextInt())))
		case reflect.Bool:
			v.SetBool(nextInt()&0xff != 0)
		case reflect.UnsafePointer:
			v.SetPointer(unsafe.Pointer(uintptr(nextInt())))
		default: // unsigned kinds
			v.SetUint(nextInt())
		}
		in[i] = v
	}
	out := fn.Call(in)
	if len(out) == 0 {
		return
	}
	r := out[0]
	switch r.Kind() {
	case reflect.Float32:
		cpu.VR[0] = [16]byte{}
		*(*float32)(unsafe.Pointer(&cpu.VR[0][0])) = float32(r.Float())
	case reflect.Float64:
		cpu.VR[0] = [16]byte{}
		*(*float64)(unsafe.Pointer(&cpu.VR[0][0])) = r.Float()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		cpu.X[0] = uint64(r.Int())
	case reflect.Bool:
		if r.Bool() {
			cpu.X[0] = 1
		} else {
			cpu.X[0] = 0
		}
	case reflect.UnsafePointer:
		cpu.X[0] = uint64(uintptr(r.UnsafePointer()))
	default:
		cpu.X[0] = r.Uint()
	}
}
