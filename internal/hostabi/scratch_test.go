package hostabi

import (
	"math"
	"testing"
	"unsafe"
)

// The garbage collector is off, so what these calls allocate is never freed,
// and a game makes them hundreds of times a second for hours.
func TestBusyCallsDoNotAllocate(t *testing.T) {
	c := func(s string) uintptr { return CString(s) }
	var gp [22]uint64 // the register save area: 6 integers, 8 SSE pairs
	gp[0], gp[1], gp[2] = uint64(c("name")), 0xbeef, ^uint64(41)
	gp[6] = math.Float64bits(2.5)
	args := &vaList{}
	reset := func() uintptr {
		*args = vaList{fpOffset: 48, regSave: uintptr(unsafe.Pointer(&gp[0]))}
		return uintptr(unsafe.Pointer(args))
	}
	out := make([]byte, 64)
	outP := uintptr(unsafe.Pointer(&out[0]))
	format, in, scan := c("%s: 0x%04x %5ld %.2f%c"), c("12"), c("%d")
	got := &scanned // not on the stack, which may move
	gp2 := [6]uint64{uint64(uintptr(unsafe.Pointer(got)))}
	thermalHeadroom()

	for name, f := range map[string]func(){
		"vsnprintf": func() { goVsnprintf(outP, 64, format, reset()) },
		"sscanf": func() {
			*args = vaList{fpOffset: 48, regSave: uintptr(unsafe.Pointer(&gp2[0]))}
			runSscanf(in, scan, args)
		},
		"JNI call arguments": func() {
			reset()
			jniCallArgs(1, "(Ljava/lang/String;JF)V", uintptr(unsafe.Pointer(args)), 0, 0)
		},
		"NewMethod": func() { NewMethod("java/lang/Runnable", "run", "()V") },
		"recvfrom":  func() { goRecvfrom(^uintptr(0), outP, 1, 0, 0, 0) },
		"thermal":   func() { goAThermalGetThermalHeadroom(0, 0) },
		"input":     func() { pushInput(InputEvent{Time: 1}); PollInput() },
	} {
		for range 4 { // let the reused buffers grow
			f()
		}
		if n := testing.AllocsPerRun(1000, f); n >= 0.5 {
			t.Errorf("%s allocates %v times per call", name, n)
		}
	}
	goVsnprintf(outP, 64, c("%s: 0x%04x %5ld %.2f"), reset())
	if s, want := cstr(outP), "name: 0xbeef   -42 2.50"; s != want {
		t.Errorf("vsnprintf wrote %q, want %q", s, want)
	}
	if *got != 12 {
		t.Errorf("sscanf read %d, want 12", *got)
	}
}

var scanned int32

func TestLeadingInt(t *testing.T) {
	for in, want := range map[string]int64{"45000\n": 45000, "-5000\n": -5000, "": 0, "x": 0} {
		if got := leadingInt([]byte(in)); got != want {
			t.Errorf("leadingInt(%q) = %d, want %d", in, got, want)
		}
	}
}
