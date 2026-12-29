package hostabi

import (
	"math/bits"
	"os"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// Guest signals. The guest's sigaction() only records handlers (libc3.go);
// this file delivers the signals guest code sends to its own threads with
// pthread_kill, which garbage collectors use to stop the world (Boehm, in
// il2cpp: SIGPWR to suspend each thread, SIGXCPU to resume it).
//
// Each guest thread keeps a pending and a blocked set. A signal is delivered
// on the target thread itself, in one of two ways:
//
//   - cooperatively, when the thread waits in the runtime (sigsuspend, futex
//     waits): the guest handler runs before the wait returns;
//   - asynchronously, when it runs guest code: the host signal kickSignal
//     interrupts it, and if the interrupted instruction is in a loaded guest
//     library, the kernel's return context is redirected to sigDivertTramp,
//     which saves every register, delivers the pending signals as an ordinary
//     call on the guest stack, restores everything and resumes - what a kernel
//     does for a real signal. Interrupted Go code is left alone; a
//     re-kicker retries until the signal is delivered.

const (
	kickSignal = 30 // host signal that interrupts a thread (SIGPWR)

	saSiginfo   = 0x4
	saNodefer   = 0x40000000
	saResethand = 0x80000000
	saOnstack   = 0x08000000
	saRestorer  = 0x04000000

	sigBlock   = 0
	sigUnblock = 1
	sigSetmask = 2
)

// Guest code ranges for the asynchronous path, read by sigKickHandler
// (assembly): guestCodeN pairs of [lo, hi) in guestCodeRanges.
var (
	guestCodeMu     sync.Mutex
	guestCodeN      uintptr
	guestCodeRanges [256]uintptr
)

// AddGuestCode records a loaded guest library's mapped range.
func AddGuestCode(lo, hi uintptr) {
	guestCodeMu.Lock()
	defer guestCodeMu.Unlock()
	n := atomic.LoadUintptr(&guestCodeN)
	if int(n)*2+1 >= len(guestCodeRanges) {
		return
	}
	guestCodeRanges[n*2] = lo
	guestCodeRanges[n*2+1] = hi
	atomic.StoreUintptr(&guestCodeN, n+1)
}

type sigThread struct {
	queued  atomic.Int64 // nanotime of the oldest undelivered queue (trace)
	tid     int
	pending atomic.Uint64
	blocked atomic.Uint64
	word    uint32 // futex word: bumped when a signal is queued
}

var (
	sigByTid     sync.Map // tid -> *sigThread
	sigByPthread sync.Map // pthread_t -> *sigThread
	sigKickOnce  sync.Once
	sigAnyQueued atomic.Bool
)

func sigThreadOf(tid int) *sigThread {
	if v, ok := sigByTid.Load(tid); ok {
		return v.(*sigThread)
	}
	v, _ := sigByTid.LoadOrStore(tid, &sigThread{tid: tid})
	return v.(*sigThread)
}

func sigSelf() *sigThread { return sigThreadOf(syscall.Gettid()) }

// noteSigThread ties a pthread_t to the calling OS thread, so pthread_kill
// can find it.
func noteSigThread(pt uintptr) {
	if pt == 0 {
		return
	}
	if _, ok := sigByPthread.Load(pt); ok {
		return
	}
	sigByPthread.Store(pt, sigSelf())
}

func sigBit(sig uintptr) uint64 { return 1 << (sig - 1) }

func sigHandlerOf(sig uintptr) (flags uint32, handler uintptr, mask uint64) {
	sigMu.Lock()
	a := sigActions[sig]
	sigMu.Unlock()
	return *(*uint32)(unsafe.Pointer(&a[0])), *(*uintptr)(unsafe.Pointer(&a[8])), *(*uint64)(unsafe.Pointer(&a[16]))
}

// queueSignal makes sig pending on st and wakes the thread.
func queueSignal(st *sigThread, sig uintptr) {
	if traceSig {
		st.queued.CompareAndSwap(0, time.Now().UnixNano())
		sigQueuedCount.Add(1)
	}
	st.pending.Or(sigBit(sig))
	sigAnyQueued.Store(true)
	atomic.AddUint32(&st.word, 1)
	rawSysNoEnter6(syscall.SYS_FUTEX, uintptr(unsafe.Pointer(&st.word)), futexOpWake|futexPrivate, 1, 0, 0, 0)
	sigKickOnce.Do(installKick)
	kickThread(st.tid)
}

func kickThread(tid int) {
	rawSysNoEnter(syscall.SYS_TGKILL, uintptr(syscall.Getpid()), uintptr(tid), kickSignal)
}

// rekicker resends the kick to every thread that still has an unblocked
// pending signal: a kick that landed in Go code was not acted on.
func rekicker() {
	runtime.LockOSThread()
	PreciseTimers()
	for {
		kernelSleep(time.Millisecond)
		if !sigAnyQueued.Load() {
			continue
		}
		found := false
		sigByTid.Range(func(_, v any) bool {
			st := v.(*sigThread)
			if st.pending.Load()&^st.blocked.Load() != 0 {
				found = true
				kickThread(st.tid)
				if traceSig {
					if q := st.queued.Load(); q != 0 && time.Now().UnixNano()-q > int64(2*time.Second) && st.queued.CompareAndSwap(q, q+int64(5*time.Second)) {
						sc, _ := os.ReadFile("/proc/self/task/" + itoa(st.tid) + "/syscall")
						stat, _ := os.ReadFile("/proc/self/task/" + itoa(st.tid) + "/stat")
						writeLog("unityrt", "signal stuck on thread "+itoa(st.tid)+" pending "+strconv.FormatUint(st.pending.Load(), 16)+" syscall "+string(sc)+" stat "+string(stat))
					}
				}
			}
			return true
		})
		if !found {
			sigAnyQueued.Store(false)
			// a signal queued between the scan and the store sets it again
			sigByTid.Range(func(_, v any) bool {
				st := v.(*sigThread)
				if st.pending.Load()&^st.blocked.Load() != 0 {
					sigAnyQueued.Store(true)
				}
				return true
			})
		}
	}
}

// kernel struct sigaction on x86-64
type kSigaction struct {
	handler  uintptr
	flags    uint64
	restorer uintptr
	mask     uint64
}

func sigKickHandlerAddr() uintptr
func sigRestorerAddr() uintptr
func sigDivertTrampAddr() uintptr

var sigDeliverTarget uintptr

func installKick() {
	sigDeliverTarget = funcAddr(deliverSignalsAsync)
	sigDivertPC = sigDivertTrampAddr()
	act := kSigaction{
		handler:  sigKickHandlerAddr(),
		flags:    saSiginfo | saOnstack | saRestorer, // no SA_RESTART: waits end with EINTR
		restorer: sigRestorerAddr(),
	}
	rawSysNoEnter6(syscall.SYS_RT_SIGACTION, kickSignal, uintptr(unsafe.Pointer(&act)), 0, 8, 0, 0)
	go rekicker()
}

var sigDivertPC uintptr // read by sigKickHandler

var (
	traceSig       = os.Getenv("UNITYRT_TRACE_SIG") != ""
	sigQueuedCount atomic.Int64
)

func itoa(i int) string { return strconv.Itoa(i) }

// deliverSignalsAsync runs on a thread diverted out of guest code.
//
//go:noinline
func deliverSignalsAsync() {
	saved := *errnoPtr()
	deliverSignals()
	*errnoPtr() = saved
}

// deliverSignals runs the guest handlers of the calling thread's unblocked
// pending signals.
func deliverSignals() {
	if !sigAnyQueued.Load() {
		return
	}
	v, ok := sigByTid.Load(syscall.Gettid())
	if !ok {
		return
	}
	st := v.(*sigThread)
	for {
		p := st.pending.Load()
		ready := p &^ st.blocked.Load()
		if ready == 0 {
			return
		}
		bit := uint64(1) << bits.TrailingZeros64(ready)
		if !st.pending.CompareAndSwap(p, p&^bit) {
			continue
		}
		if traceSig {
			if q := st.queued.Swap(0); q != 0 {
				if d := time.Duration(time.Now().UnixNano() - q); d > 20*time.Millisecond {
					writeLog("unityrt", "signal "+itoa(bits.TrailingZeros64(ready)+1)+" to thread "+itoa(st.tid)+" took "+d.String())
				}
			}
		}
		runGuestHandler(st, uintptr(bits.TrailingZeros64(ready)+1))
	}
}

func runGuestHandler(st *sigThread, sig uintptr) {
	flags, h, mask := sigHandlerOf(sig)
	if h == 0 || h == 1 { // SIG_DFL / SIG_IGN
		return
	}
	old := st.blocked.Load()
	nb := old | mask
	if flags&saNodefer == 0 {
		nb |= sigBit(sig)
	}
	st.blocked.Store(nb)
	if flags&saSiginfo != 0 {
		info := guestMalloc(128 + 1024)
		if info != 0 {
			b := unsafe.Slice((*byte)(unsafe.Pointer(info)), 128+1024)
			for i := range b {
				b[i] = 0
			}
			*(*int32)(unsafe.Pointer(info)) = int32(sig)
			*(*int32)(unsafe.Pointer(info + 8)) = -6           // SI_TKILL
			*(*uint64)(unsafe.Pointer(info + 128 + 296)) = old // uc_sigmask (approximate offset)
		}
		CallGuestInt3(h, sig, info, info+128)
		guestFreeMem(info)
	} else {
		CallGuestInt3(h, sig, 0, 0)
	}
	st.blocked.Store(old)
	if flags&saResethand != 0 {
		sigMu.Lock()
		*(*uintptr)(unsafe.Pointer(&sigActions[sig][8])) = 0
		sigMu.Unlock()
	}
}

var guestFreeFn uintptr

func guestFreeMem(p uintptr) {
	if p == 0 {
		return
	}
	if guestFreeFn == 0 && dlHooks.Sym != nil {
		guestFreeFn = dlHooks.Sym(0, "free")
	}
	if guestFreeFn != 0 {
		CallGuestInt3(guestFreeFn, p, 0, 0)
	}
}

// pthread_kill and raise: queue the signal on the target thread.
//
//go:noinline
func goPthreadKill(thread, sig uintptr) int {
	if sig == 0 {
		return 0
	}
	if sig >= bionicNSIG {
		return 22 // EINVAL
	}
	if _, h, _ := sigHandlerOf(sig); h == 0 || h == 1 {
		return 0 // default or ignored: nothing to run
	}
	v, ok := sigByPthread.Load(thread)
	if !ok {
		return 3 // ESRCH
	}
	queueSignal(v.(*sigThread), sig)
	return 0
}

//go:noinline
func goRaise(sig uintptr) int {
	if sig == 0 || sig >= bionicNSIG {
		return 0
	}
	if _, h, _ := sigHandlerOf(sig); h == 0 || h == 1 {
		return 0
	}
	st := sigSelf()
	st.pending.Or(sigBit(sig))
	sigAnyQueued.Store(true)
	deliverSignals()
	return 0
}

// sigsuspend(mask): wait, with mask as the blocked set, until a signal not
// in it is delivered; returns -1 (EINTR) after its handler ran.
//
//go:noinline
func goSigsuspend(mask uintptr) int {
	st := sigSelf()
	m := *(*uint64)(unsafe.Pointer(mask))
	old := st.blocked.Load()
	st.blocked.Store(m)
	ts := [2]int64{0, int64(5 * time.Millisecond)}
	for {
		w := atomic.LoadUint32(&st.word)
		if st.pending.Load()&^m != 0 {
			sigAnyQueued.Store(true)
			deliverSignals()
			break
		}
		rawSysNoEnter6(syscall.SYS_FUTEX, uintptr(unsafe.Pointer(&st.word)), futexOpWait|futexPrivate, uintptr(w), uintptr(unsafe.Pointer(&ts)), 0, 0)
	}
	st.blocked.Store(old)
	setErrno(4) // EINTR
	return -1
}

// pthread_sigmask / sigprocmask on the thread's guest blocked set.
//
//go:noinline
func goPthreadSigmask(how, set, old uintptr) int {
	st := sigSelf()
	cur := st.blocked.Load()
	if old != 0 {
		*(*uint64)(unsafe.Pointer(old)) = cur
	}
	if set != 0 {
		s := *(*uint64)(unsafe.Pointer(set))
		switch how {
		case sigBlock:
			cur |= s
		case sigUnblock:
			cur &^= s
		case sigSetmask:
			cur = s
		default:
			return 22
		}
		st.blocked.Store(cur)
		if st.pending.Load()&^cur != 0 {
			sigAnyQueued.Store(true)
			deliverSignals()
		}
	}
	return 0
}

//go:noinline
func goSigprocmask(how, set, old uintptr) int {
	if r := goPthreadSigmask(how, set, old); r != 0 {
		setErrno(int32(r))
		return -1
	}
	return 0
}
