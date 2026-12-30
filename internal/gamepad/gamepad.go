// Package gamepad reads game controllers from Linux (/dev/input/event*) and
// reports them the way Android does: Android's key codes, axis numbers and
// directions. Controllers may come and go at any time.
//
// It is used by the runners, whose Go garbage collector is off: reading and
// polling allocate nothing once a controller is there.
package gamepad

import (
	"math"
	"math/bits"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// Android's KEYCODE_BUTTON_* codes.
const (
	ButtonA      = 96
	ButtonB      = 97
	ButtonX      = 99
	ButtonY      = 100
	ButtonL1     = 102
	ButtonR1     = 103
	ButtonL2     = 104
	ButtonR2     = 105
	ButtonThumbL = 106
	ButtonThumbR = 107
	ButtonStart  = 108
	ButtonSelect = 109
	ButtonMode   = 110
)

// The axes of a controller, in Pad.Axes. Sticks and the D-pad are -1..1 with
// right and down positive, triggers 0..1.
const (
	LeftX = iota
	LeftY
	RightX
	RightY
	LeftTrigger
	RightTrigger
	DpadX
	DpadY
	NumAxes
)

// AndroidAxis is Android's MotionEvent.AXIS_* number of each axis.
var AndroidAxis = [NumAxes]int{0, 1, 11, 14, 17, 18, 15, 16}

// Type is the kind of controller, which decides the button pictures a game
// shows. The numbers are Roblox's.
type Type int

const (
	Generic Type = iota
	PS4
	PS5
	Xbox
)

// Info describes a controller.
type Info struct {
	ID              int // counts up from FirstID: as an Android input device id
	Name            string
	Type            Type
	Vendor, Product uint16
	Buttons         []int // Android key codes it has
	Triggers        bool  // it has analogue (or digital) triggers
}

// FirstID is the first controller's ID. Smaller ones are for the touchscreen,
// mouse and keyboard.
const FirstID = 10

// Kinds of Event.
const (
	Connected = iota
	Disconnected
	Button // Code, Down
	Motion // Axes: all of them, as they are now
)

type Event struct {
	Kind int
	Pad  *Info
	Code int
	Down bool
	Axes [NumAxes]float32
}

// Linux input event codes.
const (
	evKey, evAbs, evSyn = 1, 3, 0
	synDropped          = 3

	absX, absY, absZ, absRX, absRY, absRZ = 0, 1, 2, 3, 4, 5
	absGas, absBrake                      = 9, 10
	absHat0X, absHat0Y                    = 16, 17
	numAbs                                = 24

	btnSouth, btnEast, btnNorth, btnWest = 0x130, 0x131, 0x133, 0x134
	btnTL, btnTR, btnTL2, btnTR2         = 0x136, 0x137, 0x138, 0x139
	btnSelect, btnStart, btnMode         = 0x13a, 0x13b, 0x13c
	btnThumbL, btnThumbR                 = 0x13d, 0x13e
	btnDpadUp, btnDpadRight              = 0x220, 0x223
)

type absRange struct{ min, max, flat int32 }

// pad is one open controller.
type pad struct {
	info    *Info
	fd      int
	path    string
	keys    [96]byte // the keys it has, as a bit set
	hasAbs  uint64
	abs     [numAbs]absRange
	swapXY  bool // the kernel names the left button WEST, not X
	axisOf  [numAbs]int8
	raw     [NumAxes]float32
	sent    [NumAxes]float32 // what was last reported
	digital [2]bool          // the triggers are buttons only
}

type reader struct {
	dir    string // /dev/input
	mu     sync.Mutex
	queue  []Event
	spare  []Event
	out    []Event
	pads   []*pad // the reading thread's own
	nextID int

	// Poll's own.
	focused bool
	held    map[int]uint32 // pad ID: buttons down, as the game knows it
	axes    map[int]Event  // pad ID: the axes as they really are
}

var def *reader

// Start begins reading controllers.
func Start() {
	if def != nil {
		return
	}
	def = newReader("/dev/input")
	go def.run()
}

func newReader(dir string) *reader {
	return &reader{dir: dir, nextID: FirstID, held: map[int]uint32{}, axes: map[int]Event{}, focused: true}
}

// Poll returns what happened since the last call. The slice is good until the
// next one. While focused is false nothing is pressed: the controller belongs
// to whatever window is in front.
func Poll(focused bool) []Event {
	if def == nil {
		return nil
	}
	return def.poll(focused || background)
}

// GAMEPAD_BACKGROUND=1: the controller also works while another window is in
// front.
var background = os.Getenv("GAMEPAD_BACKGROUND") != ""

func (r *reader) poll(focused bool) []Event {
	r.mu.Lock()
	in := r.queue
	r.queue, r.spare = r.spare[:0], in
	r.mu.Unlock()
	out := r.out[:0]

	if r.focused && !focused { // let go of everything
		for id, e := range r.axes {
			for h := r.held[id]; h != 0; h &= h - 1 {
				out = append(out, Event{Kind: Button, Pad: e.Pad, Code: ButtonA + bits.TrailingZeros32(h)})
			}
			r.held[id] = 0
			out = append(out, Event{Kind: Motion, Pad: e.Pad})
		}
	}
	back := focused && !r.focused
	r.focused = focused

	for _, e := range in {
		id := e.Pad.ID
		switch e.Kind {
		case Connected:
			r.axes[id] = Event{Kind: Motion, Pad: e.Pad}
			r.held[id] = 0
		case Disconnected:
			delete(r.axes, id)
			delete(r.held, id)
		case Motion:
			r.axes[id] = e
			if !focused || back {
				continue
			}
		case Button:
			bit := uint32(1) << (e.Code - ButtonA)
			if e.Down {
				if !focused {
					continue
				}
				r.held[id] |= bit
			} else {
				if r.held[id]&bit == 0 { // pressed while another window was in front
					continue
				}
				r.held[id] &^= bit
			}
		}
		out = append(out, e)
	}
	if back {
		for _, e := range r.axes {
			out = append(out, e)
		}
	}
	r.out = out
	return out
}

func (r *reader) push(e Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n := len(r.queue); n > 0 && e.Kind == Motion && r.queue[n-1].Kind == Motion && r.queue[n-1].Pad == e.Pad {
		r.queue[n-1] = e // only the newest position matters
		return
	}
	if len(r.queue) < 1024 || e.Kind == Connected || e.Kind == Disconnected {
		r.queue = append(r.queue, e)
	}
}

type pollFd struct {
	fd             int32
	events, revent int16
}

// run reads all controllers and watches the folder for new ones.
func (r *reader) run() {
	watch, err := syscall.InotifyInit1(syscall.IN_NONBLOCK | syscall.IN_CLOEXEC)
	if err == nil {
		// ATTRIB: the device is there first, the permission to read it after
		_, err = syscall.InotifyAddWatch(watch, r.dir, syscall.IN_CREATE|syscall.IN_ATTRIB)
	}
	if err != nil {
		watch = -1
	}
	r.scan()
	buf := make([]byte, 64*24)
	fds := make([]pollFd, 0, 9)
	for {
		fds = append(fds[:0], pollFd{fd: int32(watch), events: 1})
		for _, p := range r.pads {
			fds = append(fds, pollFd{fd: int32(p.fd), events: 1})
		}
		if len(r.pads) == 0 && watch < 0 {
			return // nothing to read and nothing will come
		}
		_, _, e := syscall.Syscall(syscall.SYS_POLL, uintptr(unsafe.Pointer(&fds[0])), uintptr(len(fds)), ^uintptr(0))
		if e != 0 && e != syscall.EINTR {
			return
		}
		if e != 0 {
			continue
		}
		for i := len(r.pads) - 1; i >= 0; i-- { // backwards: read may remove it
			if fds[i+1].revent != 0 && !r.read(r.pads[i], buf) {
				p := r.pads[i]
				syscall.Close(p.fd)
				r.pads = append(r.pads[:i], r.pads[i+1:]...)
				r.push(Event{Kind: Disconnected, Pad: p.info})
			}
		}
		if fds[0].revent != 0 {
			for {
				if n, _ := syscall.Read(watch, buf); n <= 0 {
					break
				}
			}
			r.scan()
		}
	}
}

// scan opens the controllers that are not open yet.
func (r *reader) scan() {
	names, _ := filepath.Glob(filepath.Join(r.dir, "event*"))
next:
	for _, path := range names {
		for _, p := range r.pads {
			if p.path == path {
				continue next
			}
		}
		if p := openPad(path); p != nil {
			p.info.ID = r.nextID
			r.nextID++
			r.pads = append(r.pads, p)
			r.push(Event{Kind: Connected, Pad: p.info})
			r.sync(p)
		}
	}
}

func ioctl(fd int, nr, size uintptr, p unsafe.Pointer) bool {
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), 2<<30|size<<16|0x45<<8|nr, uintptr(p))
	return e == 0
}

