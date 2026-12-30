package main

import (
	"fmt"
	"math"
	"os"
	"strings"
	"sync"

	"apk-launcher/internal/hostabi"
)

// The window's mouse is a finger on Unity's touchscreen: the left button
// down/up and motion while it is held become android.view.MotionEvent
// objects (ACTION_DOWN, ACTION_MOVE, ACTION_UP) given to
// UnityPlayer.nativeInjectEvent. Keys become android.view.KeyEvent objects
// (Escape is Android's Back key). Unity reads each event through JNI calls
// on it, answered here from the event's own state.

const (
	motionEventClass = "android/view/MotionEvent"
	keyEventClass    = "android/view/KeyEvent"

	actionDown   = 0
	actionUp     = 1
	actionMove   = 2
	sourceTouch  = 0x1002 // SOURCE_TOUCHSCREEN
	sourceKbd    = 0x101  // SOURCE_KEYBOARD
	toolFinger   = 1
	keyActDown   = 0
	keyActUp     = 1
	keycodeBack  = 4
	keycodeEsc   = 111
	evdevLeftBtn = 0x110
)

type motion struct {
	action       int
	x, y         float32
	time, downAt int64 // ms, uptime clock
}

type keyEv struct {
	action, code, meta, scan int
	unicode                  rune
	time                     int64
}

var events struct {
	sync.Mutex
	motions map[uintptr]motion
	keys    map[uintptr]keyEv
	down    bool
	downAt  int64
}

var traceInput = os.Getenv("UNITYRT_TRACE_INPUT") != ""

// UNITYRT_NO_INPUT=1: the real mouse and keyboard do nothing (tests with UNITYRT_TAP)
var ignoreInput = os.Getenv("UNITYRT_NO_INPUT") != ""

func f32(v float32) uintptr { return uintptr(math.Float32bits(v)) }

