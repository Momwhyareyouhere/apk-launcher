package hostabi

import (
	"testing"
	"unsafe"
)

// The machine code of direct.go, called on a guest stack as the engine does.
func TestFastThreadLocals(t *testing.T) {
	old := fastTLS
	fastTLS = true
	defer func() { fastTLS = old }()
	get := fastCode("pthread_getspecific", mkThunk(funcAddr(goPthreadGetspecific)))
	set := mkThunk(funcAddr(goPthreadSetspecific))
	self := fastCode("pthread_self", mkThunk(funcAddr(goPthreadSelf)))
	errno := fastCode("__errno", mkThunk(funcAddr(goErrnoAddr)))
	once := fastCode("pthread_once", mkThunk(funcAddr(goPthreadOnce)))
	arenaMakeExec()

	var key [2]uint32
	goPthreadKeyCreate(uintptr(unsafe.Pointer(&key[0])), 0)
	k := uintptr(key[0])
	for _, key := range []uintptr{k, fastTLSKeys + 7} { // one in the array, one beyond it
		if v := CallGuestInt3(get, key, 0, 0); v != 0 {
			t.Errorf("key %d: %#x before it was set", key, v)
		}
		CallGuestInt3(set, key, 0x1234, 0)
		if v := CallGuestInt3(get, key, 0, 0); v != 0x1234 {
			t.Errorf("key %d: %#x, want 0x1234", key, v)
		}
	}
	other := make(chan int)
	go func() { other <- CallGuestInt3(get, k, 0, 0) }()
	if v := <-other; v != 0 {
		t.Errorf("another thread sees %#x", v)
	}
	goPthreadKeyDelete(k)
	if v := CallGuestInt3(get, k, 0, 0); v != 0 {
		t.Errorf("deleted key: %#x", v)
	}

	first, again := CallGuestInt3(self, 0, 0, 0), CallGuestInt3(self, 0, 0, 0)
	if first == 0 || first != again {
		t.Errorf("pthread_self: %#x then %#x", first, again)
	}
	if a := uintptr(CallGuestInt3(errno, 0, 0, 0)); a != uintptr(unsafe.Pointer(errnoPtr())) {
		t.Errorf("__errno: %#x, want %#x", a, errnoPtr())
	}
	done := uint32(2)
	if r := int32(CallGuestInt3(once, uintptr(unsafe.Pointer(&done)), 0, 0)); r != 0 {
		t.Errorf("pthread_once on a finished one: %d", r)
	}
}

// A futex wake whose bitset cannot be read (a caller on an engine fiber) must
// still wake: the kernel rejects a bitset of 0.
func TestFutexWakeWithoutBitset(t *testing.T) {
	word := new(uint32)
	r := goSyscall(202, uintptr(unsafe.Pointer(word)), futexOpWakeBitset|futexPrivate, 1, 0, 0)
	if int64(r) != 0 {
		t.Errorf("wake with nobody waiting returned %d", int64(r))
	}
}

// A FILE from fdopen reads and seeks like one from fopen, and a slot that is
// used again starts without the last file's end-of-file mark.
func TestFdopen(t *testing.T) {
	mode := []byte("rb\x00")
	buf := make([]byte, 8)
	for i := 0; i < 2; i++ {
		f := goFdopen(uintptr(memfdFromBytes("t", []byte("0123456789"))), uintptr(unsafe.Pointer(&mode[0])))
		if f == 0 {
			t.Fatal("fdopen failed")
		}
		if goFeof(f) != 0 {
			t.Error("a new file is at its end")
		}
		if r := goFseek(f, 4, 0); r != 0 {
			t.Fatalf("fseek: %d", r)
		}
		n := goFread(uintptr(unsafe.Pointer(&buf[0])), 1, 8, f)
		if string(buf[:n]) != "456789" {
			t.Errorf("read %q", buf[:n])
		}
		lookupFastFile(f).eof = true
		if r := goFclose(f); r != 0 {
			t.Errorf("fclose: %d", r)
		}
	}
}
