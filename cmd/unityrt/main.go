// Command unityrt runs Android games made with Unity (IL2CPP builds) on Linux.
//
// Like rbxrt, it loads the APK's x86_64 native libraries into this process
// (or, built as unityrt-arm64, a game's arm64-v8a ones into the ARM64
// emulator when it has no x86_64 ones: see arm64.go),
// answers their Android imports from internal/hostabi, and plays the part of
// the Java app (Unity's UnityPlayer) itself. The game's Java code (ad, analytics
// and store SDKs) is not run.
//
// This is the first stage: it loads libunity.so, runs its constructors and
// JNI_OnLoad, and reports the native methods Unity registers - the calls the
// Java side will have to make.
package main

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"apk-launcher/internal/apk"
	"apk-launcher/internal/engine"
	"apk-launcher/internal/hostabi"
	"apk-launcher/internal/loader"
)

const usage = `usage: unityrt boot|run <game.apk> [--dir <folder>] [--seconds N]

boot   unpack the x86_64 Unity libraries, load libunity.so, run its
       constructors and JNI_OnLoad, and list the Java natives it registers
run    the same, then open a window and play Unity's Java side: initJni,
       the surface, resume, focus, and nativeRender once per frame

--dir      where the unpacked libraries and the game's files go
           (default: ~/unityrt-instance/<apk name>)
--seconds  how long to play (default 60; 0: until the window closes)`

func main() {
	// Guest threads block in raw futex waits that keep their Go P; with the
	// default GOMAXPROCS (the CPU count) a few waiting engine threads take
	// every P and the thread that would wake them never runs: the game hangs
	// at a random point of its start. Same fix as cmd/rbxrt's main, before any
	// guest code runs (changing it later stops the world, which cannot finish
	// once a P is parked in a raw wait). UNITYRT_GOMAXPROCS overrides it.
	procs := 256
	if n, err := strconv.Atoi(os.Getenv("UNITYRT_GOMAXPROCS")); err == nil && n > 0 {
		procs = n
	}
	runtime.GOMAXPROCS(procs)
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "unityrt: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) < 2 || (args[0] != "boot" && args[0] != "run") {
		return fmt.Errorf("%s", usage)
	}
	mode, apkPath := args[0], args[1]
	dir := ""
	seconds := 60
	for i := 2; i < len(args); i++ {
		switch {
		case args[i] == "--dir" && i+1 < len(args):
			dir = args[i+1]
			i++
		case args[i] == "--seconds" && i+1 < len(args):
			n, err := strconv.Atoi(args[i+1])
			if err != nil || n < 0 {
				return fmt.Errorf("--seconds wants a number of seconds (0: until the window closes)")
			}
			seconds = n
			i++
		default:
			return fmt.Errorf("unexpected argument %s\n%s", args[i], usage)
		}
	}
	if dir == "" {
		home, _ := os.UserHomeDir()
		name := strings.TrimSuffix(filepath.Base(apkPath), filepath.Ext(apkPath))
		if i := strings.IndexByte(name, '_'); i > 0 && isBundle(apkPath) {
			name = name[:i] // com.nekki.vector_2.10.2-..._apkmirror.com -> com.nekki.vector
		}
		dir = filepath.Join(home, "unityrt-instance", name)
	}
	sources := []string{apkPath}
	if isBundle(apkPath) {
		// an app bundle (.apkm, .apks, .xapk): the base APK holds the game,
		// split_config.*.apk the per-processor libraries
		apks, err := unpackBundle(apkPath, filepath.Join(dir, "apks"))
		if err != nil {
			return err
		}
		apkPath, sources = apks[0], apks
	}
	// The game's processor: x86_64 runs natively; arm64-v8a (only when the
	// game has no x86_64 libraries) in the ARM64 emulator
	libDir := filepath.Join(dir, "lib")
	if !hasUnity(sources, "x86_64") && hasUnity(sources, "arm64-v8a") {
		if arm64Boot == nil {
			return fmt.Errorf("%s has only ARM libraries, no x86_64 ones: it needs unityrt-arm64, which runs them in the ARM64 emulator", apkPath)
		}
		gameABI = "arm64-v8a"
		libDir = filepath.Join(dir, "lib", gameABI)
	}
	if err := extractLibs(sources, libDir); err != nil {
		return err
	}
	if mode == "run" {
		dir, _ = filepath.Abs(dir)
		libDir, _ = filepath.Abs(libDir)
		hostabi.SetWindowName(apkPackage(apkPath), "unityrt")
		chooseWindow(apkPath)
		switch apkPackage(apkPath) {
		case "com.kiloo.subwaysurf":
			keySwipes = true
		case "com.yodo1.crossyroad":
			keySwipes, spaceTaps = true, 1
		case "com.imangi.templerun2", "com.imangi.templerun":
			keySwipes, keyTilt = true, true
			hostabi.UseTilt()
		}
		seedJava(dir, libDir, apkPath, apkPackage(apkPath))
		seedSplits(sources[1:])
		if err := seedJavaIO(apkPath); err != nil {
			return err
		}
		if name := resources(apkPath).StringNamed("app_name"); name != "" {
			soundName = name
		}
		hostabi.SoundName = soundName
		seedFMOD()
		seedLoopers()
		hostabi.SeedShots("unityrt")
		hostabi.UseVideo()
		device, err := deviceID(dir)
		if err != nil {
			return fmt.Errorf("the install's device id: %w", err)
		}
		seedReflection(device)
		seedNekki(device)
		seedSybo(dir)
		seedGoogle(libDir)
		seedPackageManager(apkPath)
		seedLocale()
		seedCSharpProxies()
		seedInput()
		seedInputDevices()
		seedTLS()
		seedServices()
		seedFirebase(apkPath)
		seedImangi(dir, apkPath)
		seedCrossy(dir)
		seedRovio(dir, apkPackage(apkPath))
		seedFacebook()
		seedPlayGames()
		seedIntegrity()
		seedPrefs(dir, apkPackage(apkPath))
		// il2cpp's garbage collector pauses every thread with a signal before
		// it collects. In the ARM64 mode the emulator delivers those
		// (threads.c). For x86_64 games it stays off: memory only grows, which
		// is fine for a play session of some minutes. UNITYRT_GC=1 or 0 overrides.
		gc := gameABI == "arm64-v8a"
		if v := os.Getenv("UNITYRT_GC"); v != "" {
			gc = v != "0"
		}
		if !gc && os.Getenv("GC_DONT_GC") == "" {
			os.Setenv("GC_DONT_GC", "1")
		}
		// Unity keeps files relative to the working directory too: the
		// game's folder, as an Android app runs in its data directory
		if err := os.Chdir(dir); err != nil {
			return err
		}
	}
	heapProfile()
	if gameABI == "arm64-v8a" {
		return arm64Boot(libDir, mode == "run", seconds)
	}
	return boot(libDir, mode == "run", seconds)
}

