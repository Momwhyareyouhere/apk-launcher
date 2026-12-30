package hostabi

import (
	"testing"
	"unsafe"
)

// Memory the calls write to: not on the Go stack, which can move.
var cameraTest struct {
	cell  uintptr
	stamp int64
	n     int32
}

func TestImageReader(t *testing.T) {
	cell := &cameraTest.cell
	out := uintptr(unsafe.Pointer(cell))
	if goImageReaderNew(4, 2, 0x22, 2, out) == amediaOK {
		t.Error("made a reader for a format it cannot fill")
	}
	if rv := goImageReaderNew(4, 2, imageFormatYUV420, 2, out); rv != amediaOK {
		t.Fatal(rv)
	}
	h := *cell
	r := imageReaders.get(h)
	if rv := goImageReaderNext(h, out); rv != amediaImgReaderNoBuffer || *cell != 0 {
		t.Errorf("an empty reader gave %d, %#x", rv, *cell)
	}
	frame := make([]byte, 16)
	put := func(v byte) {
		for i := range frame {
			frame[i] = v
		}
		r.put(frame, 8, int64(v))
	}
	stamp := func(m uintptr) int64 {
		v := &cameraTest.stamp
		goImageTimestamp(m, uintptr(unsafe.Pointer(v)))
		return *v
	}
	for v := byte(1); v <= 5; v++ { // more than fit: the oldest go
		put(v)
	}
	if goImageReaderNext(h, out); stamp(*cell) != 3 {
		t.Errorf("next: picture %d, want 3", stamp(*cell))
	}
	first := *cell
	if goImageReaderLatest(h, out); stamp(*cell) != 5 {
		t.Errorf("latest: picture %d, want 5", stamp(*cell))
	}
	second := *cell
	put(6)
	if rv := goImageReaderNext(h, out); rv != amediaImgReaderMaxAcquired {
		t.Errorf("a third image at once gave %d", rv)
	}
	goImageDelete(first, 0)
	if goImageReaderNext(h, out); stamp(*cell) != 6 {
		t.Errorf("after a delete: picture %d, want 6", stamp(*cell))
	}
	n := &cameraTest.n
	goImagePlaneData(second, 1, out, uintptr(unsafe.Pointer(n)))
	if *n != 2 || *(*byte)(unsafe.Pointer(*cell)) != 5 {
		t.Errorf("u plane: %d bytes, first %d", *n, *(*byte)(unsafe.Pointer(*cell)))
	}
	goImageReaderDelete(h)
	if goImageReaderNext(h, out) != amediaErrorInvalidObject || images.get(second) != nil {
		t.Error("the reader outlived its delete")
	}
}
