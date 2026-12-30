package main

import (
	"fmt"

	"apk-launcher/internal/gamepad"
	"apk-launcher/internal/hostabi"
	"apk-launcher/internal/loader"
)

// Game controllers, given to the engine as Roblox's Java input layer does it
// (recovered from the APK's dex, classes zj.q, zj.h, zj.j):
//
//	nativeSetGamepadSupportedKeyWithGamepadType(device, keyCode, has, type)
//	nativeSetGamepadSupportedMotionWithGamepadType(device, axis, direction, has, type)
//	nativeGamepadConnectEventWithGamepadType(device, type)   type: gamepad.Type
//	nativeGamepadButtonEvent(device, keyCode, down)
//	nativeGamepadAxisEvent(device, axis, x, y, z)
//	nativeGamepadDisconnectEvent(device)
//
// A stick is sent as x and -y under both of its axis numbers, a trigger or a
// D-pad direction as z.

// robloxPadKeys are the buttons the app asks about.
var robloxPadKeys = [...]int{gamepad.ButtonA, gamepad.ButtonB, gamepad.ButtonX, gamepad.ButtonY,
	19, 20, 21, 22, // KEYCODE_DPAD_*
	gamepad.ButtonR1, gamepad.ButtonL1, gamepad.ButtonThumbL, gamepad.ButtonThumbR,
	gamepad.ButtonSelect, gamepad.ButtonStart}

// robloxPadAxes are the axes it asks about: the sticks, both names of the
// triggers, and the D-pad.
var robloxPadAxes = [...]int{0, 1, 11, 14, 17, 18, 22, 23, 15, 16}

// gamepadDriver returns the main loop's controller step, or nil when the
// engine lacks the functions. The step's argument is whether the app has
// started: controllers are announced from then on.
func gamepadDriver(im *loader.Image) func(ready bool) {
	exp := func(name string) uintptr { return im.Exports[inputClass+name] }
	keyFn := exp("nativeSetGamepadSupportedKeyWithGamepadType")
	motionFn := exp("nativeSetGamepadSupportedMotionWithGamepadType")
	connectFn := exp("nativeGamepadConnectEventWithGamepadType")
	disconnectFn := exp("nativeGamepadDisconnectEvent")
	buttonFn := exp("nativeGamepadButtonEvent")
	axisFn := exp("nativeGamepadAxisEvent")
	if keyFn == 0 || motionFn == 0 || connectFn == 0 || disconnectFn == 0 || buttonFn == 0 || axisFn == 0 {
		fmt.Printf("input: this Roblox has no known controller functions\n")
		return nil
	}
	gamepad.Start()
	env := hostabi.JNIEnvAddr()
	cls := hostabi.FindClassHandle("com/roblox/engine/jni/NativeInputInterface")
	one := func(b bool) uintptr {
		if b {
			return 1
		}
		return 0
	}
	supported := func(p *gamepad.Info, here bool) {
		id, typ := uintptr(p.ID), uintptr(p.Type)
		if !here {
			typ = 0
		}
		for _, k := range robloxPadKeys {
			has := false
			for _, b := range p.Buttons {
				has = has || b == k
			}
			hostabi.CallGuestInt8(keyFn, env, cls, id, uintptr(k), one(here && has), typ, 0, 0)
		}
		for _, a := range robloxPadAxes {
			has := one(here && a != 22 && a != 23 && (a != 17 && a != 18 || p.Triggers))
			hostabi.CallGuestInt8(motionFn, env, cls, id, uintptr(a), uintptr(0xffffffff), has, typ, 0)
			if a == 15 || a == 16 { // the D-pad's other direction
				hostabi.CallGuestInt8(motionFn, env, cls, id, uintptr(a), 1, has, typ, 0)
			}
		}
	}
	axis := func(p *gamepad.Info, a uintptr, x, y, z float32) {
		hostabi.CallGuestWide(axisFn, []uintptr{env, cls, uintptr(p.ID), a}, x, y, z)
	}
	known := map[int][gamepad.NumAxes]float32{} // what the engine was told last
	connect := func(p *gamepad.Info) {
		if _, ok := known[p.ID]; ok {
			return
		}
		known[p.ID] = [gamepad.NumAxes]float32{}
		supported(p, true)
		hostabi.CallGuestInt8(connectFn, env, cls, uintptr(p.ID), uintptr(p.Type), 0, 0, 0, 0)
		fmt.Printf("input: controller %d connected: %q (%04x:%04x, type %d)\n", p.ID, p.Name, p.Vendor, p.Product, p.Type)
	}
	return func(ready bool) {
		if !ready { // the events wait in the queue
			return
		}
		for _, e := range gamepad.Poll(hostabi.WindowFocused()) {
			p := e.Pad
			if e.Kind == gamepad.Button || e.Kind == gamepad.Motion {
				hostabi.ControllerUsed()
			}
			switch e.Kind {
			case gamepad.Connected:
				connect(p)
			case gamepad.Disconnected:
				if _, ok := known[p.ID]; !ok {
					continue
				}
				delete(known, p.ID)
				supported(p, false)
				hostabi.CallGuestInt3(disconnectFn, env, cls, uintptr(p.ID))
				fmt.Printf("input: controller %d disconnected\n", p.ID)
			case gamepad.Button:
				switch e.Code {
				case gamepad.ButtonL2, gamepad.ButtonR2, gamepad.ButtonMode:
					continue // the triggers are axes; Roblox does not take the middle button
				}
				hostabi.CallGuestInt8(buttonFn, env, cls, uintptr(p.ID), uintptr(e.Code), one(e.Down), 0, 0, 0)
				if debugInput {
					fmt.Printf("input: controller %d button %d down=%v\n", p.ID, e.Code, e.Down)
				}
			case gamepad.Motion:
				old, a := known[p.ID], e.Axes
				known[p.ID] = a
				if a[0] != old[0] || a[1] != old[1] {
					axis(p, 0, a[0], -a[1], 0)
					axis(p, 1, a[0], -a[1], 0)
				}
				if a[2] != old[2] || a[3] != old[3] {
					axis(p, 11, a[2], -a[3], 0)
					axis(p, 14, a[2], -a[3], 0)
				}
				if a[4] != old[4] {
					axis(p, 17, 0, 0, a[4])
				}
				if a[5] != old[5] {
					axis(p, 18, 0, 0, a[5])
				}
				if a[6] != old[6] {
					axis(p, 15, 0, 0, a[6])
				}
				if a[7] != old[7] {
					axis(p, 16, 0, 0, -a[7])
				}
				if debugInput {
					fmt.Printf("input: controller %d axes %.2f\n", p.ID, a)
				}
			}
		}
	}
}
