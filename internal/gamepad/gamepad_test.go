package gamepad

import (
	"encoding/binary"
	"slices"
	"testing"
)

func ev(typ, code uint16, v int32) []byte {
	b := make([]byte, 24)
	binary.LittleEndian.PutUint16(b[16:], typ)
	binary.LittleEndian.PutUint16(b[18:], code)
	binary.LittleEndian.PutUint32(b[20:], uint32(v))
	return b
}

func testPad(vendor uint16, name, product string, keys []int, abs map[int]absRange) *pad {
	p := &pad{info: &Info{ID: FirstID, Name: name, Vendor: vendor}}
	for _, k := range keys {
		p.keys[k/8] |= 1 << (k % 8)
	}
	for a, r := range abs {
		p.hasAbs |= 1 << a
		p.abs[a] = r
	}
	p.setup(product)
	return p
}

var (
	stick = absRange{-32768, 32767, 128}
	trig  = absRange{0, 255, 0}
	hat   = absRange{-1, 1, 0}
	xpad  = map[int]absRange{absX: stick, absY: stick, absZ: trig, absRX: stick, absRY: stick, absRZ: trig, absHat0X: hat, absHat0Y: hat}
	xkeys = []int{0x130, 0x131, 0x133, 0x134, 0x136, 0x137, 0x13a, 0x13b, 0x13c, 0x13d, 0x13e}
)

func TestXboxStylePad(t *testing.T) {
	r := newReader("")
	p := testPad(0x146b, "Generic X-Box pad", "Wireless Controller for PS4", xkeys, xpad)
	if p.info.Type != PS4 {
		t.Errorf("type %d: its own name says PS4", p.info.Type)
	}
	if want := []int{ButtonA, ButtonB, ButtonX, ButtonY, ButtonL1, ButtonR1, ButtonSelect, ButtonStart, ButtonMode, ButtonThumbL, ButtonThumbR}; !slices.Equal(p.info.Buttons, want) {
		t.Errorf("buttons %v", p.info.Buttons)
	}
	r.push(Event{Kind: Connected, Pad: p.info})
	r.events(p, slices.Concat(ev(evAbs, absX, 32767), ev(evAbs, absRY, -32768), ev(evAbs, absRZ, 255), ev(evAbs, absHat0Y, 1), ev(evAbs, absY, 100),
		ev(evKey, 0x133, 1), ev(evKey, 0x133, 0), ev(evSyn, 0, 0)))
	got := r.poll(true)
	if len(got) != 4 || got[0].Kind != Connected || got[1].Kind != Motion {
		t.Fatalf("events %+v", got)
	}
	if want := [NumAxes]float32{LeftX: 1, RightY: -1, RightTrigger: 1, DpadY: 1}; got[1].Axes != want {
		t.Errorf("axes %v, want %v", got[1].Axes, want)
	}
	if got[2].Code != ButtonX || !got[2].Down || got[3].Down {
		t.Errorf("button %+v %+v", got[2], got[3])
	}
}

func TestOtherLayouts(t *testing.T) {
	sony := testPad(0x054c, "Wireless Controller", "", append(xkeys, 0x138, 0x139), xpad)
	if sony.info.Type != PS4 || sony.button(btnNorth) != ButtonY || sony.button(btnWest) != ButtonX {
		t.Errorf("Sony: type %d, triangle %d, square %d", sony.info.Type, sony.button(btnNorth), sony.button(btnWest))
	}
	bt := testPad(0x045e, "Xbox Wireless Controller", "", xkeys, map[int]absRange{absX: {0, 65535, 0}, absY: {0, 65535, 0},
		absZ: {0, 65535, 0}, absRZ: {0, 65535, 0}, absGas: {0, 1023, 0}, absBrake: {0, 1023, 0}})
	r := newReader("")
	r.events(bt, slices.Concat(ev(evAbs, absZ, 65535), ev(evAbs, absGas, 1023), ev(evAbs, absX, 32767), ev(evAbs, absY, 32767), ev(evAbs, absRZ, 32767)))
	if a := r.poll(true)[0].Axes; a != [NumAxes]float32{RightX: 1, RightTrigger: 1} || bt.info.Type != Xbox {
		t.Errorf("Xbox on Bluetooth: %v", a)
	}
	old := testPad(1, "USB Gamepad", "", append(xkeys, 0x138, 0x139, 0x220, 0x221, 0x222, 0x223), map[int]absRange{absX: {0, 255, 15}, absY: {0, 255, 15}})
	r.events(old, slices.Concat(ev(evKey, 0x138, 1), ev(evKey, 0x222, 1), ev(evKey, 0x221, 1), ev(evAbs, absX, 128)))
	e := r.poll(true)
	if a := e[len(e)-1].Axes; a != [NumAxes]float32{LeftTrigger: 1, DpadX: -1, DpadY: 1} {
		t.Errorf("buttons as triggers and D-pad: %v", a)
	}
}

// In another window the controller must do nothing, and nothing may stay down.
func TestFocus(t *testing.T) {
	r := newReader("")
	p := testPad(1, "pad", "", xkeys, xpad)
	r.push(Event{Kind: Connected, Pad: p.info})
	r.events(p, slices.Concat(ev(evAbs, absX, 32767), ev(evKey, btnSouth, 1)))
	r.poll(true)
	e := r.poll(false)
	if len(e) != 2 || e[0].Code != ButtonA || e[0].Down || e[1].Axes != [NumAxes]float32{} {
		t.Fatalf("leaving: %+v", e)
	}
	r.events(p, slices.Concat(ev(evKey, btnSouth, 0), ev(evKey, btnEast, 1), ev(evAbs, absY, 32767)))
	if e := r.poll(false); len(e) != 0 {
		t.Fatalf("in the background: %+v", e)
	}
	if e = r.poll(true); len(e) != 1 || e[0].Axes[LeftX] != 1 || e[0].Axes[LeftY] != 1 {
		t.Fatalf("back: %+v", e)
	}
	r.events(p, ev(evKey, btnEast, 0))
	if e := r.poll(true); len(e) != 0 {
		t.Fatalf("a button pressed elsewhere: %+v", e)
	}
	r.push(Event{Kind: Disconnected, Pad: p.info})
	if e := r.poll(true); len(e) != 1 || e[0].Kind != Disconnected || len(r.axes) != 0 {
		t.Fatalf("unplugged: %+v", e)
	}
}

func TestDeadZone(t *testing.T) {
	r := newReader("")
	p := testPad(1, "pad", "", xkeys, xpad)
	r.events(p, slices.Concat(ev(evAbs, absX, 3500), ev(evSyn, 0, 0), ev(evAbs, absX, 3100)))
	if e := r.poll(true); len(e) != 0 {
		t.Errorf("a stick at rest: %+v", e)
	}
	r.events(p, ev(evAbs, absX, 18842)) // 0.575: half way from 0.15 to 1
	if a := r.poll(true)[0].Axes; a[LeftX] < 0.49 || a[LeftX] > 0.51 {
		t.Errorf("half way: %v", a)
	}
}

func TestNoAllocations(t *testing.T) {
	r := newReader("")
	p := testPad(1, "pad", "", xkeys, xpad)
	r.push(Event{Kind: Connected, Pad: p.info})
	b := slices.Concat(ev(evAbs, absX, 32767), ev(evKey, btnSouth, 1), ev(evKey, btnSouth, 0), ev(evAbs, absX, 0))
	for range 4 {
		r.events(p, b)
		r.poll(true)
	}
	if n := testing.AllocsPerRun(100, func() { r.events(p, b); r.poll(true) }); n != 0 {
		t.Errorf("%v allocations", n)
	}
}
