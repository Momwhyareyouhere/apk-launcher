//go:build arm64emu

package main

// rbxrt arm64: the ARM64 mode (build with: go build -tags arm64emu ./cmd/rbxrt,
// after `make libarm64emu.a` in ~/arm64emu).
//
// It runs the APK's arm64-v8a engine in the ARM64 emulator instead of the
// x86_64 one natively. rbxrt still plays Android: imports, JNI and the Java
// values come from the same code as in the normal mode (see
// internal/hostabi/arm64emu.go).
//
// For now it goes as far as JNI_OnLoad, the first call of a real start.

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"apk-launcher/internal/apk"
	"apk-launcher/internal/hostabi"
	"apk-launcher/internal/loader"
)

func init() {
	extraCommands["arm64"] = cmdArm64
	emulatorThreadDump = hostabi.Arm64DumpThreads
}

func cmdArm64(args []string) error {
	const usage = "usage: rbxrt arm64 <instance-dir | libroblox.so for arm64-v8a> [--apk <file.apk>] [--jni]"
	if len(args) < 1 {
		return fmt.Errorf("%s", usage)
	}
	lib, ownAPK, jniOnly := args[0], "", false
	for i := 1; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--jni":
			jniOnly = true
		case a == "--apk" && i+1 < len(args):
			i++
			ownAPK = args[i]
		case strings.HasPrefix(a, "--apk="):
			ownAPK = strings.TrimPrefix(a, "--apk=")
		default:
			return fmt.Errorf("unknown argument %q\n%s", a, usage)
		}
	}
	if ownAPK != "" && strings.HasSuffix(lib, ".so") {
		return fmt.Errorf("--apk goes with an instance directory, not a .so file\n%s", usage)
	}
	if !strings.HasSuffix(lib, ".so") {
		var err error
		if lib, err = arm64InstanceEngine(args[0], ownAPK); err != nil {
			return err
		}
		// The same settings `rbxrt run` gives the engine (run.go)
		dir, _ := filepath.Abs(args[0])
		for k, v := range map[string]string{
			"RBXRT_APK":  filepath.Join(dir, "base.apk"),
			"RBXRT_DATA": instanceData(dir),
			"RBXRT_BOOT": "1",
		} {
			if os.Getenv(k) == "" {
				os.Setenv(k, v)
			}
		}
	}
	lib, _ = filepath.Abs(lib)

	// The Java side, as in the normal start (javadata.go)
	seedJavaValues()
	setJavaStringValues(nil)
	hostabi.SetJavaString(javaNativeLib, filepath.Dir(lib))
	hostabi.SetSystemProperty("ro.product.cpu.abi", "arm64-v8a")

	if err := ensureDataDir(); err != nil {
		return err
	}
	if err := os.Chdir(rbxrtDataDir()); err != nil {
		return fmt.Errorf("enter data directory: %w", err)
	}

	// Graphics first, as in the normal start: the engine's gl*/egl* imports
	// then bind to the host's real Mesa functions (called as native code).
	if err := hostabi.InitGraphics(); err != nil {
		fmt.Fprintf(os.Stderr, "rbxrt: graphics: %v\n", err)
	}
	hostabi.Arm64Init()
	go arm64Speed()
	fmt.Printf("arm64: loading %s in the emulator (build %s)\n", lib, hostabi.Arm64LibStamp())
	if err := hostabi.Arm64Load(lib); err != nil {
		return err
	}
	fmt.Println("arm64: loaded, constructors ran")

	// From here on the normal launch code runs unchanged (load.go): every call
	// it makes into the engine goes to the emulator. It only needs the exports.
	im := &loader.Image{Exports: hostabi.Arm64Exports()}
	fmt.Printf("arm64: %d exports\n", len(im.Exports))
	if err := callJNIOnLoad(im); err != nil {
		return err
	}
	if jniOnly {
		return nil
	}
	h, err := probeInitializeNativeCode(im)
	if err != nil {
		return err
	}
	return launchGameActivity(im, h)
}

// arm64InstanceEngine prepares an instance for the ARM64 mode and returns its
// arm64-v8a libroblox.so. With ownAPK, that APK is checked and copied in as
// base.apk first (the same checks as `rbxrt run --apk`, but it needs the
// arm64-v8a engine instead of the x86_64 one, so ARM-only APKs work too).
// base.apk is verified before every use, as in the normal mode, and the
// engine is unpacked again whenever base.apk is newer than the unpacked copy
// (before, a changed APK kept running the old engine).
func arm64InstanceEngine(instance, ownAPK string) (string, error) {
	apkPath := instanceAPK(instance)
	if ownAPK != "" {
		if err := importAPK(ownAPK, apkPath, arm64Engine); err != nil {
			return "", err
		}
	}
	if _, err := os.Stat(apkPath); err != nil {
		return "", fmt.Errorf("arm64: the instance has no APK (%w): give one with --apk, or run `rbxrt fetch %s`", err, instance)
	}
	trusted, err := apk.TrustedCertificates()
	if err != nil {
		return "", err
	}
	v, err := apk.Verify(apkPath, trusted)
	if err != nil {
		return "", fmt.Errorf("%s: %w", apkPath, err)
	}
	fmt.Printf("arm64: %s verified (signature v%d, Roblox certificate)\n", apkPath, v.Scheme)

	out := filepath.Join(instance, "lib", "arm64-v8a", "libroblox.so")
	ai, err := os.Stat(apkPath)
	if err != nil {
		return "", err
	}
	if li, err := os.Stat(out); err == nil && li.ModTime().After(ai.ModTime()) && li.Size() > 0 {
		return out, nil
	}
	zr, err := zip.OpenReader(apkPath)
	if err != nil {
		return "", fmt.Errorf("arm64: open the instance's APK: %w", err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name != arm64Engine {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return "", err
		}
		r, err := f.Open()
		if err != nil {
			return "", err
		}
		defer r.Close()
		w, err := os.Create(out + ".partial")
		if err != nil {
			return "", err
		}
		if _, err := io.Copy(w, r); err != nil {
			w.Close()
			return "", err
		}
		if err := w.Close(); err != nil {
			return "", err
		}
		fmt.Printf("arm64: unpacked the arm64-v8a engine from %s\n", apkPath)
		return out, os.Rename(out+".partial", out)
	}
	return "", fmt.Errorf("arm64: %s has no %s", apkPath, arm64Engine)
}

// arm64Speed prints the emulator's speed every 10 seconds: it shows whether
// the engine is busy (millions per second) or waiting (near 0).
func arm64Speed() {
	last, t0 := hostabi.Arm64Instructions(), time.Now()
	for {
		time.Sleep(10 * time.Second)
		n, t := hostabi.Arm64Instructions(), time.Now()
		fmt.Fprintf(os.Stderr, "arm64: %.1f million instructions/s (%.0f million so far)\n",
			float64(n-last)/t.Sub(t0).Seconds()/1e6, float64(n)/1e6)
		last, t0 = n, t
	}
}
