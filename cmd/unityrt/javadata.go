package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"apk-launcher/internal/hostabi"
)

// The Java side's answers to Unity's questions about the "phone": where the
// APK and the app's folders are, what the app is called, and that the PC has
// no sensors, location or AR. Each entry answers a call Unity makes through
// JNI (the run log names every call that is still unanswered).

const activityClass = "com/unity3d/player/UnityPlayerActivity"

// javaFile makes a java.io.File standing for path (created as a folder).
func javaFile(path string) uintptr {
	os.MkdirAll(path, 0o755)
	f := hostabi.NewFakeObject("java/io/File")
	javaFilePaths.Store(f, path)
	return f
}

// seedJava fills in the answers. dir is the game's folder, libDir its unpacked
// libraries, apk the APK the game data is read from.
func seedJava(dir, libDir, apk, pkg string) {
	str := hostabi.NewJavaString
	apkAbs, _ := filepath.Abs(apk)
	os.Setenv("RBXRT_APK", apkAbs) // AAssetManager reads assets/ from it

	files := javaFile(filepath.Join(dir, "files"))
	cache := javaFile(filepath.Join(dir, "cache"))
	external := javaFile(filepath.Join(dir, "external"))
	loader := hostabi.NewFakeObject("java/lang/ClassLoader")

	for _, class := range []string{activityClass, "android/content/Context", "android/app/Activity"} {
		hostabi.SetFakeMethodResult(class, "getPackageCodePath", str(apkAbs))
		hostabi.SetFakeMethodResult(class, "getPackageResourcePath", str(apkAbs))
		hostabi.SetFakeMethodResult(class, "getPackageName", str(pkg))
		hostabi.SetFakeMethodResult(class, "getFilesDir", files)
		hostabi.SetFakeMethodResult(class, "getCacheDir", cache)
		hostabi.SetFakeMethodResult(class, "getExternalFilesDir", external)
		hostabi.SetFakeMethodResult(class, "getExternalCacheDir", cache)
		hostabi.SetFakeMethodResult(class, "getObbDir", external)
		hostabi.SetFakeMethodResult(class, "getClassLoader", loader)
		hostabi.SetFakeMethodResult(class, "getAssets", hostabi.NewFakeObject("android/content/res/AssetManager"))
		hostabi.SetFakeMethodResult(class, "getIntent", hostabi.NewFakeObject("android/content/Intent"))
	}
	hostabi.SetFakeMethodResult(unityPlayer, "getClassLoader", loader)
	hostabi.SetFakeMethodResult("java/lang/Class", "getClassLoader", loader)
	// ClassLoader.findLibrary("il2cpp"): where System.loadLibrary would find it
	findLib := func(_ uintptr, _ string, a [3]uintptr) uintptr {
		name, _ := hostabi.JavaStringValue(a[0])
		p := filepath.Join(libDir, "lib"+name+".so")
		if _, err := os.Stat(p); err != nil {
			return 0
		}
		return str(p)
	}
	for _, c := range []string{"java/lang/ClassLoader", "dalvik/system/BaseDexClassLoader", "dalvik/system/PathClassLoader"} {
		hostabi.SetFakeMethodCallFunc(c, "findLibrary", findLib)
	}
	// Unity's engine is started by the runner; plugins (Firebase ...) come
	// through here and get their JavaVM in JNI_OnLoad.
	hostabi.NoteJavaLibrary(filepath.Join(libDir, "libunity.so"))
	hostabi.NoteJavaLibrary(filepath.Join(libDir, "libil2cpp.so"))
	hostabi.NoteJavaLibrary(filepath.Join(libDir, "libmain.so"))
	load := func(path string) uintptr {
		if err := hostabi.LoadJavaLibrary(path); err != nil {
			fmt.Fprintf(os.Stderr, "unityrt: System.load(%s): %v\n", path, err)
		} else {
			fmt.Fprintf(os.Stderr, "unityrt: System.load(%s)\n", filepath.Base(path))
			return 1
		}
		return 0
	}
	hostabi.SetFakeMethodCallFunc("java/lang/System", "loadLibrary", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		name, _ := hostabi.JavaStringValue(a[0])
		return load(filepath.Join(libDir, "lib"+name+".so"))
	})
	hostabi.SetFakeMethodCallFunc("java/lang/System", "load", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		path, _ := hostabi.JavaStringValue(a[0])
		return load(path)
	})
	// Unity 6 loads C#'s plugins with a method of its own, which says whether it worked
	hostabi.SetFakeMethodCallFunc("com/unity3d/player/UnityPlayer", "loadLibrary", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		path, _ := hostabi.JavaStringValue(a[0])
		if !strings.Contains(path, "/") {
			path = filepath.Join(libDir, "lib"+strings.TrimSuffix(strings.TrimPrefix(path, "lib"), ".so")+".so")
		}
		return load(path)
	})

	info := hostabi.NewFakeObject("android/content/pm/ApplicationInfo")
	hostabi.SetFakeField("android/content/pm/ApplicationInfo", "nativeLibraryDir", str(libDir))
	hostabi.SetFakeField("android/content/pm/ApplicationInfo", "sourceDir", str(apkAbs))
	hostabi.SetFakeField("android/content/pm/ApplicationInfo", "publicSourceDir", str(apkAbs))
	hostabi.SetFakeField("android/content/pm/ApplicationInfo", "dataDir", str(dir))
	hostabi.SetFakeMethodResult(activityClass, "getApplicationInfo", info)

	// The "phone": a neutral made-up device, Android 12 (API 31)
	for field, v := range map[string]string{
		"MANUFACTURER": "unityrt", "BRAND": "unityrt", "MODEL": "Linux PC",
		"DEVICE": "pc", "PRODUCT": "pc", "HARDWARE": gameABI, "BOARD": "pc",
		"FINGERPRINT": "unityrt/pc/pc:12/unityrt/1:user/release-keys",
		"ID":          "unityrt", "TAGS": "release-keys", "TYPE": "user", "CPU_ABI": gameABI,
	} {
		hostabi.SetFakeField("android/os/Build", field, str(v))
	}
	hostabi.SetFakeField("android/os/Build$VERSION", "SDK_INT", 31)
	hostabi.SetFakeField("android/os/Build$VERSION", "RELEASE", str("12"))
	hostabi.SetFakeField("android/os/Build$VERSION", "INCREMENTAL", str("1"))

	// Context constants
	for field, v := range map[string]string{
		"DISPLAY_SERVICE": "display", "WINDOW_SERVICE": "window", "AUDIO_SERVICE": "audio",
		"ACTIVITY_SERVICE": "activity", "INPUT_METHOD_SERVICE": "input_method",
		"VIBRATOR_SERVICE": "vibrator", "CONNECTIVITY_SERVICE": "connectivity",
		"SENSOR_SERVICE": "sensor", "POWER_SERVICE": "power", "LOCATION_SERVICE": "location",
		"UI_MODE_SERVICE": "uimode",
	} {
		hostabi.SetFakeField("android/content/Context", field, str(v))
	}
	hostabi.SetFakeField("android/content/Context", "MODE_PRIVATE", 0)

	// Storage: "mounted"
	hostabi.SetFakeMethodResult("android/os/Environment", "getExternalStorageState", str("mounted"))
	hostabi.SetFakeField("android/os/Environment", "MEDIA_MOUNTED", str("mounted"))
}

