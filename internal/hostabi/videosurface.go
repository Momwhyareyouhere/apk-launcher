package hostabi

import (
	"fmt"
	"os"
	"sync"
	"unsafe"
)

// Where a decoder's pictures go: android.graphics.SurfaceTexture, which turns
// them into a GL_TEXTURE_EXTERNAL_OES texture of the game's.
//
// The game makes one from a texture name, wraps it in an android.view.Surface,
// and gives that as an ANativeWindow to the codec (AMediaCodec_configure). Every
// picture the codec renders is converted to RGBA and queued here, and
// onFrameAvailable is called; updateTexImage, on the game's render thread, loads
// the next one. An external texture cannot be filled directly: the picture goes
// into an ordinary texture, and an EGLImage makes the external one show it.

type picture struct {
	pix  []byte // RGBA
	w, h int
	pts  int64
}

type videoSurface struct {
	mu       sync.Mutex
	object   uintptr // the SurfaceTexture
	listener uintptr
	texture  uint32 // the game's external texture
	queue    []*picture
	free     []*picture
	pts      int64 // of the picture shown, microseconds

	scaler                uintptr // SwsContext
	scaleW, scaleH, scale int32   // what it was made for (scale: the pixel format)

	source     uint32 // our texture
	srcW, srcH int
	image      uintptr // EGLImage of it
	released   bool
}

const maxQueuedPictures = 4

// OnVideoFrame is called when a SurfaceTexture has a new picture, to tell its
// OnFrameAvailableListener.
var OnVideoFrame func(listener, surfaceTexture uintptr)

var videoSurfaces = struct {
	sync.Mutex
	byObject map[uintptr]*videoSurface // SurfaceTexture
	byWindow map[uintptr]*videoSurface // ANativeWindow
}{byObject: map[uintptr]*videoSurface{}, byWindow: map[uintptr]*videoSurface{}}

func useVideoSurfaces() {
	const class = "android/graphics/SurfaceTexture"
	on := func(name string, f func(s *videoSurface, a [3]uintptr) uintptr) {
		SetFakeMethodCallFunc(class, name, func(obj uintptr, _ string, a [3]uintptr) uintptr {
			return f(surfaceTexture(obj), a)
		})
	}
	on("setOnFrameAvailableListener", func(s *videoSurface, a [3]uintptr) uintptr {
		s.mu.Lock()
		s.listener = a[0]
		s.mu.Unlock()
		return 0
	})
	on("setDefaultBufferSize", func(*videoSurface, [3]uintptr) uintptr { return 0 })
	on("attachToGLContext", func(s *videoSurface, a [3]uintptr) uintptr {
		s.mu.Lock()
		s.texture = uint32(a[0])
		s.mu.Unlock()
		return 0
	})
	on("detachFromGLContext", func(*videoSurface, [3]uintptr) uintptr { return 0 })
	on("releaseTexImage", func(*videoSurface, [3]uintptr) uintptr { return 0 })
	on("updateTexImage", func(s *videoSurface, _ [3]uintptr) uintptr { s.update(); return 0 })
	on("getTimestamp", func(s *videoSurface, _ [3]uintptr) uintptr { return uintptr(s.pts * 1000) })
	on("getTransformMatrix", func(_ *videoSurface, a [3]uintptr) uintptr {
		// The picture's first row is its top; textures start at the bottom.
		WriteFloatArray(a[0], []float32{1, 0, 0, 0, 0, -1, 0, 0, 0, 0, 1, 0, 0, 1, 0, 1})
		return 0
	})
	on("release", func(s *videoSurface, _ [3]uintptr) uintptr { s.release(); return 0 })
	on("isReleased", func(s *videoSurface, _ [3]uintptr) uintptr {
		if s.released {
			return 1
		}
		return 0
	})
}