func seedInput() {
	events.motions = map[uintptr]motion{}
	events.keys = map[uintptr]keyEv{}
	hostabi.SetExclusiveClasses(motionEventClass, keyEventClass)
	get := func(obj uintptr) motion {
		events.Lock()
		defer events.Unlock()
		return events.motions[obj]
	}
	call := hostabi.SetFakeMethodCallFunc
	ans := func(name string, f func(m motion, sig string, a [3]uintptr) uintptr) {
		call(motionEventClass, name, func(obj uintptr, sig string, a [3]uintptr) uintptr {
			r := f(get(obj), sig, a)
			if traceInput {
				fmt.Fprintf(os.Stderr, "unityrt: input: %#x.%s%s -> %#x\n", obj, name, sig, r)
			}
			return r
		})
	}
	ans("getAction", func(m motion, _ string, _ [3]uintptr) uintptr { return uintptr(m.action) })
	ans("getActionMasked", func(m motion, _ string, _ [3]uintptr) uintptr { return uintptr(m.action) })
	ans("getActionIndex", func(motion, string, [3]uintptr) uintptr { return 0 })
	ans("getPointerCount", func(motion, string, [3]uintptr) uintptr { return 1 })
	ans("getPointerId", func(motion, string, [3]uintptr) uintptr { return 0 })
	ans("findPointerIndex", func(motion, string, [3]uintptr) uintptr { return 0 })
	for _, n := range []string{"getX", "getRawX", "getHistoricalX"} {
		ans(n, func(m motion, _ string, _ [3]uintptr) uintptr { return f32(m.x) })
	}
	for _, n := range []string{"getY", "getRawY", "getHistoricalY"} {
		ans(n, func(m motion, _ string, _ [3]uintptr) uintptr { return f32(m.y) })
	}
	ans("getAxisValue", func(m motion, _ string, a [3]uintptr) uintptr {
		switch int32(a[0]) {
		case 0: // AXIS_X
			return f32(m.x)
		case 1: // AXIS_Y
			return f32(m.y)
		case 2: // AXIS_PRESSURE
			return f32(1)
		}
		return f32(0)
	})
	ans("getPressure", func(motion, string, [3]uintptr) uintptr { return f32(1) })
	for _, n := range []string{"getSize", "getTouchMajor", "getTouchMinor", "getToolMajor", "getToolMinor"} {
		ans(n, func(motion, string, [3]uintptr) uintptr { return f32(0.1) })
	}
	for _, n := range []string{"getXPrecision", "getYPrecision"} {
		ans(n, func(motion, string, [3]uintptr) uintptr { return f32(1) })
	}
	ans("getOrientation", func(motion, string, [3]uintptr) uintptr { return f32(0) })
	ans("getEventTime", func(m motion, _ string, _ [3]uintptr) uintptr { return uintptr(m.time) })
	ans("getEventTimeNano", func(m motion, _ string, _ [3]uintptr) uintptr { return uintptr(m.time * 1e6) })
	ans("getDownTime", func(m motion, _ string, _ [3]uintptr) uintptr { return uintptr(m.downAt) })
	ans("getSource", func(motion, string, [3]uintptr) uintptr { return sourceTouch })
	ans("isFromSource", func(_ motion, _ string, a [3]uintptr) uintptr {
		if uint32(a[0])&sourceTouch == uint32(a[0]) {
			return 1
		}
		return 0
	})
	ans("getToolType", func(motion, string, [3]uintptr) uintptr { return toolFinger })
	ans("getDeviceId", func(motion, string, [3]uintptr) uintptr { return 1 })
	for _, n := range []string{"getMetaState", "getButtonState", "getHistorySize", "getFlags", "getEdgeFlags", "getHistoricalEventTime"} {
		ans(n, func(motion, string, [3]uintptr) uintptr { return 0 })
	}
	ans("getDevice", func(motion, string, [3]uintptr) uintptr { return hostabi.NewFakeObject("android/view/InputDevice") })
	ans("recycle", func(motion, string, [3]uintptr) uintptr { return 0 })
	// MotionEvent.obtain(other): a copy Unity keeps while the original is recycled
	call(motionEventClass, "obtain", func(_ uintptr, sig string, a [3]uintptr) uintptr {
		if sig != "(Landroid/view/MotionEvent;)Landroid/view/MotionEvent;" {
			return 0
		}
		m := get(a[0])
		obj := hostabi.NewFakeObject(motionEventClass)
		events.Lock()
		events.motions[obj] = m
		events.Unlock()
		return obj
	})

	getKey := func(obj uintptr) keyEv {
		events.Lock()
		defer events.Unlock()
		return events.keys[obj]
	}
	kans := func(name string, f func(k keyEv) uintptr) {
		call(keyEventClass, name, func(obj uintptr, _ string, _ [3]uintptr) uintptr { return f(getKey(obj)) })
	}
	kans("getAction", func(k keyEv) uintptr { return uintptr(k.action) })
	kans("getKeyCode", func(k keyEv) uintptr { return uintptr(k.code) })
	kans("getScanCode", func(k keyEv) uintptr { return uintptr(k.scan) })
	kans("getMetaState", func(k keyEv) uintptr { return uintptr(k.meta) })
	kans("getModifiers", func(k keyEv) uintptr { return uintptr(k.meta) })
	kans("getUnicodeChar", func(k keyEv) uintptr { return uintptr(k.unicode) })
	kans("getRepeatCount", func(keyEv) uintptr { return 0 })
	kans("getEventTime", func(k keyEv) uintptr { return uintptr(k.time) })
	kans("getDownTime", func(k keyEv) uintptr { return uintptr(k.time) })
	kans("getSource", func(keyEv) uintptr { return sourceKbd })
	kans("getDeviceId", func(keyEv) uintptr { return 2 })
	kans("getFlags", func(keyEv) uintptr { return 0 })
	kans("isSystem", func(k keyEv) uintptr {
		if k.code == keycodeBack {
			return 1
		}
		return 0
	})
	kans("getCharacters", func(keyEv) uintptr { return 0 })
}

