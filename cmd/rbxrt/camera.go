package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"time"
	"unsafe"

	"apk-launcher/internal/hostabi"
)

// The camera, which Roblox uses to move the avatar's face like the player's.
// The engine reads it itself, through the NDK (internal/hostabi/camera.go).
// The Java app's part is Android's permission: the engine asks for it over the
// message bus, in the "PermissionsProtocol" (from the APK's dex):
//
//	SupportsPermissions {permissions}  -> {permissions: those the device has}
//	HasPermissions, PermissionsRequest -> {status: AUTHORIZED|DENIED, missingPermissions}
//	ShouldShowPermissionUpsell, ShouldShowRequestPermissionRationale
//	                                   -> {upsellStatus: SHOW|HIDE, hiddenUpsellPermissions}
//
// The user gives the permission in the launcher (RBXRT_CAMERA=1). Without it
// the engine finds no camera at all.

const permissionCamera = "CAMERA_ACCESS"

func cameraAllowed() bool { return os.Getenv("RBXRT_CAMERA") == "1" }

// answerPermissions is the reply to one request of the protocol.
func answerPermissions(method string, asked []string, camera bool) map[string]any {
	has, missing := []string{}, []string{}
	for _, p := range asked {
		if p == permissionCamera && camera {
			has = append(has, p)
		} else {
			missing = append(missing, p)
		}
	}
	switch method {
	case "SupportsPermissions":
		return map[string]any{"permissions": has}
	case "HasPermissions", "PermissionsRequest":
		status := "AUTHORIZED"
		if len(missing) > 0 {
			status = "DENIED"
		}
		return map[string]any{"status": status, "missingPermissions": missing}
	default:
		return map[string]any{"upsellStatus": "HIDE", "hiddenUpsellPermissions": append([]string{}, asked...)}
	}
}

func askedPermissions(params map[string]any) []string {
	var out []string
	list, _ := params["permissions"].([]any)
	for _, p := range list {
		if s, ok := p.(string); ok && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// registerCamera answers the engine's questions about permissions. It runs on
// the main thread, like registerWebView.
func registerCamera(exports map[string]uintptr, env uintptr) {
	if !cameraAllowed() {
		return
	}
	const protocol = "PermissionsProtocol"
	subscribe, publish := exports[classBus+"doSubscribeProtocolMethodRequestRaw"], exports[classBus+"publishProtocolMethodResponseRaw"]
	if subscribe == 0 || publish == 0 {
		fmt.Println("camera: this engine has no permissions protocol; the camera stays off")
		return
	}
	str := hostabi.NewJavaString
	bus := hostabi.NewFakeObject("com/roblox/universalapp/messagebus/MessageBus")
	for _, method := range []string{"SupportsPermissions", "HasPermissions", "PermissionsRequest",
		"ShouldShowPermissionUpsell", "ShouldShowRequestPermissionRationale"} {
		cb := busCallback(func(params map[string]any) {
			asked := askedPermissions(params)
			answer := answerPermissions(method, asked, hostabi.HasCamera())
			fmt.Printf("camera: %s %v -> %v\n", method, asked, answer)
			text, _ := json.Marshal(answer)
			webView.later(func() {
				hostabi.CallGuestInt8(publish, env, bus, str(protocol), str(method), str(string(text)), 0, str("{}"), 0)
			})
		})
		hostabi.CallGuestInt8(subscribe, env, bus, str(protocol), str(method), cb, 0, 0, 0)
	}
	if os.Getenv("RBXRT_CAMERA_TEST") != "" {
		time.AfterFunc(15*time.Second, func() { webView.later(func() { testCamera(exports, env) }) })
	}
}

// testCamera runs the engine's own camera stream for a few seconds, without a
// game or a login (RBXRT_CAMERA_TEST=1). It counts the pictures and measures
// their brightness; it keeps none.
func testCamera(exports map[string]uintptr, env uintptr) {
	const native = "Java_com_roblox_engine_jni_NativeVideoInterface_"
	const listener = "com/roblox/engine/jni/NativeVideoInterface$VideoStreamListener"
	cls := hostabi.FindClassHandle("com/roblox/engine/jni/NativeVideoInterface")
	fn := func(name string) uintptr {
		if exports[native+name] == 0 {
			fmt.Printf("camera test: the engine has no %s\n", name)
		}
		return exports[native+name]
	}
	hostabi.SetFakeConstructorFunc("com/roblox/engine/jni/NativeVideoInterface$VideoDeviceId", func(a []uintptr) {
		if len(a) >= 4 {
			id, _ := hostabi.JavaStringValue(a[1])
			name, _ := hostabi.JavaStringValue(a[2])
			fmt.Printf("camera test: device preferred=%d %q %q orientation=%d\n", a[0], id, name, a[3])
		}
	})
	if f := fn("nativeGetCameraDevices"); f != 0 {
		hostabi.CallGuestInt3(f, env, cls, 0)
	}
	create, connect, open, play, destroy := fn("createCameraStream"), fn("connectListener"), fn("openVideoStream"), fn("setPlaying"), fn("destroyCameraStream")
	if create == 0 || connect == 0 || open == 0 || play == 0 || destroy == 0 {
		return
	}
	frames := 0
	for _, m := range []string{"signalCameraDisconnected", "signalFormatChanged", "signalVideoStart", "signalVideoStop"} {
		hostabi.SetFakeMethodCallFunc(listener, m, func(_ uintptr, _ string, a [3]uintptr) uintptr {
			fmt.Printf("camera test: %s %d %d %d\n", m, int32(a[0]), int32(a[1]), int32(a[2]))
			return 0
		})
	}
	hostabi.SetFakeMethodCallFunc(listener, "signalVideoFrameArrived", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		if frames++; frames%30 == 1 {
			if addr, size := hostabi.DirectBuffer(a[1]); size > 0 {
				b, sum := unsafe.Slice((*byte)(unsafe.Pointer(addr)), size), 0
				lo, hi := byte(255), byte(0)
				for _, v := range b {
					sum, lo, hi = sum+int(v), min(lo, v), max(hi, v)
				}
				fmt.Printf("camera test: frame %d: %d bytes, width %d, average %d, from %d to %d\n", frames, size, a[2], sum/len(b), lo, hi)
			} else {
				fmt.Printf("camera test: frame %d without a buffer\n", frames)
			}
		}
		return 0
	})
	stream := uintptr(hostabi.CallGuestInt3(create, env, cls, 0))
	obj := hostabi.NewFakeObject(listener)
	fmt.Printf("camera test: connect -> %d\n", hostabi.CallGuestInt8(connect, env, cls, stream, obj, 0, 0, 0, 0)&1)
	rv := hostabi.CallGuestWide(open, []uintptr{env, cls, stream, hostabi.NewJavaString("0"), 640, 480}, 0, 0)
	fmt.Printf("camera test: open -> %d\n", int32(rv))
	hostabi.CallGuestInt8(play, env, cls, stream, 1, 0, 0, 0, 0)
	time.AfterFunc(8*time.Second, func() {
		webView.later(func() {
			hostabi.CallGuestInt8(play, env, cls, stream, 0, 0, 0, 0, 0)
			hostabi.CallGuestInt3(destroy, env, cls, stream)
			fmt.Printf("camera test: done, %d frames in 8 seconds\n", frames)
		})
	})
}
