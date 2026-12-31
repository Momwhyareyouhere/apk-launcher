package hostabi

import (
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"unsafe"
)

// What Unity's Android engine (libunity.so, libil2cpp.so) needs beyond what
// Roblox's does. Roblox brings its own allocator; Unity uses the C library's,
// so UseHostLibc binds malloc and a set of pure functions straight to the
// host's glibc (its threads are real glibc threads, as for Mesa). Functions
// that touch errno, files or the runtime's own objects (semaphores, threads)
// are written here in Go, in the style of the rest of the package.

// hostPureLibc: bionic functions whose glibc versions behave the same for a
// guest (same arguments and structs on x86-64, no errno the guest relies on).
var hostPureLibc = []string{
	"nextafter", "strcasestr", "fmaf", "sqrtf",
	"malloc", "free", "calloc", "realloc", "memalign", "posix_memalign", "aligned_alloc",
	"malloc_usable_size", "valloc", "pvalloc", "strdup", "strndup",
	"wmemcpy", "wmemset", "wmemmove", "strcoll", "strxfrm", "wcscoll", "wcsxfrm",
	"strtold", "wcstol", "wcstoul", "wcstoll", "wcstoull", "wcstof", "wcstod", "wcstold", "swprintf",
	"fnmatch", "strtok_r", "lldiv", "div", "sqrtf", "fmaf", "logb", "srand48", "lrand48",
	"inet_addr", "gethostbyaddr", "getpwuid", "getpwuid_r", "strlcpy", "strlcat",
}

// hostZlib: zlib's API is the same everywhere; the host's libz.so.1 serves it.
var hostZlib = []string{
	"inflateInit2_", "inflateInit_", "inflate", "inflateEnd", "inflateReset",
	"deflateInit2_", "deflateInit_", "deflate", "deflateEnd", "deflateReset", "deflateBound",
	"crc32", "adler32", "uncompress", "compress", "compress2", "compressBound", "zlibVersion", "zError",
}

var hostLibcOnce sync.Once

// UseHostLibc binds the guest's malloc family, a set of pure C library
// functions and zlib to the host's own libraries. Call it before loading.
func UseHostLibc() {
	hostLibcOnce.Do(func() {
		registerHostLibc(hostPureLibc)
		// strtold_l(s, end, locale): bionic's locale_t is not glibc's; the
		// guest only ever uses the C locale, so plain strtold serves (it
		// ignores the third argument).
		if a := libcSymbol("strtold"); a != 0 {
			RegisterRawSymbol("strtold_l", a)
		}
		// basename: bionic's never modifies its argument; glibc's GNU
		// basename (the plain symbol) does not either.
		if a := libcSymbol("basename"); a != 0 {
			RegisterRawSymbol("basename", a)
		}
		guestMallocFn = libcSymbol("malloc")
		UseHostZlib()
	})
}

// registerHostLibc binds these functions to glibc's.
func registerHostLibc(names []string) {
	// dlsym, not libcSymbol: for functions glibc has in several versions
	// (IFUNCs: strcasestr, wmemset, fmaf ...) the symbol table has the
	// address of the code that picks one, not of the function. The maths
	// ones are in libm.
	libc, libm := hostDlopen("libc.so.6", rtldNow), hostDlopen("libm.so.6", rtldNow)
	for _, n := range names {
		a := uintptr(0)
		for _, lib := range []uintptr{libc, libm} {
			if a == 0 && lib != 0 {
				a = hostDlsym(lib, n)
			}
		}
		if a == 0 {
			a = libcSymbol(n)
		}
		if a != 0 {
			RegisterRawSymbol(n, a)
		}
	}
}

// arm64PureLibc: what the emulator's own C library leaves out and glibc can
// serve on ARM64 as well (no long double, no variable arguments).
var arm64PureLibc = []string{
	"nextafter", "strcasestr", "memalign", "strcoll", "strxfrm", "wcscoll", "wcsxfrm", "wmemcpy", "wmemset", "wmemmove",
	"wcstol", "wcstoul", "wcstoll", "wcstoull", "wcstof", "wcstod", "fnmatch", "strtok_r", "div", "lldiv", "logb",
	"srand48", "lrand48", "drand48", "inet_addr", "gethostbyaddr", "getpwuid", "getpwuid_r", "strsignal", "basename",
}

// UseHostLibcArm64 is UseHostLibc for the ARM64 mode.
func UseHostLibcArm64() {
	registerHostLibc(arm64PureLibc)
	hostMallocFn = libcSymbol("malloc")
	UseHostZlib()
}

var hostZlibOnce sync.Once

