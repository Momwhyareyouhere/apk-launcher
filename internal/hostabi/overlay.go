package hostabi

import (
	"image"
	"image/draw"
	"sync/atomic"
	"unsafe"
)

// Drawing over the engine's finished frame, for what Android would show in a
// view above the game (the text box being edited). The area under the picture
// is read back, blended on the CPU and copied in again, so that no shader or
// blending state of the engine's context is touched.

const (
	glDrawFramebuffer     = 0x8CA9
	glDrawFramebufferBind = 0x8CA6
	glTexture2D           = 0x0DE1
	glTextureBinding2D    = 0x8069
	glColorAttachment0    = 0x8CE0
	glScissorTest         = 0x0C11
	glColorBufferBit      = 0x4000
	glNearest             = 0x2600
	glPixelPackBuffer     = 0x88EB
	glPixelPackBufBind    = 0x88ED
	glPixelUnpackBuffer   = 0x88EC
	glPixelUnpackBufBind  = 0x88EF
)

// Pixel transfer settings that must be at their defaults here: name, default.
var glPixelStore = [][2]uintptr{
	{0x0D05, 4}, {0x0D02, 0}, {0x0D03, 0}, {0x0D04, 0}, // PACK alignment, row length, skip rows, skip pixels
	{0x0CF5, 4}, {0x0CF2, 0}, {0x0CF3, 0}, {0x0CF4, 0}, // UNPACK, the same
}

// OverlayFunc gives the picture to draw over the frame for a surface of w by h
// pixels, and where its top left corner goes; nil for none.
type OverlayFunc func(w, h int) (img *image.RGBA, x, y int)

// overlayFunc is what SetOverlay got, for the Vulkan path (overlay_wayland.go).
var overlayFunc atomic.Pointer[OverlayFunc]

