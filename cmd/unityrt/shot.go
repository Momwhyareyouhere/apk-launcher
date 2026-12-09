package main

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unsafe"

	"apk-launcher/internal/hostabi"
)

// Screenshots for testing without looking at the window:
// UNITYRT_SHOT=100,600 saves frames 100 and 600 as shot-<n>.png in
// UNITYRT_SHOT_DIR (default: the current folder). The frame is read from the
// back buffer just before it is shown.

const (
	glViewport            = 0x0BA2
	glReadFramebuffer     = 0x8CA8
	glReadFramebufferBind = 0x8CAA
	glRGBA                = 0x1908
	glUnsignedByte        = 0x1401
)

func seedShots() {
	spec := os.Getenv("UNITYRT_SHOT")
	if spec == "" {
		return
	}
	want := map[int64]bool{}
	for _, f := range strings.Split(spec, ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(f)); err == nil {
			want[int64(n)] = true
		}
	}
	dir := os.Getenv("UNITYRT_SHOT_DIR")
	if dir == "" {
		dir, _ = os.Getwd()
	}
	hostabi.SetSwapHook(func(frame int64) {
		if want[frame] {
			if err := saveShot(filepath.Join(dir, fmt.Sprintf("shot-%d.png", frame))); err != nil {
				fmt.Fprintf(os.Stderr, "unityrt: screenshot %d: %v\n", frame, err)
			}
		}
	})
}

func saveShot(path string) error {
	getInt := hostabi.HostGLProc("glGetIntegerv")
	bind := hostabi.HostGLProc("glBindFramebuffer")
	read := hostabi.HostGLProc("glReadPixels")
	if getInt == 0 || bind == 0 || read == 0 {
		return fmt.Errorf("no GL functions")
	}
	var vp [4]int32
	hostabi.CallHostC(getInt, glViewport, uintptr(unsafe.Pointer(&vp[0])))
	var oldFB int32
	hostabi.CallHostC(getInt, glReadFramebufferBind, uintptr(unsafe.Pointer(&oldFB)))
	w, h := int(vp[2]), int(vp[3])
	if w <= 0 || h <= 0 || w > 8192 || h > 8192 {
		return fmt.Errorf("odd viewport %v", vp)
	}
	hostabi.CallHostC(bind, glReadFramebuffer, 0)
	buf := make([]byte, w*h*4)
	hostabi.CallHostC(read, 0, 0, uintptr(w), uintptr(h), glRGBA, glUnsignedByte, uintptr(unsafe.Pointer(&buf[0])))
	hostabi.CallHostC(bind, glReadFramebuffer, uintptr(oldFB))
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ { // GL rows go bottom-up
		copy(img.Pix[y*w*4:(y+1)*w*4], buf[(h-1-y)*w*4:(h-y)*w*4])
	}
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 255
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	fmt.Fprintf(os.Stderr, "unityrt: saved %s (%dx%d)\n", path, w, h)
	return png.Encode(f, img)
}