// UseHostZlib binds the guest's zlib functions to the host's libz.so.1. The
// ARM64 mode uses it alone: there the emulator has its own C library, and
// zlib's structures are laid out the same on ARM64 and x86-64 (the guest's
// z_stream must not name its own allocator then: zlib would call ARM code
// natively; the games pass none).
func UseHostZlib() {
	hostZlibOnce.Do(func() {
		if z := hostDlopen("libz.so.1", rtldNow); z != 0 {
			for _, n := range hostZlib {
				if a := hostDlsym(z, n); a != 0 {
					RegisterRawSymbol(n, a)
				}
			}
		}
	})
}

func init() {
	for name, fn := range map[string]any{
		"chmod":             goChmod,
		"truncate":          goTruncate,
		"flock":             goFlock,
		"lseek64":           goLseek,
		"statfs":            goStatfs,
		"statfs64":          goStatfs,
		"umask":             goUmask,
		"__umask_chk":       goUmask,
		"__memchr_chk":      goMemchr, // the buffer's size comes last
		"__pread64_chk":     goPread,
		"inotify_init":      goInotifyInit,
		"inotify_init1":     goInotifyInit1,
		"inotify_add_watch": goInotifyAddWatch,
		"inotify_rm_watch":  goInotifyRmWatch,
		"dup":               goDup,
		"dup2":              goDup2,
		"link":              goLink,
		"sendfile":          goSendfile,
		"futimens":          goFutimens,
		"recv":              goRecv,
		"send":              goSend,
		"isatty":            goIsatty,
		"tcflush":           goTcflush,
		"usleep":            goUsleep,
		"sched_getaffinity": goSchedGetaffinity,
		"sched_setaffinity": goSchedSetaffinity,
		"clock_getres":      goClockGetres,
		"getegid":           goGetegid,
		"sigaddset":         goSigaddset,
		"sigdelset":         goSigdelset,
		"sigsuspend":        goSigsuspend,
		"pthread_kill":      goPthreadKill,
		"process_vm_readv":  goProcessVMReadv,
		"symlink":           goSymlink,
		"setbuf":            goSetbuf,
		"__assert2":         goAssert2,
		"sigprocmask":       goSigprocmask,
		"sem_timedwait":     goSemTimedwait,
		"sem_getvalue":      goSemGetvalue,
		"sem_trywait":       goSemTrywait,

		"ANativeWindow_setBuffersGeometry": goANativeWindowSetBuffersGeometry,

		"__system_property_find": goSystemPropertyFind,
		"__system_property_read": goSystemPropertyRead,
		"__android_log_vprint":   goAndroidLogVprint,

		"ASensorManager_getInstance":           goASensorManagerGetInstance,
		"ASensorManager_getInstanceForPackage": goASensorManagerGetInstance,
		"ASensorManager_getSensorList":         goASensorManagerGetSensorList,
		"ASensorManager_getDefaultSensor":      goASensorManagerGetDefaultSensor,
		"ASensorManager_createEventQueue":      goASensorManagerCreateEventQueue,
		"ASensorManager_destroyEventQueue":     goReturnZero2,
		"ASensorEventQueue_hasEvents":          goASensorEventQueueHasEvents,
		"ASensorEventQueue_getEvents":          goASensorEventQueueGetEvents,
		"ASensorEventQueue_enableSensor":       goASensorEventQueueEnable,
		"ASensorEventQueue_disableSensor":      goASensorEventQueueDisable,
		"ASensorEventQueue_setEventRate":       goASensorEventQueueSetRate,
		"ASensor_getType":                      goASensorGetType,
		"ASensor_getResolution":                goReturnZero1,
		"ASensor_getMinDelay":                  goReturnZero1,
		"ASensor_getName":                      goASensorGetName,
		"ASensor_getVendor":                    goASensorGetVendor,
	} {
		if _, ok := hostFuncs[name]; !ok {
			hostFuncs[name] = fn
		}
	}
}

// sysErr turns a raw syscall result into the C convention: -1 and errno.
func sysErr(r uintptr) int {
	if int64(r) < 0 {
		setErrno(int32(-int64(r)))
		return -1
	}
	return int(r)
}

const atFdcwd = ^uintptr(99) // AT_FDCWD (-100)

//go:noinline
func goChmod(path, mode uintptr) int { return sysErr(rawSysNoEnter(90, path, mode, 0)) }

//go:noinline
func goTruncate(path, length uintptr) int { return sysErr(rawSysNoEnter(76, path, length, 0)) }

//go:noinline
func goFlock(fd, op uintptr) int { return sysErr(rawSysNoEnter(73, fd, op, 0)) }

