package main

import (
	"fmt"
	"os"
	"strings"

	"apk-launcher/internal/hostabi"
)

// Swipes from the keyboard: a game that is played only by swiping (Subway
// Surfers) gets the arrow keys or WASD as short swipes in the middle of the
// screen, and the space bar as a double tap.

var (
	keySwipes   bool          // this game wants them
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
		queuedTaps = append(queuedTaps, scriptedTap{x: x, y: y, x2: x, y2: y, steps: 1},
			scriptedTap{frame: 3, x: x, y: y, x2: x, y2: y, steps: 1})
		return true
	}
	queuedTaps = append(queuedTaps, scriptedTap{x: x, y: y, x2: x + dx*d, y2: y + dy*d, steps: 3})
	return true
}

// controlTaps is what the keyboard and the control file ask for at this frame.
//
// UNITYRT_CONTROL=<file> steers a running game in tests: when the file
// appears, its lines are carried out and it is deleted. A line is a tap
// ("270,660"), a swipe ("130,556>260,556"), "shot <file.png>" or "inspect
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
