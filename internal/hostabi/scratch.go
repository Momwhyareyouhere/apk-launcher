package hostabi

import (
	"sync"
	"unsafe"
)

// The garbage collector is off (gcinhibit.go): whatever a host function
// allocates stays until the program ends. Functions the engine calls all the
// time therefore work in place or in the reused buffers here.

// scratch is a reusable buffer and argument list for formatting text.
type scratch struct {
	b    []byte
	args vaList
	scan scanSrc
}

var scratchPool = sync.Pool{New: func() any { return &scratch{b: make([]byte, 0, 1024)} }}

func getScratch() *scratch { return scratchPool.Get().(*scratch) }

func (s *scratch) put() {
	if cap(s.b) > 1<<20 {
		s.b = make([]byte, 0, 1024)
	}
	s.b = s.b[:0]
	s.scan = scanSrc{}
	scratchPool.Put(s)
}

// guestStr is the NUL-terminated string at p, in place: not a copy. Use it only
// while the guest function that passed p waits for the answer.
func guestStr(p uintptr) string {
	if p == 0 {
		return ""
	}
	return unsafe.String((*byte)(unsafe.Pointer(p)), int(goStrnlen(p, 1<<20)))
}

// bytesStr is b as a string, in place.
func bytesStr(b []byte) string { return unsafe.String(unsafe.SliceData(b), len(b)) }

// format renders a C format string into the buffer.
func (s *scratch) format(format string, v *vaList) []byte {
	s.b = appendC(s.b[:0], format, v)
	return s.b
}