// gameABI is the processor the game's libraries are for: x86_64, or
// arm64-v8a in the ARM64 mode.
var gameABI = "x86_64"

// arm64Boot starts a game in the ARM64 emulator (arm64.go); nil unless this
// unityrt is built with it (the arm64emu build tag).
var arm64Boot func(libDir string, play bool, seconds int) error

// hasUnity reports whether one of the APKs has lib/<abi>/libunity.so.
func hasUnity(apkPaths []string, abi string) bool {
	for _, p := range apkPaths {
		z, err := zip.OpenReader(p)
		if err != nil {
			continue
		}
		for _, f := range z.File {
			if f.Name == "lib/"+abi+"/libunity.so" {
				z.Close()
				return true
			}
		}
		z.Close()
	}
	return false
}

// extractLibs copies the APK's lib/<gameABI>/*.so into libDir, skipping files
// that are already there and newer than the APK.
func extractLibs(apkPaths []string, libDir string) error {
	if err := os.MkdirAll(libDir, 0o755); err != nil {
		return err
	}
	found := false
	for _, apkPath := range apkPaths {
		ok, err := extractLibsFrom(apkPath, libDir)
		if err != nil {
			return err
		}
		found = found || ok
	}
	apkPath := apkPaths[0]
	if !found {
		return fmt.Errorf("%s has no x86_64 libraries (lib/x86_64) and no arm64-v8a ones: unityrt runs only those", apkPath)
	}
	if _, err := os.Stat(filepath.Join(libDir, "libunity.so")); err != nil {
		return fmt.Errorf("%s has no lib/%s/libunity.so: not a Unity game", apkPath, gameABI)
	}
	return nil
}

// extractLibsFrom copies one APK's lib/<gameABI>/*.so into libDir.
func extractLibsFrom(apkPath, libDir string) (bool, error) {
	apkInfo, err := os.Stat(apkPath)
	if err != nil {
		return false, err
	}
	z, err := zip.OpenReader(apkPath)
	if err != nil {
		return false, fmt.Errorf("%s: %w", apkPath, err)
	}
	defer z.Close()
	found := false
	for _, f := range z.File {
		if !strings.HasPrefix(f.Name, "lib/"+gameABI+"/") || !strings.HasSuffix(f.Name, ".so") {
			continue
		}
		found = true
		out := filepath.Join(libDir, filepath.Base(f.Name))
		if st, err := os.Stat(out); err == nil && st.ModTime().After(apkInfo.ModTime()) && st.Size() == int64(f.UncompressedSize64) {
			continue
		}
		if err := extractOne(f, out); err != nil {
			return false, err
		}
	}
	return found, nil
}

