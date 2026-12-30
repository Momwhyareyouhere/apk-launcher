package hostabi

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"unsafe"
)

// Drawing smaller than the window (RBXRT_RENDER_SCALE, 0.4 to 1). On a PC whose
// graphics chip is the limit, fewer pixels are more frames. The engine is told
// of a smaller screen with a lower density, so everything it places in dp stays
// where it was: dp are window pixels, whatever the scale. The compositor
// stretches the picture to the window (wp_viewporter), which costs next to
// nothing as it draws the window anyway.

const (
	minRenderScale = 0.4

	wpViewporterGetViewport   = 1
	wpViewportSetDestination  = 2
	wpViewporterInterfaceName = "wp_viewporter"
)

var renderScale = struct {
	scale          float64
	viewporterName uintptr // set by wlOnGlobal
}{scale: 1}

var (
	wpViewporterIface, wpViewportIface       wlInterface
	wpViewporterRequests, wpViewportRequests []wlMessage
	wpGetViewportTypes                       [2]uintptr
)

// RenderScale is the size the engine draws at, as a part of the window's: the
// screen density to report to it.
func RenderScale() float64 { return renderScale.scale }

// windowPixels is the window's size, where WindowSize is the engine's surface.
func windowPixels() (int, int) {
	if vulkan.enabled && winSize.w != 0 {
		return winSize.w, winSize.h
	}
	return gfx.width, gfx.height
}

// parseRenderScale reads RBXRT_RENDER_SCALE; 1 when it is unset or no number.
func parseRenderScale(s string) float64 {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) {
		return 1
	}
	return min(max(v, minRenderScale), 1)
}

// scaledSize is w by h at scale, in even numbers.
func scaledSize(w, h int, scale float64) (int, int) {
	if scale == 1 {
		return w, h
	}
	f := func(n int) int { return int(math.Round(float64(n)*scale/2)) * 2 }
	return f(w), f(h)
}

// newViewport makes the window's wp_viewport, or returns 0 if the compositor
// cannot stretch windows.
func newViewport() uintptr {
	if renderScale.viewporterName == 0 {
		return 0
	}
	wpGetViewportTypes = [2]uintptr{uintptr(unsafe.Pointer(&wpViewportIface)), wl.surfaceIface}
	wpViewporterRequests = []wlMessage{
		wlMsg("destroy", "", 0),
		wlMsg("get_viewport", "no", uintptr(unsafe.Pointer(&wpGetViewportTypes[0]))),
	}
	wpViewportRequests = []wlMessage{
		wlMsg("destroy", "", 0),
		wlMsg("set_source", "ffff", 0),
		wlMsg("set_destination", "ii", 0),
	}
	wlIface(&wpViewporterIface, wpViewporterInterfaceName, 1, wpViewporterRequests, nil)
	wlIface(&wpViewportIface, "wp_viewport", 1, wpViewportRequests, nil)
	mgr := wlMarshal(wl.registry, wlRegistryBind, uintptr(unsafe.Pointer(&wpViewporterIface)), 1,
		renderScale.viewporterName, CString(wpViewporterInterfaceName), 1, 0)
	if mgr == 0 {
		return 0
	}
	return wlMarshal(mgr, wpViewporterGetViewport, uintptr(unsafe.Pointer(&wpViewportIface)), 1, 0, wl.surface)
}

// applyRenderScale sets the engine's surface up at the wanted size. It is
// called once the engine is known to draw with Vulkan on a Wayland window.
func applyRenderScale() {
	scale := parseRenderScale(os.Getenv("RBXRT_RENDER_SCALE"))
	if scale == 1 {
		return
	}
	s := &winSize
	if s.viewport == 0 {
		fmt.Fprintf(os.Stderr, "rbxrt: graphics: the compositor cannot stretch windows (no wp_viewporter); drawing at full size\n")
		return
	}
	wlMarshal(s.viewport, wpViewportSetDestination, 0, 1, uintptr(s.w), uintptr(s.h))
	renderScale.scale = scale
	setEngineSize(scaledSize(s.w, s.h, scale))
}
