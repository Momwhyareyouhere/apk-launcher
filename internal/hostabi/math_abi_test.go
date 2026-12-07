package hostabi

import (
	"testing"
	"unsafe"
)

// TestLdexpNegativeExponent is the regression test for ldexp taking its C int
// exponent as a Go int: a negative exponent written to EDI arrives with the
// upper half of RDI clear, so ldexp(1024, -10) returned +Inf instead of 1.
func TestLdexpNegativeExponent(t *testing.T) {
	th := mkThunk(funcAddr(goLdexp))
	arenaMakeExec()
	for _, c := range []struct {
		x    float64
		e    int32
		want float64
	}{{1024, -10, 1}, {3, 2, 12}, {1, -788 + 790, 4}} {
		var got float64
		withGuestStackContext(func() uintptr {
			got = thunkCallFI(th, c.x, uintptr(uint32(c.e))) // what a C caller leaves in RDI
			return 0
		})
		if got != c.want {
			t.Errorf("ldexp(%v, %d) = %v, want %v", c.x, c.e, got, c.want)
		}
	}
}

// mathTestOut is frexp's out-parameter plus the C int after it. It is
// package-level so its address never moves (see aaudioTestOut).
var mathTestOut [2]int32

// TestFrexpWritesCInt is the regression test for frexp storing its exponent
// as a Go int (8 bytes) through a C int* (4), clobbering the next 4 bytes.
func TestFrexpWritesCInt(t *testing.T) {
	mathTestOut = [2]int32{0, 0x5a5a5a5a}
	if f := goFrexp(8, uintptr(unsafe.Pointer(&mathTestOut[0]))); f != 0.5 || mathTestOut[0] != 4 {
		t.Errorf("frexp(8) = %v, exp %d; want 0.5, 4", f, mathTestOut[0])
	}
	if mathTestOut[1] != 0x5a5a5a5a {
		t.Errorf("frexp overwrote the int after its exponent: %#x", mathTestOut[1])
	}
}

// TestLroundHalfAwayFromZero: C's lround family rounds halfway cases away
// from zero.
func TestLroundHalfAwayFromZero(t *testing.T) {
	for x, want := range map[float32]int64{2.5: 3, -2.5: -3, 0.5: 1, 1.4: 1} {
		if got := goLroundf(x); got != want {
			t.Errorf("lroundf(%v) = %d, want %d", x, got, want)
		}
		if got := goLlround(float64(x)); got != want {
			t.Errorf("llround(%v) = %d, want %d", x, got, want)
		}
	}
}
