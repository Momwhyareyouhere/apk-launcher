package webcam

import "testing"

func TestToI420(t *testing.T) {
	const w, h, stride = 4, 2, 10
	in := []byte{
		1, 50, 2, 60, 3, 51, 4, 61, 0, 0,
		5, 99, 6, 99, 7, 99, 8, 99, 0, 0,
	}
	y, u, v := make([]byte, w*h), make([]byte, 2), make([]byte, 2)
	ToI420(in, stride, w, h, y, u, v)
	if string(y) != "\x01\x02\x03\x04\x05\x06\x07\x08" || u[0] != 50 || u[1] != 51 || v[0] != 60 || v[1] != 61 {
		t.Errorf("got y=%v u=%v v=%v", y, u, v)
	}
}

// A camera that is missing must be an error, not a crash.
func TestOpenMissing(t *testing.T) {
	if _, err := Open("/dev/null", 640, 480, 30); err == nil {
		t.Error("opened /dev/null as a camera")
	}
}

func TestList(t *testing.T) {
	for _, d := range List() {
		t.Logf("%s %q %v", d.Path, d.Name, d.Sizes)
	}
}