// statfs: bionic's struct statfs on x86-64 is the kernel's
//
//go:noinline
func goUmask(mask uint32) int { return int(rawSysNoEnter(95, uintptr(mask&0o777), 0, 0)) }

// inotify: Firebase's messages watch a file with it.
//
//go:noinline
func goInotifyInit() int { return sysErr(rawSysNoEnter(294, 0, 0, 0)) }

//go:noinline
func goInotifyInit1(flags uintptr) int { return sysErr(rawSysNoEnter(294, flags, 0, 0)) }

//go:noinline
func goInotifyAddWatch(fd, path, mask uintptr) int {
	return sysErr(rawSysNoEnter(254, fd, path, mask))
}

//go:noinline
func goInotifyRmWatch(fd, wd uintptr) int { return sysErr(rawSysNoEnter(255, fd, wd, 0)) }

//go:noinline
func goStatfs(path, buf uintptr) int { return sysErr(rawSysNoEnter(137, path, buf, 0)) }

//go:noinline
func goDup(fd uintptr) int { return sysErr(rawSysNoEnter(32, fd, 0, 0)) }

//go:noinline
func goDup2(fd, fd2 uintptr) int { return sysErr(rawSysNoEnter(33, fd, fd2, 0)) }

//go:noinline
func goLink(oldpath, newpath uintptr) int { return sysErr(rawSysNoEnter(86, oldpath, newpath, 0)) }

//go:noinline
func goSendfile(out, in, offset, count uintptr) int64 {
	return int64(sysErr(rawSysNoEnter6(40, out, in, offset, count, 0, 0)))
}

// futimens(fd, times): utimensat(fd, NULL, times, 0)
//
//go:noinline
func goFutimens(fd, times uintptr) int { return sysErr(rawSysNoEnter6(280, fd, 0, times, 0, 0, 0)) }

//go:noinline
func goRecv(fd, buf, n, flags uintptr) int64 {
	return int64(sysErr(rawSysNoEnter6(45, fd, buf, n, flags, 0, 0)))
}

//go:noinline
func goSend(fd, buf, n, flags uintptr) int64 {
	return int64(sysErr(rawSysNoEnter6(44, fd, buf, n, flags, 0, 0)))
}

// isatty: TCGETS succeeds only on a terminal
//
//go:noinline
func goIsatty(fd uintptr) int {
	var termios [64]byte
	if int64(rawSysNoEnter(16, fd, 0x5401, uintptr(unsafe.Pointer(&termios[0])))) < 0 {
		setErrno(25) // ENOTTY
		return 0
	}
	return 1
}

//go:noinline
func goTcflush(fd, queue uintptr) int { return sysErr(rawSysNoEnter(16, fd, 0x540b, queue)) }

//go:noinline
func goUsleep(us uintptr) int {
	ts := [2]int64{int64(us / 1000000), int64(us%1000000) * 1000}
	return goNanosleep(uintptr(unsafe.Pointer(&ts[0])), 0)
}

// sched_getaffinity: the syscall returns the mask's size, the C function 0
//
//go:noinline
func goSchedGetaffinity(pid, size, mask uintptr) int {
	if sysErr(rawSysNoEnter(204, pid, size, mask)) < 0 {
		return -1
	}
	return 0
}

//go:noinline
func goSchedSetaffinity(pid, size, mask uintptr) int {
	return sysErr(rawSysNoEnter(203, pid, size, mask))
}

//go:noinline
func goClockGetres(clock, res uintptr) int { return sysErr(rawSysNoEnter(229, clock, res, 0)) }

//go:noinline
func goGetegid() uintptr { return uintptr(os.Getegid()) }

// sigaddset / sigdelset on bionic's LP64 sigset_t: one 64-bit word
//
//go:noinline
func goSigaddset(set, sig uintptr) int {
	if set == 0 || sig == 0 || sig >= bionicNSIG {
		setErrno(errEINVAL)
		return -1
	}
	st64(set, *(*uint64)(unsafe.Pointer(set))|1<<(sig-1))
	return 0
}

//go:noinline
func goSigdelset(set, sig uintptr) int {
	if set == 0 || sig == 0 || sig >= bionicNSIG {
		setErrno(errEINVAL)
		return -1
	}
	st64(set, *(*uint64)(unsafe.Pointer(set))&^(1<<(sig-1)))
	return 0
}

// sigsuspend: guest signal handlers are recorded, not installed (see
// goSigaction), so no guest signal can end the wait. It sleeps as the kernel
// call would, with the mask the guest gave.
//