func hasBit(b []byte, i int) bool { return b[i/8]>>(i%8)&1 != 0 }

// openPad opens a device if it is a controller: it has the main button of a
// gamepad and a stick. Mice, keyboards and the motion sensors and touchpad of
// a PlayStation controller, which are devices of their own, have not.
func openPad(path string) *pad {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil
	}
	p := &pad{fd: fd, path: path}
	var name [128]byte
	var id [4]uint16 // bus, vendor, product, version
	ioctl(fd, 0x06, uintptr(len(name)), unsafe.Pointer(&name))
	ioctl(fd, 0x02, 8, unsafe.Pointer(&id))
	if !ioctl(fd, 0x20+evKey, uintptr(len(p.keys)), unsafe.Pointer(&p.keys)) ||
		!ioctl(fd, 0x20+evAbs, 8, unsafe.Pointer(&p.hasAbs)) ||
		!hasBit(p.keys[:], btnSouth) || p.hasAbs&3 != 3 {
		syscall.Close(fd)
		return nil
	}
	for a := range p.abs {
		if p.hasAbs>>a&1 != 0 {
			var v [6]int32 // value, min, max, fuzz, flat, resolution
			ioctl(fd, uintptr(0x40+a), 24, unsafe.Pointer(&v))
			p.abs[a] = absRange{v[1], v[2], v[4]}
		}
	}
	p.info = &Info{Name: strings.TrimRight(string(name[:]), "\x00"), Vendor: id[1], Product: id[2]}
	p.setup(usbProduct(path))
	return p
}

