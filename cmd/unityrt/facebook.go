package main

import (
	"encoding/json"

	"apk-launcher/internal/hostabi"
)

// seedFacebook answers Facebook's plugin for Unity: it is ready, and nobody is
// signed in. Some games wait for it before they start. Signing in is refused
// as if the player had cancelled it.
func seedFacebook() {
	const fb = "com/facebook/unity/FB"
	const object = "UnityFacebookSDKPlugin" // the plugin's game object
	hostabi.SetFakeMethodCallFunc(fb, "Init", func(uintptr, string, [3]uintptr) uintptr {
		world.main.post(0, func() { unitySendMessage(object, "OnInitComplete", "{}") })
		return 0
	})
	for _, m := range []string{"LoginWithReadPermissions", "LoginWithPublishPermissions"} {
		hostabi.SetFakeMethodCallFunc(fb, m, func(_ uintptr, _ string, a [3]uintptr) uintptr {
			params, _ := hostabi.JavaStringValue(a[0])
			world.main.post(0, func() { unitySendMessage(object, "OnLoginComplete", facebookCancelled(params)) })
			return 0
		})
	}
	for _, m := range []string{"GetUserID", "GetCurrentProfile", "GetCurrentAuthenticationToken"} {
		hostabi.SetFakeMethodResult(fb, m, hostabi.NewJavaString(""))
	}
	hostabi.SetFakeMethodResult(fb, "GetSdkVersion", hostabi.NewJavaString("18.0.0"))
	hostabi.SetFakeMethodResult(fb, "IsImplicitPurchaseLoggingEnabled", 0)
	for _, m := range []string{"ActivateApp", "LogAppEvent", "Logout", "OnInitialized", "SetUserAgentSuffix", "SetUserID",
		"SetAdvertiserIDCollectionEnabled", "SetAutoLogAppEventsEnabled", "SetDataProcessingOptions", "SetLimitEventUsage"} {
		hostabi.SetFakeMethodResult(fb, m, 0)
	}
}

// facebookCancelled is the plugin's answer to a cancelled request with these
// parameters: its callback_id lets the game find who asked.
func facebookCancelled(params string) string {
	var p struct {
		ID string `json:"callback_id"`
	}
	json.Unmarshal([]byte(params), &p)
	b, _ := json.Marshal(map[string]any{"callback_id": p.ID, "cancelled": true})
	return string(b)
}
