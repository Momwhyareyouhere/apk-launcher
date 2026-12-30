//go:build arm64emu

package main

// The ARM64 mode (unityrt-arm64: build with ./build-arm64.sh, CMD=unityrt):
// a Unity game with only ARM libraries runs its arm64-v8a ones in arm64emu,
// the ARM64 emulator. Everything else is the same as in the normal mode: the
// Java side, imports and JNI come from the same code (internal/hostabi/arm64emu.go
// routes the emulator's calls there, and hostabi's calls into the game go to
// the emulator). libunity.so loads libil2cpp.so and the game's other
// libraries itself, through the emulator's dlopen (from libDir).

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"apk-launcher/internal/hostabi"
)

func init() { arm64Boot, emulatorSymbol = bootArm64, hostabi.Arm64Symbol }

func bootArm64(libDir string, play bool, seconds int) error {
	hostabi.SetSystemProperty("ro.product.cpu.abi", "arm64-v8a")
	if play {
		if err := hostabi.InitGraphics(); err != nil {
			return fmt.Errorf("graphics: %w", err)
		}
		w, h := hostabi.WindowSize()
		fmt.Printf("window: %s, %dx%d\n", hostabi.DisplayPlatform(), w, h)
	}
	hostabi.UseHostLibcArm64()
	hostabi.Arm64Init()
	go arm64Speed()
	// kill -USR1 <pid>: where every emulated thread is (for finding hangs)
	usr1 := make(chan os.Signal, 1)
	signal.Notify(usr1, syscall.SIGUSR1)
	go func() {
		for range usr1 {
			hostabi.Arm64DumpThreads()
			if os.Getenv("UNITYRT_DUMP_GOROUTINES") != "" { // stops the world
				buf := make([]byte, 4<<20)
				os.Stderr.Write(buf[:runtime.Stack(buf, true)])
			}
		}
	}()
	path := filepath.Join(libDir, "libunity.so")
	fmt.Printf("arm64: loading %s in the emulator (build %s)\n", path, hostabi.Arm64LibStamp())
	if err := hostabi.Arm64Load(path); err != nil {
		return err
	}
	exports := hostabi.Arm64Exports()
	fmt.Printf("arm64: loaded, constructors ran, %d exports\n", len(exports))
	// Unity up to 2022 depends on libmain.so, which has a JNI_OnLoad of its own
	if fn := hostabi.Arm64LibrarySymbol(path, "JNI_OnLoad"); fn != 0 {
		exports["JNI_OnLoad"] = fn
	}
	return startUnity(exports, play, seconds)
}

// arm64Speed prints the emulator's speed every 10 seconds (UNITYRT_ARM64_SPEED=1):
// near 0 means the game waits, millions per second that it works.
func arm64Speed() {
	if os.Getenv("UNITYRT_ARM64_SPEED") == "" {
		return
	}
	last, t0 := hostabi.Arm64Instructions(), time.Now()
	for {
		time.Sleep(10 * time.Second)
		n, t := hostabi.Arm64Instructions(), time.Now()
		fmt.Fprintf(os.Stderr, "arm64: %.1f million instructions/s (%.0f million so far)\n",
			float64(n-last)/t.Sub(t0).Seconds()/1e6, float64(n)/1e6)
		last, t0 = n, t
	}
}
