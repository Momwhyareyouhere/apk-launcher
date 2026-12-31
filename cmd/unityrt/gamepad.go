package main

import (
	"fmt"
	"os"
	"sync"

	"apk-launcher/internal/gamepad"
	"apk-launcher/internal/hostabi"
)

// Game controllers. Unity finds them as android.view.InputDevice objects,
// at the start or later through InputManager's listener, and gets a KeyEvent
// for each button and a MotionEvent with all axes when a stick, a trigger or
// the D-pad moves, as on a phone.
//
// A game that is played only by swiping (keyswipe.go) gets swipes instead.

const (
	inputDeviceClass  = "android/view/InputDevice"
	inputManagerClass = "android/hardware/input/InputManager"
	deviceListener    = "android/hardware/input/InputManager$InputDeviceListener"

	sourceJoystick = 0x01000010
	sourcePadKeys  = 0x501      // KEYBOARD | GAMEPAD: what a button's KeyEvent has
	sourcesPad     = 0x01000511 // all of a controller's
)

type padDevice struct {
	info *gamepad.Info
	obj  uintptr
	axes [gamepad.NumAxes]float32
}

var inputDevs struct {
	sync.Mutex
	ids       []int32
	objs      map[int32]uintptr
	sources   map[uintptr]uint32
	pads      map[int]*padDevice
	padOf     map[uintptr]*padDevice
	ranges    map[uintptr][]uintptr // a List of MotionRange objects
	listeners []uintptr
	swipe     [2]int // the stick's and the D-pad's direction, as a key code
}

// newInputDevice makes an InputDevice and adds it to those the system has.
func newInputDevice(id int, name string, sources uint32) uintptr {
	o := hostabi.NewFakeObject(inputDeviceClass)
	set := func(m string, v uintptr) { hostabi.SetObjectMethodResult(o, m, v) }
	set("getId", uintptr(id))
	set("getName", hostabi.NewJavaString(name))
	set("getDescriptor", hostabi.NewJavaString(fmt.Sprintf("unityrt-%d", id)))
	set("getSources", uintptr(sources))
	set("getKeyboardType", 0)
	set("isVirtual", 0)
	set("isExternal", 0)
	set("isEnabled", 1)
	set("getVendorId", 0)
	set("getProductId", 0)
	set("getControllerNumber", 0)
	inputDevs.Lock()
	defer inputDevs.Unlock()
	if inputDevs.objs == nil {
		inputDevs.objs, inputDevs.sources = map[int32]uintptr{}, map[uintptr]uint32{}
		inputDevs.pads, inputDevs.padOf = map[int]*padDevice{}, map[uintptr]*padDevice{}
		inputDevs.ranges = map[uintptr][]uintptr{}
	}
	inputDevs.ids = append(inputDevs.ids, int32(id))
	inputDevs.objs[int32(id)] = o
	inputDevs.sources[o] = sources
	return o
}

func inputDevice(id int32) uintptr {
	inputDevs.Lock()
	defer inputDevs.Unlock()
	return inputDevs.objs[id]
}

// padAxisRange is the i-th axis's lowest and highest value.
func padAxisRange(i int) (lo, hi float32) {
	if i == gamepad.LeftTrigger || i == gamepad.RightTrigger {
		return 0, 1
	}
	return -1, 1
}

// padAxis is a controller's value for one of Android's axis numbers.
func padAxis(axes *[gamepad.NumAxes]float32, axis int) float32 {
	switch axis { // Android gives the triggers under two names
	case 23: // AXIS_BRAKE
		return axes[gamepad.LeftTrigger]
	case 22: // AXIS_GAS
		return axes[gamepad.RightTrigger]
	}
	for i, a := range gamepad.AndroidAxis {
		if a == axis {
			return axes[i]
		}
	}
	return 0
}