// surfaceTexture finds the surface behind a SurfaceTexture object, made with
// new SurfaceTexture(int texture) or, without a texture yet, (boolean).
func surfaceTexture(obj uintptr) *videoSurface {
	videoSurfaces.Lock()
	defer videoSurfaces.Unlock()
	s := videoSurfaces.byObject[obj]
	if s == nil {
		s = &videoSurface{object: obj, texture: uint32(ConstructorArgs(obj)[0])}
		videoSurfaces.byObject[obj] = s
	}
	return s
}

// bindVideoWindow connects a new ANativeWindow to the SurfaceTexture its
// Surface was made from, if it was.
func bindVideoWindow(window, surface uintptr) {
	of := ConstructorArgs(surface)[0]
	if of == 0 || ObjectClass(of) != "android/graphics/SurfaceTexture" {
		return
	}
	s := surfaceTexture(of)
	videoSurfaces.Lock()
	videoSurfaces.byWindow[window] = s
	videoSurfaces.Unlock()
}

func videoSurfaceOf(window uintptr) *videoSurface {
	videoSurfaces.Lock()
	defer videoSurfaces.Unlock()
	return videoSurfaces.byWindow[window]
}

// swsArgs is memory for the arrays sws_scale reads: not on a Go stack, which
// can move.
type swsArgs struct {
	dst       [4]uintptr
	dstStride [4]int32
}

var swsArgsPool = sync.Pool{New: func() any { return new(swsArgs) }}

// show converts a decoded frame and queues it. space and rng are the stream's
// AVColorSpace and AVColorRange.
func (s *videoSurface) show(frame uintptr, pts int64, space, rng int32) {
	w, h, format := ld32(frame+avFrameWidth), ld32(frame+avFrameHeight), ld32(frame+avFrameFormat)
	s.mu.Lock()
	if s.released || w <= 0 || h <= 0 {
		s.mu.Unlock()
		return
	}
	if s.scaler == 0 || w != s.scaleW || h != s.scaleH || format != s.scale {
		s.newScaler(w, h, format, space, rng)
	}
	if s.scaler == 0 {
		s.mu.Unlock()
		return
	}
	var p *picture
	if n := len(s.free); n > 0 {
		p, s.free = s.free[n-1], s.free[:n-1]
	} else if len(s.queue) >= maxQueuedPictures { // the game does not take them: drop the oldest
		p, s.queue = s.queue[0], append(s.queue[:0], s.queue[1:]...)
	} else {
		p = &picture{}
	}
	if size := int(w) * int(h) * 4; cap(p.pix) < size {
		p.pix = make([]byte, size)
	} else {
		p.pix = p.pix[:size]
	}
	p.w, p.h, p.pts = int(w), int(h), pts
	a := swsArgsPool.Get().(*swsArgs)
	a.dst[0], a.dstStride[0] = addrOf(&p.pix[0]), w*4
	ff("sws_scale", s.scaler, frame+avFrameData, frame+avFrameLinesize, 0, uintptr(h), addrOf(&a.dst[0]), addrOf(&a.dstStride[0]))
	swsArgsPool.Put(a)
	s.queue = append(s.queue, p)
	listener := s.listener
	s.mu.Unlock()
	if listener != 0 && OnVideoFrame != nil {
		OnVideoFrame(listener, s.object)
	}
}

