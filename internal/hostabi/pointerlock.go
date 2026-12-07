package hostabi

import (
	"fmt"
	"os"
	"sync/atomic"
	"unsafe"
)

// Pointer lock: what Android's View.requestPointerCapture gives the app. When
// a game locks the mouse (first person, shift lock, holding the right button
// in some games) the engine reports it through
// NativeInputInterface.nativeGetMainWindowIsMouseLockedCenter, which the Java
// app polls; it then captures the pointer, so the cursor disappears and stays
// put while the mouse keeps turning the camera.
//
// Here the launch driver polls the same native and calls SetPointerLocked.
// While locked the window backend hides the cursor, keeps it from leaving the
// window, and queues PointerRelative events carrying the mouse's motion:
//
//   - Wayland: zwp_pointer_constraints_v1.lock_pointer and
//     zwp_relative_pointer_v1.relative_motion (supported by KDE, GNOME,
//     wlroots compositors).
//   - X11: a pointer grab with an invisible cursor; each motion is measured
//     from the window's centre and the pointer warped back there.

var pointerLocked atomic.Bool

// cursorHidden is set while the system cursor is hidden over the window for
// another reason than a lock: in a game the engine draws its own cursor
// (Cursors/KeyboardMouse/ArrowCursor), and the desktop's arrow on top of it
// would make two.
var cursorHidden atomic.Bool

// hideCursor reports whether the system cursor should be hidden now.
func hideCursor() bool { return pointerLocked.Load() || cursorHidden.Load() }

// SetCursorHidden hides or shows the system cursor over the window, without
// locking it: the pointer still moves freely and leaves the window.
func SetCursorHidden(on bool) {
	if !gfx.ready || cursorHidden.Load() == on {
		return
	}
	pumpMu.Lock()
	defer pumpMu.Unlock()
	cursorHidden.Store(on)
	applyCursor()
	if debugInput() {
		fmt.Fprintf(os.Stderr, "rbxrt: input: system cursor hidden %v\n", on)
	}
}

// applyCursor shows or hides the system cursor to match hideCursor. Callers
// hold pumpMu.
func applyCursor() {
	switch gfx.platform {
	case "wayland":
		wlShowCursor(!hideCursor())
		callHostC(wl.fnFlush, &[9]uintptr{wl.display})
	case "x11":
		x11ApplyCursor()
	}
}

// PointerLocked reports whether the pointer is currently locked.
func PointerLocked() bool { return pointerLocked.Load() }

// SetPointerLocked locks or releases the pointer. It is a no-op without a
// window, and when the state does not change.
func SetPointerLocked(on bool) {
	if !gfx.ready || pointerLocked.Load() == on {
		return
	}
	pumpMu.Lock()
	defer pumpMu.Unlock()
	var ok bool
	switch gfx.platform {
	case "wayland":
		ok = waylandSetLocked(on)
	case "x11":
		ok = x11SetLocked(on)
	}
	if ok || !on {
		pointerLocked.Store(on)
	}
	applyCursor()
	if debugInput() {
		fmt.Fprintf(os.Stderr, "rbxrt: input: pointer lock %v (applied=%v)\n", on, ok)
	}
}

func debugInput() bool { return os.Getenv("RBXRT_DEBUG_INPUT") != "" }

// relativeMotion queues mouse motion while the pointer is locked.
func relativeMotion(dx, dy float32) {
	if dx == 0 && dy == 0 {
		return
	}
	x, y := pointerAt()
	pushInput(InputEvent{Kind: InputPointer, Action: PointerRelative, X: x, Y: y, DX: dx, DY: dy})
}

// --- Wayland ---------------------------------------------------------------

const (
	zwpConstraintsLockPointer        = 1
	zwpRelativeManagerGetRelative    = 1
	zwpLockedPointerDestroy          = 0
	zwpConstraintsLifetimePersistent = 2
	wlMarshalFlagDestroy             = 1
)

var (
	wlLock struct {
		fnMarshalArray              uintptr
		constraintsName, relMgrName uintptr
		constraints, relMgr         uintptr
		relPointer, locked          uintptr
		enterSerial                 uintptr
	}

	zwpConstraintsIface, zwpLockedIface, zwpRelMgrIface, zwpRelPointerIface wlInterface

	zwpConstraintsRequests, zwpLockedRequests, zwpLockedEvents    []wlMessage
	zwpRelMgrRequests, zwpRelPointerRequests, zwpRelPointerEvents []wlMessage

	zwpLockTypes        [5]uintptr
	zwpGetRelativeTypes [2]uintptr

	zwpLockedListener     [2]uintptr
	zwpRelPointerListener [1]uintptr
)

