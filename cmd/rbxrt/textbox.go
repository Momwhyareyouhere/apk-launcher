package main

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"

	"apk-launcher/internal/hostabi"
)

// The text box being edited. While one has the focus the engine leaves its
// text out of the frame: on Android the app's keyboard view (RbxKeyboard, an
// EditText) sits over the box and shows it. The runtime draws the text and the
// cursor there instead, the way the app styles that view: position, padding,
// alignment, colour and font come from the engine (NativeTextBoxInfo).

const classTextBoxInfo = "com/roblox/engine/jni/model/NativeTextBoxInfo"

// textBoxInfo holds the NativeTextBoxInfo constructor's arguments that matter
// here. Positions and sizes are in dp, which are pixels (screenDensity 1).
type textBoxInfo struct {
	x, y, w, h, fontSize   float32
	multiline, wrapped     bool
	xAlign, yAlign         int
	color                  uint32 // ARGB
	font                   int    // Enum.Font
	inputType              int    // Enum.TextInputType
	padL, padT, padR, padB float32
}

// Enum.TextInputType values the app hides the text for.
const (
	inputTypePassword    = 5
	inputTypeNewPassword = 9
)

func (i textBoxInfo) secret() bool {
	return i.inputType == inputTypePassword || i.inputType == inputTypeNewPassword
}

// parseTextBoxInfo reads the constructor's arguments: (FFFFFZIIIIIIZZZ) or the
// same with four paddings (left, top, right, bottom).
func parseTextBoxInfo(a []uintptr) (textBoxInfo, bool) {
	if len(a) < 15 {
		return textBoxInfo{}, false
	}
	f := func(i int) float32 { return math.Float32frombits(uint32(a[i])) }
	info := textBoxInfo{
		x: f(0), y: f(1), w: f(2), h: f(3), fontSize: f(4),
		multiline: a[5]&0xff != 0,
		xAlign:    int(int32(a[6])), yAlign: int(int32(a[7])),
		color: uint32(a[8]), font: int(int32(a[9])), inputType: int(int32(a[10])),
		wrapped: a[13]&0xff != 0,
	}
	if len(a) >= 19 {
		info.padL, info.padT, info.padR, info.padB = f(15), f(16), f(17), f(18)
	}
	return info, true
}

// textInput tracks the focused text box (0 when none), its text and cursor.
var textInput struct {
	mu      sync.Mutex
	active  uintptr
	info    textBoxInfo
	text    []rune
	cursor  int          // index into text
	typed   map[int]bool // keys whose press typed into the box: swallow their release
	checked time.Time    // when the box's place was last asked for
}

func setupTextInput() {
	textInput.typed = map[int]bool{}
	hostabi.SetFakeConstructorFunc(classTextBoxInfo, func(args []uintptr) {
		if info, ok := parseTextBoxInfo(args); ok {
			textInput.mu.Lock()
			textInput.info = info
			textInput.mu.Unlock()
			if debugInput {
				fmt.Printf("input: text box info %+v\n", info)
			}
		}
	})
	// showKeyboard(long box, boolean, byte[] text, NativeTextBoxInfo info)
	hostabi.SetFakeMethodCallFunc(classGLJava, "showKeyboard", func(_ uintptr, _ string, args [3]uintptr) uintptr {
		text := []rune(string(hostabi.ByteArrayBytes(args[2])))
		textInput.mu.Lock()
		textInput.active = args[0]
		textInput.text, textInput.cursor = text, len(text)
		textInput.mu.Unlock()
		if debugInput {
			fmt.Printf("input: text box %#x focused, %d characters\n", args[0], len(text))
		}
		return 0
	})
	hostabi.SetFakeMethodFunc(classGLJava, "hideKeyboard", func() uintptr {
		textInput.mu.Lock()
		textInput.active = 0
		textInput.text, textInput.cursor = nil, 0
		textInput.mu.Unlock()
		if debugInput {
			fmt.Printf("input: text box unfocused\n")
		}
		return 0
	})
	var drawer textDrawer
	hostabi.SetOverlay(drawer.frame)
}

// textBoxToCheck returns the focused box when its place should be asked for
// again: it moves when the page scrolls or the window lays itself out.
func textBoxToCheck() uintptr {
	textInput.mu.Lock()
	defer textInput.mu.Unlock()
	if textInput.active == 0 || time.Since(textInput.checked) < 200*time.Millisecond {
		return 0
	}
	textInput.checked = time.Now()
	return textInput.active
}

// textEdit is what a key press did to the focused text box.
type textEdit struct {
	box     uintptr
	text    string
	cursor  int  // in UTF-16 units, as a Java string index
	changed bool // the text or the cursor changed
	enter   bool
}

