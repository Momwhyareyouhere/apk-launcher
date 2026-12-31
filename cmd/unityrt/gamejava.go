package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"apk-launcher/internal/hostabi"
)

// Small Java helpers that games bring themselves, answered as their own code
// does (read from the games' DEX files).

// seedSybo: Subway Surfers (SYBO, Kiloo) and the plugins it uses.
func seedSybo(dir string) {
	str := hostabi.NewJavaString
	call := hostabi.SetFakeMethodCallFunc

	// The profile's folder: activity.getFilesDir().getAbsolutePath()
	hostabi.SetFakeMethodResult("com/sybogames/chili/migration/KilooPlatformAndroidBridge", "getUserdataPath",
		str(filepath.Join(dir, "files")))

	// PreciseLocale: the system's language, as in seedLocale
	const locale = "com/kokosoft/preciselocale/PreciseLocale"
	for method, v := range map[string]string{"getLanguage": "en", "getRegion": "US", "getLanguageID": "en_US",
		"getCurrencyCode": "USD", "getCurrencySymbol": "$"} {
		hostabi.SetFakeMethodResult(locale, method, str(v))
	}

	// The network: 0 none, 1 there is one, 2 a metered one. Android calls back
	// once after registering, and at every change (which a PC rarely has).
	const network = "com/sybo/utility/network/NetworkConnectionHelper"
	helper := hostabi.NewFakeObject(network)
	call(network, "CreateInstance", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		callback := a[0]
		world.main.post(100*time.Millisecond, func() {
			invokeProxy(callback, network+"$NetworkStatusCallback", "OnReceivedNetworkStatus", "(I)V",
				[]uintptr{hostabi.Box("java/lang/Integer", 1)})
		})
		return helper
	})

	// Google's consent form for personalised ads needs Google Play services: it
	// fails as on a phone without them, and the game goes on without consent.
	const ump = "com/sybo/ads/admob/UMP"
	for method, l := range map[string]struct {
		listener string
		arg      int
	}{"loadConsent": {"$LoadListener", 1}, "presentScreen": {"$PresentListener", 2}} {
		call(ump, method, func(_ uintptr, _ string, a [3]uintptr) uintptr {
			world.main.post(0, func() {
				invokeProxy(a[l.arg], ump+l.listener, "OnFailed", "(Ljava/lang/String;I)V",
					[]uintptr{str("no Google Play services"), hostabi.Box("java/lang/Integer", 2)}) // INTERNET_ERROR
			})
			return 0
		})
	}
	// No advertising id either: all zeros, as the helper answers itself then
	const adID = "com/sybo/consent/ConsentAdvertisingIdHelper"
	for _, method := range []string{"RequestAdvertisingIdentifierAsync", "RequestAmazonAdvertisingIdentifierAsync"} {
		call(adID, method, func(_ uintptr, _ string, a [3]uintptr) uintptr {
			world.main.post(0, func() {
				invokeProxy(a[1], adID+"$AdvertisingIdCallback", "OnResult", "(Ljava/lang/String;ZLjava/lang/String;)V",
					[]uintptr{str("00000000-0000-0000-0000-000000000000"), hostabi.Box("java/lang/Boolean", 0), str("no Google Play services")})
			})
			return 0
		})
	}
	// Notifications: not allowed (there is nowhere to show them)
	const notes = "com/sybo/notifications/NotificationsPermissionsActivity"
	for _, method := range []string{"RequestPermission", "ShouldShowPermissionRationaleUI"} {
		call(notes, method, func(_ uintptr, _ string, a [3]uintptr) uintptr {
			world.main.post(0, func() {
				invokeProxy(a[1], notes+"$ActionCallback", "OnFinish", "(Z)V", []uintptr{hostabi.Box("java/lang/Boolean", 0)})
			})
			return 0
		})
	}
	const memory = "com/sybo/corenative/MemoryHelper"
	hostabi.SetFakeMethodResult(memory, "instance", hostabi.NewFakeObject(memory))
	call(memory, "GetAndroidAvailableMemory", func(uintptr, string, [3]uintptr) uintptr { return availableMemory() })

	hostabi.SetFakeMethodResult("com/sybo/analytics/ChipsetUtils", "GetChipsetName", str("unknown"))

	// Play Asset Delivery: no Play Store here, all of the game is in the APK
	const packs = "com/unity3d/player/PlayAssetDeliveryUnityWrapper"
	hostabi.SetFakeMethodResult(packs, "init", hostabi.NewFakeObject(packs))
	hostabi.SetFakeMethodResult(packs, "getInstance", hostabi.NewFakeObject(packs))
	hostabi.SetFakeMethodResult(packs, "playCoreApiMissing", 1)
}

// availableMemory is the PC's, in bytes.
func availableMemory() uintptr { return systemMemory("MemAvailable") }

// systemMemory reads one line of /proc/meminfo, in bytes.
func systemMemory(name string) uintptr {
	b, _ := os.ReadFile("/proc/meminfo")
	for _, line := range strings.Split(string(b), "\n") {
		var kb uintptr
		if n, _ := fmt.Sscanf(line, name+": %d kB", &kb); n == 1 {
			return kb << 10
		}
	}
	return 1 << 30
}

// activityManager is Android's service that tells an app about the memory.
var activityManager = sync.OnceValue(func() uintptr {
	const am = "android/app/ActivityManager"
	hostabi.SetFakeMethodCallFunc(am, "getMemoryInfo", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		for field, v := range map[string]uintptr{"availMem": availableMemory(), "totalMem": systemMemory("MemTotal"),
			"threshold": 100 << 20, "lowMemory": 0} {
			hostabi.SetObjectField(a[0], field, v)
		}
		return 0
	})
	hostabi.SetFakeMethodResult(am, "isLowRamDevice", 0)
	hostabi.SetFakeMethodResult(am, "getMemoryClass", 256) // MB
	hostabi.SetFakeMethodResult(am, "getLargeMemoryClass", 512)
	return hostabi.NewFakeObject(am)
})

// chooseWindow gives a game for an upright phone an upright window, unless a
// size is asked for.
func chooseWindow(apkPath string) {
	if os.Getenv("RBXRT_WINDOW_WIDTH") != "" || os.Getenv("RBXRT_WINDOW_HEIGHT") != "" || !wantsPortrait(apkPath) {
		return
	}
	os.Setenv("RBXRT_WINDOW_WIDTH", "540")
	os.Setenv("RBXRT_WINDOW_HEIGHT", "960")
	fmt.Println("the game is made for an upright screen")
}

// wantsPortrait reads android:screenOrientation of the game's main activity,
// the first one, or of its Unity one.
func wantsPortrait(apkPath string) bool {
	m := apkManifest(apkPath)
	if m == nil {
		return false
	}
	if m.Package == "com.kiloo.subwaysurf" {
		return true // its manifest allows every orientation, but it is played upright
	}
	for _, e := range m.Elements {
		if e.Name != "activity" {
			continue
		}
		name, orientation := "", int64(-1)
		for _, at := range e.Attrs {
			switch {
			case at.Name == "name":
				name = at.Value
			case at.Name == "screenOrientation" || at.ResID == 0x0101001e:
				orientation = at.Int
			}
		}
		switch orientation {
		case 1, 7, 9, 12: // portrait, sensorPortrait, reversePortrait, userPortrait
			return true
		}
		if strings.Contains(name, "UnityPlayer") || orientation >= 0 {
			break
		}
	}
	return false
}