// usbProduct is what the controller calls itself on USB, which can say more
// than the driver's name for it ("Generic X-Box pad").
func usbProduct(path string) string {
	dir, err := filepath.EvalSymlinks("/sys/class/input/" + filepath.Base(path) + "/device")
	if err != nil {
		return ""
	}
	for range 4 {
		dir = filepath.Dir(dir)
		if b, err := os.ReadFile(dir + "/product"); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	return ""
}

func typeOf(vendor, product uint16, names ...string) Type {
	for _, n := range names { // its own name first, then the driver's
		n = strings.ToUpper(n)
		has := func(s string) bool { return strings.Contains(n, s) }
		switch {
		case has("DUALSENSE"), has("PS5"):
			return PS5
		case has("DUALSHOCK"), has("PS4"), has("PS3"), has("PLAYSTATION"):
			return PS4
		case has("XBOX"), has("X-BOX"), has("XINPUT"):
			return Xbox
		}
	}
	switch vendor {
	case 0x054c: // Sony
		if product == 0x0ce6 || product == 0x0df2 {
			return PS5
		}
		return PS4
	case 0x045e: // Microsoft
		return Xbox
	}
	return Generic
}

// setup decides what the device's buttons and axes are.
func (p *pad) setup(product string) {
	in := p.info
	in.Type = typeOf(in.Vendor, in.Product, product, in.Name)
	// Most drivers call the left button X and the top one Y, by the letters on
	// an Xbox pad. Sony's and Nintendo's say where they are: north and west.
	in.Buttons = nil
	p.swapXY = in.Vendor == 0x054c || in.Vendor == 0x057e
	for c := btnSouth; c <= btnThumbR; c++ {
		if code := p.button(c); code != 0 && hasBit(p.keys[:], c) {
			in.Buttons = append(in.Buttons, code)
		}
	}
	for i := range p.axisOf {
		p.axisOf[i] = -1
	}
	has := func(a int) bool { return p.hasAbs>>a&1 != 0 }
	set := func(a, to int) {
		if has(a) {
			p.axisOf[a] = int8(to)
		}
	}
	set(absX, LeftX)
	set(absY, LeftY)
	set(absHat0X, DpadX)
	set(absHat0Y, DpadY)
	left, right := absZ, absRZ
	if has(absRX) && has(absRY) {
		set(absRX, RightX)
		set(absRY, RightY)
	} else { // Xbox pads on Bluetooth, many older ones
		set(absZ, RightX)
		set(absRZ, RightY)
		left, right = absBrake, absGas
	}
	set(left, LeftTrigger)
	set(right, RightTrigger)
	p.digital = [2]bool{!has(left) && hasBit(p.keys[:], btnTL2), !has(right) && hasBit(p.keys[:], btnTR2)}
	in.Triggers = has(left) || p.digital[0]
}

// button is the Android key code of a Linux button (0: none).
func (p *pad) button(c int) int {
	if p.swapXY {
		switch c {
		case btnNorth:
			c = btnWest
		case btnWest:
			c = btnNorth
		}
	}
	switch c {
	case btnSouth:
		return ButtonA
	case btnEast:
		return ButtonB
	case btnNorth:
		return ButtonX
	case btnWest:
		return ButtonY
	case btnTL:
		return ButtonL1
	case btnTR:
		return ButtonR1
	case btnTL2:
		return ButtonL2
	case btnTR2:
		return ButtonR2
	case btnSelect:
		return ButtonSelect
	case btnStart:
		return ButtonStart
	case btnMode:
		return ButtonMode
	case btnThumbL:
		return ButtonThumbL
	case btnThumbR:
		return ButtonThumbR
	}
	return 0
}

// value scales an axis to -1..1, or 0..1 for a trigger.
func (r absRange) value(v int32, trigger bool) float32 {
	if r.max <= r.min {
		return 0
	}
	f := float32(int64(v)-int64(r.min)) / float32(int64(r.max)-int64(r.min))
	if trigger {
		return min(max(f, 0), 1)
	}
	mid := (int64(r.min) + int64(r.max)) / 2
	if d := int64(v) - mid; d <= int64(r.flat) && -d <= int64(r.flat) {
		return 0 // at rest, or nearly
	}
	return min(max(2*f-1, -1), 1)
}

// set takes one axis position; false: it means nothing.
func (p *pad) set(a int, v int32) bool {
	if a >= numAbs || p.axisOf[a] < 0 {
		return false
	}
	to := p.axisOf[a]
	p.raw[to] = p.abs[a].value(v, to == LeftTrigger || to == RightTrigger)
	return true
}

// deadZone is how far a stick may be off its middle and still count as at
// rest: many do not come back exactly (0.1 on the first one this was tried
// with), and a game's character would walk by itself.
const deadZone = 0.15

// rest takes the dead zone out of a stick's position. Beyond it the values
// start at 0 again, so that small movements stay possible.
func rest(x, y *float32) {
	d := float32(math.Hypot(float64(*x), float64(*y)))
	if d <= deadZone {
		*x, *y = 0, 0
		return
	}
	k := (d - deadZone) / (1 - deadZone) / d
	*x, *y = min(max(*x*k, -1), 1), min(max(*y*k, -1), 1)
}

// motion reports the axes if they have changed.
func (r *reader) motion(p *pad) {
	a := p.raw
	rest(&a[LeftX], &a[LeftY])
	rest(&a[RightX], &a[RightY])
	if a == p.sent {
		return
	}
	p.sent = a
	r.push(Event{Kind: Motion, Pad: p.info, Axes: a})
}

// sync asks where the axes are now.
func (r *reader) sync(p *pad) {
	for a := range p.abs {
		var v [6]int32
		if p.axisOf[a] >= 0 && ioctl(p.fd, uintptr(0x40+a), 24, unsafe.Pointer(&v)) {
			p.set(a, v[0])
		}
	}
	r.motion(p)
}

// read takes what the controller has sent; false: it is gone.
func (r *reader) read(p *pad, buf []byte) bool {
	for {
		n, err := syscall.Read(p.fd, buf)
		if err == syscall.EAGAIN {
			return true
		}
		if err == syscall.EINTR {
			continue
		}
		if err != nil || n <= 0 {
			return false
		}
		r.events(p, buf[:n])
	}
}

// events handles a run of struct input_event { time 16 bytes, type, code, value }.
func (r *reader) events(p *pad, b []byte) {
	moved := false
	for ; len(b) >= 24; b = b[24:] {
		typ, code := *(*uint16)(unsafe.Pointer(&b[16])), int(*(*uint16)(unsafe.Pointer(&b[18])))
		v := *(*int32)(unsafe.Pointer(&b[20]))
		switch typ {
		case evAbs:
			moved = p.set(code, v) || moved
		case evKey:
			if v == 2 { // repeat
				continue
			}
			if code >= btnDpadUp && code <= btnDpadRight { // up, down, left, right
				axis, to := DpadY, float32(-1)
				if code >= btnDpadUp+2 {
					axis = DpadX
				}
				if code&1 != 0 {
					to = 1
				}
				if v != 0 {
					p.raw[axis] = to
				} else if p.raw[axis] == to {
					p.raw[axis] = 0
				}
				moved = true
				continue
			}
			if t := code - btnTL2; t >= 0 && t < 2 && p.digital[t] {
				p.raw[LeftTrigger+t] = float32(v)
				moved = true
			}
			if c := p.button(code); c != 0 {
				if moved { // keep the order
					r.motion(p)
					moved = false
				}
				r.push(Event{Kind: Button, Pad: p.info, Code: c, Down: v != 0})
			}
		case evSyn:
			if code == synDropped {
				r.sync(p)
				moved = false
			}
		}
	}
	if moved {
		r.motion(p)
	}
}