// seedReflection answers com.unity3d.player.ReflectionHelper, the Java side of
// C#'s AndroidJavaObject: it looks methods and fields up by name and
// signature, and JNI's FromReflectedMethod/Field turn the results into ids.
func seedReflection(device uint64) {
	const rh = "com/unity3d/player/ReflectionHelper"
	className := func(cls uintptr) string { return hostabi.ClassName(cls) }
	call := hostabi.SetFakeMethodCallFunc
	call(rh, "getMethodID", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		name, _ := hostabi.JavaStringValue(a[1])
		sig, _ := hostabi.JavaStringValue(a[2])
		return hostabi.NewMethod(className(a[0]), name, sig)
	})
	call(rh, "getConstructorID", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		sig, _ := hostabi.JavaStringValue(a[1])
		return hostabi.NewMethod(className(a[0]), "<init>", sig)
	})
	call(rh, "getFieldID", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		name, _ := hostabi.JavaStringValue(a[1])
		sig, _ := hostabi.JavaStringValue(a[2])
		return hostabi.NewField(className(a[0]), name, sig)
	})
	call(rh, "getFieldSignature", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		if _, _, sig, ok := hostabi.FieldOf(a[0]); ok {
			return hostabi.NewJavaString(sig)
		}
		return 0
	})

	// Class.forName(name[, initialize, loader]): every class "exists"
	call("java/lang/Class", "forName", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		name, ok := hostabi.JavaStringValue(a[0])
		if !ok || name == "" {
			return 0
		}
		return hostabi.FindClassHandle(strings.ReplaceAll(name, ".", "/"))
	})

	// Settings.Secure.getString(resolver, "android_id"): made up for this install (deviceid.go)
	for _, c := range []string{activityClass, "android/content/Context"} {
		hostabi.SetFakeMethodResult(c, "getContentResolver", hostabi.NewFakeObject("android/content/ContentResolver"))
	}
	call("android/provider/Settings$Secure", "getString", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		if key, _ := hostabi.JavaStringValue(a[1]); key == "android_id" {
			return hostabi.NewJavaString(androidID(device))
		}
		return 0
	})
	hostabi.SetFakeField("android/provider/Settings$Secure", "ANDROID_ID", hostabi.NewJavaString("android_id"))
}

