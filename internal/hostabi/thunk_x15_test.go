package hostabi

import (
	"testing"
	"unsafe"
)

// zeroFour clears four words at p. The compiler emits stores of X15, Go's
// fixed zero register, for the composite literal.
//
//go:noinline
func zeroFour(p uintptr) {
	*(*[4]uint64)(unsafe.Pointer(p)) = [4]uint64{}
}

// TestThunkClearsX15 is the regression test for game audio coming out as a
// stuck, drifting offset instead of sound: guest code reached Go through host
// thunks with xmm15 still holding its own data, and Go code "zeroed" memory
// and locals with it. The probe fills X15 with ones before calling the thunk.
func TestThunkClearsX15(t *testing.T) {
	th := mkThunk(funcAddr(zeroFour))
	arenaMakeExec()
	buf := [4]uint64{1, 2, 3, 4}
	p := uintptr(unsafe.Pointer(&buf[0]))
	withGuestStackContext(func() uintptr { thunkX15Probe(th, p); return 0 })
	if buf != [4]uint64{} {
		t.Fatalf("Go code behind a host thunk saw a nonzero X15: buffer %#x", buf)
	}
}
