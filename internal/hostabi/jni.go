package hostabi

import (
	"fmt"
	"math"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"unicode/utf16"
	"unsafe"
)

// This file provides a host-side Java Native Interface environment. The guest
// (libroblox.so) is an Android JNI library: its real entry point is
// JNI_OnLoad(JavaVM*, void*), and the Java application drives the engine
// through the 557 Java_* native methods the library exports. A bare Linux host
// has no ART or Dalvik, so the runtime supplies the VM and environment the
// guest expects.
//
// The environment is two C-style interface tables:
//
//	JNINativeInterface (JNIEnv)  — 256 entries, offsets 0x00..0x7f8
//	JNIInvokeInterface (JavaVM)  — 8 entries,   offsets 0x00..0x38
//
// Every table entry is a trampoline that loads a function id into R10 and jumps
// to jniEntry (see abi_amd64.s), which saves the guest's SysV argument registers
// and calls goJNIEntry. A single dispatcher therefore covers every JNI function
// whatever its signature.
//
// Java classes, objects, method ids and field ids are opaque to native code, so
// the runtime represents them as small non-null integer handles and remembers
// what they denote. Nothing here invents Java behaviour: an unimplemented JNI
// call is logged once and returns a null/zero result, and what the guest does
// with that result is what actually drives progress.

// jniVersion16 is JNI_VERSION_1_6, the version Android reports and the version
// JNI_OnLoad asks for (GetEnv was called with 0x10006).
const jniVersion16 = 0x00010006

// JNINativeInterface indices (bionic ordering). Only the entries the host
// implements are named; the dispatcher handles whole ranges generically.
const (
	jniGetVersion              = 4
	jniFindClass               = 6
	jniExceptionOccurred       = 15
	jniExceptionClear          = 17
	jniNewGlobalRef            = 21
	jniDeleteGlobalRef         = 22
	jniDeleteLocalRef          = 23
	jniIsSameObject            = 24
	jniNewLocalRef             = 25
	jniAllocObject             = 27
	jniNewObject               = 28
	jniNewObjectV              = 29
	jniNewObjectA              = 30
	jniGetObjectClass          = 31
	jniIsInstanceOf            = 32
	jniGetMethodID             = 33
	jniGetFieldID              = 94
	jniGetStaticMethodID       = 113
	jniGetStaticFieldID        = 144
	jniNewString               = 163
	jniNewStringUTF            = 167
	jniGetStringUTFLength      = 168
	jniGetStringUTFChars       = 169
	jniReleaseStringUTFChars   = 170
	jniGetArrayLength          = 171
	jniRegisterNatives         = 215
	jniUnregisterNatives       = 216
	jniMonitorEnter            = 217
	jniMonitorExit             = 218
	jniGetJavaVM               = 219
	jniNewWeakGlobalRef        = 226
	jniDeleteWeakGlobalRef     = 227
	jniExceptionCheck          = 228
	jniNewDirectByteBuffer     = 229
	jniGetDirectBufferAddress  = 230
	jniGetDirectBufferCapacity = 231
	jniGetObjectRefType        = 232
)

// JNIInvokeInterface (JavaVM) indices.
const (
	jniDestroyJavaVM               = 3
	jniAttachCurrentThread         = 4
	jniDetachCurrentThread         = 5
	jniGetEnv                      = 6
	jniAttachCurrentThreadAsDaemon = 7
)

const (
	jniEnvTableLen = 256
	jniVMTableLen  = 8
	// VM trampolines use a disjoint id range so the dispatcher can tell which
	// interface a call arrived through.
	jniVMIDBase = 0x1000
)

// jniTarget is goJNIEntry's ABIInternal entry, published for assembly. A direct
// symbol reference from asm would bind to the ABI0 wrapper (see variadicTarget).
var jniTarget uintptr

func init() { jniTarget = funcAddr(goJNIEntry) }

// The JNI tables are built eagerly at package init: constructing them lazily
// (on the first JavaVM()/JNIEnvAddr() call) would rewrite the code arena while
// guest threads created by the constructors are already executing thunks, and
// nothing may render a live, guest-callable arena non-executable even for an
// instant (see codeArena). Building here keeps the tables fixed before main
// runs and is cheap (264 x 32-byte trampolines).
func init() { jniOnce.Do(jniInit) }

// jniEntryAddr and jniEntry are implemented in abi_amd64.s.
func jniEntryAddr() uintptr

