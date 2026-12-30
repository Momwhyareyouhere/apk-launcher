package main

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestAppFilter(t *testing.T) {
	matches := func(name string) bool {
		for _, r := range appFilter().Rules {
			if ok, _ := filepath.Match(r.Pattern, name); ok {
				return true
			}
		}
		return false
	}
	for _, n := range []string{"a.apk", "A.APK", "b.xapk", "c.Apkm", "d+1 x.apks"} {
		if !matches(n) {
			t.Errorf("%s is not shown", n)
		}
	}
	for _, n := range []string{"a.zip", "apk", "a.apk.part", "photo.png"} {
		if matches(n) {
			t.Errorf("%s is shown", n)
		}
	}
}

func TestPickedFiles(t *testing.T) {
	answer := func(status uint32, uris ...string) []any {
		return []any{status, map[string]dbus.Variant{"uris": dbus.MakeVariant(uris)}}
	}
	got, err := pickedFiles(answer(0, "file:///media/usb/A+B%20%C3%BC.xapk", "file:///x/100%25.apk"))
	if want := []string{"/media/usb/A+B ü.xapk", "/x/100%.apk"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, %v", got, err)
	}
	if got, err := pickedFiles([]any{uint32(1), map[string]dbus.Variant{}}); got != nil || err != nil {
		t.Errorf("cancelled: %q, %v", got, err)
	}
	for _, bad := range [][]any{nil, {uint32(2), map[string]dbus.Variant{}}, {uint32(0), map[string]dbus.Variant{}}, answer(0, "smb://pc/a.apk")} {
		if got, err := pickedFiles(bad); err == nil {
			t.Errorf("%v gave %q", bad, got)
		}
	}
}
