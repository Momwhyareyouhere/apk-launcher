package hostabi

import "testing"

func TestRenderScale(t *testing.T) {
	for in, want := range map[string]float64{"": 1, "x": 1, "NaN": 1, "0.75": 0.75, "2": 1, "0": 0.4, "-1": 0.4} {
		if got := parseRenderScale(in); got != want {
			t.Errorf("parseRenderScale(%q) = %v, want %v", in, got, want)
		}
	}
	if w, h := scaledSize(1280, 720, 0.75); w != 960 || h != 540 {
		t.Errorf("scaledSize = %dx%d, want 960x540", w, h)
	}
	if w, h := scaledSize(1280, 720, 0.85); w != 1088 || h != 612 {
		t.Errorf("scaledSize = %dx%d, want 1088x612", w, h)
	}
	if w, h := scaledSize(1280, 720, 0.67); w%2 != 0 || h%2 != 0 {
		t.Errorf("scaledSize = %dx%d: odd", w, h)
	}
}