var (
	jniOnce sync.Once

	// jniEnvTable/jniVMTable are the interface tables; the *Slot globals hold
	// each table's base address, and jniEnvAddr/jniVMAddr are the guest-visible
	// JNIEnv* / JavaVM* (JNI hands these out as pointers to a pointer to the
	// table).
	jniEnvTable []uintptr
	jniVMTable  []uintptr
	jniEnvSlot  uintptr
	jniVMSlot   uintptr
	jniEnvAddr  uintptr
	jniVMAddr   uintptr
)

// JavaVM returns a guest-visible JavaVM* for JNI_OnLoad, building the interface
// tables on first use.
func JavaVM() uintptr {
	jniOnce.Do(jniInit)
	return jniVMAddr
}

// JNIEnvAddr returns the guest-visible JNIEnv* the VM hands out for the
// current thread.
//
// A guest thread is modelled as a goroutine, and a JNIEnv is thread-specific:
// each thread must observe its own *env slot. This matters because the engine's
// generated bindings cache the interface table in *env — function 0x6d25f14
// writes *env = <per-thread table> after copying the caller's table into its
// own storage. With one shared slot, the first thread to run that code replaced
// every other thread's view of the table, so a later thread dereferenced the
// wrong entry (slot 228, which the generated table points back at the telemetry
// wrapper) and recursed into it until the re-entrancy guard fired _Exit(1000).
// A distinct slot per thread isolates that write.
func JNIEnvAddr() uintptr {
	jniOnce.Do(jniInit)
	return envSlotForCurrentThread()
}

// envSlotByG maps a goroutine's g pointer to its own JNIEnv slot: a single
// uintptr holding the interface-table base. Entries live as long as the guest
// thread does; releaseEnvSlot clears one when the goroutine exits so the reused
// g struct cannot inherit a stale env.
var (
	envSlotMu  sync.Mutex
	envSlotByG = map[uintptr]*uintptr{}
)

func envSlotForCurrentThread() uintptr {
	g := getg()
	envSlotMu.Lock()
	p := envSlotByG[g]
	if p == nil {
		p = new(uintptr)
		*p = jniEnvSlot
		envSlotByG[g] = p
	}
	envSlotMu.Unlock()
	return uintptr(unsafe.Pointer(p))
}

func releaseEnvSlot(g uintptr) {
	envSlotMu.Lock()
	delete(envSlotByG, g)
	envSlotMu.Unlock()
}

func jniInit() {
	jniEnvTable = make([]uintptr, jniEnvTableLen)
	jniVMTable = make([]uintptr, jniVMTableLen)
	for i := range jniEnvTable {
		jniEnvTable[i] = mkJNIThunk(uintptr(i))
	}
	for i := range jniVMTable {
		jniVMTable[i] = mkJNIThunk(uintptr(jniVMIDBase + i))
	}
	jniEnvSlot = uintptr(unsafe.Pointer(&jniEnvTable[0]))
	jniVMSlot = uintptr(unsafe.Pointer(&jniVMTable[0]))
	jniEnvAddr = uintptr(unsafe.Pointer(&jniEnvSlot))
	jniVMAddr = uintptr(unsafe.Pointer(&jniVMSlot))
	arenaMakeExec()
}

// mkJNIThunk emits a trampoline that loads id into R10 and jumps to jniEntry
// through an inline absolute slot. R10 is scratch under the SysV ABI, so
// clobbering it here is invisible to the guest; the callee-saved registers are
// preserved by jniEntry itself.
func mkJNIThunk(id uintptr) uintptr {
	b := codeArena(32)
	off := 0
	// MOVL $id, R10d  (41 BA imm32)
	b[off] = 0x41
	b[off+1] = 0xBA
	put32(b[off+2:], uint32(id))
	off += 6
	// JMP [RIP+0] followed by the 8-byte absolute target.
	copy(b[off:], []byte{0xFF, 0x25, 0x00, 0x00, 0x00, 0x00})
	off += 6
	put64(b[off:], jniEntryAddr())
	off += 8
	return uintptr(unsafe.Pointer(&b[0]))
}

// ld64 reads a word from guest memory.
func ld64(p uintptr) uintptr { return *(*uintptr)(unsafe.Pointer(p)) }

// stPtr writes a pointer-sized value to guest memory.
func stPtr(dst, v uintptr) { st64(dst, uint64(v)) }

// --- handle bookkeeping --------------------------------------------------