// editText applies a key event to the focused text box. It reports whether
// the key was consumed, and so must not also go out as a key event.
func editText(e hostabi.InputEvent) (edit textEdit, consumed bool) {
	const (
		keycodeLeft, keycodeRight = 21, 22
		keycodeEnter              = 66
		keycodeDel                = 67 // Backspace
		keycodeForwardDel         = 112
		keycodeHome, keycodeEnd   = 122, 123
		keycodeNumpadEnter        = 160
	)
	b := &textInput
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.active == 0 {
		return textEdit{}, false
	}
	result := func(changed, enter bool) (textEdit, bool) {
		return textEdit{b.active, string(b.text), utf16Len(b.text[:b.cursor]), changed, enter}, true
	}
	if !e.Down && b.typed[e.ScanCode] {
		delete(b.typed, e.ScanCode)
		return result(false, false)
	}
	move := func(to int) (textEdit, bool) {
		if !e.Down || to < 0 || to > len(b.text) || to == b.cursor {
			return result(false, false)
		}
		b.cursor = to
		return result(true, false)
	}
	remove := func(at int) (textEdit, bool) {
		if !e.Down || at < 0 || at >= len(b.text) {
			return result(false, false)
		}
		b.text = append(b.text[:at:at], b.text[at+1:]...)
		b.cursor = at
		return result(true, false)
	}
	switch e.KeyCode {
	case keycodeEnter, keycodeNumpadEnter:
		return result(false, e.Down)
	case keycodeLeft:
		return move(b.cursor - 1)
	case keycodeRight:
		return move(b.cursor + 1)
	case keycodeHome:
		return move(0)
	case keycodeEnd:
		return move(len(b.text))
	case keycodeDel:
		return remove(b.cursor - 1)
	case keycodeForwardDel:
		return remove(b.cursor)
	}
	if e.Down && e.Unicode >= ' ' { // 0 for shortcuts; AltGr characters (@, €) count
		b.text = append(b.text[:b.cursor:b.cursor], append([]rune{e.Unicode}, b.text[b.cursor:]...)...)
		b.cursor++
		b.typed[e.ScanCode] = true
		return result(true, false)
	}
	return textEdit{}, false
}

func utf16Len(r []rune) (n int) {
	for _, c := range r {
		n++
		if c > 0xffff {
			n++
		}
	}
	return n
}

// textDrawer draws the focused text box's text. It is used by the render
// thread only.
type textDrawer struct {
	last struct { // what frame showed last
		info   textBoxInfo
		text   string
		cursor int
		img    *image.RGBA
	}
	fonts map[int]rbxFont
	face  font.Face
	size  float64
	font  int
}

// rbxFont is one line of the app's font table.
type rbxFont struct {
	Enum  int     `json:"enum"`
	Font  string  `json:"font"`
	Ratio float64 `json:"fromRbxFontRatio"` // the engine's font size to an em size
	sfnt  *opentype.Font
}

const defaultFontRatio = 0.793 // the app's, for fonts not in its table

func (d *textDrawer) frame(int, int) (*image.RGBA, int, int) {
	b := &textInput
	b.mu.Lock()
	if b.active == 0 {
		b.mu.Unlock()
		return nil, 0, 0
	}
	info, cursor := b.info, b.cursor
	text := append([]rune(nil), b.text...)
	b.mu.Unlock()
	// Drawn once per change, not per frame: nothing frees the pictures (the
	// garbage collector is off), and the Vulkan overlay sends each to the
	// compositor.
	if last := &d.last; last.img == nil || last.info != info || last.cursor != cursor || last.text != string(text) {
		last.info, last.cursor, last.text = info, cursor, string(text)
		last.img = d.draw(info, text, cursor)
	}
	return d.last.img, int(info.x), int(info.y)
}

