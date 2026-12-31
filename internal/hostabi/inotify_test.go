package hostabi

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"unsafe"
)

func TestInotify(t *testing.T) {
	file := filepath.Join(t.TempDir(), "messages")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fd := goInotifyInit1(syscall.IN_NONBLOCK | syscall.IN_CLOEXEC)
	if fd < 0 {
		t.Fatal("inotify_init1 failed")
	}
	defer syscall.Close(fd)
	path := append([]byte(file), 0)
	wd := goInotifyAddWatch(uintptr(fd), uintptr(unsafe.Pointer(&path[0])), syscall.IN_CLOSE_WRITE)
	if wd < 0 {
		t.Fatal("inotify_add_watch failed")
	}
	os.WriteFile(file, []byte("x"), 0o600)
	buf := make([]byte, 256)
	if n, err := syscall.Read(fd, buf); err != nil || n < syscall.SizeofInotifyEvent {
		t.Errorf("no event for the change: %d bytes, %v", n, err)
	}
	if goInotifyRmWatch(uintptr(fd), uintptr(wd)) != 0 {
		t.Error("inotify_rm_watch failed")
	}
}
