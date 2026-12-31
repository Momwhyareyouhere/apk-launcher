package main

import (
	"testing"

	"apk-launcher/internal/gamepad"
)

func TestPadSwipes(t *testing.T) {
	queuedTaps, fingerFree = nil, 0
	move := func(x, y float32) {
		e := gamepad.Event{Kind: gamepad.Motion}
		e.Axes[gamepad.LeftX], e.Axes[gamepad.LeftY] = x, y
		padSwipes(e, nil)
	}
	for _, p := range [][2]float32{{0.3, 0}, {0.7, 0}, {1, 0.1}, {0.9, 0}, {0, 0}, {0, -1}, {0, 0}} {
		move(p[0], p[1])
	}
	taps := controlTaps(100)
	if len(taps) != 2 {
		t.Fatalf("%d swipes, want right and up: %+v", len(taps), taps)
	}
	if a, b := taps[0], taps[1]; a.frame != 100 || b.frame <= a.frame+a.steps {
		t.Errorf("they overlap: %+v", taps)
	}
}

func TestPadAxis(t *testing.T) {
	var a [gamepad.NumAxes]float32
	a[gamepad.RightX], a[gamepad.LeftTrigger], a[gamepad.DpadY] = 0.5, 0.7, -1
	for axis, want := range map[int]float32{11: 0.5, 17: 0.7, 23: 0.7, 16: -1, 0: 0, 99: 0} {
		if got := padAxis(&a, axis); got != want {
			t.Errorf("axis %d: %v, want %v", axis, got, want)
		}
	}
}

// The space bar is two taps, or as many as the game wants (Crossy Road: one).
func TestSpaceTaps(t *testing.T) {
	saved := spaceTaps
	defer func() { spaceTaps = saved }()
	for _, n := range []int{2, 1} {
		queuedTaps, fingerFree, spaceTaps = nil, 0, n
		queueKeySwipe(keySpace, true)
		queueKeySwipe(keySpace, true) // held down: the key repeats
		queueKeySwipe(keySpace, false)
		if taps := controlTaps(100); len(taps) != n {
			t.Errorf("%d taps, want %d", len(taps), n)
		}
	}
}