// seedPads answers Unity's questions about input devices.
func seedPads() {
	call := hostabi.SetFakeMethodCallFunc
	ids := func(uintptr, string, [3]uintptr) uintptr {
		inputDevs.Lock()
		defer inputDevs.Unlock()
		return hostabi.NewIntArray(inputDevs.ids)
	}
	device := func(_ uintptr, _ string, a [3]uintptr) uintptr { return inputDevice(int32(a[0])) }
	call(inputDeviceClass, "getDeviceIds", ids)
	call(inputDeviceClass, "getDevice", device)
	call(inputManagerClass, "getInputDeviceIds", ids)
	call(inputManagerClass, "getInputDevice", device)
	call(inputDeviceClass, "supportsSource", func(obj uintptr, _ string, a [3]uintptr) uintptr {
		inputDevs.Lock()
		defer inputDevs.Unlock()
		if s := inputDevs.sources[obj]; s != 0 && s&uint32(a[0]) == uint32(a[0]) {
			return 1
		}
		return 0
	})
	list := func(obj uintptr) []uintptr {
		inputDevs.Lock()
		defer inputDevs.Unlock()
		return inputDevs.ranges[obj]
	}
	call(inputDeviceClass, "getMotionRanges", func(obj uintptr, _ string, _ [3]uintptr) uintptr {
		o := hostabi.NewFakeObject("java/util/ArrayList")
		inputDevs.Lock()
		p := inputDevs.padOf[obj]
		inputDevs.Unlock()
		if p == nil {
			return o // empty
		}
		var items []uintptr
		for i := range gamepad.NumAxes {
			items = append(items, newMotionRange(i))
		}
		hostabi.SetObjectMethodResult(o, "size", uintptr(len(items)))
		hostabi.SetObjectMethodResult(o, "isEmpty", 0)
		inputDevs.Lock()
		inputDevs.ranges[o] = items
		inputDevs.Unlock()
		return o
	})
	for _, c := range []string{"java/util/List", "java/util/ArrayList"} {
		call(c, "get", func(obj uintptr, _ string, a [3]uintptr) uintptr {
			if l, i := list(obj), int(int32(a[0])); i >= 0 && i < len(l) {
				return l[i]
			}
			return 0
		})
		call(c, "iterator", func(obj uintptr, _ string, _ [3]uintptr) uintptr {
			o := hostabi.NewFakeObject("java/util/Iterator")
			javaIterators.Store(o, &javaIterator{items: list(obj)})
			return o
		})
	}
	call(inputDeviceClass, "getMotionRange", func(obj uintptr, _ string, a [3]uintptr) uintptr {
		inputDevs.Lock()
		p := inputDevs.padOf[obj]
		inputDevs.Unlock()
		if p != nil {
			for i, n := range gamepad.AndroidAxis {
				if n == int(int32(a[0])) {
					return newMotionRange(i)
				}
			}
		}
		return 0
	})
	call(inputDeviceClass, "hasKeys", func(obj uintptr, _ string, a [3]uintptr) uintptr {
		inputDevs.Lock()
		p := inputDevs.padOf[obj]
		inputDevs.Unlock()
		codes := hostabi.IntArrayElements(a[0])
		has := make([]byte, len(codes))
		for i, c := range codes {
			if p == nil {
				break
			}
			for _, b := range p.info.Buttons {
				if int(c) == b {
					has[i] = 1
				}
			}
		}
		return hostabi.NewByteArray(has) // a boolean[] looks the same
	})

	// the system service that tells when a controller comes or goes
	manager := hostabi.NewFakeObject(inputManagerClass)
	appContext := hostabi.NewFakeObject("android/content/Context")
	const pm, um = "android/os/PowerManager", "android/app/UiModeManager"
	powerManager, uiMode := hostabi.NewFakeObject(pm), hostabi.NewFakeObject(um)
	hostabi.SetFakeMethodResult(pm, "isPowerSaveMode", 0)
	hostabi.SetFakeMethodResult(pm, "isInteractive", 1)
	hostabi.SetFakeMethodResult(um, "getCurrentModeType", 1) // UI_MODE_TYPE_NORMAL: no television
	for _, c := range []string{"android/content/Context", "android/app/Activity", "com/unity3d/player/UnityPlayerActivity", "com/unity3d/player/UnityPlayerGameActivity"} {
		hostabi.SetFakeMethodResult(c, "getApplicationContext", appContext)
		call(c, "getSystemService", func(_ uintptr, _ string, a [3]uintptr) uintptr {
			switch s, _ := hostabi.JavaStringValue(a[0]); s {
			case "input":
				return manager
			case "activity":
				return activityManager()
			case "power":
				return powerManager
			case "uimode":
				return uiMode
			}
			return 0
		})
	}
	call(inputManagerClass, "registerInputDeviceListener", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		inputDevs.Lock()
		inputDevs.listeners = append(inputDevs.listeners, a[0])
		inputDevs.Unlock()
		return 0
	})
	call(inputManagerClass, "unregisterInputDeviceListener", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		inputDevs.Lock()
		defer inputDevs.Unlock()
		for i, l := range inputDevs.listeners {
			if l == a[0] {
				inputDevs.listeners = append(inputDevs.listeners[:i:i], inputDevs.listeners[i+1:]...)
				break
			}
		}
		return 0
	})
	gamepad.Start()
}

