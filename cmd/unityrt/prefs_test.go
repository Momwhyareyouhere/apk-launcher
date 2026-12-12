package main

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrefsSurviveARestart(t *testing.T) {
	file := prefsFile(t.TempDir(), "com.example.v2.playerprefs")
	p := openPrefs(file)
	e := p.edit()
	e.put("level", &prefValue{Type: "string", Text: "STORY%5F02 ü\x01"})
	e.put("volume", prefFromBits("float", uintptr(math.Float32bits(0.3))))
	e.put("coins", prefFromBits("int", uintptr(0xffffffff))) // -1 as JNI passes an int
	e.put("seen", prefFromBits("long", 1<<40))
	e.put("music", prefFromBits("boolean", 1))
	if _, ok := p.get("level", "string"); ok {
		t.Fatal("a change counted before apply")
	}
	if err := e.apply(); err != nil {
		t.Fatal(err)
	}
	p = openPrefs(file)
	if v, ok := p.get("level", "string"); !ok || v.Text != "STORY%5F02 ü\x01" {
		t.Errorf("level = %q, %v", v.Text, ok)
	}
	if v, _ := p.get("volume", "float"); math.Float32frombits(uint32(v.bits())) != 0.3 {
		t.Errorf("volume = %v", v)
	}
	if v, _ := p.get("coins", "int"); int32(v.bits()) != -1 {
		t.Errorf("coins = %v", v)
	}
	if v, _ := p.get("seen", "long"); v.bits() != 1<<40 {
		t.Errorf("seen = %v", v)
	}
	if v, _ := p.get("music", "boolean"); v.bits() != 1 {
		t.Errorf("music = %v", v)
	}
	if _, ok := p.get("coins", "string"); ok {
		t.Error("a number was read as a text")
	}
	e = p.edit()
	e.put("coins", nil)
	e.apply()
	e = p.edit()
	e.put("new", prefFromBits("int", 5))
	e.clear = true // clear goes first, whatever the order
	e.apply()
	if p = openPrefs(file); len(p.values) != 1 || p.values["new"].Text != "5" {
		t.Errorf("after clear: %v", p.values)
	}
}

func TestDamagedPrefsAreKeptAside(t *testing.T) {
	file := prefsFile(t.TempDir(), "x")
	os.MkdirAll(filepath.Dir(file), 0o700)
	os.WriteFile(file, []byte("{half"), 0o600)
	if p := openPrefs(file); len(p.values) != 0 {
		t.Error("values from a damaged file")
	}
	if _, err := os.Stat(file + ".bad"); err != nil {
		t.Error("the damaged file is gone")
	}
}

func TestPrefsFileStaysInTheFolder(t *testing.T) {
	for _, name := range []string{"../../x", "..", "/etc/passwd", "a/b", ""} {
		f := prefsFile("/game", name)
		if filepath.Dir(f) != "/game/shared_prefs" || !strings.HasPrefix(filepath.Base(f), "p.") {
			t.Errorf("%q is saved at %s", name, f)
		}
	}
}

func TestUriEncode(t *testing.T) {
	for in, want := range map[string]string{
		"DOWNTOWN_STORY_02": "DOWNTOWN_STORY_02", "a b+c/d": "a%20b%2Bc%2Fd", "ü": "%C3%BC", "-!.~'()*": "-!.~'()*", "": "",
	} {
		if got := uriEncode(in, ""); got != want {
			t.Errorf("encode %q = %q, want %q", in, got, want)
		}
		if got := uriDecode(want); got != in {
			t.Errorf("decode %q = %q, want %q", want, got, in)
		}
	}
	if got := uriEncode("a/b c", "/"); got != "a/b%20c" {
		t.Errorf("allowed characters: %q", got)
	}
	if got := uriDecode("1+1%"); got != "1+1�" {
		t.Errorf("broken sequence: %q", got)
	}
}