// pumpInput turns the window's events into Unity input events and hands each
// to inject (nativeInjectEvent).
func pumpInput(inject func(event uintptr)) {
	for _, e := range hostabi.PollInput() {
		if ignoreInput { // scripted taps only
			continue
		}
		now := monotonicNanos() / 1e6
		switch e.Kind {
		case hostabi.InputPointer:
			action := -1
			events.Lock()
			switch {
			case e.Action == hostabi.PointerDown && e.Button == evdevLeftBtn:
				action, events.down, events.downAt = actionDown, true, now
			case e.Action == hostabi.PointerUp && e.Button == evdevLeftBtn && events.down:
				action, events.down = actionUp, false
			case e.Action == hostabi.PointerMove && events.down:
				action = actionMove
			case e.Action == hostabi.PointerLeave && events.down:
				action, events.down = actionUp, false
			}
			downAt := events.downAt
			events.Unlock()
			if action < 0 {
				continue
			}
			obj := hostabi.NewFakeObject(motionEventClass)
			events.Lock()
			events.motions[obj] = motion{action: action, x: e.X, y: e.Y, time: now, downAt: downAt}
			events.Unlock()
			if traceInput {
				fmt.Fprintf(os.Stderr, "unityrt: input: inject motion %#x action %d at %.0f,%.0f\n", obj, action, e.X, e.Y)
			}
			inject(obj)
		case hostabi.InputKey:
			code := e.KeyCode
			if keySwipes && queueKeySwipe(code, e.Down) {
				continue
			}
			if e.ScanCode == 1 || code == keycodeEsc { // Escape: Back, as on a phone
				code = keycodeBack
			}
			action := keyActUp
			if e.Down {
				action = keyActDown
			}
			obj := hostabi.NewFakeObject(keyEventClass)
			events.Lock()
			events.keys[obj] = keyEv{action: action, code: code, meta: e.Meta, scan: e.ScanCode, unicode: e.Unicode, time: now}
			events.Unlock()
			inject(obj)
		}
	}
}

// Scripted taps for testing without a mouse: UNITYRT_TAP="2600:640,502;3000:100,80"
// taps at (x, y) at those frames (finger down, and up three frames later);
// "2600:900,400>300,400" swipes from the first point to the second in 12 frames.
type scriptedTap struct {
	frame  int
	x, y   float32
	x2, y2 float32
	steps  int // frames from finger down to up
}

func parseTaps(spec string) []scriptedTap {
	var taps []scriptedTap
	for _, part := range strings.Split(spec, ";") {
		t := scriptedTap{steps: 3}
		from, to, swipe := strings.Cut(strings.TrimSpace(part), ">")
		if n, _ := fmt.Sscanf(from, "%d:%f,%f", &t.frame, &t.x, &t.y); n != 3 {
			continue
		}
		t.x2, t.y2 = t.x, t.y
		if swipe {
			if n, _ := fmt.Sscanf(to, "%f,%f", &t.x2, &t.y2); n != 2 {
				continue
			}
			t.steps = 12
		}
		taps = append(taps, t)
	}
	return taps
}

var scriptedDownAt int64 // when the scripted finger went down (ms)

// scriptedInput injects the taps due at this frame.
func scriptedInput(taps []scriptedTap, frame int, inject func(event uintptr)) {
	for _, t := range taps {
		step := frame - t.frame
		action := -1
		switch {
		case step == 0:
			action = actionDown
		case step == t.steps:
			action = actionUp
		case step > 0 && step < t.steps && (t.x2 != t.x || t.y2 != t.y):
			action = actionMove
		}
		if action < 0 {
			continue
		}
		now := monotonicNanos() / 1e6
		if action == actionDown {
			scriptedDownAt = now
		}
		k := float32(step) / float32(t.steps)
		x, y := t.x+(t.x2-t.x)*k, t.y+(t.y2-t.y)*k
		obj := hostabi.NewFakeObject(motionEventClass)
		events.Lock()
		events.motions[obj] = motion{action: action, x: x, y: y, time: now, downAt: scriptedDownAt}
		events.Unlock()
		if action != actionMove {
			fmt.Fprintf(os.Stderr, "unityrt: scripted tap %s at %.0f,%.0f (frame %d)\n", map[int]string{actionDown: "down", actionUp: "up"}[action], x, y, frame)
		}
		inject(obj)
	}
}

