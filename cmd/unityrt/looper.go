package main

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"apk-launcher/internal/hostabi"
)

// Android's message loops, played in Go: a Looper is a thread running queued
// work; a Handler puts Runnables and Messages on a Looper's queue; the
// Choreographer calls frame callbacks at the display's rate (60 Hz here).
// Unity implements the Java interfaces it hands these (Runnable,
// Handler.Callback, Choreographer.FrameCallback) in native code through
// JNIBridge proxies; delivering a callback calls JNIBridge.invoke.

type looper struct {
	obj   uintptr
	name  string
	queue chan func()
	tid   int
}

var world struct {
	sync.Mutex
	loopers      map[uintptr]*looper // Looper object -> looper
	byThread     map[int]*looper     // OS thread -> its looper
	handlerLoop  map[uintptr]*looper // Handler -> looper
	handlerCB    map[uintptr]uintptr // Handler -> Handler.Callback
	handlerThr   map[uintptr]*looper // HandlerThread -> looper
	choreo       map[*looper]uintptr // looper -> its Choreographer
	proxies      map[uintptr]proxy   // JNIBridge proxy -> native peer
	cancelled    map[uintptr]bool    // Runnables removed with removeCallbacks
	frameCancels map[uintptr]bool    // FrameCallbacks removed
	main         *looper
}

type proxy struct {
	ptr        uintptr
	interfaces []string
	disabled   bool
	csharp     bool // made by ReflectionHelper.newProxyInstance (C#), not JNIBridge
}

var traceWorld = os.Getenv("UNITYRT_TRACE_LOOPER") != ""

func worldLog(format string, args ...any) {
	if traceWorld {
		fmt.Fprintf(os.Stderr, "unityrt: looper: "+format+"\n", args...)
	}
}

// newLooper starts a looper thread.
func newLooper(name string) *looper {
	l := &looper{obj: hostabi.NewFakeObject("android/os/Looper"), name: name, queue: make(chan func(), 1024)}
	ready := make(chan struct{})
	hostabi.GoGuestThread(func() {
		l.tid = syscall.Gettid()
		world.Lock()
		world.byThread[l.tid] = l
		world.Unlock()
		close(ready)
		for f := range l.queue {
			f()
		}
	})
	<-ready
	world.Lock()
	world.loopers[l.obj] = l
	world.Unlock()
	worldLog("started looper %q (thread %d)", name, l.tid)
	return l
}

// post queues f on l after delay.
func (l *looper) post(delay time.Duration, f func()) {
	if delay <= 0 {
		l.queue <- f
		return
	}
	time.AfterFunc(delay, func() { l.queue <- f })
}

func currentLooper() *looper {
	world.Lock()
	defer world.Unlock()
	return world.byThread[syscall.Gettid()]
}

func looperOf(obj uintptr) *looper {
	world.Lock()
	defer world.Unlock()
	return world.loopers[obj]
}

// invokeProxy calls method (of interface iface) on a JNIBridge proxy, as the
// Java proxy's InvocationHandler does: JNIBridge.invoke(ptr, iface, method,
// args). It reports whether obj was a proxy.
func invokeProxy(obj uintptr, iface, name, sig string, args []uintptr) (uintptr, bool) {
	return invokeProxyArray(obj, iface, name, sig, args, 0)
}

// invokeProxyArray is invokeProxy with args in an Object[] that exists already
// (0: a new one).
func invokeProxyArray(obj uintptr, iface, name, sig string, args []uintptr, arr uintptr) (uintptr, bool) {
	world.Lock()
	p, ok := world.proxies[obj]
	world.Unlock()
	if !ok {
		return 0, false
	}
	if p.disabled {
		return 0, true
	}
	if p.csharp {
		// AndroidJavaProxy (C#): ReflectionHelper.nativeProxyInvoke(ptr, name, args)
		const rh = "com/unity3d/player/ReflectionHelper"
		fn, found := hostabi.NativeMethod(rh, "nativeProxyInvoke")
		if !found {
			fmt.Fprintln(os.Stderr, "unityrt: ReflectionHelper.nativeProxyInvoke is not registered")
			return 0, true
		}
		worldLog("invoke C# %s.%s on proxy %#x", iface, name, p.ptr)
		r := hostabi.CallGuestInt8(fn, hostabi.JNIEnvAddr(), hostabi.FindClassHandle(rh), p.ptr,
			hostabi.NewJavaString(name), hostabi.NewObjectArray(args), 0, 0, 0)
		return uintptr(r), true
	}
	invoke, found := hostabi.NativeMethod("bitter/jnibridge/JNIBridge", "invoke")
	if !found {
		fmt.Fprintln(os.Stderr, "unityrt: JNIBridge.invoke is not registered")
		return 0, true
	}
	// the interface the proxy really implements, when it names one
	for _, i := range p.interfaces {
		if i == iface || iface == "" {
			iface = i
			break
		}
	}
	env := hostabi.JNIEnvAddr()
	bridge := hostabi.FindClassHandle("bitter/jnibridge/JNIBridge")
	cls := hostabi.FindClassHandle(iface)
	method := hostabi.NewMethod(iface, name, sig)
	if arr == 0 {
		arr = hostabi.NewObjectArray(args)
	}
	worldLog("invoke %s.%s on proxy %#x", iface, name, p.ptr)
	r := hostabi.CallGuestInt8(invoke, env, bridge, p.ptr, cls, method, arr, 0, 0)
	return uintptr(r), true
}

