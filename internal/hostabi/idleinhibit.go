package hostabi

import (
	"os"
	"strconv"
	"sync"
	"time"
	"unsafe"
)

// Desktops count only the mouse and the keyboard as activity: somebody who
// plays with a controller would see the screen go dark and lock, and the
// laptop go to sleep. So the window asks the desktop to stay awake while a
// controller is used, and for some minutes after.
//
//   - Wayland: zwp_idle_inhibit_manager_v1 (KDE, GNOME, wlroots, ...). It holds
//     only while the window can be seen.
//   - X11: the screen saver's clock is reset every half minute.

const (
	idleManagerInterface = "zwp_idle_inhibit_manager_v1"

	idleManagerCreate    = 1
	idleInhibitorDestroy = 0
	x11IdleResetEvery    = 30 * time.Second
)

var idle struct {
	sync.Mutex
	used      time.Duration // when a controller was last used
	awake     bool
	nextReset time.Duration // X11

	managerName        uintptr // set by wlOnGlobal
	manager, inhibitor uintptr
}

// stayAwake is how long after the last use the desktop may count again.
// GAMEPAD_AWAKE=<seconds> changes it.
var stayAwake = func() time.Duration {
	if n, err := strconv.Atoi(os.Getenv("GAMEPAD_AWAKE")); err == nil {
		return time.Duration(n) * time.Second
	}
	return 5 * time.Minute
}()

var (
	idleManagerIface, idleInhibitorIface       wlInterface
	idleManagerRequests, idleInhibitorRequests []wlMessage
	idleCreateTypes                            [2]uintptr
)

// ControllerUsed tells that the player did something on a controller.
func ControllerUsed() {
	if !gfx.ready {
		return
	}
	idle.Lock()
	defer idle.Unlock()
	idle.used = monotonicNow()
	if !idle.awake {
		idle.awake = true
		if gfx.platform == "wayland" {
			wlInhibitIdle(true)
		}
	}
}

// idleStep runs with every look for input.
func idleStep() {
	idle.Lock()
	defer idle.Unlock()
	if !idle.awake {
		return
	}
	now := monotonicNow()
	if now-idle.used > stayAwake {
		idle.awake = false
		if gfx.platform == "wayland" {
			wlInhibitIdle(false)
		}
		return
	}
	if gfx.platform == "x11" && now >= idle.nextReset {
		idle.nextReset = now + x11IdleResetEvery
		if x11.fnXResetScreenSaver != 0 {
			pumpMu.Lock()
			callHostC(x11.fnXResetScreenSaver, &[9]uintptr{x11.display})
			pumpMu.Unlock()
		}
	}
}

func wlInhibitIdle(on bool) {
	pumpMu.Lock()
	defer pumpMu.Unlock()
	if !on {
		if idle.inhibitor != 0 {
			wlMarshalDestroy(idle.inhibitor, idleInhibitorDestroy)
			idle.inhibitor = 0
			callHostC(wl.fnFlush, &[9]uintptr{wl.display})
		}
		return
	}
	if idle.managerName == 0 || wl.surface == 0 || idle.inhibitor != 0 {
		return
	}
	if idle.manager == 0 {
		idleCreateTypes = [2]uintptr{uintptr(unsafe.Pointer(&idleInhibitorIface)), wl.surfaceIface}
		idleManagerRequests = []wlMessage{
			wlMsg("destroy", "", 0),
			wlMsg("create_inhibitor", "no", uintptr(unsafe.Pointer(&idleCreateTypes[0]))),
		}
		idleInhibitorRequests = []wlMessage{wlMsg("destroy", "", 0)}
		wlIface(&idleManagerIface, idleManagerInterface, 1, idleManagerRequests, nil)
		wlIface(&idleInhibitorIface, "zwp_idle_inhibitor_v1", 1, idleInhibitorRequests, nil)
		idle.manager = wlMarshal(wl.registry, wlRegistryBind, uintptr(unsafe.Pointer(&idleManagerIface)), 1,
			idle.managerName, CString(idleManagerInterface), 1, 0)
		if idle.manager == 0 {
			return
		}
	}
	idle.inhibitor = wlMarshal(idle.manager, idleManagerCreate, uintptr(unsafe.Pointer(&idleInhibitorIface)), 1, 0, wl.surface)
	callHostC(wl.fnFlush, &[9]uintptr{wl.display})
}
