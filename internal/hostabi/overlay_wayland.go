package hostabi

import (
	"image"
	"os"
	"syscall"
	"unsafe"
)

// The overlay (overlay.go) when the engine draws with Vulkan: its frames go
// from the driver to the compositor, so the picture is a small surface of its
// own above the window (a wl_subsurface) and the compositor blends the two.

const (
	wlCompositorCreateRegion  = 1
	wlSurfaceSetInputRegion   = 5
	wlSubcompositorSubsurface = 1
	wlSubsurfaceSetPosition   = 1
	wlSubsurfaceSetDesync     = 5
	wlShmCreatePool           = 0
	wlShmPoolCreateBuffer     = 0
	wlShmPoolDestroy          = 1
	wlBufferDestroy           = 0
	wlShmFormatARGB8888       = 0
)

var wlOverlay struct {
	subcompositorName uintptr // set by wlOnGlobal

	tried, ok        bool
	surface, sub     uintptr
	poolIface        uintptr
	bufferIface      uintptr
	fnMarshalArray   uintptr
	shown            *image.RGBA
	x, y             int
	buffer, previous uintptr
}

// wlMarshalArray is wlMarshal for requests with more than four arguments.
func wlMarshalArray(proxy, opcode, iface, version uintptr, args ...uintptr) uintptr {
	return callHostC(wlOverlay.fnMarshalArray, &[9]uintptr{proxy, opcode, iface, version,
		wlMarshalFlagNone, uintptr(unsafe.Pointer(&args[0]))})
}

func wlOverlayInit() bool {
	o := &wlOverlay
	if o.tried {
		return o.ok
	}
	o.tried = true
	compIface := hostDlsym(wl.client, "wl_subcompositor_interface")
	subIface := hostDlsym(wl.client, "wl_subsurface_interface")
	regionIface := hostDlsym(wl.client, "wl_region_interface")
	o.poolIface = hostDlsym(wl.client, "wl_shm_pool_interface")
	o.bufferIface = hostDlsym(wl.client, "wl_buffer_interface")
	o.fnMarshalArray = hostDlsym(wl.client, "wl_proxy_marshal_array_flags")
	if o.subcompositorName == 0 || wl.shm == 0 || compIface == 0 || subIface == 0 || regionIface == 0 ||
		o.poolIface == 0 || o.bufferIface == 0 || o.fnMarshalArray == 0 {
		return false
	}
	comp := wlMarshal(wl.registry, wlRegistryBind, compIface, 1, o.subcompositorName, CString("wl_subcompositor"), 1, 0)
	o.surface = wlMarshal(wl.compositor, wlCompositorCreate, wl.surfaceIface, wlVersion(wl.compositor), 0)
	if comp == 0 || o.surface == 0 {
		return false
	}
	if o.sub = wlMarshal(comp, wlSubcompositorSubsurface, subIface, 1, 0, o.surface, wl.surface); o.sub == 0 {
		return false
	}
	wlMarshal(o.sub, wlSubsurfaceSetDesync, 0, 1)
	// Clicks go through it to the window.
	if region := wlMarshal(wl.compositor, wlCompositorCreateRegion, regionIface, wlVersion(wl.compositor), 0); region != 0 {
		wlMarshal(o.surface, wlSurfaceSetInputRegion, 0, wlVersion(o.surface), region)
	}
	o.ok = true
	return true
}

// wlOverlayFrame shows f's picture above the frame about to be presented; the
// position takes effect with that frame's commit.
func wlOverlayFrame(f OverlayFunc) {
	o := &wlOverlay
	img, x, y := f(gfx.width, gfx.height)
	if img != nil && img.Rect.Empty() {
		img = nil
	}
	if img == o.shown && (img == nil || x == o.x && y == o.y) {
		return
	}
	if !wlOverlayInit() {
		return
	}
	ver := wlVersion(o.surface)
	if img == nil {
		wlMarshal(o.surface, wlSurfaceAttach, 0, ver, 0, 0, 0)
		wlMarshal(o.surface, wlSurfaceCommit, 0, ver)
		o.shown = nil
		return
	}
	if img != o.shown {
		buf := wlShmBuffer(img)
		if buf == 0 {
			return
		}
		wlMarshal(o.surface, wlSurfaceAttach, 0, ver, buf, 0, 0)
		wlMarshal(o.surface, wlSurfaceDamage, 0, ver, 0, 0, uintptr(img.Rect.Dx()), uintptr(img.Rect.Dy()))
		// The compositor may still read the last one; the one before is free.
		if o.previous != 0 {
			callHostC(wl.fnMarshalFlags, &[9]uintptr{o.previous, wlBufferDestroy, 0, 1, wlMarshalFlagDestroy})
		}
		o.previous, o.buffer = o.buffer, buf
	}
	wlMarshal(o.sub, wlSubsurfaceSetPosition, 0, 1, uintptr(x), uintptr(y))
	wlMarshal(o.surface, wlSurfaceCommit, 0, ver)
	o.shown, o.x, o.y = img, x, y
}

// wlShmBuffer copies a picture (premultiplied RGBA) into a new wl_buffer.
func wlShmBuffer(img *image.RGBA) uintptr {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	size := w * h * 4
	name := []byte("rbxrt-overlay\x00")
	fd, _, e := syscall.RawSyscall(319 /* memfd_create */, uintptr(unsafe.Pointer(&name[0])), 1 /* CLOEXEC */, 0)
	if e != 0 {
		return 0
	}
	file := os.NewFile(fd, "overlay")
	defer file.Close()
	pix := make([]byte, size)
	for y := 0; y < h; y++ {
		src := img.Pix[y*img.Stride : y*img.Stride+w*4]
		dst := pix[y*w*4:]
		for i := 0; i < len(src); i += 4 { // ARGB8888 is B, G, R, A in memory
			dst[i], dst[i+1], dst[i+2], dst[i+3] = src[i+2], src[i+1], src[i], src[i+3]
		}
	}
	if _, err := file.Write(pix); err != nil {
		return 0
	}
	pool := wlMarshal(wl.shm, wlShmCreatePool, wlOverlay.poolIface, 1, 0, fd, uintptr(size))
	if pool == 0 {
		return 0
	}
	buf := wlMarshalArray(pool, wlShmPoolCreateBuffer, wlOverlay.bufferIface, 1,
		0, 0, uintptr(w), uintptr(h), uintptr(w*4), wlShmFormatARGB8888)
	callHostC(wl.fnMarshalFlags, &[9]uintptr{pool, wlShmPoolDestroy, 0, 1, wlMarshalFlagDestroy})
	return buf
}