var (
	jniMu           sync.Mutex
	jniClasses              = map[string]uintptr{}
	jniClassNext    uintptr = 0x10000
	jniMethodKeys           = map[string]uintptr{}
	jniMethodNext   uintptr = 0x1000000
	jniFieldKeys            = map[string]uintptr{}
	jniFieldNext    uintptr = 0x1800000
	jniStrings              = map[uintptr][]byte{}
	jniStringNext   uintptr = 0x2000000
	jniUnimplSeen           = map[uintptr]bool{}
	jniNatives              = map[uintptr]map[string]uintptr{}
	jniLoggedNative         = 0
	jniCallLog      atomic.Int32
)

func jniFindClassHandle(name string) uintptr {
	jniMu.Lock()
	defer jniMu.Unlock()
	if h, ok := jniClasses[name]; ok {
		return h
	}
	h := jniClassNext
	jniClassNext += 16
	jniClasses[name] = h
	jniNoteClass(h, name)
	fmt.Fprintf(os.Stderr, "rbxrt: JNI: FindClass %q -> %#x\n", name, h)
	return h
}

// FindClassHandle returns the JNI class handle for name, allocating it if the
// engine has not looked the class up itself. When the launch driver has to
// stand in for Java and call a static native directly, it needs the same
// jclass the engine would have passed.
func FindClassHandle(name string) uintptr { return jniFindClassHandle(name) }

func jniMethodHandle(cls uintptr, name, sig string) uintptr {
	key := fmt.Sprintf("%x\x00%s\x00%s", cls, name, sig)
	jniMu.Lock()
	if h, ok := jniMethodKeys[key]; ok {
		jniMu.Unlock()
		return h
	}
	h := jniMethodNext
	jniMethodNext += 16
	jniMethodKeys[key] = h
	jniMu.Unlock()
	m := jniMember{jniClassName(cls), name, sig}
	jniObjMu.Lock()
	jniMethodIds[h] = m
	jniObjMu.Unlock()
	jniTraceMember("GetMethodID", m)
	return h
}

func jniFieldHandle(cls uintptr, name, sig string) uintptr {
	key := fmt.Sprintf("%x\x00%s\x00%s", cls, name, sig)
	jniMu.Lock()
	if h, ok := jniFieldKeys[key]; ok {
		jniMu.Unlock()
		return h
	}
	h := jniFieldNext
	jniFieldNext += 16
	jniFieldKeys[key] = h
	jniMu.Unlock()
	m := jniMember{jniClassName(cls), name, sig}
	jniObjMu.Lock()
	jniFieldIds[h] = m
	jniObjMu.Unlock()
	jniTraceMember("GetFieldID", m)
	return h
}

func jniNewStringFromUTF(s string) uintptr {
	b := make([]byte, len(s)+1)
	copy(b, s)
	jniMu.Lock()
	h := jniStringNext
	jniStringNext += 16
	jniStrings[h] = b
	jniMu.Unlock()
	return h
}

// newStringObject is new String(...): a string like any other, not an object
// with no text in it. Unity's engine makes every text it hands to Java this
// way, as new String(bytes, "UTF-8").
func newStringObject(sig string, args [3]uintptr) (uintptr, bool) {
	switch sig {
	case "()V":
		return jniNewStringFromUTF(""), true
	case "([B)V", "([BLjava/lang/String;)V", "([BLjava/nio/charset/Charset;)V":
		return jniNewStringFromUTF(string(ByteArrayBytes(args[0]))), true
	case "(Ljava/lang/String;)V":
		s, ok := JavaStringValue(args[0])
		return jniNewStringFromUTF(s), ok
	}
	return 0, false
}

// jniNewStringFromUTF16 makes a string of a jchar array.
func jniNewStringFromUTF16(p uintptr, n int) uintptr {
	b := []byte(string(utf16.Decode(unsafe.Slice((*uint16)(unsafe.Pointer(p)), n))))
	b = append(b, 0)
	jniMu.Lock()
	h := jniStringNext
	jniStringNext += 16
	jniStrings[h] = b
	jniMu.Unlock()
	return h
}

func jniStringBytes(h uintptr) uintptr {
	jniMu.Lock()
	defer jniMu.Unlock()
	b := jniStrings[h]
	if b == nil {
		b = []byte{0}
		jniStrings[h] = b
	}
	return uintptr(unsafe.Pointer(&b[0]))
}

