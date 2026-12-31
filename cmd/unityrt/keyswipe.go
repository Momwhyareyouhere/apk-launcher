package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"apk-launcher/internal/hostabi"
)

// Swipes from the keyboard: a game that is played only by swiping (Subway
// Surfers) gets the arrow keys or WASD as short swipes in the middle of the
// screen, and the space bar as a double tap (one in Crossy Road). In a game that is also steered by
// tilting the phone (Temple Run), A and D tilt it instead.

var (
	keySwipes   bool          // this game wants them
	spaceTaps   = 2           // how many taps the space bar is
	keyTilt     bool          // and tilting
	tiltTo      float64       // where the keys or the stick tilt the phone: -1 left, 1 right
	tiltNow     float64       // where it is
	queuedTaps  []scriptedTap // frame: how many frames from now
	fingerFree  int           // the frame from which no swipe is under way
	keysHeld    = map[int]bool{}
	controlFile = os.Getenv("UNITYRT_CONTROL")
)

const (
	keyUp, keyDown, keyLeft, keyRight = 19, 20, 21, 22 // Android's KEYCODE_DPAD_*
	keyA, keyD, keyS, keyW, keySpace  = 29, 32, 47, 51, 62
)

// queueKeySwipe turns a key press into a swipe; false: not one of its keys.
func queueKeySwipe(code int, down bool) bool {
	if keyTilt && (code == keyA || code == keyD) {
		keysHeld[code] = down
		tiltTo = 0
		if keysHeld[keyA] {
			tiltTo--
		}
		if keysHeld[keyD] {
			tiltTo++
		}
		return true
	}
	dx, dy := float32(0), float32(0)
	switch code {
	case keyUp, keyW:
		dy = -1
	case keyDown, keyS:
		dy = 1
	case keyLeft, keyA:
		dx = -1
	case keyRight, keyD:
		dx = 1
	case keySpace:
	default:
		return false
	}
	repeat := down && keysHeld[code]
	keysHeld[code] = down
	if !down || repeat {
		return true
	}
	w, h := hostabi.WindowSize()
	x, y, d := float32(w)/2, float32(h)/2, float32(min(w, h))/4
	if code == keySpace {
		for i := range spaceTaps {
			queuedTaps = append(queuedTaps, scriptedTap{frame: 3 * i, x: x, y: y, x2: x, y2: y, steps: 1})
		}
		return true
	}
	queuedTaps = append(queuedTaps, scriptedTap{x: x, y: y, x2: x + dx*d, y2: y + dy*d, steps: 3})
	return true
}

// tiltFrame moves the phone a bit further towards where it is to be tilted,
// as a hand does: all the way in about a sixth of a second.
func tiltFrame() {
	if !keyTilt {
		return
	}
	tiltNow += min(max(tiltTo-tiltNow, -0.1), 0.1)
	hostabi.Tilt(tiltNow * maxTilt)
}

const maxTilt = 30 // degrees

// controlTaps is what the keyboard and the control file ask for at this frame.
//
// UNITYRT_CONTROL=<file> steers a running game in tests: when the file
// appears, its lines are carried out and it is deleted. A line is a tap
// ("270,660"), a swipe ("130,556>260,556"), "tilt -1" (to 1), "shot <file.png>" or "inspect
// <regular expression>" (as UNITYRT_INSPECT, right now).
func controlTaps(frame int) []scriptedTap {
	if controlFile != "" {
		if b, err := os.ReadFile(controlFile); err == nil {
			os.Remove(controlFile)
			for i, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
				if path, ok := strings.CutPrefix(line, "shot "); ok {
					hostabi.ShotNext(path)
					continue
				}
				if v, ok := strings.CutPrefix(line, "tilt "); ok {
					tiltTo, _ = strconv.ParseFloat(v, 64)
					continue
				}
				if spec, ok := strings.CutPrefix(line, "inspect "); ok {
					os.Setenv("UNITYRT_INSPECT", fmt.Sprintf("%d:%s", frame, spec))
					newInspector().run(frame)
					continue
				}
				for _, t := range parseTaps("0:" + line) {
					t.frame = 20 * i
					queuedTaps = append(queuedTaps, t)
				}
			}
		}
	}
	taps := queuedTaps
	queuedTaps = nil
	for i := range taps { // one finger: each begins after the one before
		taps[i].frame = max(taps[i].frame+frame, fingerFree)
		fingerFree = taps[i].frame + taps[i].steps + 1
	}
	return taps
}
