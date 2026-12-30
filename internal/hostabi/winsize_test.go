package hostabi

import (
	"testing"
	"unsafe"
)

func TestFitSize(t *testing.T) {
	for _, c := range [][6]int{
		{1280, 720, 1920, 1080, 1920, 1080},
		{1280, 720, 1920, 1200, 1920, 1080},
		{1280, 720, 2560, 1080, 1920, 1080},
		{1280, 720, 640, 1000, 640, 360},
	} {
		if w, h := fitSize(c[0], c[1], c[2], c[3]); w != c[4] || h != c[5] {
			t.Errorf("fitSize(%v) = %dx%d", c, w, h)
		}
	}
}

func TestEnginePoint(t *testing.T) {
	old, vk := [4]int{winSize.baseW, winSize.baseH, winSize.w, winSize.h}, vulkan.enabled
	defer func() {
		winSize.baseW, winSize.baseH, winSize.w, winSize.h = old[0], old[1], old[2], old[3]
		vulkan.enabled = vk
	}()
	winSize.baseW, winSize.baseH, winSize.w, winSize.h = 1280, 720, 1920, 1080
	vulkan.enabled = false
	if x, y := enginePoint(1920, 540); x != 1280 || y != 360 {
		t.Errorf("GL: %v,%v", x, y)
	}
	vulkan.enabled = true
	if x, y := enginePoint(1920, 540); x != 1920 || y != 540 {
		t.Errorf("Vulkan: %v,%v", x, y)
	}
}

func TestHasState(t *testing.T) {
	s := []uint32{4, 2}
	a := [3]uintptr{8, 8, uintptr(unsafe.Pointer(&s[0]))}
	p := uintptr(unsafe.Pointer(&a[0]))
	if !hasState(p, 2) || !hasState(p, 4) || hasState(p, 1) || hasState(0, 2) {
		t.Error("hasState")
	}
	a[0] = 4
	if hasState(p, 2) {
		t.Error("read past the end")
	}
}