func jniStringLen(h uintptr) int {
	jniMu.Lock()
	defer jniMu.Unlock()
	return len(jniStrings[h])
}

// jniRecordNatives walks a JNINativeMethod[] ({name, signature, fnPtr}, 24
// bytes each) and records each guest implementation so the runtime can call it
// later when it plays the role of Java.
func jniRecordNatives(cls, methods uintptr, n int) {
	jniMu.Lock()
	m, ok := jniNatives[cls]
	if !ok {
		m = map[string]uintptr{}
		jniNatives[cls] = m
	}
	jniLoggedNative += n
	dir := len(jniNatives)
	jniMu.Unlock()
	for i := 0; i < n; i++ {
		base := methods + uintptr(i)*24
		name := cstr(ld64(base))
		sig := cstr(ld64(base + 8))
		fn := ld64(base + 16)
		m[name] = fn
		if debugJNI {
			fmt.Fprintf(os.Stderr, "rbxrt: JNI:   native %q %q -> image+%#x\n", name, sig, fn)
		}
	}
	fmt.Fprintf(os.Stderr, "rbxrt: JNI: RegisterNatives class=%#x count=%d (classes=%d, total natives=%d)\n",
		cls, n, dir, jniLoggedNative)
}

func jniUnimpl(id uintptr) uintptr {
	jniMu.Lock()
	seen := jniUnimplSeen[id]
	jniUnimplSeen[id] = true
	jniMu.Unlock()
	if !seen {
		fmt.Fprintf(os.Stderr, "rbxrt: JNI: unimplemented JNIEnv call (index %d)\n", id)
	}
	return 0
}

// NativeMethod returns the guest function registered for a native method on the
// named class, e.g. NativeMethod("com/google/androidgamesdk/GameActivity",
// "onStartNative"). It lets the runtime play the role of Java and drive the
// lifecycle the framework would.
func NativeMethod(class, name string) (uintptr, bool) {
	jniMu.Lock()
	defer jniMu.Unlock()
	h, ok := jniClasses[class]
	if !ok {
		return 0, false
	}
	fn, ok := jniNatives[h][name]
	return fn, ok
}

