package hostabi

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"unsafe"
)

// Stored and compressed assets, and files of an asset directory, give the same
// bytes through the buffer, reads and a descriptor, and closing one releases it.
func TestAssets(t *testing.T) {
	dir := t.TempDir()
	want := bytes.Repeat([]byte("0123456789abcdef"), 5000)
	apk := filepath.Join(dir, "a.apk")
	f, err := os.Create(apk)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, method := range map[string]uint16{"assets/stored": zip.Store, "assets/packed": zip.Deflate} {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: method})
		if err != nil {
			t.Fatal(err)
		}
		w.Write(want)
	}
	zw.CreateHeader(&zip.FileHeader{Name: "assets/empty"})
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := os.WriteFile(filepath.Join(dir, "loose"), want, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RBXRT_APK", apk)
	t.Setenv("RBXRT_ASSETS", dir)
	old := assetMgr
	assetMgr = nil
	defer func() { assetMgr = old }()

	open := func(name string) uintptr {
		b := append([]byte(name), 0)
		h := goAAssetManagerOpen(0, uintptr(unsafe.Pointer(&b[0])), aAssetModeBuffer)
		if h == 0 {
			t.Fatalf("%s: not found", name)
		}
		return h
	}
	for _, name := range []string{"stored", "packed", "loose"} {
		h := open(name)
		if n := goAAssetGetLength(h); n != uintptr(len(want)) {
			t.Errorf("%s: length %d", name, n)
		}
		p := goAAssetGetBuffer(h)
		if p == 0 || !bytes.Equal(unsafe.Slice((*byte)(unsafe.Pointer(p)), len(want)), want) {
			t.Errorf("%s: wrong buffer", name)
		}
		goAAssetSeek(h, 10, 0)
		var buf [6]byte
		if n := goAAssetRead(h, uintptr(unsafe.Pointer(&buf[0])), 6); n != 6 || string(buf[:]) != "abcdef" {
			t.Errorf("%s: read %d %q", name, n, buf[:])
		}
		var start, length uint64
		fd := goAAssetOpenFileDescriptor(h, uintptr(unsafe.Pointer(&start)), uintptr(unsafe.Pointer(&length)))
		got := make([]byte, len(want))
		if n, err := syscall.Pread(fd, got, int64(start)); n != len(want) || err != nil || !bytes.Equal(got, want) || length != uint64(len(want)) {
			t.Errorf("%s: descriptor: %d bytes from %d, length %d, %v", name, n, start, length, err)
		}
		syscall.Close(fd)
		a := assetAt(h)
		goAAssetClose(h)
		if a.region != nil || assetAt(h) != nil {
			t.Errorf("%s: still there after close", name)
		}
	}
	h := open("empty")
	if goAAssetGetLength(h) != 0 || goAAssetGetBuffer(h) != 0 {
		t.Error("empty: not empty")
	}
	goAAssetClose(h)
}
