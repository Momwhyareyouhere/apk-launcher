package main

import "testing"

func TestVersionName(t *testing.T) {
	for version, want := range map[string]string{
		"2.750.0.2046": "2.750.2046",
		"2.748.0.1527": "2.748.1527",
		"2.750.2046":   "2.750.2046",
		"":             "",
	} {
		if got := (&buildProfile{version: version}).versionName(); got != want {
			t.Errorf("%q: got %q, want %q", version, got, want)
		}
	}
}