// seedNekki answers the game's own Java plugin (com.nekki.unityplugins).
func seedNekki(device uint64) {
	const pkg = "com/nekki/unityplugins/"
	call := hostabi.SetFakeMethodCallFunc
	// IdHelperUnityApi.GetFullID(salt): this install's made-up device id
	call(pkg+"IdHelperUnityApi", "GetFullID", func(uintptr, string, [3]uintptr) uintptr {
		return hostabi.NewJavaString(nekkiID(device)) // parsed as a UInt64 (decimal or hex)
	})
	call(pkg+"NekkiAndroidThreadingTools", "getCurrentThreadPriority", func(uintptr, string, [3]uintptr) uintptr { return 0 })
	call(pkg+"NekkiAndroidThreadingTools", "setCurrentThreadName", func(uintptr, string, [3]uintptr) uintptr { return 0 })
	call(pkg+"NekkiAndroidThreadingTools", "setCurrentThreadPriority", func(uintptr, string, [3]uintptr) uintptr { return 0 })
}

// seedGoogle: Google Play Services are not on this PC. GoogleApiAvailability
// says so (SERVICE_MISSING), as on a phone without Google, which games handle.
func seedGoogle(libDir string) {
	const gaa = "com/google/android/gms/common/GoogleApiAvailability"
	inst := hostabi.NewFakeObject(gaa)
	call := hostabi.SetFakeMethodCallFunc
	call(gaa, "getInstance", func(uintptr, string, [3]uintptr) uintptr { return inst })
	missing := uintptr(1) // SERVICE_MISSING
	if _, err := os.Stat(filepath.Join(libDir, "libFirebaseCppMessaging.so")); err == nil {
		// Firebase's messages do not start without them, and a game that has
		// that part may not start then either (Crossy Road)
		missing = 0 // SUCCESS
	}
	call(gaa, "isGooglePlayServicesAvailable", func(uintptr, string, [3]uintptr) uintptr { return missing })
	call(gaa, "isUserResolvableError", func(uintptr, string, [3]uintptr) uintptr { return 0 })
	hostabi.SetFakeField("com/google/android/gms/common/ConnectionResult", "SUCCESS", 0)
	hostabi.SetFakeField("com/google/android/gms/common/ConnectionResult", "SERVICE_MISSING", 1)
}

