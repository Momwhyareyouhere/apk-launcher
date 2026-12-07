package hostabi

import (
	"encoding/binary"
	"testing"
	"unsafe"
)

// pthreadTestOut holds the test's out-parameters, written through uintptrs: a
// local variable could sit on a goroutine stack that moves when it grows,
// leaving the write in the old copy. A package-level variable never moves.
var pthreadTestOut struct{ created, self [2]uintptr }

// TestPthreadSelfMatchesCreate checks that a guest thread sees, as
// pthread_self(), the pthread_t its creator got from pthread_create.
func TestPthreadSelfMatchesCreate(t *testing.T) {
	th := mkThunk(funcAddr(goPthreadSelf))
	// subq $8, %rsp ; movabsq $th, %rax ; call *%rax ; addq $8, %rsp ; ret
	code := []byte{0x48, 0x83, 0xEC, 0x08, 0x48, 0xB8}
	code = binary.LittleEndian.AppendUint64(code, uint64(th))
	code = append(code, 0xFF, 0xD0, 0x48, 0x83, 0xC4, 0x08, 0xC3)
	b := codeArena(len(code))
	copy(b, code)
	arenaMakeExec()
	start := uintptr(unsafe.Pointer(&b[0]))

	created, self := &pthreadTestOut.created, &pthreadTestOut.self
	*created, *self = [2]uintptr{}, [2]uintptr{}
	for i := range created {
		if r := goPthreadCreate(uintptr(unsafe.Pointer(&created[i])), 0, start, 0); r != 0 {
			t.Fatalf("pthread_create: %d", r)
		}
	}
	for i := range created {
		if r := goPthreadJoin(created[i], uintptr(unsafe.Pointer(&self[i]))); r != 0 {
			t.Fatalf("pthread_join: %d", r)
		}
		if self[i] != created[i] {
			t.Errorf("thread %d: pthread_self() = %#x, pthread_create gave %#x", i, self[i], created[i])
		}
	}
	if created[0] == created[1] {
		t.Errorf("two threads share the id %#x", created[0])
	}
}
