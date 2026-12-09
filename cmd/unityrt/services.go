package main

import (
	"rbxrt/internal/hostabi"
)

// Google and store services the game asks about before its menu. None exist
// on this PC; each answers the way a phone without them would, so the game
// carries on offline: no consent form is needed, billing is unavailable.

func seedServices() {
	call := hostabi.SetFakeMethodCallFunc
	self := func(obj uintptr, _ string, _ [3]uintptr) uintptr { return obj }

	// User Messaging Platform (ad consent): consent not required.
	const ump = "com/google/android/ump/"
	ci := hostabi.NewFakeObject(ump + "ConsentInformation")
	call(ump+"UserMessagingPlatform", "getConsentInformation", func(uintptr, string, [3]uintptr) uintptr { return ci })
	for _, b := range []string{ump + "ConsentRequestParameters$Builder", ump + "ConsentDebugSettings$Builder"} {
		for _, m := range []string{"setTagForUnderAgeOfConsent", "setConsentDebugSettings", "setAdMobAppId", "setDebugGeography", "addTestDeviceHashedId", "setForceTesting"} {
			call(b, m, self)
		}
		params := hostabi.NewFakeObject(b[:len(b)-len("$Builder")])
		call(b, "build", func(uintptr, string, [3]uintptr) uintptr { return params })
	}
	const cic = ump + "ConsentInformation"
	call(cic, "requestConsentInfoUpdate", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		success := a[2]
		world.main.post(0, func() {
			invokeProxy(success, cic+"$OnConsentInfoUpdateSuccessListener", "onConsentInfoUpdateSuccess", "()V", nil)
		})
		return 0
	})
	call(cic, "canRequestAds", func(uintptr, string, [3]uintptr) uintptr { return 1 })
	call(cic, "getConsentStatus", func(uintptr, string, [3]uintptr) uintptr { return 1 }) // NOT_REQUIRED
	call(cic, "isConsentFormAvailable", func(uintptr, string, [3]uintptr) uintptr { return 0 })
	call(cic, "reset", func(uintptr, string, [3]uintptr) uintptr { return 0 })
	notRequired := hostabi.NewFakeObject(cic + "$PrivacyOptionsRequirementStatus")
	hostabi.SetObjectMethodResult(notRequired, "ordinal", 1)
	hostabi.SetObjectMethodResult(notRequired, "name", hostabi.NewJavaString("NOT_REQUIRED"))
	call(cic, "getPrivacyOptionsRequirementStatus", func(uintptr, string, [3]uintptr) uintptr { return notRequired })

	// Nekki's billing helper: the store is unavailable (BILLING_UNAVAILABLE = 3).
	const bh = "com/nekki/billing/BillingHelper"
	call(bh, "Init", func(uintptr, string, [3]uintptr) uintptr { return 0 })
	call(bh, "Connect", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		cb := a[0]
		world.main.post(0, func() {
			invokeProxy(cb, "com/nekki/billing/IConnectingCallback", "onResult", "(ILjava/lang/Boolean;)V",
				[]uintptr{hostabi.Box("java/lang/Integer", 3), hostabi.Box("java/lang/Boolean", 0)})
		})
		return 0
	})

	// Google Play Games sign-in: answered at once with "sign-in required"
	// (CommonStatusCodes.SIGN_IN_REQUIRED = 4), as for a player who is not
	// signed in, instead of the game waiting for its timeout.
	const bridge = "com/google/games/bridge/"
	status := hostabi.NewFakeObject("com/google/android/gms/common/api/Status")
	hostabi.SetObjectMethodResult(status, "getStatusCode", 4)
	hostabi.SetObjectMethodResult(status, "isSuccess", 0)
	hostabi.SetObjectMethodResult(status, "isCanceled", 0)
	token := hostabi.NewFakeObject(bridge + "TokenResult")
	hostabi.SetObjectMethodResult(token, "getStatusCode", 4)
	hostabi.SetObjectMethodResult(token, "getStatus", status)
	for _, m := range []string{"getAuthCode", "getEmail", "getIdToken"} {
		hostabi.SetObjectMethodResult(token, m, hostabi.NewJavaString(""))
	}
	pending := hostabi.NewFakeObject(bridge + "TokenPendingResult")
	hostabi.SetObjectMethodResult(pending, "await", token)
	hostabi.SetObjectMethodResult(pending, "isCanceled", 0)
	hostabi.SetObjectMethodResult(pending, "cancel", 0)
	call(bridge+"TokenPendingResult", "setResultCallback", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		cb := a[0]
		world.main.post(0, func() {
			invokeProxy(cb, "com/google/android/gms/common/api/ResultCallback", "onResult",
				"(Lcom/google/android/gms/common/api/Result;)V", []uintptr{token})
		})
		return 0
	})
	call(bridge+"HelperFragment", "fetchToken", func(uintptr, string, [3]uintptr) uintptr { return pending })

	// KeyEvent key codes the game reads
	codes := map[string]uintptr{
		"KEYCODE_BACK": 4, "KEYCODE_MENU": 82, "KEYCODE_ESCAPE": 111, "KEYCODE_CAMERA": 27,
		"KEYCODE_VOLUME_UP": 24, "KEYCODE_VOLUME_DOWN": 25, "KEYCODE_ZOOM_IN": 168, "KEYCODE_ZOOM_OUT": 169,
		"KEYCODE_SPACE": 62, "KEYCODE_ENTER": 66, "KEYCODE_DPAD_UP": 19, "KEYCODE_DPAD_DOWN": 20,
		"KEYCODE_DPAD_LEFT": 21, "KEYCODE_DPAD_RIGHT": 22, "ACTION_DOWN": 0, "ACTION_UP": 1,
	}
	for n, v := range codes {
		hostabi.SetFakeField("android/view/KeyEvent", n, v)
	}
}