// runRunnable runs a java.lang.Runnable.
func runRunnable(r uintptr) {
	world.Lock()
	cancelled := world.cancelled[r]
	delete(world.cancelled, r)
	world.Unlock()
	if cancelled || r == 0 {
		return
	}
	if _, ok := invokeProxy(r, "java/lang/Runnable", "run", "()V", nil); !ok {
		fmt.Fprintf(os.Stderr, "unityrt: looper: cannot run a %s (Java code)\n", hostabi.ObjectClass(r))
	}
}

// frameTime is what a frame callback gets: a java.lang.Long in an Object[].
type frameTime struct {
	args  []uintptr
	array uintptr
}

var frameTimes = map[*looper]*frameTime{} // guarded by world

func seedLoopers() {
	world.loopers = map[uintptr]*looper{}
	world.byThread = map[int]*looper{}
	world.handlerLoop = map[uintptr]*looper{}
	world.handlerCB = map[uintptr]uintptr{}
	world.handlerThr = map[uintptr]*looper{}
	world.choreo = map[*looper]uintptr{}
	world.proxies = map[uintptr]proxy{}
	world.cancelled = map[uintptr]bool{}
	world.frameCancels = map[uintptr]bool{}
	world.main = newLooper("main")

	hostabi.OnVideoFrame = func(listener, texture uintptr) {
		world.main.post(0, func() {
			invokeProxy(listener, "android/graphics/SurfaceTexture$OnFrameAvailableListener", "onFrameAvailable",
				"(Landroid/graphics/SurfaceTexture;)V", []uintptr{texture})
		})
	}

	call := hostabi.SetFakeMethodCallFunc

	// ---- JNIBridge: Java proxies implemented by native code
	call("bitter/jnibridge/JNIBridge", "newInterfaceProxy", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		var names []string
		for _, c := range hostabi.ObjectArrayElements(a[1]) {
			names = append(names, hostabi.ClassName(c))
		}
		obj := hostabi.NewFakeObject("bitter/jnibridge/JNIBridge$Proxy")
		world.Lock()
		world.proxies[obj] = proxy{ptr: a[0], interfaces: names}
		world.Unlock()
		worldLog("proxy %#x for %v", a[0], names)
		return obj
	})
	call("bitter/jnibridge/JNIBridge", "disableInterfaceProxy", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		world.Lock()
		if p, ok := world.proxies[a[0]]; ok {
			p.disabled = true
			world.proxies[a[0]] = p
		}
		world.Unlock()
		return 0
	})

	// ---- Looper
	call("android/os/Looper", "getMainLooper", func(uintptr, string, [3]uintptr) uintptr { return world.main.obj })
	call("android/os/Looper", "myLooper", func(uintptr, string, [3]uintptr) uintptr {
		if l := currentLooper(); l != nil {
			return l.obj
		}
		return 0
	})
	call("android/os/Looper", "getThread", func(obj uintptr, _ string, _ [3]uintptr) uintptr {
		return hostabi.NewFakeObject("java/lang/Thread")
	})
	call("android/os/Looper", "quit", func(uintptr, string, [3]uintptr) uintptr { return 0 })
	call("android/os/Looper", "quitSafely", func(uintptr, string, [3]uintptr) uintptr { return 0 })

	// ---- HandlerThread
	handlerThread := func(obj uintptr) *looper {
		world.Lock()
		l := world.handlerThr[obj]
		world.Unlock()
		if l == nil {
			name, _ := hostabi.JavaStringValue(hostabi.ConstructorArgs(obj)[0])
			l = newLooper(name)
			world.Lock()
			world.handlerThr[obj] = l
			world.Unlock()
		}
		return l
	}
	call("android/os/HandlerThread", "start", func(obj uintptr, _ string, _ [3]uintptr) uintptr { handlerThread(obj); return 0 })
	call("android/os/HandlerThread", "getLooper", func(obj uintptr, _ string, _ [3]uintptr) uintptr { return handlerThread(obj).obj })
	call("android/os/HandlerThread", "quit", func(uintptr, string, [3]uintptr) uintptr { return 1 })
	call("android/os/HandlerThread", "quitSafely", func(uintptr, string, [3]uintptr) uintptr { return 1 })
	call("android/os/HandlerThread", "getThreadId", func(obj uintptr, _ string, _ [3]uintptr) uintptr {
		return uintptr(handlerThread(obj).tid)
	})

	// ---- Handler: new Handler([looper][, callback])
	handler := func(obj uintptr) (*looper, uintptr) {
		world.Lock()
		l, known := world.handlerLoop[obj]
		cb := world.handlerCB[obj]
		world.Unlock()
		if known {
			return l, cb
		}
		args := hostabi.ConstructorArgs(obj)
		for _, a := range args[:2] {
			if x := looperOf(a); x != nil && l == nil {
				l = x
				continue
			}
			world.Lock()
			_, isProxy := world.proxies[a]
			world.Unlock()
			if isProxy && cb == 0 {
				cb = a
			}
		}
		if l == nil {
			l = currentLooper()
		}
		if l == nil {
			l = world.main
		}
		world.Lock()
		world.handlerLoop[obj] = l
		world.handlerCB[obj] = cb
		world.Unlock()
		return l, cb
	}
	millis := func(v uintptr) time.Duration { return time.Duration(int64(v)) * time.Millisecond }
	post := func(h uintptr, delay time.Duration, r uintptr) uintptr {
		l, _ := handler(h)
		world.Lock()
		delete(world.cancelled, r)
		world.Unlock()
		l.post(delay, func() { runRunnable(r) })
		return 1
	}
	call("android/os/Handler", "post", func(h uintptr, _ string, a [3]uintptr) uintptr { return post(h, 0, a[0]) })
	call("android/os/Handler", "postAtFrontOfQueue", func(h uintptr, _ string, a [3]uintptr) uintptr { return post(h, 0, a[0]) })
	call("android/os/Handler", "postDelayed", func(h uintptr, sig string, a [3]uintptr) uintptr {
		if sig == "(Ljava/lang/Runnable;J)Z" {
			return post(h, millis(a[1]), a[0])
		}
		return post(h, millis(a[2]), a[0]) // (Runnable, Object token, long)
	})
	call("android/os/Handler", "removeCallbacks", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		world.Lock()
		world.cancelled[a[0]] = true
		world.Unlock()
		return 0
	})
	call("android/os/Handler", "getLooper", func(h uintptr, _ string, _ [3]uintptr) uintptr { l, _ := handler(h); return l.obj })
	call("android/os/Handler", "hasMessages", func(uintptr, string, [3]uintptr) uintptr { return 0 })
	call("android/os/Handler", "removeMessages", func(uintptr, string, [3]uintptr) uintptr { return 0 })
	call("android/os/Handler", "removeCallbacksAndMessages", func(uintptr, string, [3]uintptr) uintptr { return 0 })

	// Messages
	newMessage := func(h uintptr, what, obj uintptr) uintptr {
		m := hostabi.NewFakeObject("android/os/Message")
		hostabi.SetObjectField(m, "what", what)
		hostabi.SetObjectField(m, "obj", obj)
		hostabi.SetObjectField(m, "arg1", 0)
		hostabi.SetObjectField(m, "arg2", 0)
		hostabi.SetObjectField(m, "target", h)
		return m
	}
	deliver := func(h, m uintptr, delay time.Duration) uintptr {
		l, cb := handler(h)
		l.post(delay, func() {
			if cb != 0 {
				invokeProxy(cb, "android/os/Handler$Callback", "handleMessage", "(Landroid/os/Message;)Z", []uintptr{m})
				return
			}
			what, _ := hostabi.ObjectField(m, "what")
			worldLog("message %d for a handler without callback", what)
		})
		return 1
	}
	call("android/os/Handler", "obtainMessage", func(h uintptr, sig string, a [3]uintptr) uintptr {
		switch sig {
		case "()Landroid/os/Message;":
			return newMessage(h, 0, 0)
		case "(I)Landroid/os/Message;":
			return newMessage(h, uintptr(int32(a[0])), 0)
		case "(ILjava/lang/Object;)Landroid/os/Message;":
			return newMessage(h, uintptr(int32(a[0])), a[1])
		case "(III)Landroid/os/Message;":
			m := newMessage(h, uintptr(int32(a[0])), 0)
			hostabi.SetObjectField(m, "arg1", uintptr(int32(a[1])))
			hostabi.SetObjectField(m, "arg2", uintptr(int32(a[2])))
			return m
		}
		m := newMessage(h, uintptr(int32(a[0])), 0) // (what, arg1, arg2, obj): obj is the 4th argument
		hostabi.SetObjectField(m, "arg1", uintptr(int32(a[1])))
		hostabi.SetObjectField(m, "arg2", uintptr(int32(a[2])))
		return m
	})
	call("android/os/Handler", "sendMessage", func(h uintptr, _ string, a [3]uintptr) uintptr { return deliver(h, a[0], 0) })
	call("android/os/Handler", "sendMessageAtFrontOfQueue", func(h uintptr, _ string, a [3]uintptr) uintptr { return deliver(h, a[0], 0) })
	call("android/os/Handler", "sendMessageDelayed", func(h uintptr, _ string, a [3]uintptr) uintptr { return deliver(h, a[0], millis(a[1])) })
	call("android/os/Handler", "sendEmptyMessage", func(h uintptr, _ string, a [3]uintptr) uintptr {
		return deliver(h, newMessage(h, uintptr(int32(a[0])), 0), 0)
	})
	call("android/os/Handler", "sendEmptyMessageDelayed", func(h uintptr, _ string, a [3]uintptr) uintptr {
		return deliver(h, newMessage(h, uintptr(int32(a[0])), 0), millis(a[1]))
	})
	call("android/os/Message", "sendToTarget", func(m uintptr, _ string, _ [3]uintptr) uintptr {
		h, _ := hostabi.ObjectField(m, "target")
		deliver(h, m, 0)
		return 0
	})
	call("android/os/Message", "recycle", func(uintptr, string, [3]uintptr) uintptr { return 0 })
	call("android/os/Message", "getTarget", func(m uintptr, _ string, _ [3]uintptr) uintptr { h, _ := hostabi.ObjectField(m, "target"); return h })

	// Activity.runOnUiThread and View.post run on the main looper
	for _, c := range []string{activityClass, "android/app/Activity", "android/view/View", unityPlayer} {
		call(c, "runOnUiThread", func(_ uintptr, _ string, a [3]uintptr) uintptr {
			r := a[0]
			world.main.post(0, func() { runRunnable(r) })
			return 0
		})
		call(c, "post", func(_ uintptr, _ string, a [3]uintptr) uintptr {
			r := a[0]
			world.main.post(0, func() { runRunnable(r) })
			return 1
		})
		call(c, "postDelayed", func(_ uintptr, _ string, a [3]uintptr) uintptr {
			r := a[0]
			world.main.post(millis(a[1]), func() { runRunnable(r) })
			return 1
		})
	}

	// ---- Choreographer: frame callbacks at 60 Hz on the looper that asked
	const frame = time.Second / 60
	choreographer := func() uintptr {
		l := currentLooper()
		if l == nil {
			l = world.main
		}
		world.Lock()
		defer world.Unlock()
		c, ok := world.choreo[l]
		if !ok {
			c = hostabi.NewFakeObject("android/view/Choreographer")
			world.choreo[l] = c
			world.handlerLoop[c] = l // the choreographer posts to its looper
		}
		return c
	}
	postFrame := func(c, cb uintptr, delay time.Duration) {
		world.Lock()
		l := world.handlerLoop[c]
		delete(world.frameCancels, cb)
		world.Unlock()
		if l == nil {
			l = world.main
		}
		// the next vsync: frame boundaries of a 60 Hz clock
		now := time.Now().Add(delay)
		next := now.Truncate(frame).Add(frame)
		l.post(time.Until(next), func() {
			world.Lock()
			cancelled := world.frameCancels[cb]
			delete(world.frameCancels, cb)
			world.Unlock()
			if cancelled {
				return
			}
			// Unity's native code reads the time at once, so each choreographer
			// has one Long and one Object[] for all its frames. C# code might
			// keep them: it gets new ones.
			world.Lock()
			t, csharp := frameTimes[l], world.proxies[cb].csharp
			world.Unlock()
			if t == nil || csharp {
				t = &frameTime{args: []uintptr{hostabi.Box("java/lang/Long", 0)}}
				t.array = hostabi.NewObjectArray(t.args)
				if !csharp {
					world.Lock()
					frameTimes[l] = t
					world.Unlock()
				}
			}
			hostabi.SetBoxed(t.args[0], uintptr(monotonicNanos()))
			if _, ok := invokeProxyArray(cb, "android/view/Choreographer$FrameCallback", "doFrame", "(J)V", t.args, t.array); !ok {
				fmt.Fprintf(os.Stderr, "unityrt: looper: cannot call doFrame on a %s\n", hostabi.ObjectClass(cb))
			}
		})
	}
	call("android/view/Choreographer", "getInstance", func(uintptr, string, [3]uintptr) uintptr { return choreographer() })
	call("android/view/Choreographer", "postFrameCallback", func(c uintptr, _ string, a [3]uintptr) uintptr {
		postFrame(c, a[0], 0)
		return 0
	})
	call("android/view/Choreographer", "postFrameCallbackDelayed", func(c uintptr, _ string, a [3]uintptr) uintptr {
		postFrame(c, a[0], millis(a[1]))
		return 0
	})
	call("android/view/Choreographer", "removeFrameCallback", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		world.Lock()
		world.frameCancels[a[0]] = true
		world.Unlock()
		return 0
	})

	// ---- clocks
	call("java/lang/System", "nanoTime", func(uintptr, string, [3]uintptr) uintptr { return uintptr(monotonicNanos()) })
	call("java/lang/System", "currentTimeMillis", func(uintptr, string, [3]uintptr) uintptr {
		return uintptr(time.Now().UnixMilli())
	})
	call("android/os/SystemClock", "uptimeMillis", func(uintptr, string, [3]uintptr) uintptr { return uintptr(monotonicNanos() / 1e6) })
	call("android/os/SystemClock", "elapsedRealtime", func(uintptr, string, [3]uintptr) uintptr { return uintptr(monotonicNanos() / 1e6) })
	call("android/os/SystemClock", "elapsedRealtimeNanos", func(uintptr, string, [3]uintptr) uintptr { return uintptr(monotonicNanos()) })
	call("android/os/Process", "setThreadPriority", func(uintptr, string, [3]uintptr) uintptr { return 0 })
	call("android/os/Process", "myPid", func(uintptr, string, [3]uintptr) uintptr { return uintptr(os.Getpid()) })
	call("android/os/Process", "myTid", func(uintptr, string, [3]uintptr) uintptr { return uintptr(syscall.Gettid()) })
}