func (s *videoSurface) newScaler(w, h, format, space, rng int32) {
	if s.scaler != 0 {
		ff("sws_freeContext", s.scaler)
	}
	s.scaleW, s.scaleH, s.scale = w, h, format
	s.scaler = ff("sws_alloc_context")
	rgba := int64(int32(ff("av_get_pix_fmt", CString("rgba"))))
	for name, v := range map[string]int64{"srcw": int64(w), "srch": int64(h), "src_format": int64(format),
		"dstw": int64(w), "dsth": int64(h), "dst_format": rgba, "sws_flags": 2 /* SWS_BILINEAR */} {
		ff("av_opt_set_int", s.scaler, CString(name), uintptr(v), 0)
	}
	if r := int32(ff("sws_init_context", s.scaler, 0, 0)); r < 0 {
		fmt.Fprintf(os.Stderr, "hostabi: video: cannot convert pictures of format %d (%d)\n", format, r)
		ff("sws_freeContext", s.scaler)
		s.scaler = 0
		return
	}
	// AVColorSpace: 1 is BT.709, 2 not said: HD video is BT.709 then.
	if space == 2 || space == 0 {
		space = 5 // BT.601
		if h >= 720 {
			space = 1
		}
	}
	full := uintptr(0)
	if rng == 2 { // AVCOL_RANGE_JPEG
		full = 1
	}
	table := ff("sws_getCoefficients", uintptr(space))
	ff("sws_setColorspaceDetails", s.scaler, table, full, table, 1, 0, 1<<16, 1<<16)
}

// --- the texture ------------------------------------------------------------

const (
	glTextureExternal = 0x8D65
	glUnpackBuffer    = 0x88EC
	eglGLTexture2D    = 0x30B1
)

// GL state that loading a texture depends on: what to ask for, what to set.
var glUnpackState = [4]uintptr{0x0CF5 /* ALIGNMENT */, 0x0CF2 /* ROW_LENGTH */, 0x0CF3 /* SKIP_ROWS */, 0x0CF4 /* SKIP_PIXELS */}

var glVideo struct {
	once sync.Once
	fn   map[string]uintptr
	cell [8]int32 // for glGetIntegerv and glGenTextures; the render thread's
}

func glv(name string, args ...uintptr) uintptr {
	var a [9]uintptr
	copy(a[:], args)
	return callHostC(glVideo.fn[name], &a)
}

func glVideoInit() {
	glVideo.fn = map[string]uintptr{}
	for _, n := range []string{"glGetIntegerv", "glGenTextures", "glDeleteTextures", "glBindTexture", "glTexImage2D",
		"glTexSubImage2D", "glTexParameteri", "glPixelStorei", "glBindBuffer", "glGetError"} {
		glVideo.fn[n] = hostDlsym(gfx.gles, n)
	}
	glVideo.fn["eglGetCurrentContext"] = hostDlsym(gfx.egl, "eglGetCurrentContext")
	for _, n := range []string{"eglCreateImageKHR", "eglDestroyImageKHR", "glEGLImageTargetTexture2DOES"} {
		glVideo.fn[n] = callHostC(eglGetProcAddressHost, &[9]uintptr{CString(n)})
	}
	for n, a := range glVideo.fn {
		if a == 0 {
			fmt.Fprintf(os.Stderr, "hostabi: video: the graphics driver has no %s: no pictures\n", n)
			glVideo.fn = nil
			return
		}
	}
}

func glGet(what uintptr) uintptr {
	glv("glGetIntegerv", what, addrOf(&glVideo.cell[0]))
	return uintptr(uint32(glVideo.cell[0]))
}