// isBundle reports whether path is an app bundle: a zip holding APKs, without
// being one itself.
func isBundle(path string) bool {
	z, err := zip.OpenReader(path)
	if err != nil {
		return false
	}
	defer z.Close()
	for _, f := range z.File {
		if f.Name == "AndroidManifest.xml" {
			return false
		}
	}
	return len(apk.BundleAPKs(&z.Reader)) > 0
}

// unpackBundle copies the base APK and the splits this PC can use (x86_64,
// arm64-v8a when the ARM64 mode is built in, and language/density configs;
// not the 32-bit ones) out of a bundle into dir.
// The first path returned is the base APK.
func unpackBundle(bundle, dir string) ([]string, error) {
	info, err := os.Stat(bundle)
	if err != nil {
		return nil, err
	}
	z, err := zip.OpenReader(bundle)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", bundle, err)
	}
	defer z.Close()
	in, err := os.Open(bundle)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	baseFile, err := apk.BundleBase(in, &z.Reader)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", bundle, err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	var base string
	var splits []string
	for _, f := range apk.BundleAPKs(&z.Reader) {
		name := f.Name
		arm64 := strings.Contains(name, "arm64")
		if f != baseFile && ((strings.Contains(name, "arm") && !(arm64 && arm64Boot != nil)) || strings.Contains(name, "x86.")) {
			continue
		}
		out := filepath.Join(dir, name)
		if st, err := os.Stat(out); err != nil || !st.ModTime().After(info.ModTime()) || st.Size() != int64(f.UncompressedSize64) {
			fmt.Printf("unpacking %s\n", name)
			if err := extractOne(f, out); err != nil {
				return nil, err
			}
		}
		if f == baseFile {
			base = out
		} else {
			splits = append(splits, out)
		}
	}
	return append([]string{base}, splits...), nil
}

// apkPackage is the APK's package name: the folder the games keeps under
// Android/data. Read from the manifest by rbxrt's APK package.
func apkPackage(apkPath string) string {
	if m := apkManifest(apkPath); m != nil && m.Package != "" {
		return m.Package
	}
	return "com.unity.game"
}

// apkManifest reads the APK's AndroidManifest.xml (nil if it cannot).
func apkManifest(apkPath string) *apk.Manifest {
	z, err := zip.OpenReader(apkPath)
	if err == nil {
		defer z.Close()
		for _, f := range z.File {
			if f.Name != "AndroidManifest.xml" {
				continue
			}
			if r, err := f.Open(); err == nil {
				data, _ := io.ReadAll(r)
				r.Close()
				if m, err := apk.ParseManifest(data); err == nil {
					return m
				}
			}
		}
	}
	return nil
}

func extractOne(f *zip.File, out string) error {
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	tmp := out + ".part"
	w, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(w, r); err != nil {
		w.Close()
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, out)
}

func boot(libDir string, play bool, seconds int) error {
	hostabi.UseHostLibc()
	loader.InstallHooks()
	// The window first, so the engine's egl* imports bind to the host's Mesa
	if play {
		if err := hostabi.InitGraphics(); err != nil {
			return fmt.Errorf("graphics: %w", err)
		}
		w, h := hostabi.WindowSize()
		fmt.Printf("window: %s, %dx%d\n", hostabi.DisplayPlatform(), w, h)
	}
	loader.SetSearchPaths([]string{libDir})

	path := filepath.Join(libDir, "libunity.so")
	b, err := engine.Open(path)
	if err != nil {
		return err
	}
	b.ClassifyImports()
	im, err := loader.Load(b, loader.Options{})
	if err != nil {
		return err
	}
	fmt.Printf("loaded %s at %#x: %d bytes, %d constructors\n", path, im.Base, im.Size, len(im.InitFuncs))
	if len(im.Unresolved) > 0 {
		names := make([]string, 0, len(im.Unresolved))
		for _, u := range im.Unresolved {
			names = append(names, u.Name)
		}
		fmt.Printf("still missing (%d): %s\n", len(names), strings.Join(names, " "))
	}

	if err := im.RunInit(); err != nil {
		return err
	}
	fmt.Println("constructors: done")

	return startUnity(im.Exports, play, seconds)
}