// buildPointerLock describes the two unstable-v1 protocols from their XML and
// makes the listener thunks. Called from openWayland after the core
// interfaces are known.
func buildPointerLock() {
	wlLock.fnMarshalArray = hostDlsym(wl.client, "wl_proxy_marshal_array_flags")

	zwpLockTypes = [5]uintptr{uintptr(unsafe.Pointer(&zwpLockedIface)), wl.surfaceIface, wl.pointerIface, 0, 0}
	zwpConstraintsRequests = []wlMessage{
		wlMsg("destroy", "", 0),
		wlMsg("lock_pointer", "noo?ou", uintptr(unsafe.Pointer(&zwpLockTypes[0]))),
		// confine_pointer is never sent; its new_id type only has to be valid.
		wlMsg("confine_pointer", "noo?ou", uintptr(unsafe.Pointer(&zwpLockTypes[0]))),
	}
	zwpLockedRequests = []wlMessage{
		wlMsg("destroy", "", 0),
		wlMsg("set_cursor_position_hint", "ff", 0),
		wlMsg("set_region", "?o", 0),
	}
	zwpLockedEvents = []wlMessage{wlMsg("locked", "", 0), wlMsg("unlocked", "", 0)}
	wlIface(&zwpConstraintsIface, "zwp_pointer_constraints_v1", 1, zwpConstraintsRequests, nil)
	wlIface(&zwpLockedIface, "zwp_locked_pointer_v1", 1, zwpLockedRequests, zwpLockedEvents)

	zwpGetRelativeTypes = [2]uintptr{uintptr(unsafe.Pointer(&zwpRelPointerIface)), wl.pointerIface}
	zwpRelMgrRequests = []wlMessage{
		wlMsg("destroy", "", 0),
		wlMsg("get_relative_pointer", "no", uintptr(unsafe.Pointer(&zwpGetRelativeTypes[0]))),
	}
	zwpRelPointerRequests = []wlMessage{wlMsg("destroy", "", 0)}
	zwpRelPointerEvents = []wlMessage{wlMsg("relative_motion", "uuffff", 0)}
	wlIface(&zwpRelMgrIface, "zwp_relative_pointer_manager_v1", 1, zwpRelMgrRequests, nil)
	wlIface(&zwpRelPointerIface, "zwp_relative_pointer_v1", 1, zwpRelPointerRequests, zwpRelPointerEvents)

	zwpLockedListener = [2]uintptr{mkThunk(funcAddr(wlOnLockedEvent)), mkThunk(funcAddr(wlOnLockedEvent))}
	zwpRelPointerListener = [1]uintptr{mkThunk(funcAddr(wlOnRelativeMotion))}
	arenaMakeExec()
}

// wlLockGlobal records the protocols' globals as the registry announces them.
func wlLockGlobal(iface string, name uintptr) {
	switch iface {
	case "zwp_pointer_constraints_v1":
		wlLock.constraintsName = name
	case "zwp_relative_pointer_manager_v1":
		wlLock.relMgrName = name
	}
}

func waylandSetLocked(on bool) bool {
	if !on {
		if wlLock.locked != 0 {
			wlMarshalDestroy(wlLock.locked, zwpLockedPointerDestroy)
			wlLock.locked = 0
		}
		return true
	}
	if wl.pointer == 0 || wlLock.constraintsName == 0 || wlLock.relMgrName == 0 || wlLock.fnMarshalArray == 0 {
		fmt.Fprintf(os.Stderr, "rbxrt: input: the compositor cannot lock the pointer "+
			"(needs zwp_pointer_constraints_v1 and zwp_relative_pointer_manager_v1)\n")
		return false
	}
	if wlLock.constraints == 0 {
		wlLock.constraints = wlMarshal(wl.registry, wlRegistryBind, uintptr(unsafe.Pointer(&zwpConstraintsIface)), 1,
			wlLock.constraintsName, CString("zwp_pointer_constraints_v1"), 1, 0)
		wlLock.relMgr = wlMarshal(wl.registry, wlRegistryBind, uintptr(unsafe.Pointer(&zwpRelMgrIface)), 1,
			wlLock.relMgrName, CString("zwp_relative_pointer_manager_v1"), 1, 0)
	}
	if wlLock.constraints == 0 || wlLock.relMgr == 0 {
		return false
	}
	if wlLock.relPointer == 0 {
		wlLock.relPointer = wlMarshal(wlLock.relMgr, zwpRelativeManagerGetRelative,
			uintptr(unsafe.Pointer(&zwpRelPointerIface)), 1, 0, wl.pointer)
		if wlLock.relPointer == 0 {
			return false
		}
		wlListen(wlLock.relPointer, &zwpRelPointerListener[0])
	}
	// lock_pointer has five arguments, one more than wlMarshal carries, so it
	// goes through the array form (union wl_argument is 8 bytes).
	args := [5]uintptr{0, wl.surface, wl.pointer, 0, zwpConstraintsLifetimePersistent}
	wlLock.locked = callHostC(wlLock.fnMarshalArray, &[9]uintptr{wlLock.constraints, zwpConstraintsLockPointer,
		uintptr(unsafe.Pointer(&zwpLockedIface)), 1, wlMarshalFlagNone, uintptr(unsafe.Pointer(&args[0]))})
	if wlLock.locked == 0 {
		return false
	}
	wlListen(wlLock.locked, &zwpLockedListener[0])
	return true
}