// update shows the next queued picture in the game's texture. The external
// texture stays bound, as on Android.
func (s *videoSurface) update() {
	glVideo.once.Do(glVideoInit)
	s.mu.Lock()
	defer s.mu.Unlock()
	if glVideo.fn == nil || s.released {
		return
	}
	if len(s.queue) == 0 {
		glv("glBindTexture", glTextureExternal, uintptr(s.texture))
		return
	}
	p := s.queue[0]
	s.queue = append(s.queue[:0], s.queue[1:]...)

	bound, buffer := glGet(0x8069 /* TEXTURE_BINDING_2D */), glGet(0x88EF /* PIXEL_UNPACK_BUFFER_BINDING */)
	var unpack [4]uintptr
	for i, name := range glUnpackState {
		unpack[i] = glGet(name)
		want := uintptr(0)
		if i == 0 {
			want = 4
		}
		glv("glPixelStorei", name, want)
	}
	glv("glBindBuffer", glUnpackBuffer, 0)
	if s.source == 0 {
		glv("glGenTextures", 1, addrOf(&glVideo.cell[0]))
		s.source = uint32(glVideo.cell[0])
	}
	glv("glBindTexture", glTexture2D, uintptr(s.source))
	if s.image == 0 || p.w != s.srcW || p.h != s.srcH {
		if s.image != 0 {
			glv("eglDestroyImageKHR", gfx.eglDisplay, s.image)
			// The old picture's memory belongs to the image: a new texture.
			glVideo.cell[0] = int32(s.source)
			glv("glDeleteTextures", 1, addrOf(&glVideo.cell[0]))
			glv("glGenTextures", 1, addrOf(&glVideo.cell[0]))
			s.source = uint32(glVideo.cell[0])
			glv("glBindTexture", glTexture2D, uintptr(s.source))
		}
		s.srcW, s.srcH = p.w, p.h
		glv("glTexParameteri", glTexture2D, 0x2801 /* MIN_FILTER */, 0x2601 /* LINEAR */)
		glv("glTexParameteri", glTexture2D, 0x2800 /* MAG_FILTER */, 0x2601)
		glv("glTexParameteri", glTexture2D, 0x2802 /* WRAP_S */, 0x812F /* CLAMP_TO_EDGE */)
		glv("glTexParameteri", glTexture2D, 0x2803 /* WRAP_T */, 0x812F)
		glv("glTexImage2D", glTexture2D, 0, 0x8058 /* RGBA8 */, uintptr(p.w), uintptr(p.h), 0, glRGBA, glUnsignedByte, addrOf(&p.pix[0]))
		s.image = glv("eglCreateImageKHR", gfx.eglDisplay, glv("eglGetCurrentContext"), eglGLTexture2D, uintptr(s.source), 0)
		mediaLog("texture %d shows pictures of %dx%d (image %#x, GL error %#x)", s.texture, p.w, p.h, s.image, glv("glGetError"))
	} else {
		glv("glTexSubImage2D", glTexture2D, 0, 0, 0, uintptr(p.w), uintptr(p.h), glRGBA, glUnsignedByte, addrOf(&p.pix[0]))
	}
	glv("glBindTexture", glTexture2D, bound)
	glv("glBindBuffer", glUnpackBuffer, buffer)
	for i, name := range glUnpackState {
		glv("glPixelStorei", name, unpack[i])
	}
	glv("glBindTexture", glTextureExternal, uintptr(s.texture))
	if s.image != 0 {
		glv("glEGLImageTargetTexture2DOES", glTextureExternal, s.image)
	}
	s.pts = p.pts
	s.free = append(s.free, p)
}

func (s *videoSurface) release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.released {
		return
	}
	s.released = true
	s.queue, s.free = nil, nil
	if s.scaler != 0 {
		ff("sws_freeContext", s.scaler)
		s.scaler = 0
	}
	// release may come from a thread without the game's GL context
	if glVideo.fn != nil && glv("eglGetCurrentContext") != 0 {
		if s.image != 0 {
			glv("eglDestroyImageKHR", gfx.eglDisplay, s.image)
		}
		if s.source != 0 {
			glVideo.cell[0] = int32(s.source)
			glv("glDeleteTextures", 1, addrOf(&glVideo.cell[0]))
		}
		s.image, s.source = 0, 0
	}
	videoSurfaces.Lock()
	delete(videoSurfaces.byObject, s.object)
	for w, v := range videoSurfaces.byWindow {
		if v == s {
			delete(videoSurfaces.byWindow, w)
		}
	}
	videoSurfaces.Unlock()
}

// WriteFloatArray fills a Java float[] from its start.
func WriteFloatArray(h uintptr, v []float32) {
	if len(v) > 0 {
		WriteByteArray(h, 0, unsafe.Slice((*byte)(unsafe.Pointer(&v[0])), len(v)*4))
	}
}
