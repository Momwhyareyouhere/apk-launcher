package main

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"apk-launcher/internal/apk"
	"apk-launcher/internal/hostabi"
)

// Firebase, Google's services for apps (remote settings, crash reports,
// sign-in). Its C++ library runs in the game and needs a few Java objects to
// start; without them it throws, and a game that starts it first stops there.

// seedFirebase gives Firebase the game's own settings, which its Java side
// reads from the app's resources.
func seedFirebase(apkPath string) {
	const fb = "com/google/firebase/"
	call := hostabi.SetFakeMethodCallFunc
	self := func(obj uintptr, _ string, _ [3]uintptr) uintptr { return obj }

	// It notes its libraries' versions here before anything else.
	const registrar = fb + "platforminfo/GlobalLibraryVersionRegistrar"
	hostabi.SetFakeMethodResult(registrar, "getInstance", hostabi.NewFakeObject(registrar))
	call(registrar, "registerVersion", func(uintptr, string, [3]uintptr) uintptr { return 0 })

	// Work in the background (fetching settings, signing in) is a Task, whose
	// result comes back through this callback(task, C++ function, its data):
	// it failed, as on a phone without a connection.
	const cb = fb + "app/internal/cpp/JniResultCallback"
	offline := hostabi.NewFakeObject("java/lang/Exception")
	message := hostabi.NewJavaString("no Google services on this PC")
	for _, m := range []string{"getMessage", "getLocalizedMessage", "toString"} {
		hostabi.SetObjectMethodResult(offline, m, message)
	}
	// The app's ID for statistics is made on the phone itself, so that one does
	// arrive: all zeros, like the advertising ID (services.go).
	done := map[uintptr]uintptr{} // tasks that succeed -> their results
	succeeds := func(class, method string, result uintptr) {
		task := hostabi.NewFakeObject("com/google/android/gms/tasks/Task")
		done[task] = result
		hostabi.SetFakeMethodResult(class, method, task)
	}
	succeeds(fb+"analytics/FirebaseAnalytics", "getAppInstanceId", hostabi.NewJavaString("00000000000000000000000000000000"))
	remoteConfig(succeeds)
	hostabi.SetFakeConstructorFunc(cb, func(a []uintptr) {
		if len(a) < 3 {
			return
		}
		fn, data := a[1], a[2]
		result, success, text := offline, uintptr(0), message
		if r, ok := done[a[0]]; ok {
			result, success, text = r, 1, hostabi.NewJavaString("")
		}
		world.main.post(0, func() {
			if native, ok := hostabi.NativeMethod(cb, "nativeOnResult"); ok {
				hostabi.CallGuestInt8(native, hostabi.JNIEnvAddr(), hostabi.FindClassHandle(cb), result, success, 0, text, fn, data)
			}
		})
	})

	res := resources(apkPath)
	id := res.StringNamed("google_app_id")
	if id == "" {
		return // no Firebase in this app: as on a phone, there are no options
	}
	const fo = fb + "FirebaseOptions"
	options := hostabi.NewFakeObject(fo)
	for method, name := range map[string]string{
		"getApplicationId": "google_app_id", "getApiKey": "google_api_key", "getDatabaseUrl": "firebase_database_url",
		"getGcmSenderId": "gcm_defaultSenderId", "getStorageBucket": "google_storage_bucket",
		"getProjectId": "project_id", "getGaTrackingId": "ga_trackingId",
	} {
		v := uintptr(0)
		if s := res.StringNamed(name); s != "" {
			v = hostabi.NewJavaString(s)
		}
		hostabi.SetFakeMethodResult(fo, method, v)
	}
	hostabi.SetFakeMethodResult(fo, "fromResource", options)
	for _, m := range []string{"setApplicationId", "setApiKey", "setDatabaseUrl", "setGcmSenderId", "setStorageBucket", "setProjectId", "setGaTrackingId"} {
		call(fo+"$Builder", m, self)
	}
	hostabi.SetFakeMethodResult(fo+"$Builder", "build", options)

	const fa = fb + "FirebaseApp"
	app := hostabi.NewFakeObject(fa)
	hostabi.SetFakeMethodResult(fa, "getInstance", app)
	hostabi.SetFakeMethodResult(fa, "initializeApp", app)
	hostabi.SetFakeMethodResult(fa, "getOptions", options)
	hostabi.SetFakeMethodResult(fa, "getName", hostabi.NewJavaString("[DEFAULT]"))
	hostabi.SetFakeMethodResult(fa, "isDefaultApp", 1)
}

// remoteConfig: settings the maker can change from afar. There are only the
// defaults, which the game sets itself, as on a phone that was never online.
func remoteConfig(succeeds func(class, method string, result uintptr)) {
	const rc = "com/google/firebase/remoteconfig/FirebaseRemoteConfig"
	call := hostabi.SetFakeMethodCallFunc
	succeeds(rc, "setConfigSettingsAsync", 0)
	succeeds(rc, "setDefaultsAsync", 0)
	succeeds(rc, "ensureInitialized", 0)
	settings := hostabi.NewFakeObject(rc + "Settings")
	hostabi.SetFakeMethodResult(rc+"Settings$Builder", "build", settings)

	var mu sync.Mutex
	defaults := map[string]string{}
	// The defaults come in a HashMap of texts, filled right before the call.
	call("java/util/HashMap", "put", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		k, ok := hostabi.JavaStringValue(a[0])
		v, isText := hostabi.JavaStringValue(a[1])
		if ok && isText {
			mu.Lock()
			defaults[k] = v
			mu.Unlock()
		}
		return 0
	})
	call(rc, "getValue", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		k, _ := hostabi.JavaStringValue(a[0])
		mu.Lock()
		v, ok := defaults[k]
		mu.Unlock()
		o := hostabi.NewFakeObject(rc + "Value")
		source := uintptr(0) // VALUE_SOURCE_STATIC: there is none
		if ok {
			source = 1 // VALUE_SOURCE_DEFAULT
		}
		hostabi.SetObjectMethodResult(o, "getSource", source)
		hostabi.SetObjectMethodResult(o, "asString", hostabi.NewJavaString(v))
		hostabi.SetObjectMethodResult(o, "asByteArray", hostabi.NewByteArray([]byte(v)))
		return o
	})
	call(rc, "getKeysByPrefix", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		prefix, _ := hostabi.JavaStringValue(a[0])
		mu.Lock()
		defer mu.Unlock()
		var keys []uintptr
		for k := range defaults {
			if strings.HasPrefix(k, prefix) {
				keys = append(keys, hostabi.NewJavaString(k))
			}
		}
		return newJavaSet(keys)
	})
}

// resources reads an APK's resource table; nil when it has none.
func resources(apkPath string) *apk.ResTable {
	z, err := zip.OpenReader(apkPath)
	if err != nil {
		return nil
	}
	defer z.Close()
	f, err := z.Open("resources.arsc")
	if err != nil {
		return nil
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		return nil
	}
	t, err := apk.ParseResTable(b)
	if err != nil {
		fmt.Fprintf(os.Stderr, "unityrt: the app's resources: %v\n", err)
		return nil
	}
	return t
}
