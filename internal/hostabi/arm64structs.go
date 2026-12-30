//go:build arm64emu

package hostabi

// Structs whose layout differs between x86_64 and ARM64 Android. rbxrt's host
// functions write the x86_64 layout; in the ARM64 mode these versions convert
// to the layout the ARM64 engine expects. The rest of the structs the engine
// passes (timespec, statvfs, sigaction, sockaddr, dirent...) are the same on
// both.

import (
	"encoding/binary"
	"fmt"
	"math"
	"runtime"
	"unsafe"

	"apk-launcher/internal/arm64emu"
)

// arm64Overrides replace a host function in the ARM64 mode (arm64Resolve).
var arm64Overrides = map[string]any{
	"stat":       func(path, buf uintptr) int { return arm64StatVia(buf, func(x uintptr) int { return goStat(path, x) }) },
	"lstat":      func(path, buf uintptr) int { return arm64StatVia(buf, func(x uintptr) int { return goLstat(path, x) }) },
	"fstat":      func(fd, buf uintptr) int { return arm64StatVia(buf, func(x uintptr) int { return goFstat(fd, x) }) },
	"nextafter":  math.Nextafter,
	"epoll_ctl":  arm64EpollCtl,
	"epoll_wait": arm64EpollWait,
	"epoll_pwait": func(epfd, events, maxevents, timeout, _ uintptr) int {
		return arm64EpollWait(epfd, events, maxevents, timeout)
	},
}

// arm64StatVia runs a stat call into an x86_64 struct stat (144 bytes) and
// copies the fields into the ARM64 one (128 bytes) at buf:
//
//	field      x86_64        ARM64
//	st_dev     0  u64        0  u64
//	st_ino     8  u64        8  u64
//	st_nlink   16 u64        20 u32
//	st_mode    24 u32        16 u32
//	st_uid     28 u32        24 u32
//	st_gid     32 u32        28 u32
//	st_rdev    40 u64        32 u64
//	st_size    48 i64        48 i64
//	st_blksize 56 i64        56 i32
//	st_blocks  64 i64        64 i64
//	times      72..120       72..120 (3 x timespec, same)
func arm64StatVia(buf uintptr, stat func(x uintptr) int) int {
	// On the heap, not the stack: the address goes out as a plain number, and
	// a goroutine's stack can move while the call runs (heap memory does not).
	x := new([144]byte)
	r := stat(uintptr(unsafe.Pointer(&x[0])))
	runtime.KeepAlive(x)
	if r != 0 || buf == 0 {
		return r
	}
	a := unsafe.Slice((*byte)(unsafe.Pointer(buf)), 128)
	clear(a)
	le := binary.LittleEndian
	le.PutUint64(a[0:], le.Uint64(x[0:]))
	le.PutUint64(a[8:], le.Uint64(x[8:]))
	le.PutUint32(a[16:], le.Uint32(x[24:]))
	le.PutUint32(a[20:], uint32(le.Uint64(x[16:])))
	le.PutUint32(a[24:], le.Uint32(x[28:]))
	le.PutUint32(a[28:], le.Uint32(x[32:]))
	le.PutUint64(a[32:], le.Uint64(x[40:]))
	le.PutUint64(a[48:], le.Uint64(x[48:]))
	le.PutUint32(a[56:], uint32(le.Uint64(x[56:])))
	le.PutUint64(a[64:], le.Uint64(x[64:]))
	copy(a[72:120], x[72:120])
	return 0
}

// struct epoll_event is packed on x86_64 (events u32, data u64 at 4: 12 bytes)
// and naturally aligned on ARM64 (data at 8: 16 bytes).
func arm64EpollCtl(epfd, op, fd, event uintptr) int {
	if event == 0 {
		return goEpollCtl(epfd, op, fd, 0)
	}
	x := new([12]byte) // heap: see arm64StatVia
	a := unsafe.Slice((*byte)(unsafe.Pointer(event)), 16)
	copy(x[0:4], a[0:4])
	copy(x[4:12], a[8:16])
	r := goEpollCtl(epfd, op, fd, uintptr(unsafe.Pointer(&x[0])))
	runtime.KeepAlive(x)
	return r
}

func arm64EpollWait(epfd, events, maxevents, timeout uintptr) int {
	if int(maxevents) <= 0 || events == 0 {
		return goEpollWait(epfd, events, maxevents, timeout)
	}
	x := make([]byte, 12*int(maxevents))
	n := goEpollWait(epfd, uintptr(unsafe.Pointer(&x[0])), maxevents, timeout)
	runtime.KeepAlive(x)
	if n > 0 {
		a := unsafe.Slice((*byte)(unsafe.Pointer(events)), 16*n)
		for i := 0; i < n; i++ {
			copy(a[16*i:16*i+4], x[12*i:12*i+4])
			clear(a[16*i+4 : 16*i+8])
			copy(a[16*i+8:16*i+16], x[12*i+4:12*i+12])
		}
	}
	return n
}

// Registered in init: arm64EglGetProcAddress uses arm64Resolve, which reads
// arm64Overrides, so it cannot sit in the map's own initializer.
func init() { arm64Overrides["eglGetProcAddress"] = arm64EglGetProcAddress }

// arm64EglGetProcAddress returns an address ARM64 code can call: the engine
// calls what eglGetProcAddress returns, and a PC function address would make it
// run x86-64 machine code as ARM64 instructions. The name is resolved like an
// import (rbxrt's Go function -> callback stub, GPU library -> native stub);
// what only the driver's eglGetProcAddress knows gets a native stub too.
func arm64EglGetProcAddress(name uintptr) uintptr {
	n := cstr(name)
	how, a := arm64GetProc(name, n)
	writeStderrRaw(fmt.Sprintf("rbxrt: gfx: eglGetProcAddress(%s) = %#x (%s)\n", n, a, how))
	return a
}

func arm64GetProc(name uintptr, n string) (how string, a uintptr) {
	switch kind, v := arm64Resolve(n); kind {
	case arm64emu.Callback:
		return "rbxrt", arm64Stub(int(v), n)
	case arm64emu.Native:
		return "GPU library", arm64emu.NativeStub(uintptr(v), n)
	}
	if eglGetProcAddressHost == 0 {
		return "no EGL", 0
	}
	if a = callHostC(eglGetProcAddressHost, &[9]uintptr{name}); a == 0 {
		return "driver: none", 0
	}
	return "driver", arm64emu.NativeStub(a, n)
}