// wlShowCursor sets the arrow cursor back, or hides it (a NULL surface).
func wlShowCursor(show bool) {
	if wl.pointer == 0 || wlLock.enterSerial == 0 {
		return
	}
	if show && wl.cursorSurface != 0 {
		wlMarshal(wl.pointer, wlPointerSetCursor, 0, 1, wlLock.enterSerial, wl.cursorSurface,
			wl.cursorHotX, wl.cursorHotY)
	} else if !show {
		wlMarshal(wl.pointer, wlPointerSetCursor, 0, 1, wlLock.enterSerial, 0, 0, 0)
	}
}

// wlMarshalDestroy sends a destructor request and frees the proxy.
func wlMarshalDestroy(proxy, opcode uintptr) {
	callHostC(wl.fnMarshalFlags, &[9]uintptr{proxy, opcode, 0, wlVersion(proxy), wlMarshalFlagDestroy})
}

//go:noinline
func wlOnLockedEvent(data, locked uintptr) {}

// relative_motion(utime_hi, utime_lo, dx, dy, dx_unaccel, dy_unaccel): the
// accelerated motion, as the desktop pointer would have moved.
//
//go:noinline
func wlOnRelativeMotion(data, rel, hi, lo, dx, dy uintptr) {
	if pointerLocked.Load() {
		relativeMotion(wlFixed(dx), wlFixed(dy))
	}
}

// --- X11 -------------------------------------------------------------------

var x11Lock struct {
	cursor uintptr // invisible cursor, made on first use
	cx, cy int32   // window centre the pointer is kept at
}

func x11SetLocked(on bool) bool {
	sym := func(name string) uintptr { return hostDlsym(x11.lib, name) }
	dpy, win := x11.display, x11.window
	if !on {
		callHostC(sym("XUngrabPointer"), &[9]uintptr{dpy, 0})
		callHostC(x11.fnXFlush, &[9]uintptr{dpy})
		return true
	}
	x11BlankCursor()
	w, h := WindowSize()
	x11Lock.cx, x11Lock.cy = int32(w/2), int32(h/2)
	const grabModeAsync = 1
	r := callHostC(sym("XGrabPointer"), &[9]uintptr{dpy, win, 1,
		x11ButtonPressMask | x11ButtonReleaseMask | x11PointerMotionMask,
		grabModeAsync, grabModeAsync, win, x11Lock.cursor, 0})
	if int32(r) != 0 { // GrabSuccess
		return false
	}
	x11WarpCentre()
	callHostC(x11.fnXFlush, &[9]uintptr{dpy})
	return true
}

// x11BlankCursor makes the invisible cursor on first use.
func x11BlankCursor() uintptr {
	if x11Lock.cursor == 0 {
		sym := func(name string) uintptr { return hostDlsym(x11.lib, name) }
		dpy, win := x11.display, x11.window
		data := []byte{0}
		pix := callHostC(sym("XCreateBitmapFromData"), &[9]uintptr{dpy, win, uintptr(unsafe.Pointer(&data[0])), 1, 1})
		var black [2]uintptr // XColor, all zero
		x11Lock.cursor = callHostC(sym("XCreatePixmapCursor"), &[9]uintptr{dpy, pix, pix,
			uintptr(unsafe.Pointer(&black[0])), uintptr(unsafe.Pointer(&black[0])), 0, 0})
	}
	return x11Lock.cursor
}

// x11ApplyCursor sets the window's cursor to the invisible one or back to the
// default arrow.
func x11ApplyCursor() {
	dpy, win := x11.display, x11.window
	if hideCursor() {
		callHostC(hostDlsym(x11.lib, "XDefineCursor"), &[9]uintptr{dpy, win, x11BlankCursor()})
	} else {
		callHostC(hostDlsym(x11.lib, "XUndefineCursor"), &[9]uintptr{dpy, win})
	}
	callHostC(x11.fnXFlush, &[9]uintptr{dpy})
}

func x11WarpCentre() {
	callHostC(hostDlsym(x11.lib, "XWarpPointer"), &[9]uintptr{x11.display, 0, x11.window, 0, 0, 0, 0,
		uintptr(x11Lock.cx), uintptr(x11Lock.cy)})
}

// x11LockedMotion turns a motion event into relative motion while locked. The
// warp back to the centre produces a motion event of its own, at the centre,
// which measures as no motion and is dropped.
func x11LockedMotion(x, y int32) {
	dx, dy := x-x11Lock.cx, y-x11Lock.cy
	if dx == 0 && dy == 0 {
		return
	}
	relativeMotion(float32(dx), float32(dy))
	x11WarpCentre()
}
