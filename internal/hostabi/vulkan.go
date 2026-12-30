package hostabi

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"
)

// Vulkan for the engine's own renderer. The engine loads libvulkan.so at run
// time and finds everything through vkGetInstanceProcAddr. It gets the PC's
// Vulkan loader, so its calls go to the driver directly; only what concerns
// the window differs between Android and the desktop and is translated here:
//
//   - VK_KHR_android_surface stands for VK_KHR_wayland_surface, and
//     vkCreateAndroidSurfaceKHR makes a surface for the runtime's window;
//   - a Wayland surface has no size of its own (currentExtent is all ones),
//     where Android reports the window's size;
//   - vkQueuePresentKHR is where a frame ends, as eglSwapBuffers is for GL.
//
// The window must be a Wayland one: on X11 the engine is told there is no
// Vulkan and uses OpenGL ES. RBXRT_RENDERER=gl does the same anywhere.

const (
	vkStructWaylandSurface = 1000006000 // VK_STRUCTURE_TYPE_WAYLAND_SURFACE_CREATE_INFO_KHR
	vkExtPropSize          = 260        // VkExtensionProperties: name[256], version
	vkErrorInitFailed      = -3
	vkSuboptimal           = 1000001003

	extAndroidSurface = "VK_KHR_android_surface"
	extWaylandSurface = "VK_KHR_wayland_surface"
)

var vulkan struct {
	enabled bool
	lib     uintptr
	gipa    uintptr // the host's vkGetInstanceProcAddr
	gdpa    uintptr // ... and vkGetDeviceProcAddr
	inst    uintptr
	thunks  map[string]uintptr
	present uintptr

	createSwapchain uintptr
	procs           sync.Map // instance functions looked up by the wrappers
}

// UseVulkan lets the engine load libvulkan.so. Call it after InitGraphics and
// before the engine is loaded, for x86-64 engines only.
func UseVulkan() {
	if gfx.platform != "wayland" || strings.EqualFold(os.Getenv("RBXRT_RENDERER"), "gl") {
		return
	}
	if os.Getenv("RBXRT_SHOT") != "" {
		return // screenshots (shot.go) are read back through GL
	}
	v := &vulkan
	if v.lib = hostDlopen("libvulkan.so.1", rtldNow); v.lib == 0 {
		return
	}
	if v.gipa = hostDlsym(v.lib, "vkGetInstanceProcAddr"); v.gipa == 0 {
		return
	}
	v.thunks = map[string]uintptr{}
	for name, fn := range map[string]any{
		"vkGetInstanceProcAddr":                      goVkGetInstanceProcAddr,
		"vkGetDeviceProcAddr":                        goVkGetDeviceProcAddr,
		"vkEnumerateInstanceExtensionProperties":     goVkEnumerateInstanceExtensions,
		"vkCreateInstance":                           goVkCreateInstance,
		"vkCreateAndroidSurfaceKHR":                  goVkCreateAndroidSurface,
		"vkGetPhysicalDeviceSurfaceCapabilitiesKHR":  goVkGetSurfaceCapabilities,
		"vkGetPhysicalDeviceSurfaceCapabilities2KHR": goVkGetSurfaceCapabilities2,
		"vkGetPhysicalDeviceSurfacePresentModesKHR":  goVkGetPresentModes,
		"vkQueuePresentKHR":                          goVkQueuePresent,
		"vkCreateSwapchainKHR":                       goVkCreateSwapchain,
	} {
		v.thunks[name] = mkThunk(funcAddr(fn))
	}
	arenaMakeExec()
	v.enabled = true
	virtualLibs = append(virtualLibs, "libvulkan.so")
	applyRenderScale()
}

// vulkanSymbol answers dlsym on libvulkan.so.
func vulkanSymbol(name string) (uintptr, bool) {
	if !vulkan.enabled || !strings.HasPrefix(name, "vk") {
		return 0, false
	}
	if a := vulkan.thunks[name]; a != 0 {
		return a, true
	}
	a := hostDlsym(vulkan.lib, name)
	return a, a != 0
}

func vkInstanceProc(name string) uintptr {
	if a, ok := vulkan.procs.Load(name); ok {
		return a.(uintptr)
	}
	a := callHostC(vulkan.gipa, &[9]uintptr{vulkan.inst, CString(name)})
	vulkan.procs.Store(name, a)
	return a
}

// goVkGetPresentModes leaves out VK_PRESENT_MODE_IMMEDIATE_KHR (0), which
// Android drivers rarely offer and the engine would take: its frames then
// follow the engine's own timer instead of the display and reach the screen
// unevenly. RBXRT_PRESENT_MODE=immediate keeps it.
//
//go:noinline
func goVkGetPresentModes(phys, surface, count, modes uintptr) uintptr {
	const max = 16
	var all [max]uint32
	n := uint32(max)
	r := callHostC(vkInstanceProc("vkGetPhysicalDeviceSurfacePresentModesKHR"),
		&[9]uintptr{phys, surface, uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&all[0]))})
	if int32(r) < 0 {
		return r
	}
	var keep []uint32
	want := strings.ToLower(os.Getenv("RBXRT_PRESENT_MODE"))
	for _, m := range all[:n] {
		if m == 0 && want != "immediate" || m == 1 && want == "fifo" {
			continue
		}
		keep = append(keep, m)
	}
	out := (*uint32)(unsafe.Pointer(count))
	if modes == 0 {
		*out = uint32(len(keep))
		return 0
	}
	r = 0
	if int(*out) < len(keep) {
		keep, r = keep[:*out], 5 // VK_INCOMPLETE
	}
	for i, m := range keep {
		*(*uint32)(unsafe.Pointer(modes + uintptr(i)*4)) = m
	}
	*out = uint32(len(keep))
	return r
}