// NativeClasses returns the classes that have registered native methods, sorted.
func NativeClasses() []string {
	jniMu.Lock()
	defer jniMu.Unlock()
	var names []string
	for name, h := range jniClasses {
		if len(jniNatives[h]) > 0 {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// NativeNames returns the registered native method names for a class, sorted.
func NativeNames(class string) []string {
	jniMu.Lock()
	defer jniMu.Unlock()
	m := jniNatives[jniClasses[class]]
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// --- dispatch ------------------------------------------------------------

// goJNIEntry is the single dispatcher behind every JNI table entry. It is the
// target of the jniEntry trampoline (see abi_amd64.s); its ABIInternal entry is
// published through jniTarget.
//
//go:noinline
func goJNIEntry(id, args uintptr) uintptr {
	noteSP("jni")
	if debugJNI && jniCallLog.Add(1) <= 300 {
		fmt.Fprintf(os.Stderr, "rbxrt: JNI call id=%d\n", id)
	}
	a0 := ld64(args)
	if id >= jniVMIDBase {
		return jniVMFn(id-jniVMIDBase, a0, ld64(args+8), ld64(args+16))
	}
	return jniEnvFn(id, a0, ld64(args+8), ld64(args+16), ld64(args+24), ld64(args+32), ld64(args+40))
}

func jniVMFn(idx, vm, a1, a2 uintptr) uintptr {
	switch idx {
	case jniGetEnv, jniAttachCurrentThread, jniAttachCurrentThreadAsDaemon:
		if a1 != 0 {
			stPtr(a1, envSlotForCurrentThread())
		}
		return 0
	case jniDetachCurrentThread, jniDestroyJavaVM:
		return 0
	}
	return 0
}

func jniEnvFn(id, env, a1, a2, a3, a4, a5 uintptr) uintptr {
	// Ranges with real behaviour in the object model (jobject.go): instance
	// calls and field reads are answered from the value tables the driver
	// fills, writes are stored so a later read sees them.
	switch {
	case id >= 34 && id <= 63: // Call<Type>Method[V/A]
		form := (id - 34) % 3
		return jniCallInstance(id, a1, a2, jniFirstCallArg(form, a3), jniCallArgs(form, jniMethod(a2).sig, a3, a4, a5))
	case id >= 95 && id <= 112: // Get<Type>Field 95..103, Set<Type>Field 104..112
		// The JNI table lists the nine getters (Object, Boolean, Byte, Char,
		// Short, Int, Long, Float, Double) and then the nine setters. An
		// earlier "odd = get" rule answered every Boolean/Char/Int/Float
		// field read as a write, so they all read 0 - the engine saw a
		// PlatformParams.dpiScale of 0 and laid its whole UI out at zero size.
		if id <= 103 {
			return jniGetFieldValue(a1, a2)
		}
		jniSetFieldValue(a1, a2, a3)
		return 0
	case id >= 114 && id <= 143: // CallStatic<Type>Method[V/A]
		form := (id - 114) % 3
		return jniCallStatic(a1, a2, jniFirstCallArg(form, a3), jniCallArgs(form, jniMethod(a2).sig, a3, a4, a5))
	case id >= 145 && id <= 162: // GetStatic<Type>Field 145..153, SetStatic 154..162
		if id <= 153 {
			return jniGetStaticFieldValue(a1, a2)
		}
		jniSetStaticFieldValue(a1, a2, a3)
		return 0
	case id >= 171 && id <= 214, id == jniArrGetCritical, id == jniArrReleaseCritical: // array access and creation
		// NOTE: the range must start at 171 (GetArrayLength). The string
		// functions live at 163..170 and have real handlers below; an earlier
		// 164 lower bound shadowed them, so GetStringUTFChars (169) silently
		// returned NULL and the guest's std::string assignment crashed on it.
		return jniArrayFn(id, a1, a2, a3, a4)
	}

	switch id {
	case jniGetVersion:
		return jniVersion16
	case jniFindClass:
		return jniFindClassHandle(cstr(a1))
	case jniExceptionOccurred, jniExceptionClear, jniExceptionCheck:
		return 0
	case jniNewGlobalRef, jniNewLocalRef, jniNewWeakGlobalRef:
		return a1
	case jniDeleteGlobalRef, jniDeleteLocalRef, jniDeleteWeakGlobalRef:
		return 0
	case jniIsSameObject:
		if a1 == a2 {
			return 1
		}
		return 0
	case jniGetObjectClass:
		// A fake object resolves to its class; a class handle is already one.
		if name := jniObjectClass(a1); name != "" {
			return jniFindClassHandle(name)
		}
		return a1
	case jniAllocObject, jniNewObject, jniNewObjectV, jniNewObjectA:
		// The engine constructs Java objects of its own (bundles, params):
		// mint one of the requested class so its field reads resolve, and
		// keep the constructor's arguments for objects with behaviour.
		if id != jniAllocObject && jniClassName(a1) == "java/lang/String" {
			sig := jniMethod(a2).sig
			if s, ok := newStringObject(sig, jniCallArgs(id-jniNewObject, sig, a3, a4, a5)); ok {
				return s
			}
		}
		obj := NewFakeObject(jniClassName(a1))
		if id != jniAllocObject {
			args := jniCallArgs(id-jniNewObject, jniMethod(a2).sig, a3, a4, a5)
			jniObjMu.Lock()
			jniCtorArgs[obj] = args
			made := jniCtorFuncs[jniObjClasses[obj]]
			jniObjMu.Unlock()
			if made != nil {
				made(jniAllCallArgs(id-jniNewObject, jniMethod(a2).sig, a3))
			}
		}
		return obj
	case jniIsInstanceOf:
		return jniInstanceOf(a1, a2)
	case jniGetMethodID, jniGetStaticMethodID:
		return jniMethodHandle(a1, cstr(a2), cstr(a3))
	case jniGetFieldID, jniGetStaticFieldID:
		return jniFieldHandle(a1, cstr(a2), cstr(a3))
	case jniNewStringUTF:
		return jniNewStringFromUTF(cstr(a1))
	case jniNewString:
		return jniNewStringFromUTF16(a1, int(a2))
	case jniGetStringUTFLength:
		return uintptr(jniStringLen(a1))
	case jniGetStringUTFChars:
		if a2 != 0 {
			st8(a2, 1) // JNI_TRUE: the guest must call ReleaseStringUTFChars
		}
		return jniStringBytes(a1)
	case jniReleaseStringUTFChars:
		return 0
	case jniGetArrayLength:
		return 0
	case jniRegisterNatives:
		jniRecordNatives(a1, a2, int(a3))
		return 0
	case jniUnregisterNatives:
		return 0
	case jniMonitorEnter, jniMonitorExit:
		return 0
	case jniGetJavaVM:
		if a1 != 0 {
			stPtr(a1, jniVMAddr)
		}
		return 0
	case jniNewDirectByteBuffer: // (address, capacity)
		return newDirectBufferAt(a1, a2)
	case jniGetDirectBufferAddress:
		if b, ok := directBuffer(a1); ok {
			return b[0]
		}
		return 0
	case jniGetDirectBufferCapacity:
		if b, ok := directBuffer(a1); ok {
			return b[1]
		}
		return ^uintptr(0) // -1: not a direct buffer
	case jniGetObjectRefType:
		return 1 // JNILocalRefType
	case 7: // FromReflectedMethod(method)
		return jniFromReflectedMethod(a1)
	case 8: // FromReflectedField(field)
		return jniFromReflectedField(a1)
	case 9: // ToReflectedMethod(class, methodID, isStatic)
		return jniToReflectedMethod(a1, a2)
	case 12: // ToReflectedField(class, fieldID, isStatic)
		return jniToReflectedField(a1, a2)
	case 164: // GetStringLength: UTF-16 units
		v, _ := JavaStringValue(a1)
		return uintptr(len(utf16.Encode([]rune(v))))
	case 165, 224: // GetStringChars, GetStringCritical(str, isCopy): a UTF-16 copy
		v, _ := JavaStringValue(a1)
		u := utf16.Encode([]rune(v))
		buf := guestMalloc(uintptr(len(u)+1) * 2)
		if buf == 0 {
			return 0
		}
		dst := unsafe.Slice((*uint16)(unsafe.Pointer(buf)), len(u)+1)
		copy(dst, u)
		dst[len(u)] = 0
		if a2 != 0 {
			st8(a2, 1)
		}
		return buf
	case 166, 225: // ReleaseStringChars, ReleaseStringCritical: the copy is small and kept
		return 0
	case 220: // GetStringRegion(str, start, len, buf)
		v, _ := JavaStringValue(a1)
		u := utf16.Encode([]rune(v))
		start, n := int(int32(a2)), int(int32(a3))
		if start < 0 || n < 0 || start+n > len(u) || a4 == 0 {
			return 0
		}
		copy(unsafe.Slice((*uint16)(unsafe.Pointer(a4)), n), u[start:start+n])
		return 0
	case 221: // GetStringUTFRegion(str, start, len, buf)
		v, _ := JavaStringValue(a1)
		u := utf16.Encode([]rune(v))
		start, n := int(int32(a2)), int(int32(a3))
		if start < 0 || n < 0 || start+n > len(u) || a4 == 0 {
			return 0
		}
		b := []byte(string(utf16.Decode(u[start : start+n])))
		dst := unsafe.Slice((*byte)(unsafe.Pointer(a4)), len(b)+1)
		copy(dst, b)
		dst[len(b)] = 0
		return 0
	case 19: // PushLocalFrame(capacity): local references are never freed here
		return 0
	case 20: // PopLocalFrame(result): hands the result back
		return a1
	}
	return jniUnimpl(id)
}

// jniFirstCallArg normalizes the first argument of the three JNI call forms.
// Direct calls pass it in the third register; V calls pass a SysV va_list;
// A calls pass a jvalue array. This matters for ClassLoader.findClass, whose
// argument is otherwise mistaken for the va_list address itself.
//
// form is the entry's position in its Call<Type>Method / ...V / ...A triple:
// (id-34)%3 for instance calls, (id-114)%3 for static calls. The two ranges
// are not aligned the same way modulo 3, so the raw id cannot be used.
// vaListArgs, when set, reads the first three arguments of a va_list in
// another layout (ARM64's, in the arm64emu mode) than x86-64's, as
// jniCallArgs gives them (kinds from jniParamKinds).
var vaListArgs func(p uintptr, kinds []byte) []uintptr

// vaListArgs3 is the same for exactly three, by value: the common calls do not
// allocate then (nothing allocated is ever freed, gcinhibit.go).
var vaListArgs3 func(p uintptr, kinds [3]byte) [3]uintptr

// jniCallArgs returns the first three arguments of a Call<Type>Method call in
// any of its three forms: varargs (they are in the next registers), V (a
// va_list) and A (a jvalue array). A float or double, as the method's
// signature says, comes back as its bits, like in a jvalue; in the varargs
// form it is in a vector register the JNI entry does not save, and reads 0.
func jniCallArgs(form uintptr, sig string, a3, a4, a5 uintptr) [3]uintptr {
	kinds := jniParamKinds(sig)
	isFP := func(i int) bool { return kinds[i] == 'F' || kinds[i] == 'D' }
	switch form {
	case 0:
		var out [3]uintptr
		regs := []uintptr{a3, a4, a5}
		for i := range out {
			if !isFP(i) {
				out[i], regs = regs[0], regs[1:]
			}
		}
		return out
	case 2:
		if a3 == 0 {
			return [3]uintptr{}
		}
		return [3]uintptr{ld64(a3), ld64(a3 + 8), ld64(a3 + 16)}
	}
	if a3 == 0 {
		return [3]uintptr{}
	}
	var out [3]uintptr
	if vaListArgs3 != nil {
		return vaListArgs3(a3, kinds)
	}
	readVaListInto(a3, kinds[:], out[:])
	return out
}

// jniAllCallArgs is jniCallArgs for every argument of a call with a va_list
// or a jvalue array (the forms C++ code makes); nil for the varargs form.
func jniAllCallArgs(form uintptr, sig string, p uintptr) []uintptr {
	kinds := jniAllParamKinds(sig)
	if p == 0 || form == 0 {
		return nil
	}
	if form == 2 {
		out := make([]uintptr, len(kinds))
		for i := range out {
			out[i] = ld64(p + uintptr(8*i))
		}
		return out
	}
	return readVaList(p, kinds)
}

// readVaList reads one argument per kind from a va_list, without advancing it.
func readVaList(a3 uintptr, kinds []byte) []uintptr {
	if vaListArgs != nil {
		return vaListArgs(a3, kinds)
	}
	out := make([]uintptr, len(kinds))
	readVaListInto(a3, kinds, out)
	return out
}

func readVaListInto(a3 uintptr, kinds []byte, out []uintptr) {
	isFP := func(i int) bool { return kinds[i] == 'F' || kinds[i] == 'D' }
	gp, fp := uint32(ld64(a3)), uint32(ld64(a3)>>32)
	overflow := ld64(a3 + 8)
	regSave := ld64(a3 + 16)
	for i := range out {
		if isFP(i) {
			if fp < 176 {
				out[i] = ld64(regSave + uintptr(fp))
				fp += 16
			} else {
				out[i] = ld64(overflow)
				overflow += 8
			}
			if kinds[i] == 'F' { // a variadic float travels as a double
				out[i] = uintptr(math.Float32bits(float32(math.Float64frombits(uint64(out[i])))))
			}
		} else if gp < 48 {
			out[i] = ld64(regSave + uintptr(gp))
			gp += 8
		} else {
			out[i] = ld64(overflow)
			overflow += 8
		}
	}
}

// jniParamKinds gives the first letter of a method signature's first three
// parameter types ('I', 'F', 'L', '[', ...; 0 where there is none).
func jniParamKinds(sig string) (kinds [3]byte) {
	var buf [32]byte // enough for nearly all, so that nothing is allocated
	copy(kinds[:], appendParamKinds(buf[:0], sig))
	return kinds
}

// jniAllParamKinds is jniParamKinds for all of a signature's parameters.
func jniAllParamKinds(sig string) []byte { return appendParamKinds(nil, sig) }

func appendParamKinds(kinds []byte, sig string) []byte {
	if sig == "" || sig[0] != '(' {
		return kinds
	}
	for i := 1; i < len(sig) && sig[i] != ')'; i++ {
		kinds = append(kinds, sig[i])
		for i < len(sig) && sig[i] == '[' {
			i++
		}
		if i < len(sig) && sig[i] == 'L' {
			for i < len(sig) && sig[i] != ';' {
				i++
			}
		}
	}
	return kinds
}

func jniFirstCallArg(form, p uintptr) uintptr {
	if p == 0 {
		return 0
	}
	if form == 1 && vaListArgs3 != nil {
		return vaListArgs3(p, [3]byte{'L'})[0]
	}
	switch form {
	case 1: // Call<Type>MethodV
		gp := uint32(ld64(p))
		if gp < 48 {
			return ld64(ld64(p+16) + uintptr(gp))
		}
		return ld64(ld64(p + 8))
	case 2: // Call<Type>MethodA
		return ld64(p)
	default: // direct varargs form
		return p
	}
}