// seedPackageManager answers PackageManager questions about the game itself
// (its version from the manifest), grants every permission, and reports no
// optional hardware features.
func seedPackageManager(apkPath string) {
	const pm = "android/content/pm/PackageManager"
	str := hostabi.NewJavaString
	m := apkManifest(apkPath)
	version, code := "1.0", int64(1)
	if m != nil {
		if m.VersionName != "" {
			version = m.VersionName
		}
		code = m.VersionCode
	}
	mgr := hostabi.NewFakeObject(pm)
	for _, c := range []string{activityClass, "android/content/Context", "android/app/Activity"} {
		hostabi.SetFakeMethodResult(c, "getPackageManager", mgr)
		hostabi.SetFakeMethodResult(c, "checkCallingOrSelfPermission", 0) // PERMISSION_GRANTED
		hostabi.SetFakeMethodResult(c, "checkSelfPermission", 0)
		hostabi.SetFakeMethodResult(c, "checkPermission", 0)
	}
	hostabi.SetFakeField(pm, "PERMISSION_GRANTED", 0)
	hostabi.SetFakeField(pm, "PERMISSION_DENIED", ^uintptr(0))
	hostabi.SetFakeField(pm, "FEATURE_AUDIO_LOW_LATENCY", str("android.hardware.audio.low_latency"))

	installed := uintptr(time.Now().Add(-24 * time.Hour).UnixMilli())
	info := hostabi.NewFakeObject("android/content/pm/PackageInfo")
	const pi = "android/content/pm/PackageInfo"
	hostabi.SetFakeField(pi, "versionName", str(version))
	hostabi.SetFakeField(pi, "versionCode", uintptr(code))
	hostabi.SetFakeField(pi, "firstInstallTime", installed)
	hostabi.SetFakeField(pi, "lastUpdateTime", installed)
	hostabi.SetFakeField(pi, "packageName", str(apkPackage(apkPath)))
	hostabi.SetFakeMethodResult(pi, "getLongVersionCode", uintptr(code))

	call := hostabi.SetFakeMethodCallFunc
	call(pm, "getPackageInfo", func(uintptr, string, [3]uintptr) uintptr { return info })
	call(pm, "getApplicationInfo", func(uintptr, string, [3]uintptr) uintptr {
		return hostabi.NewFakeObject("android/content/pm/ApplicationInfo")
	})
	call(pm, "hasSystemFeature", func(uintptr, string, [3]uintptr) uintptr { return 0 })
	call(pm, "checkPermission", func(uintptr, string, [3]uintptr) uintptr { return 0 })
	call(pm, "getInstallerPackageName", func(uintptr, string, [3]uintptr) uintptr { return 0 })
	call(pm, "queryIntentActivities", func(uintptr, string, [3]uintptr) uintptr {
		return hostabi.NewFakeObject("java/util/ArrayList") // empty
	})
	hostabi.SetFakeMethodResult("java/util/ArrayList", "size", 0)
	hostabi.SetFakeMethodResult("java/util/List", "size", 0)
}

// seedLocale: the "phone" speaks English (United States).
func seedLocale() {
	const loc = "java/util/Locale"
	l := hostabi.NewFakeObject(loc)
	str := hostabi.NewJavaString
	answers := map[string]string{
		"getLanguage": "en", "getCountry": "US", "toString": "en_US", "toLanguageTag": "en-US",
		"getDisplayLanguage": "English", "getDisplayCountry": "United States", "getDisplayName": "English (United States)",
		"getISO3Language": "eng", "getISO3Country": "USA", "getVariant": "", "getScript": "",
	}
	for m, v := range answers {
		hostabi.SetObjectMethodResult(l, m, str(v))
	}
	for _, m := range []string{"getDefault", "getAvailableLocales"} {
		hostabi.SetFakeMethodResult(loc, m, l)
	}
	hostabi.SetFakeField(loc, "US", l)
	hostabi.SetFakeField(loc, "ENGLISH", l)
	hostabi.SetFakeField(loc, "ROOT", l)
}

// seedSplits tells the app where the other APKs of its bundle are. Unity looks
// into them for the data of an install-time asset pack (UnityDataAssetPack).
func seedSplits(splits []string) {
	if len(splits) == 0 {
		return
	}
	var paths []uintptr
	for _, p := range splits {
		p, _ = filepath.Abs(p)
		paths = append(paths, hostabi.NewJavaString(p))
	}
	for _, field := range []string{"splitSourceDirs", "splitPublicSourceDirs"} {
		hostabi.SetFakeField("android/content/pm/ApplicationInfo", field, hostabi.NewObjectArray(paths))
	}
}