func newMotionRange(i int) uintptr {
	o := hostabi.NewFakeObject("android/view/InputDevice$MotionRange")
	lo, hi := padAxisRange(i)
	set := func(m string, v uintptr) { hostabi.SetObjectMethodResult(o, m, v) }
	set("getAxis", uintptr(gamepad.AndroidAxis[i]))
	set("getSource", sourceJoystick)
	set("getMin", f32(lo))
	set("getMax", f32(hi))
	set("getRange", f32(hi-lo))
	set("getFlat", f32(0)) // the reader takes care of a stick's rest position
	set("getFuzz", f32(0))
	set("getResolution", f32(0))
	return o
}

func tellListeners(method string, id int) {
	inputDevs.Lock()
	ls := append([]uintptr(nil), inputDevs.listeners...)
	inputDevs.Unlock()
	for _, l := range ls {
		invokeProxy(l, deviceListener, method, "(I)V", []uintptr{hostabi.Box("java/lang/Integer", uintptr(id))})
	}
}

// pumpPads hands on what the controllers did since the last frame.
func pumpPads(inject func(event uintptr)) {
	for _, e := range gamepad.Poll(hostabi.WindowFocused()) {
		id := e.Pad.ID
		p := inputDevs.pads[id] // (only this function changes the map)
		switch e.Kind {
		case gamepad.Connected:
			fmt.Fprintf(os.Stderr, "unityrt: controller %d connected: %q (%04x:%04x)\n", id, e.Pad.Name, e.Pad.Vendor, e.Pad.Product)
			o := newInputDevice(id, e.Pad.Name, sourcesPad)
			hostabi.SetObjectMethodResult(o, "getVendorId", uintptr(e.Pad.Vendor))
			hostabi.SetObjectMethodResult(o, "getProductId", uintptr(e.Pad.Product))
			hostabi.SetObjectMethodResult(o, "isExternal", 1)
			inputDevs.Lock()
			hostabi.SetObjectMethodResult(o, "getControllerNumber", uintptr(len(inputDevs.pads)+1))
			p = &padDevice{info: e.Pad, obj: o}
			inputDevs.pads[id], inputDevs.padOf[o] = p, p
			inputDevs.Unlock()
			tellListeners("onInputDeviceAdded", id)
			continue
		case gamepad.Disconnected:
			fmt.Fprintf(os.Stderr, "unityrt: controller %d disconnected\n", id)
			inputDevs.Lock()
			delete(inputDevs.pads, id)
			delete(inputDevs.objs, int32(id))
			for i, d := range inputDevs.ids {
				if int(d) == id {
					inputDevs.ids = append(inputDevs.ids[:i:i], inputDevs.ids[i+1:]...)
					break
				}
			}
			inputDevs.Unlock()
			tellListeners("onInputDeviceRemoved", id)
			continue
		}
		if p == nil || ignoreInput {
			continue
		}
		hostabi.ControllerUsed()
		if keySwipes {
			padSwipes(e, inject)
			continue
		}
		now := monotonicNanos() / 1e6
		if e.Kind == gamepad.Button {
			injectKey(inject, keyEv{action: keyAction(e.Down), code: e.Code, time: now, pad: p})
			continue
		}
		if e.Axes == p.axes {
			continue
		}
		p.axes = e.Axes
		obj := padMotionObject()
		events.Lock()
		events.motions[obj] = motion{action: actionMove, x: e.Axes[0], y: e.Axes[1], time: now, downAt: now, pad: p, axes: e.Axes}
		events.Unlock()
		inject(obj)
	}
}

