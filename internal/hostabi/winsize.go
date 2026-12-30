package hostabi

import (
	"fmt"
	"os"
	"sync/atomic"
	"time"
	"unsafe"
)

// The window's size on Wayland: fullscreen (F11, Alt+Enter or the desktop's own
// way), maximizing and dragging the border. The compositor suggests a size; the
// picture is stretched to it at once (wp_viewporter), and with Vulkan the engine
// is then told the new size (EngineResize), so that it draws every pixel. With
// OpenGL ES the engine keeps its size and the picture only grows, in shape.

const (
	xdgToplevelSetFullscreen   = 11
	xdgToplevelUnsetFullscreen = 12
	xdgStateFullscreen         = 2

	evdevEnter, evdevKPEnter, evdevF11 = 28, 96, 87

	minWindowW, minWindowH = 480, 270

	// A border being dragged gives a new size every frame; the engine gets the
	// one it stays at.
	resizeSettle = 200 * time.Millisecond
)

var winSize struct {
	viewport       uintptr
	baseW, baseH   int // the size it opened with
	w, h           int // the picture's size on the screen
	wantW, wantH   int // from xdg_toplevel.configure
	fullscreen     atomic.Bool
	changed        atomic.Int64 // UnixNano of the last change, 0 when the engine has it
	swapchainStale atomic.Bool  // the engine's swapchain has another size than its surface
}

// waylandSizeInit makes the window's viewport. Without wp_viewporter the window
// keeps the size it opened with.
func waylandSizeInit(w, h int) {
	s := &winSize
	s.baseW, s.baseH, s.w, s.h = w, h, w, h
	s.viewport = newViewport()
}

// fitSize is the largest w:h picture inside boxW by boxH.
func fitSize(w, h, boxW, boxH int) (int, int) {
	if boxW*h > boxH*w {
		return max(boxH*w/h, 1), boxH
	}
	return boxW, max(boxW*h/w, 1)
}

// waylandApplySize takes on the size the compositor last suggested; none (0)
// means the window's own. Callers hold pumpMu.
func waylandApplySize() {
	s := &winSize
	if s.viewport == 0 {
		return
	}
	w, h := s.wantW, s.wantH
	if w <= 0 || h <= 0 {
		w, h = s.baseW, s.baseH
	}
	if vulkan.enabled {
		w, h = max(w, minWindowW), max(h, minWindowH)
	} else {
		w, h = fitSize(s.baseW, s.baseH, w, h)
	}
	if w == s.w && h == s.h {
		return
	}
	s.w, s.h = w, h
	wlMarshal(s.viewport, wpViewportSetDestination, 0, 1, uintptr(w), uintptr(h))
	s.changed.Store(time.Now().UnixNano())
}

// EngineResize returns the new size of the engine's surface once after the
// window has changed; the caller tells the engine.
func EngineResize() (w, h int, ok bool) {
	s := &winSize
	t := s.changed.Load()
	if t == 0 || !vulkan.enabled || time.Since(time.Unix(0, t)) < resizeSettle {
		return 0, 0, false
	}
	pumpMu.Lock()
	defer pumpMu.Unlock()
	s.changed.Store(0)
	w, h = scaledSize(s.w, s.h, renderScale.scale)
	if w == gfx.width && h == gfx.height {
		return 0, 0, false
	}
	setEngineSize(w, h)
	s.swapchainStale.Store(true)
	if debugGFX {
		fmt.Fprintf(os.Stderr, "rbxrt: gfx: window %dx%d, the engine draws %dx%d\n", s.w, s.h, w, h)
	}
	return w, h, true
}

// setEngineSize changes the size every way of asking for it answers.
func setEngineSize(w, h int) {
	gfx.mu.Lock()
	gfx.width, gfx.height = w, h
	for _, win := range gfx.windows {
		win.w, win.h = w, h
	}
	gfx.mu.Unlock()
	// If the engine falls back to GL after all, its surface has the same size.
	if fn := hostDlsym(wl.eglLib, "wl_egl_window_resize"); fn != 0 {
		callHostC(fn, &[9]uintptr{wl.eglWin, uintptr(w), uintptr(h), 0, 0})
	}
}

// enginePoint is a point of the window where an engine that kept its size
// (OpenGL ES) has it. With Vulkan positions stay window pixels.
func enginePoint(x, y float32) (float32, float32) {
	s := &winSize
	if vulkan.enabled || s.w == s.baseW || s.w == 0 {
		return x, y
	}
	return x * float32(s.baseW) / float32(s.w), y * float32(s.baseH) / float32(s.h)
}

// windowKey handles the keys that belong to the window and not to the app: F11
// and Alt+Enter switch fullscreen. It reports whether the key was one.
func windowKey(evdev int, down bool, meta int) bool {
	enter := evdev == evdevEnter || evdev == evdevKPEnter
	if gfx.platform != "wayland" || winSize.viewport == 0 ||
		evdev != evdevF11 && !(enter && meta&metaAltLeft != 0) {
		return false
	}
	if down {
		op := uintptr(xdgToplevelSetFullscreen)
		if winSize.fullscreen.Load() {
			op = xdgToplevelUnsetFullscreen
		}
		wlMarshal(wl.toplevel, op, 0, waylandXdgWmBaseVersion, 0) // 0: the screen it is on
		callHostC(wl.fnFlush, &[9]uintptr{wl.display})
	}
	return true
}

// hasState reports whether a configure event's states (a wl_array) hold state.
func hasState(states uintptr, state uint32) bool {
	if states == 0 {
		return false
	}
	a := (*struct{ size, alloc, data uintptr })(unsafe.Pointer(states))
	for i := uintptr(0); i+4 <= a.size; i += 4 {
		if *(*uint32)(unsafe.Pointer(a.data + i)) == state {
			return true
		}
	}
	return false
}