// monotonicNanos is CLOCK_MONOTONIC, the clock of System.nanoTime.
func monotonicNanos() int64 {
	var ts syscall.Timespec
	syscall.Syscall(syscall.SYS_CLOCK_GETTIME, 1, uintptr(unsafe.Pointer(&ts)), 0)
	return ts.Sec*1e9 + ts.Nsec
}

// seedCSharpProxies: ReflectionHelper.newProxyInstance(ptr, interface[s])
// makes a Java object whose interface methods are implemented in C#
// (AndroidJavaProxy); it is kept like a JNIBridge proxy.
func seedCSharpProxies() {
	hostabi.SetFakeMethodCallFunc("com/unity3d/player/ReflectionHelper", "newProxyInstance", func(_ uintptr, sig string, a [3]uintptr) uintptr {
		// (long ptr, Class|Class[]), or since Unity 2023
		// (UnityPlayer player, long ptr, Class|Class[])
		ptr, classes := a[0], a[1]
		if strings.HasPrefix(sig, "(Lcom/unity3d/player/UnityPlayer;") {
			ptr, classes = a[1], a[2]
		}
		var names []string
		if strings.HasSuffix(sig, "Ljava/lang/Class;)Ljava/lang/Object;") && !strings.Contains(sig, "[Ljava/lang/Class;") {
			names = []string{hostabi.ClassName(classes)}
		} else {
			for _, c := range hostabi.ObjectArrayElements(classes) {
				names = append(names, hostabi.ClassName(c))
			}
		}
		obj := hostabi.NewFakeObject("com/unity3d/player/ReflectionHelper$Proxy")
		world.Lock()
		world.proxies[obj] = proxy{ptr: ptr, interfaces: names, csharp: true}
		world.Unlock()
		worldLog("C# proxy %#x for %v", ptr, names)
		return obj
	})
}