// startUnity calls libunity.so's JNI_OnLoad, then lists the natives Unity
// registered (boot) or plays the game (run).
func startUnity(exports map[string]uintptr, play bool, seconds int) error {
	onLoad, ok := exports["JNI_OnLoad"]
	if !ok {
		return fmt.Errorf("libunity.so has no JNI_OnLoad")
	}
	v := hostabi.CallGuestInt3(onLoad, hostabi.JavaVM(), 0, 0)
	fmt.Printf("JNI_OnLoad returned %#x\n", v)

	if !play {
		for _, class := range hostabi.NativeClasses() {
			names := hostabi.NativeNames(class)
			fmt.Printf("%s: %d natives\n  %s\n", class, len(names), strings.Join(names, "\n  "))
		}
		return nil
	}
	return playUnity(seconds)
}

const unityPlayer = "com/unity3d/player/UnityPlayer"

// playUnity does what Unity's Java side does (recovered from the APK's
// com.unity3d.player.UnityPlayer): the constructor calls initJni(context); the
// "UnityMain" thread then gets the surface (nativeRecreateGfxState), resumes,
// gains focus, and calls nativeRender for every frame. All of it here runs on
// one OS thread, which keeps Unity's EGL context on the thread that made it.
func playUnity(seconds int) error {
	runtime.LockOSThread()
	fmt.Fprintf(os.Stderr, "unityrt: main thread is %d\n", syscall.Gettid())
	native := func(name string) (uintptr, error) {
		fn, ok := hostabi.NativeMethod(unityPlayer, name)
		if !ok {
			// Unity 2023+: the per-frame natives moved to a subclass
			fn, ok = hostabi.NativeMethod(unityPlayer+"ForActivityOrService", name)
		}
		if !ok {
			return 0, fmt.Errorf("Unity registered no %s.%s", unityPlayer, name)
		}
		return fn, nil
	}
	env := hostabi.JNIEnvAddr()
	player := hostabi.NewFakeObject(unityPlayer)
	activity := hostabi.NewFakeObject("com/unity3d/player/UnityPlayerActivity")
	hostabi.SetFakeField(unityPlayer, "currentActivity", activity)
	surface := hostabi.NewFakeObject("android/view/Surface")

	steps := []struct {
		name string
		args [2]uintptr
	}{
		{"initJni", [2]uintptr{activity, 0}},
		{"nativeRecreateGfxState", [2]uintptr{0, surface}},
		{"nativeSendSurfaceChangedEvent", [2]uintptr{}},
		{"nativeResume", [2]uintptr{}},
		{"nativeFocusChanged", [2]uintptr{1, 0}},
	}
	for _, st := range steps {
		fn, err := native(st.name)
		if err != nil {
			return err
		}
		fmt.Printf("java: %s\n", st.name)
		hostabi.CallGuestInt8(fn, env, player, st.args[0], st.args[1], 0, 0, 0, 0)
	}

	render, err := native("nativeRender")
	if err != nil {
		return err
	}
	inject, err := native("nativeInjectEvent")
	if err != nil {
		return err
	}
	// nativeInjectEvent(event[, displayId]): newer Unity takes the display (0)
	injectEvent := func(event uintptr) {
		r := hostabi.CallGuestInt8(inject, env, player, event, 0, 0, 0, 0, 0)
		if traceInput {
			fmt.Fprintf(os.Stderr, "unityrt: input: nativeInjectEvent(%#x) -> %d\n", event, r&0xff)
		}
	}
	taps := parseTaps(os.Getenv("UNITYRT_TAP"))
	inspect := newInspector()
	video := newVideoTest()
	start := time.Now()
	if traceCalls != nil {
		go func() { // from the moment the game's code is there, in the first frame
			for !traceCalls() {
				time.Sleep(2 * time.Millisecond)
			}
		}()
	}
	frames := 0
	for seconds == 0 || time.Since(start) < time.Duration(seconds)*time.Second {
		pumpInput(injectEvent)
		taps = append(taps, controlTaps(frames)...)
		tiltFrame()
		scriptedInput(taps, frames, injectEvent)
		inspect.run(frames)
		video.run(frames)
		ok := hostabi.CallGuestInt3(render, env, player, 0) & 0xff
		frames++
		if frames == 1 || frames%300 == 0 {
			_, _, _, swaps := hostabi.EGLCounts()
			fmt.Printf("frame %d: nativeRender -> %d, %d buffer swaps, %.0f s\n", frames, ok, swaps, time.Since(start).Seconds())
		}
		if ok == 0 && frames > 1 {
			fmt.Println("nativeRender returned false: Unity wants to stop")
			break
		}
	}
	return nil
}
