package hostabi

import (
	"fmt"
	"runtime"
	"sync"
	"unsafe"
)

// Helpers for runners that play the Java side themselves (cmd/unityrt): a
// guest-capable thread for Go code, a PCM sound stream, and Java direct
// ByteBuffers backed by guest memory.

// GoGuestThread runs f on a new thread set up as pthread_create sets up a
// guest thread: one OS thread for its whole life, with its own guest TLS. Use
// it for Go code that calls into the guest, as a Java thread calls natives.
func GoGuestThread(f func()) {
	t := &guestThread{done: make(chan struct{}), detached: true}
	p := uintptr(unsafe.Pointer(t))
	threadMu.Lock()
	threads[p] = t
	threadMu.Unlock()
	guestThreads.Add(1)
	go func() {
		runtime.LockOSThread() // never released: see goPthreadCreate
		PreciseTimers()
		defer guestThreads.Add(-1)
		g := getg()
		getGuestStack(g).handle = p
		noteSigThread(p)
		f()
		releaseThreadLocal(g)
		threadMu.Lock()
		delete(threads, p)
		threadMu.Unlock()
		close(t.done)
	}()
}

// --- PCM output ------------------------------------------------------------

// PCMOut is a blocking 16-bit PCM playback stream on the host's sound server.
type PCMOut struct {
	pa uintptr // pa_simple*
}

// OpenPCM16 connects a stream of signed 16-bit little-endian samples.
// latencyBytes is about how much sound may wait in the server's buffer.
func OpenPCM16(name string, rate, channels, latencyBytes int) (*PCMOut, error) {
	if err := pulseLoad(); err != nil {
		return nil, err
	}
	spec := &paSampleSpec{format: 3, rate: uint32(rate), channels: uint8(channels)} // PA_SAMPLE_S16LE
	attr := &paBufferAttr{maxlength: ^uint32(0), tlength: uint32(latencyBytes), prebuf: ^uint32(0),
		minreq: ^uint32(0), fragsize: ^uint32(0)}
	var perr int32
	pa := callHostC(pulse.newFn, &[9]uintptr{
		0, CString(name), 1, 0, CString("Game audio"), // PA_STREAM_PLAYBACK
		uintptr(unsafe.Pointer(spec)), 0, uintptr(unsafe.Pointer(attr)), uintptr(unsafe.Pointer(&perr))})
	runtime.KeepAlive(spec)
	runtime.KeepAlive(attr)
	if pa == 0 {
		return nil, fmt.Errorf("cannot connect to the sound server (error %d)", perr)
	}
	return &PCMOut{pa: pa}, nil
}

// Write plays the samples at addr..addr+n; it blocks while the server's
// buffer is full, which paces the caller at the sound card's rate.
func (o *PCMOut) Write(addr uintptr, n int) error {
	var perr int32
	if int32(callHostC(pulse.write, &[9]uintptr{o.pa, addr, uintptr(n), uintptr(unsafe.Pointer(&perr))})) < 0 {
		return fmt.Errorf("sound write failed (error %d)", perr)
	}
	return nil
}

// --- direct ByteBuffers -----------------------------------------------------

var directBuffers struct {
	sync.Mutex
	m map[uintptr][2]uintptr // handle -> address, capacity
}

// NewDirectBuffer makes a java.nio.ByteBuffer.allocateDirect(size): a Java
// object whose memory the guest reaches with GetDirectBufferAddress. It
// returns the object and the memory's address.
func NewDirectBuffer(size int) (obj, addr uintptr) {
	addr = guestMalloc(uintptr(size))
	if addr == 0 {
		return 0, 0
	}
	clear(unsafe.Slice((*byte)(unsafe.Pointer(addr)), size))
	return newDirectBufferAt(addr, uintptr(size)), addr
}

func newDirectBufferAt(addr, size uintptr) uintptr {
	obj := NewFakeObject("java/nio/ByteBuffer")
	directBuffers.Lock()
	if directBuffers.m == nil {
		directBuffers.m = map[uintptr][2]uintptr{}
	}
	directBuffers.m[obj] = [2]uintptr{addr, size}
	directBuffers.Unlock()
	return obj
}

// DirectBuffer is the address and size of a direct ByteBuffer, the engine's or
// one from NewDirectBuffer; size 0 if obj is none.
func DirectBuffer(obj uintptr) (addr, size uintptr) {
	b, _ := directBuffer(obj)
	return b[0], b[1]
}

func directBuffer(obj uintptr) ([2]uintptr, bool) {
	directBuffers.Lock()
	defer directBuffers.Unlock()
	b, ok := directBuffers.m[obj]
	return b, ok
}

// --- host calls -------------------------------------------------------------

// CallHostC calls a host (glibc-ABI) C function with up to nine integer or
// pointer arguments, from the main thread or a guest thread.
func CallHostC(fn uintptr, args ...uintptr) uintptr {
	var a [9]uintptr
	copy(a[:], args)
	return callHostC(fn, &a)
}

// HostGLProc finds a GL or EGL function of the host's driver (Mesa), 0 if
// there is none; graphics must be initialised first.
func HostGLProc(name string) uintptr {
	if eglGetProcAddressHost != 0 {
		if p := callHostC(eglGetProcAddressHost, &[9]uintptr{CString(name)}); p != 0 {
			return p
		}
	}
	if gfx.gles != 0 {
		return hostDlsym(gfx.gles, name)
	}
	return 0
}