// sem_trywait / sem_getvalue / sem_timedwait on the runtime's own sem_t
// layout (count at 0, sleeping waiters at 4; see goSemWait).
//
//go:noinline
func goSemTrywait(sem uintptr) int {
	p := (*uint32)(unsafe.Pointer(sem))
	for {
		v := atomic.LoadUint32(p)
		if v == 0 {
			setErrno(11) // EAGAIN
			return -1
		}
		if atomic.CompareAndSwapUint32(p, v, v-1) {
			return 0
		}
	}
}

//go:noinline
func goSemGetvalue(sem, out uintptr) int {
	*(*int32)(unsafe.Pointer(out)) = int32(atomic.LoadUint32((*uint32)(unsafe.Pointer(sem))))
	return 0
}

// sem_timedwait(sem, abstime): abstime is CLOCK_REALTIME. The futex waits
// with FUTEX_WAIT_BITSET | FUTEX_CLOCK_REALTIME, which takes an absolute time.
//
//go:noinline
func goSemTimedwait(sem, abstime uintptr) int {
	p := (*uint32)(unsafe.Pointer(sem))
	waiters := (*uint32)(unsafe.Pointer(sem + 4))
	for {
		v := atomic.LoadUint32(p)
		if v > 0 {
			if atomic.CompareAndSwapUint32(p, v, v-1) {
				return 0
			}
			continue
		}
		atomic.AddUint32(waiters, 1)
		const futexWaitBitset, futexClockRealtime = 9, 256
		r := rawSysNoEnter6(202, sem, futexWaitBitset|futexPrivate|futexClockRealtime, 0, abstime, 0, futexBitsetMatchAny)
		atomic.AddUint32(waiters, ^uint32(0))
		if int64(r) == -110 { // ETIMEDOUT
			setErrno(110)
			return -1
		}
	}
}

// ANativeWindow_setBuffersGeometry(window, w, h, format): the window's size
// is the desktop window's; the request is accepted.
//
//go:noinline
func goANativeWindowSetBuffersGeometry(win, w, h, format uintptr) int { return 0 }

// System properties: there are none (the guest falls back to its defaults;
// __system_property_get already answers the ones it asks for by name).
//
//go:noinline
func goSystemPropertyFind(name uintptr) uintptr { return 0 }

//go:noinline
func goSystemPropertyRead(pi, name, value uintptr) int { return 0 }

// __android_log_vprint(prio, tag, fmt, va_list)
//
//go:noinline
func goAndroidLogVprint(prio, tag, fmtp, ap uintptr) int {
	if fmtp == 0 {
		return 0
	}
	writeLog(cstr(tag), string(formatC(cstr(fmtp), (*vaList)(unsafe.Pointer(ap)))))
	return 0
}

// Sensors: the PC has none, but see tilt.go. The manager and queue are distinct non-null
// handles; the sensor list is empty and every lookup finds nothing.
var sensorHandles [2]uint64

//go:noinline
func goASensorManagerGetInstance() uintptr { return uintptr(unsafe.Pointer(&sensorHandles[0])) }

//go:noinline
func goASensorManagerGetSensorList(manager, list uintptr) int {
	if list != 0 {
		st64(list, 0)
	}
	return 0
}

//go:noinline
func goASensorManagerCreateEventQueue(manager, looper, ident, callback, data uintptr) uintptr {
	tilt.callback, tilt.data = callback, data
	return uintptr(unsafe.Pointer(&sensorHandles[1]))
}

//go:noinline
func goReturnZero1(a uintptr) int { return 0 }

//go:noinline
func goReturnZero2(a, b uintptr) int { return 0 }

// process_vm_readv(pid, local, n, remote, m, flags): the kernel call itself
// (Unity reads its own memory with it, to probe addresses safely).
//
//go:noinline
func goProcessVMReadv(pid, local, n, remote, m, flags uintptr) int {
	r := rawSysNoEnter6(310, pid, local, n, remote, m, flags)
	if int64(r) < 0 {
		setErrno(int32(-int64(r)))
		return -1
	}
	return int(r)
}

//go:noinline
func goSymlink(target, link uintptr) int {
	r := rawSysNoEnter(88, target, link, 0)
	if int64(r) < 0 {
		setErrno(int32(-int64(r)))
		return -1
	}
	return 0
}

// setbuf(stream, buf): buffering is the runtime's own business; nothing to do.
//
//go:noinline
func goSetbuf(stream, buf uintptr) {}

// __assert2(file, line, function, message): bionic's assert failure.
//
//go:noinline
func goAssert2(file, line, function, msg uintptr) {
	writeLog("unityrt", "assertion failed: "+goStringOf(msg)+" in "+goStringOf(function)+" at "+goStringOf(file)+":"+strconv.Itoa(int(int32(line))))
	goAbort()
}