//go:noinline
func goVkGetInstanceProcAddr(inst, name uintptr) uintptr {
	n := cstr(name)
	if debugGFX {
		writeStderrRaw("rbxrt: vulkan: instance proc " + n + "\n")
	}
	if a := vulkan.thunks[n]; a != 0 {
		return a
	}
	return callHostC(vulkan.gipa, &[9]uintptr{inst, name})
}

//go:noinline
func goVkGetDeviceProcAddr(dev, name uintptr) uintptr {
	if vulkan.gdpa == 0 {
		vulkan.gdpa = vkInstanceProc("vkGetDeviceProcAddr")
	}
	a := callHostC(vulkan.gdpa, &[9]uintptr{dev, name})
	if cstr(name) == "vkQueuePresentKHR" && a != 0 {
		vulkan.present = a
		return vulkan.thunks["vkQueuePresentKHR"]
	}
	if cstr(name) == "vkCreateSwapchainKHR" && a != 0 {
		vulkan.createSwapchain = a
		return vulkan.thunks["vkCreateSwapchainKHR"]
	}
	return a
}

//go:noinline
func goVkEnumerateInstanceExtensions(layer, count, props uintptr) uintptr {
	r := callHostC(hostDlsym(vulkan.lib, "vkEnumerateInstanceExtensionProperties"), &[9]uintptr{layer, count, props})
	if props != 0 {
		for i := uintptr(0); i < uintptr(*(*uint32)(unsafe.Pointer(count))); i++ {
			if p := props + i*vkExtPropSize; cstr(p) == extWaylandSurface {
				putStrZ(p, extAndroidSurface)
			}
		}
	}
	return r
}

//go:noinline
func goVkCreateInstance(info, alloc, out uintptr) uintptr {
	// VkInstanceCreateInfo: enabledExtensionCount at 48, the names at 56.
	ci := *(*[8]uintptr)(unsafe.Pointer(info))
	n := uintptr(uint32(ci[6]))
	names := make([]uintptr, n+1)
	for i := uintptr(0); i < n; i++ {
		names[i] = *(*uintptr)(unsafe.Pointer(ci[7] + i*8))
		if cstr(names[i]) == extAndroidSurface {
			names[i] = CString(extWaylandSurface)
		}
	}
	ci[7] = uintptr(unsafe.Pointer(&names[0]))
	r := callHostC(hostDlsym(vulkan.lib, "vkCreateInstance"), &[9]uintptr{uintptr(unsafe.Pointer(&ci[0])), alloc, out})
	if int32(r) == 0 {
		vulkan.inst = *(*uintptr)(unsafe.Pointer(out))
	}
	if debugGFX {
		writeStderrRaw(fmt.Sprintf("rbxrt: vulkan: vkCreateInstance -> %d\n", int32(r)))
	}
	return r
}

//go:noinline
func goVkCreateAndroidSurface(inst, info, alloc, out uintptr) uintptr {
	fn := vkInstanceProc("vkCreateWaylandSurfaceKHR")
	if fn == 0 {
		r := int32(vkErrorInitFailed)
		return uintptr(uint32(r))
	}
	// VkWaylandSurfaceCreateInfoKHR: sType, pNext, flags, display, surface
	ci := [5]uintptr{vkStructWaylandSurface, 0, 0, wl.display, wl.surface}
	return callHostC(fn, &[9]uintptr{inst, uintptr(unsafe.Pointer(&ci[0])), alloc, out})
}

// vkFixExtent gives a VkSurfaceCapabilitiesKHR the window's size.
func vkFixExtent(caps uintptr) {
	w := (*uint32)(unsafe.Pointer(caps + 8))
	h := (*uint32)(unsafe.Pointer(caps + 12))
	if *w == ^uint32(0) {
		*w, *h = uint32(gfx.width), uint32(gfx.height)
	}
}

//go:noinline
func goVkGetSurfaceCapabilities(phys, surface, caps uintptr) uintptr {
	r := callHostC(vkInstanceProc("vkGetPhysicalDeviceSurfaceCapabilitiesKHR"), &[9]uintptr{phys, surface, caps})
	if int32(r) == 0 {
		vkFixExtent(caps)
	}
	return r
}

//go:noinline
func goVkGetSurfaceCapabilities2(phys, info, caps uintptr) uintptr {
	r := callHostC(vkInstanceProc("vkGetPhysicalDeviceSurfaceCapabilities2KHR"), &[9]uintptr{phys, info, caps})
	if int32(r) == 0 {
		vkFixExtent(caps + 16) // after sType and pNext
	}
	return r
}

//go:noinline
func goVkQueuePresent(queue, info uintptr) uintptr {
	if debugFPS {
		countFrame()
	}
	atomic.AddInt64(&eglSwapCount, 1)
	pumpWindow()
	if f := overlayFunc.Load(); f != nil {
		wlOverlayFrame(*f)
	}
	r := callHostC(vulkan.present, &[9]uintptr{queue, info})
	if int32(r) == 0 && winSize.swapchainStale.Load() {
		return vkSuboptimal // as Android answers after the screen has turned
	}
	return r
}

//go:noinline
func goVkCreateSwapchain(dev, info, alloc, out uintptr) uintptr {
	// VkSwapchainCreateInfoKHR: imageExtent at 44.
	w, h := *(*uint32)(unsafe.Pointer(info + 44)), *(*uint32)(unsafe.Pointer(info + 48))
	if debugGFX {
		writeStderrRaw(fmt.Sprintf("rbxrt: vulkan: swapchain %dx%d\n", w, h))
	}
	if int(w) == gfx.width && int(h) == gfx.height {
		winSize.swapchainStale.Store(false)
	}
	return callHostC(vulkan.createSwapchain, &[9]uintptr{dev, info, alloc, out})
}
