package main

import (
	"apk-launcher/internal/hostabi"
	"strings"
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

	// Google Play Billing, used by Unity's own purchasing package: the client
	// is built, but connecting says BILLING_UNAVAILABLE (3), as on a phone
	// without the Play Store. A null builder made the game's start-up throw.
	const bc = "com/android/billingclient/api/"
	billing := hostabi.NewFakeObject(bc + "BillingClient")
	builder := hostabi.NewFakeObject(bc + "BillingClient$Builder")
	call(bc+"BillingClient", "newBuilder", func(uintptr, string, [3]uintptr) uintptr { return builder })
	for _, m := range []string{"setListener", "enablePendingPurchases", "enableAlternativeBilling",
		"enableUserChoiceBilling", "enableAutoServiceReconnection"} {
		call(bc+"BillingClient$Builder", m, self)
	}
	call(bc+"BillingClient$Builder", "build", func(uintptr, string, [3]uintptr) uintptr { return billing })
	unavailable := hostabi.NewFakeObject(bc + "BillingResult")
	hostabi.SetObjectMethodResult(unavailable, "getResponseCode", 3)
	hostabi.SetObjectMethodResult(unavailable, "getDebugMessage", hostabi.NewJavaString("no Play Store on this PC"))
	call(bc+"BillingClient", "isReady", func(uintptr, string, [3]uintptr) uintptr { return 0 })
	call(bc+"BillingClient", "getConnectionState", func(uintptr, string, [3]uintptr) uintptr { return 0 }) // DISCONNECTED
	call(bc+"BillingClient", "endConnection", func(uintptr, string, [3]uintptr) uintptr { return 0 })
	call(bc+"BillingClient", "startConnection", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		listener := a[0]
		world.main.post(0, func() {
			invokeProxy(listener, bc+"BillingClientStateListener", "onBillingSetupFinished",
				"(Lcom/android/billingclient/api/BillingResult;)V", []uintptr{unavailable})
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

	// ironSource LevelPlay (ads): its start fails, as without the ad network,
	// so the game goes on without ads.
	const lp = "com/ironsource/unity/androidbridge/LevelPlayBridge"
	levelPlay := hostabi.NewFakeObject(lp)
	call(lp, "getInstance", func(uintptr, string, [3]uintptr) uintptr { return levelPlay })
	for _, m := range []string{"setAdaptersDebug", "setCCPA", "setCOPPA", "setConsent", "setGDPRConsents", "setMetaData",
		"setNetworkData", "setPluginData", "setSegment", "setUnityImpressionDataListener"} {
		call(lp, m, func(uintptr, string, [3]uintptr) uintptr { return 0 })
	}
	call(lp, "setDynamicUserId", func(uintptr, string, [3]uintptr) uintptr { return 1 })
	call(lp, "initialize", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		listener := a[2]
		world.main.post(0, func() {
			invokeProxy(listener, "com/ironsource/unity/androidbridge/IUnityLevelPlayInitListener", "onInitFailed",
				"(Ljava/lang/String;)V", []uintptr{hostabi.NewJavaString(`{"errorCode":508,"errorMessage":"no ad network on this PC"}`)})
		})
		return 0
	})

	// Google advertising ID: the all-zero ID with ad tracking limited, what a
	// phone reports when the user opted out of ad personalisation. The game
	// (and its tutorial) read it and fail on null.
	const adInfo = "com/google/android/gms/ads/identifier/AdvertisingIdClient$Info"
	info := hostabi.NewFakeObject(adInfo)
	hostabi.SetObjectMethodResult(info, "getId", hostabi.NewJavaString("00000000-0000-0000-0000-000000000000"))
	hostabi.SetObjectMethodResult(info, "isLimitAdTrackingEnabled", 1)
	call("com/google/android/gms/ads/identifier/AdvertisingIdClient", "getAdvertisingIdInfo",
		func(uintptr, string, [3]uintptr) uintptr { return info })

	// Unity's mobile-notifications plugin: a manager that schedules nothing
	const unm = "com/unity/androidnotifications/UnityNotificationManager"
	manager := hostabi.NewFakeObject(unm)
	call(unm, "getNotificationManagerImpl", func(uintptr, string, [3]uintptr) uintptr { return manager })
	for _, k := range []string{"KEY_FIRE_TIME", "KEY_ID", "KEY_INTENT_DATA", "KEY_LARGE_ICON", "KEY_REPEAT_INTERVAL",
		"KEY_NOTIFICATION", "KEY_SMALL_ICON", "KEY_SHOW_IN_FOREGROUND", "KEY_BIG_PICTURE", "KEY_BIG_LARGE_ICON",
		"KEY_BIG_CONTENT_TITLE", "KEY_BIG_SUMMARY_TEXT", "KEY_BIG_CONTENT_DESCRIPTION", "KEY_BIG_SHOW_WHEN_COLLAPSED"} {
		hostabi.SetFakeField(unm, k, hostabi.NewJavaString("com.unity."+strings.ToLower(strings.TrimPrefix(k, "KEY_"))))
	}
	call(unm, "areNotificationsEnabled", func(uintptr, string, [3]uintptr) uintptr { return 0 })
	call(unm, "getNotificationChannels", func(uintptr, string, [3]uintptr) uintptr { return hostabi.NewObjectArray(nil) })
	call(unm, "getScheduledNotificationIDs", func(uintptr, string, [3]uintptr) uintptr { return hostabi.NewIntArray(nil) })
	call(unm, "createNotificationBuilder", func(uintptr, string, [3]uintptr) uintptr {
		return hostabi.NewFakeObject("android/app/Notification$Builder")
	})
	call(unm, "scheduleNotification", func(uintptr, string, [3]uintptr) uintptr { return 0 })
	call(unm, "getNotificationFromIntent", func(uintptr, string, [3]uintptr) uintptr { return 0 })

	// android.app.Notification constants (the game's notification plugin)
	const notif = "android/app/Notification"
	for k, v := range map[string]string{
		"EXTRA_TITLE": "android.title", "EXTRA_TEXT": "android.text", "EXTRA_BIG_TEXT": "android.bigText",
		"EXTRA_SHOW_CHRONOMETER": "android.showChronometer", "EXTRA_SHOW_WHEN": "android.showWhen",
	} {
		hostabi.SetFakeField(notif, k, hostabi.NewJavaString(v))
	}
	hostabi.SetFakeField(notif, "FLAG_AUTO_CANCEL", 0x10)
	hostabi.SetFakeField(notif, "FLAG_GROUP_SUMMARY", 0x200)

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