// draw makes the picture of a text box's contents, nil when it cannot.
func (d *textDrawer) draw(info textBoxInfo, text []rune, cursor int) *image.RGBA {
	w, h := int(info.w), int(info.h)
	if w <= 0 || h <= 0 || w > 8192 || h > 8192 || !d.setFont(info) {
		return nil
	}
	if info.secret() {
		text = []rune(strings.Repeat("•", len(text)))
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	inner := image.Rect(int(info.padL), int(info.padT), w-int(info.padR), h-int(info.padB))
	if inner.Empty() {
		inner = img.Rect
	}
	c := color.NRGBA{uint8(info.color >> 16), uint8(info.color >> 8), uint8(info.color), uint8(info.color >> 24)}
	if c.A == 0 {
		c.A = 255
	}
	pen := font.Drawer{Dst: img.SubImage(inner).(*image.RGBA), Src: image.NewUniform(c), Face: d.face}
	m := d.face.Metrics()
	lineH := (m.Ascent + m.Descent).Ceil()

	lines := layoutText(text, inner.Dx(), info.multiline, info.multiline || info.wrapped, func(r []rune) int {
		return pen.MeasureString(string(r)).Ceil()
	})
	at := 0 // the cursor's line
	for i, l := range lines {
		if cursor >= l.start {
			at = i
		}
	}
	// Enum.TextYAlignment: Top 0, Center 1, Bottom 2.
	top := inner.Min.Y
	switch free := inner.Dy() - lineH*len(lines); {
	case info.yAlign == 1:
		top += free / 2
	case info.yAlign == 2:
		top += free
	}
	if y := top + at*lineH; len(lines) > 1 { // keep the cursor's line in view
		if y+lineH > inner.Max.Y {
			top -= y + lineH - inner.Max.Y
		} else if y < inner.Min.Y {
			top += inner.Min.Y - y
		}
	}
	for i, l := range lines {
		line := text[l.start:l.end]
		width := pen.MeasureString(string(line)).Ceil()
		// Enum.TextXAlignment: Left 0, Right 1, Center 2.
		x := inner.Min.X
		if free := inner.Dx() - width; free > 0 {
			switch info.xAlign {
			case 1:
				x += free
			case 2:
				x += free / 2
			}
		}
		cx := 0
		if i == at {
			cx = pen.MeasureString(string(text[l.start:min(cursor, l.end)])).Ceil()
			if x+cx > inner.Max.X-2 { // scroll a long line to the cursor
				x = inner.Max.X - 2 - cx
			}
		}
		y := top + i*lineH
		pen.Dot = fixed.Point26_6{X: fixed.I(x), Y: fixed.I(y) + m.Ascent}
		pen.DrawString(string(line))
		if i == at { // steady: an idle page draws too few frames to blink
			bar := image.Rect(x+cx, y, x+cx+2, y+lineH).Intersect(inner)
			for py := bar.Min.Y; py < bar.Max.Y; py++ {
				for px := bar.Min.X; px < bar.Max.X; px++ {
					img.Set(px, py, c)
				}
			}
		}
	}
	return img
}

// textLine is a line's place in the text.
type textLine struct{ start, end int }

// layoutText splits text into lines: at line breaks in a multi-line box and,
// when wrap is set, where a line gets wider than width.
func layoutText(text []rune, width int, multiline, wrap bool, measure func([]rune) int) []textLine {
	lines := []textLine{}
	start, space := 0, -1
	for i := 0; i < len(text); i++ {
		if multiline && text[i] == '\n' {
			lines = append(lines, textLine{start, i})
			start, space = i+1, -1
			continue
		}
		if wrap && i > start && measure(text[start:i+1]) > width {
			cut := i
			if space > start {
				cut = space + 1
			}
			lines = append(lines, textLine{start, cut})
			start, space = cut, -1
		}
		if text[i] == ' ' {
			space = i
		}
	}
	return append(lines, textLine{start, len(text)})
}

// setFont makes d.face the box's font at its size.
func (d *textDrawer) setFont(info textBoxInfo) bool {
	if d.fonts == nil {
		d.fonts = map[int]rbxFont{}
		var table []rbxFont
		b, err := os.ReadFile(filepath.Join(rbxrtDataDir(), "assets", "android", "fonts", "font-mappings.json"))
		if err == nil {
			err = json.Unmarshal(b, &table)
		}
		if err != nil {
			fmt.Printf("input: the app's font table: %v\n", err)
		}
		for _, f := range table {
			d.fonts[f.Enum] = f
		}
	}
	f, ok := d.fonts[info.font]
	if !ok {
		f = rbxFont{Enum: info.font, Font: "BuilderSans-Regular.otf", Ratio: defaultFontRatio}
	}
	if f.sfnt == nil {
		dir := filepath.Join(rbxrtDataDir(), "assets", "content", "fonts")
		for _, name := range []string{filepath.Base(f.Font), "BuilderSans-Regular.otf", "Roboto-Regular.ttf"} {
			b, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				continue
			}
			if f.sfnt, err = opentype.Parse(b); err == nil {
				break
			}
		}
		if f.sfnt == nil {
			return false
		}
		d.fonts[info.font] = f
		d.face = nil
	}
	size := float64(info.fontSize) * f.Ratio
	if size < 4 || size > 400 {
		size = 16
	}
	if d.face != nil && d.size == size && d.font == info.font {
		return true
	}
	face, err := opentype.NewFace(f.sfnt, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		return false
	}
	d.face, d.size, d.font = face, size, info.font
	return true
}