// SetOverlay draws f's picture over every frame. f runs on the render thread.
func SetOverlay(f OverlayFunc) {
	overlayFunc.Store(&f)
	var gl struct {
		getInt, bindFB, read, genTex, bindTex, texImage, genFB, attach, blit,
		enable, disable, isEnabled, bindBuf, store, delTex, delFB uintptr
	}
	loaded, ok := false, false
	SetOverlayHook(func() {
		w, h := overlaySize()
		if w <= 0 || h <= 0 {
			return
		}
		img, x, y := f(w, h)
		if img == nil {
			return
		}
		if !loaded {
			loaded, ok = true, true
			for name, p := range map[string]*uintptr{
				"glGetIntegerv": &gl.getInt, "glBindFramebuffer": &gl.bindFB, "glReadPixels": &gl.read,
				"glGenTextures": &gl.genTex, "glBindTexture": &gl.bindTex, "glTexImage2D": &gl.texImage,
				"glGenFramebuffers": &gl.genFB, "glFramebufferTexture2D": &gl.attach,
				"glBlitFramebuffer": &gl.blit, "glEnable": &gl.enable, "glDisable": &gl.disable,
				"glIsEnabled": &gl.isEnabled, "glBindBuffer": &gl.bindBuf, "glPixelStorei": &gl.store,
				"glDeleteTextures": &gl.delTex, "glDeleteFramebuffers": &gl.delFB,
			} {
				if *p = HostGLProc(name); *p == 0 {
					ok = false
				}
			}
		}
		area := image.Rect(x, y, x+img.Rect.Dx(), y+img.Rect.Dy()).Intersect(image.Rect(0, 0, w, h))
		if !ok || area.Empty() {
			return
		}
		get := func(name uintptr) uintptr {
			var v [4]int32
			CallHostC(gl.getInt, name, uintptr(unsafe.Pointer(&v[0])))
			return uintptr(uint32(v[0]))
		}
		// Save what is changed below, and put it back at the end.
		readFB, drawFB, tex := get(glReadFramebufferBind), get(glDrawFramebufferBind), get(glTextureBinding2D)
		packBuf, unpackBuf := get(glPixelPackBufBind), get(glPixelUnpackBufBind)
		scissor := CallHostC(gl.isEnabled, glScissorTest)&0xff != 0
		var stored [8]uintptr
		for i, p := range glPixelStore {
			stored[i] = get(p[0])
			CallHostC(gl.store, p[0], p[1])
		}
		CallHostC(gl.bindBuf, glPixelPackBuffer, 0)
		CallHostC(gl.bindBuf, glPixelUnpackBuffer, 0)
		CallHostC(gl.disable, glScissorTest)

		aw, ah := area.Dx(), area.Dy()
		glY := h - area.Max.Y // GL counts rows from the bottom
		buf := make([]byte, aw*ah*4)
		CallHostC(gl.bindFB, glReadFramebuffer, 0)
		CallHostC(gl.read, uintptr(area.Min.X), uintptr(glY), uintptr(aw), uintptr(ah),
			glRGBA, glUnsignedByte, uintptr(unsafe.Pointer(&buf[0])))
		under := &image.RGBA{Pix: buf, Stride: aw * 4, Rect: image.Rect(0, 0, aw, ah)}
		flipRows(under)
		for i := 3; i < len(buf); i += 4 {
			buf[i] = 255
		}
		draw.Draw(under, under.Rect, img, img.Rect.Min.Add(area.Min.Sub(image.Pt(x, y))), draw.Over)
		flipRows(under)

		var newTex, newFB uint32
		CallHostC(gl.genTex, 1, uintptr(unsafe.Pointer(&newTex)))
		CallHostC(gl.bindTex, glTexture2D, uintptr(newTex))
		CallHostC(gl.texImage, glTexture2D, 0, 0x8058 /* RGBA8 */, uintptr(aw), uintptr(ah), 0,
			glRGBA, glUnsignedByte, uintptr(unsafe.Pointer(&buf[0])))
		CallHostC(gl.genFB, 1, uintptr(unsafe.Pointer(&newFB)))
		CallHostC(gl.bindFB, glReadFramebuffer, uintptr(newFB))
		CallHostC(gl.attach, glReadFramebuffer, glColorAttachment0, glTexture2D, uintptr(newTex), 0)
		CallHostC(gl.bindFB, glDrawFramebuffer, 0)
		blitFrame(gl.blit, aw, ah, area.Min.X, glY)

		CallHostC(gl.bindFB, glReadFramebuffer, readFB)
		CallHostC(gl.bindFB, glDrawFramebuffer, drawFB)
		CallHostC(gl.bindTex, glTexture2D, tex)
		CallHostC(gl.delFB, 1, uintptr(unsafe.Pointer(&newFB)))
		CallHostC(gl.delTex, 1, uintptr(unsafe.Pointer(&newTex)))
		CallHostC(gl.bindBuf, glPixelPackBuffer, packBuf)
		CallHostC(gl.bindBuf, glPixelUnpackBuffer, unpackBuf)
		for i, p := range glPixelStore {
			CallHostC(gl.store, p[0], stored[i])
		}
		if scissor {
			CallHostC(gl.enable, glScissorTest)
		}
	})
}

func flipRows(m *image.RGBA) {
	h := m.Rect.Dy()
	tmp := make([]byte, m.Stride)
	for y := 0; y < h/2; y++ {
		a, b := m.Pix[y*m.Stride:(y+1)*m.Stride], m.Pix[(h-1-y)*m.Stride:(h-y)*m.Stride]
		copy(tmp, a)
		copy(a, b)
		copy(b, tmp)
	}
}

// overlaySize is the size of the window's surface.
func overlaySize() (int, int) { return gfx.width, gfx.height }

// blitFrame copies the read framebuffer's w by h pixels to (x, y) of the draw
// framebuffer. glBlitFramebuffer has ten arguments, one more than callHostC
// passes; the render thread is always inside guest code here (depth > 0).
func blitFrame(fn uintptr, w, h, x, y int) {
	if getGuestStack(getg()).depth == 0 {
		return
	}
	callCDirect10(fn, &[10]uintptr{0, 0, uintptr(w), uintptr(h),
		uintptr(x), uintptr(y), uintptr(x + w), uintptr(y + h), glColorBufferBit, glNearest})
}