// padMotions are the objects for stick movements, used in turn: there can be
// sixty a second for hours, and Unity is done with one after a frame or two.
var padMotions struct {
	sync.Mutex
	objs [256]uintptr
	next int
}

func padMotionObject() uintptr {
	padMotions.Lock()
	defer padMotions.Unlock()
	o := &padMotions.objs[padMotions.next%len(padMotions.objs)]
	padMotions.next++
	if *o == 0 {
		*o = hostabi.NewFakeObject(motionEventClass)
	}
	return *o
}

func keyAction(down bool) int {
	if down {
		return keyActDown
	}
	return keyActUp
}

func injectKey(inject func(event uintptr), k keyEv) {
	obj := hostabi.NewFakeObject(keyEventClass)
	events.Lock()
	events.keys[obj] = k
	events.Unlock()
	inject(obj)
}

// padSwipes plays a swiping game: the D-pad and either stick swipe (in a game
// with tilting only the right stick; the left one tilts), A is the
// space bar's double tap, B and Start are Android's Back.
func padSwipes(e gamepad.Event, inject func(event uintptr)) {
	if e.Kind == gamepad.Button {
		switch e.Code {
		case gamepad.ButtonA:
			queueKeySwipe(keySpace, e.Down)
		case gamepad.ButtonB, gamepad.ButtonStart:
			injectKey(inject, keyEv{action: keyAction(e.Down), code: keycodeBack, time: monotonicNanos() / 1e6})
		}
		return
	}
	a := &e.Axes
	sx, sy := a[gamepad.LeftX], a[gamepad.LeftY]
	if keyTilt { // the left stick tilts the phone
		tiltTo = 0
		if sx < -0.15 || sx > 0.15 {
			tiltTo = float64(sx)
		}
		sx, sy = 0, 0
	}
	if rx, ry := a[gamepad.RightX], a[gamepad.RightY]; rx*rx+ry*ry > sx*sx+sy*sy {
		sx, sy = rx, ry
	}
	padSwipe(0, sx, sy)
	padSwipe(1, a[gamepad.DpadX], a[gamepad.DpadY])
}

// padSwipe swipes once each time a stick is pushed over, or changes direction.
func padSwipe(which int, x, y float32) {
	last := &inputDevs.swipe[which]
	dir, ax, ay := 0, max(x, -x), max(y, -y)
	if ax*ax+ay*ay < 0.35*0.35 { // let go
		*last = 0
		return
	}
	switch {
	case ax > ay*1.2 && x < 0:
		dir = keyLeft
	case ax > ay*1.2:
		dir = keyRight
	case ay > ax*1.2 && y < 0:
		dir = keyUp
	case ay > ax*1.2:
		dir = keyDown
	}
	if dir == 0 || dir == *last || ax*ax+ay*ay < 0.6*0.6 {
		return
	}
	*last = dir
	queueKeySwipe(dir, true)
	queueKeySwipe(dir, false)
}
