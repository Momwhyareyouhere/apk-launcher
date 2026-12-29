package main

import (
	"math"
	"testing"

	"apk-launcher/internal/hostabi"
)

func TestEditText(t *testing.T) {
	textInput.typed = map[int]bool{}
	textInput.active, textInput.text, textInput.cursor = 7, []rune("a€"), 2
	defer func() { textInput.active, textInput.text, textInput.cursor = 0, nil, 0 }()
	press := func(code int, r rune) textEdit {
		e := hostabi.InputEvent{Down: true, KeyCode: code, ScanCode: code, Unicode: r}
		edit, consumed := editText(e)
		if !consumed {
			t.Fatalf("key %d was not consumed", code)
		}
		e.Down = false
		if up, consumed := editText(e); !consumed || up.changed {
			t.Fatalf("release of key %d: %+v, consumed %v", code, up, consumed)
		}
		return edit
	}
	for _, c := range []struct {
		code   int
		r      rune
		text   string
		cursor int
	}{
		{500, '😀', "a€😀", 4}, // two UTF-16 units
		{21, 0, "a€😀", 2},    // left
		{501, 'b', "a€b😀", 3},
		{67, 0, "a€😀", 2},  // backspace
		{122, 0, "a€😀", 0}, // home
		{112, 0, "€😀", 0},  // delete
		{123, 0, "€😀", 3},  // end
		{22, 0, "€😀", 3},   // right, at the end
		{67, 0, "€", 1},
	} {
		if got := press(c.code, c.r); got.text != c.text || got.cursor != c.cursor || got.box != 7 {
			t.Errorf("key %d: %+v, want %q at %d", c.code, got, c.text, c.cursor)
		}
	}
	if got := press(66, 0); !got.enter {
		t.Error("Enter was not reported")
	}
	if _, consumed := editText(hostabi.InputEvent{Down: true, KeyCode: 113, ScanCode: 29}); consumed {
		t.Error("Ctrl was consumed")
	}
	textInput.active = 0
	if _, consumed := editText(hostabi.InputEvent{Down: true, KeyCode: 29, ScanCode: 30, Unicode: 'a'}); consumed {
		t.Error("a key was consumed without a text box")
	}
}

func TestLayoutText(t *testing.T) {
	width := func(r []rune) int { return len(r) }
	for _, c := range []struct {
		text            string
		multiline, wrap bool
		want            []string
	}{
		{"", false, false, []string{""}},
		{"one two three", false, false, []string{"one two three"}},
		{"one two three", false, true, []string{"one ", "two ", "three"}},
		{"abcdefgh", false, true, []string{"abcde", "fgh"}},
		{"a\nb\n", true, true, []string{"a", "b", ""}},
	} {
		text := []rune(c.text)
		var got []string
		for _, l := range layoutText(text, 5, c.multiline, c.wrap, width) {
			got = append(got, string(text[l.start:l.end]))
		}
		if len(got) != len(c.want) {
			t.Errorf("%q: %q, want %q", c.text, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%q: %q, want %q", c.text, got, c.want)
			}
		}
	}
}

func TestParseTextBoxInfo(t *testing.T) {
	f := func(v float32) uintptr { return uintptr(math.Float32bits(v)) }
	args := []uintptr{f(470), f(363), f(304), f(22), f(16), 0, 0, 1, 0xffd5d7dd, 46, 5, 0, 0, 0, 1, f(1), f(2), f(3), f(4)}
	info, ok := parseTextBoxInfo(args)
	if !ok || info.x != 470 || info.fontSize != 16 || info.yAlign != 1 || info.font != 46 || !info.secret() || info.padB != 4 {
		t.Errorf("got %+v, %v", info, ok)
	}
	if _, ok := parseTextBoxInfo(args[:3]); ok {
		t.Error("too few arguments were accepted")
	}
}
