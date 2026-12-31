package main

import (
	"fmt"
	"os"
	"sync/atomic"
	"time"

	"apk-launcher/internal/hostabi"
)

// FMOD's Android audio output, played by the Java class org.fmod.FMODAudioDevice:
// start() runs a thread that asks the native side for the format
// (fmodGetInfo), then keeps calling fmodProcess(buffer), which mixes the next
// block of sound into a direct ByteBuffer, and writes that block to the
// speakers. FMOD waits for this thread; without it the game hangs at start.
// Here the thread is a Go guest thread and the speakers are PulseAudio.

const fmodClass = "org/fmod/FMODAudioDevice"

// fmodGetInfo's questions, from FMODAudioDevice's static fields
const (
	fmodSampleRate = 0
	fmodBlockSize  = 1 // frames per block
	fmodBlockCount = 2
	fmodRunning    = 3 // 1 while FMOD wants sound
	fmodChannels   = 4
)

var fmodStarted, fmodStop atomic.Bool

func seedFMOD() {
	hostabi.SetFakeMethodCallFunc(fmodClass, "start", func(obj uintptr, _ string, _ [3]uintptr) uintptr {
		if fmodStarted.CompareAndSwap(false, true) {
			fmodStop.Store(false)
			hostabi.GoGuestThread(func() { fmodThread(obj) })
		}
		return 0
	})
	hostabi.SetFakeMethodCallFunc(fmodClass, "stop", func(uintptr, string, [3]uintptr) uintptr {
		fmodStop.Store(true)
		return 0
	})
	hostabi.SetFakeMethodCallFunc(fmodClass, "close", func(uintptr, string, [3]uintptr) uintptr {
		fmodStop.Store(true)
		return 0
	})
	hostabi.SetFakeMethodCallFunc(fmodClass, "isRunning", func(uintptr, string, [3]uintptr) uintptr {
		if fmodStarted.Load() && !fmodStop.Load() {
			return 1
		}
		return 0
	})
	// no microphone
	hostabi.SetFakeMethodCallFunc(fmodClass, "startAudioRecord", func(uintptr, string, [3]uintptr) uintptr { return ^uintptr(0) })
}

func fmodThread(device uintptr) {
	defer fmodStarted.Store(false)
	getInfo, ok1 := hostabi.NativeMethod(fmodClass, "fmodGetInfo")
	process, ok2 := hostabi.NativeMethod(fmodClass, "fmodProcess")
	if !ok1 || !ok2 {
		fmt.Fprintln(os.Stderr, "unityrt: fmod: the game registered no fmodGetInfo/fmodProcess")
		return
	}
	env := hostabi.JNIEnvAddr()
	info := func(what int) int {
		return int(int32(hostabi.CallGuestInt3(getInfo, env, device, uintptr(what))))
	}
	rate, frames, channels := info(fmodSampleRate), info(fmodBlockSize), info(fmodChannels)
	if channels != 1 {
		channels = 2 // FMODAudioDevice: 1 is mono, anything else stereo
	}
	size := frames * channels * 2 // 16-bit samples
	fmt.Fprintf(os.Stderr, "unityrt: fmod: %d Hz, %d channels, blocks of %d frames\n", rate, channels, frames)
	if rate <= 0 || frames <= 0 {
		return
	}
	buf, addr := hostabi.NewDirectBuffer(size)
	if buf == 0 {
		return
	}
	out, err := hostabi.OpenPCM16(soundName, rate, channels, size*info(fmodBlockCount))
	if err != nil {
		fmt.Fprintf(os.Stderr, "unityrt: fmod: no sound: %v (the game runs silent)\n", err)
	}
	for !fmodStop.Load() {
		if info(fmodRunning) != 1 {
			sleepBlock(rate, frames)
			continue
		}
		hostabi.CallGuestInt3(process, env, device, buf)
		if out == nil || out.Write(addr, size) != nil {
			out = nil
			sleepBlock(rate, frames) // silent: keep FMOD's clock at real time
		}
	}
}

func sleepBlock(rate, frames int) {
	time.Sleep(time.Duration(frames) * time.Second / time.Duration(rate))
}

// soundName is what the desktop's volume control calls the game.
var soundName = "Unity game (unityrt)"
