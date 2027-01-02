package main

import (
	"os"
	"path/filepath"

	"apk-launcher/internal/hostabi"
)

// Angry Birds 2 (Rovio) has Java plugins of its own: for permissions, where
// without an answer its start-up ends in an exception; for headphones; and for
// keys from Android's key store, which it can do without.
func seedRovio(dir, pkg string) {
	const perms = "com/rovio/androidpermissionsplugin/AndroidPermissions"
	plugin := hostabi.NewFakeObject(perms)
	hostabi.SetFakeMethodResult(perms, "instance", plugin)
	hostabi.SetFakeMethodResult(perms, "checkPermission", 1)
	for _, m := range []string{"initialize", "shutdown", "requestPermission", "shouldShowRequestPermissionRationale"} {
		hostabi.SetFakeMethodResult(perms, m, 0)
	}
	const headphones = "com/rovio/androidheadphoneutility/Bridge"
	for _, m := range []string{"initHeadphoneDetection", "isHeadsetConnected", "unregisterReceiver"} {
		hostabi.SetFakeMethodResult(headphones, m, 0)
	}
	seedKeyStore(dir, "com/rovio/abba/keystore/AesKeyStorePlugin")
	seedBeacon(dir, pkg)
}

// seedBeacon answers Rovio's online service "Beacon", which describes the
// device before the game goes on. There is no advertising id, tracking is off,
// and the parts that need Google Play report that they failed.
func seedBeacon(dir, pkg string) {
	const beacon = "com/rovio/beacon/"
	text := func(s string) func(uintptr, string, [3]uintptr) uintptr {
		return func(uintptr, string, [3]uintptr) uintptr { return hostabi.NewJavaString(s) }
	}
	call := hostabi.SetFakeMethodCallFunc
	answer := func(listener uintptr, iface, method, sig string, args ...uintptr) {
		world.main.post(0, func() { invokeProxy(listener, beacon+iface, method, sig, args) })
	}

	const device = beacon + "DeviceInfo"
	installed := uintptr(0) // ms since 1970
	if st, err := os.Stat(dir); err == nil {
		installed = uintptr(st.ModTime().UnixMilli())
	}
	for m, s := range map[string]string{
		"getDataPath": filepath.Join(dir, "files"), "getPlatformIdentifiers": "{}", "getAdvertisingIdentifier": "", "getAppSetId": "",
		"getCarrierName": "", "getNetworkType": "wifi", "getMetaInstallReferrer": "", "packageName": pkg,
	} {
		call(device, m, text(s))
	}
	call(device, "getAndroidId", func(uintptr, string, [3]uintptr) uintptr {
		id, err := deviceID(dir)
		if err != nil {
			return hostabi.NewJavaString("")
		}
		return hostabi.NewJavaString(androidID(id))
	})
	call(device, "getDisplayWidth", func(uintptr, string, [3]uintptr) uintptr { w, _ := hostabi.WindowSize(); return uintptr(w) })
	call(device, "getDisplayHeight", func(uintptr, string, [3]uintptr) uintptr { _, h := hostabi.WindowSize(); return uintptr(h) })
	for m, v := range map[string]uintptr{
		"areRemoteNotificationsEnabled": 0, "getAdvertisingTrackingEnabled": 0, "isChromeOS": 0, "isDemoMode": 0,
		"shouldQueryInstallReferrer": 0, "getPPI": 320,
		"getInstallTime": installed, "getUpdateTime": installed,
	} {
		hostabi.SetFakeMethodResult(device, m, v)
	}
	ids := func(listener uintptr) {
		answer(listener, "DeviceInfo$AsyncIdsListener", "onComplete", "(Ljava/lang/String;ZLjava/lang/String;Ljava/lang/String;)V",
			hostabi.NewJavaString(""), hostabi.Box("java/lang/Boolean", 0), hostabi.NewJavaString(""), hostabi.NewJavaString(""))
	}
	call(device, "getAsyncIdentifiers", func(_ uintptr, _ string, a [3]uintptr) uintptr { ids(a[1]); return 0 })
	call(device, "getAdvertisingId", func(_ uintptr, _ string, a [3]uintptr) uintptr { ids(a[0]); return 0 })
	for _, c := range []string{"DeviceInfo", "Attribution"} {
		call(beacon+c, "getInstallReferrer", func(_ uintptr, _ string, a [3]uintptr) uintptr {
			answer(a[0], c+"$InstallReferrerListener", "onComplete", "(Ljava/lang/String;)V", hostabi.NewJavaString(""))
			return 0
		})
	}

	call(beacon+"Localization", "deviceLocale", text("en_US"))
	call(beacon+"Utils", "getInstallSource", text(""))
	hostabi.SetFakeMethodResult(beacon+"Utils", "isPackageInstalled", 0)
	hostabi.SetFakeMethodResult(beacon+"Utils", "useGooglePlayProvider", 1)
	hostabi.SetFakeMethodResult(beacon+"CarConnectionTracker", "getCurrentDisplayState", 0)
	hostabi.SetFakeMethodResult(beacon+"CarConnectionTracker", "observeCarConnectionState", 0)
	hostabi.SetFakeMethodResult(beacon+"Globals", "getActivity", hostabi.NewFakeObject(activityClass))

	// Google's consent form for ads cannot be shown: no consent is given
	const consent = beacon + "tcfconsent/Consent"
	// An error would make the game ask again at once, forever. The status is 0,
	// unknown: no dialog can be shown here and nobody has agreed to anything.
	for _, m := range []string{"initialize", "showDialog"} {
		call(consent, m, func(_ uintptr, _ string, a [3]uintptr) uintptr {
			answer(a[1], "tcfconsent/Listener", "onSuccess", "(I)V", hostabi.Box("java/lang/Integer", 0))
			return 0
		})
	}
	for _, m := range []string{"getStatus", "isDialogRequired", "isOptionsDialogRequired"} {
		hostabi.SetFakeMethodResult(consent, m, 0)
	}

	const store = beacon + "billing/GooglePlayBillingProvider"
	shop := uintptr(0) // who listens to the shop
	hostabi.SetFakeConstructorFunc(store, func(a []uintptr) {
		if len(a) > 0 {
			shop = a[0]
		}
	})
	call(store, "initialize", func(uintptr, string, [3]uintptr) uintptr {
		answer(shop, "billing/GooglePlayBillingListener", "onInitializeError", "(Ljava/lang/String;)V", hostabi.NewJavaString("no Google Play on this PC"))
		return 0
	})
	call(store, "restorePurchases", func(uintptr, string, [3]uintptr) uintptr {
		answer(shop, "billing/GooglePlayBillingListener", "onRestoreError", "()V")
		return 0
	})
}