// seedInputDevices: the "phone" has a touchscreen (device 1, which every
// MotionEvent comes from) and a keyboard (device 2, for KeyEvents). Unity's
// input system registers devices from InputDevice.getDeviceIds/getDevice and
// ignores events from devices it does not know.
func seedInputDevices() {
	const cls = "android/view/InputDevice"
	str := hostabi.NewJavaString
	type dev struct {
		id      int32
		name    string
		sources uintptr
		kbd     uintptr // KEYBOARD_TYPE_NONE 0, ALPHABETIC 2
	}
	devs := map[int32]uintptr{}
	for _, d := range []dev{{1, "unityrt touchscreen", sourceTouch, 0}, {2, "unityrt keyboard", sourceKbd, 2}} {
		o := hostabi.NewFakeObject(cls)
		hostabi.SetObjectMethodResult(o, "getId", uintptr(d.id))
		hostabi.SetObjectMethodResult(o, "getName", str(d.name))
		hostabi.SetObjectMethodResult(o, "getDescriptor", str(fmt.Sprintf("unityrt-%d", d.id)))
		hostabi.SetObjectMethodResult(o, "getSources", d.sources)
		hostabi.SetObjectMethodResult(o, "getKeyboardType", d.kbd)
		hostabi.SetObjectMethodResult(o, "isVirtual", 0)
		hostabi.SetObjectMethodResult(o, "isExternal", 0)
		hostabi.SetObjectMethodResult(o, "isEnabled", 1)
		hostabi.SetObjectMethodResult(o, "getVendorId", 0)
		hostabi.SetObjectMethodResult(o, "getProductId", 0)
		hostabi.SetObjectMethodResult(o, "getControllerNumber", 0)
		hostabi.SetObjectMethodResult(o, "getMotionRanges", hostabi.NewFakeObject("java/util/ArrayList"))
		devs[d.id] = o
	}
	call := hostabi.SetFakeMethodCallFunc
	call(cls, "getDeviceIds", func(uintptr, string, [3]uintptr) uintptr { return hostabi.NewIntArray([]int32{1, 2}) })
	call(cls, "getDevice", func(_ uintptr, _ string, a [3]uintptr) uintptr { return devs[int32(a[0])] })
	call(cls, "supportsSource", func(obj uintptr, _ string, a [3]uintptr) uintptr {
		for id, o := range devs {
			if o == obj {
				s := map[int32]uint32{1: sourceTouch, 2: sourceKbd}[id]
				if s&uint32(a[0]) == uint32(a[0]) {
					return 1
				}
			}
		}
		return 0
	})
	call(cls, "getMotionRange", func(uintptr, string, [3]uintptr) uintptr { return 0 })
	call(cls, "hasKeys", func(uintptr, string, [3]uintptr) uintptr { return 0 })
	hostabi.SetFakeField(cls, "SOURCE_TOUCHSCREEN", sourceTouch)
	hostabi.SetFakeField(cls, "SOURCE_KEYBOARD", sourceKbd)
	hostabi.SetFakeField(cls, "SOURCE_MOUSE", 0x2002)
	hostabi.SetFakeField(cls, "SOURCE_JOYSTICK", 0x01000010)
	hostabi.SetFakeField(cls, "SOURCE_GAMEPAD", 0x401)
	hostabi.SetFakeField(cls, "SOURCE_CLASS_POINTER", 0x2)
	hostabi.SetFakeField(cls, "SOURCE_CLASS_BUTTON", 0x1)
	// KeyCharacterMap.load(deviceId): a map that turns no key into a character
	kcm := hostabi.NewFakeObject("android/view/KeyCharacterMap")
	call("android/view/KeyCharacterMap", "load", func(uintptr, string, [3]uintptr) uintptr { return kcm })
	call("android/view/KeyCharacterMap", "get", func(uintptr, string, [3]uintptr) uintptr { return 0 })
	call("android/view/KeyCharacterMap", "getKeyboardType", func(uintptr, string, [3]uintptr) uintptr { return 2 })
}
