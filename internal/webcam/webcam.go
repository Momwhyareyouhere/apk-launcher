// Package webcam reads pictures from the PC's cameras through Video4Linux.
//
// It asks for YUYV, which practically every webcam offers at 640x480, so no
// video decoder is needed. A camera is open, and its light on, only between
// Open and Close.
package webcam

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

// Size is a picture size a camera offers.
type Size struct{ W, H int }

// Device is a camera that can be opened.
type Device struct {
	Path  string
	Name  string
	Sizes []Size // largest first, never empty
}

const (
	vidiocQueryCap   = 0x80685600
	vidiocEnumFmt    = 0xc0405602
	vidiocSFmt       = 0xc0d05605
	vidiocReqBufs    = 0xc0145608
	vidiocQueryBuf   = 0xc0585609
	vidiocQBuf       = 0xc058560f
	vidiocDQBuf      = 0xc0585611
	vidiocStreamOn   = 0x40045612
	vidiocStreamOff  = 0x40045613
	vidiocSParm      = 0xc0cc5616
	vidiocEnumSizes  = 0xc02c564a
	capVideoCapture  = 0x1
	capStreaming     = 0x04000000
	capDeviceCaps    = 0x80000000
	bufVideoCapture  = 1
	memoryMmap       = 1
	bufFlagError     = 0x40
	frameSizeDiscret = 1
	pixYUYV          = 'Y' | 'U'<<8 | 'Y'<<16 | 'V'<<24

	numBuffers = 3
)

func ioctl(fd int, req uintptr, p unsafe.Pointer) error {
	for {
		_, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), req, uintptr(p))
		if e == syscall.EINTR {
			continue
		}
		if e != 0 {
			return e
		}
		return nil
	}
}

func text(b []byte) string {
	s, _, _ := strings.Cut(string(b), "\x00")
	return s
}

// List finds the cameras. Asking them does not turn them on.
func List() []Device {
	paths, _ := filepath.Glob("/dev/video[0-9]*")
	number := func(p string) int {
		n, _ := strconv.Atoi(strings.TrimPrefix(p, "/dev/video"))
		return n
	}
	sort.Slice(paths, func(i, j int) bool { return number(paths[i]) < number(paths[j]) })
	var out []Device
	for _, p := range paths {
		if d, ok := probe(p); ok {
			out = append(out, d)
		}
	}
	return out
}

func probe(path string) (d Device, ok bool) {
	fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return d, false
	}
	defer syscall.Close(fd)
	c := new([104]byte)
	if ioctl(fd, vidiocQueryCap, unsafe.Pointer(c)) != nil {
		return d, false
	}
	caps := *(*uint32)(unsafe.Pointer(&c[84]))
	if caps&capDeviceCaps != 0 {
		caps = *(*uint32)(unsafe.Pointer(&c[88]))
	}
	// Laptop camera processors (Intel IPU) list dozens of raw sensor inputs
	// that give no picture without further setup.
	driver := text(c[:16])
	if caps&capVideoCapture == 0 || caps&capStreaming == 0 || strings.Contains(driver, "ipu") || strings.Contains(driver, "isys") {
		return d, false
	}
	d.Path, d.Name = path, text(c[16:48])
	yuyv := false
	for i := uint32(0); i < 64 && !yuyv; i++ {
		f := new([16]uint32)
		f[0], f[1] = i, bufVideoCapture
		if ioctl(fd, vidiocEnumFmt, unsafe.Pointer(f)) != nil {
			break
		}
		yuyv = f[11] == pixYUYV
	}
	if !yuyv {
		return d, false
	}
	for i := uint32(0); i < 64; i++ {
		f := new([11]uint32)
		f[0], f[1] = i, pixYUYV
		if ioctl(fd, vidiocEnumSizes, unsafe.Pointer(f)) != nil {
			break
		}
		if f[2] != frameSizeDiscret { // any size: offer the usual ones
			d.Sizes = []Size{{640, 480}, {320, 240}}
			break
		}
		// Larger YUYV pictures are slow over USB 2.
		if s := (Size{int(f[3]), int(f[4])}); s.W <= 640 && s.W%2 == 0 && s.H%2 == 0 {
			d.Sizes = append(d.Sizes, s)
		}
	}
	sort.SliceStable(d.Sizes, func(i, j int) bool { return d.Sizes[i].W*d.Sizes[i].H > d.Sizes[j].W*d.Sizes[j].H })
	return d, len(d.Sizes) > 0
}

// Camera is an open, running camera.
type Camera struct {
	W, H   int
	fd     int
	stride int
	bufs   [][]byte
	buf    [11]uint64 // struct v4l2_buffer, reused
	pfd    struct {
		fd      int32
		events  int16
		revents int16
	}
}

// ErrTimeout says no picture came in time; the camera is still open.
var ErrTimeout = errors.New("the camera sent no picture in time")

// Open starts a camera at the given size.
func Open(path string, w, h, fps int) (*Camera, error) {
	fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	c := &Camera{fd: fd}
	if err := c.start(w, h, fps); err != nil {
		c.Close()
		return nil, fmt.Errorf("start %s: %w", path, err)
	}
	return c, nil
}

func (c *Camera) start(w, h, fps int) error {
	f := new([52]uint32) // v4l2_format: the union starts at byte 8
	f[0], f[2], f[3], f[4], f[5] = bufVideoCapture, uint32(w), uint32(h), pixYUYV, 1
	if err := ioctl(c.fd, vidiocSFmt, unsafe.Pointer(f)); err != nil {
		return err
	}
	c.W, c.H, c.stride = int(f[2]), int(f[3]), int(f[6])
	if f[4] != pixYUYV || c.W != w || c.H != h {
		return fmt.Errorf("the camera does not give YUYV at %dx%d", w, h)
	}
	c.stride = max(c.stride, 2*w)
	if fps > 0 {
		p := new([51]uint32) // v4l2_streamparm: timeperframe at byte 12
		p[0], p[3], p[4] = bufVideoCapture, 1, uint32(fps)
		ioctl(c.fd, vidiocSParm, unsafe.Pointer(p)) // the rate is a wish
	}
	r := new([5]uint32)
	r[0], r[1], r[2] = numBuffers, bufVideoCapture, memoryMmap
	if err := ioctl(c.fd, vidiocReqBufs, unsafe.Pointer(r)); err != nil {
		return err
	}
	for i := uint32(0); i < r[0]; i++ {
		if err := c.bufferCall(vidiocQueryBuf, i); err != nil {
			return err
		}
		offset, length := uint32(c.buf[8]), uint32(c.buf[9])
		m, err := syscall.Mmap(c.fd, int64(offset), int(length), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
		if err != nil {
			return err
		}
		c.bufs = append(c.bufs, m)
		if err := c.bufferCall(vidiocQBuf, i); err != nil {
			return err
		}
	}
	on := new(uint32)
	*on = bufVideoCapture
	return ioctl(c.fd, vidiocStreamOn, unsafe.Pointer(on))
}

// bufferCall fills in the v4l2_buffer for buffer i and makes the call.
func (c *Camera) bufferCall(req uintptr, i uint32) error {
	c.buf = [11]uint64{}
	c.buf[0] = uint64(i) | bufVideoCapture<<32
	*(*uint32)(unsafe.Add(unsafe.Pointer(&c.buf), 60)) = memoryMmap
	return ioctl(c.fd, req, unsafe.Pointer(&c.buf))
}

// Next waits for a picture and hands it to use as YUYV rows; the bytes are
// valid only inside use. It does not allocate.
func (c *Camera) Next(timeoutMs int, use func(yuyv []byte, stride int)) error {
	c.pfd.fd, c.pfd.events, c.pfd.revents = int32(c.fd), 1, 0
	n, _, e := syscall.Syscall(syscall.SYS_POLL, uintptr(unsafe.Pointer(&c.pfd)), 1, uintptr(timeoutMs))
	if n == 0 && e == 0 || e == syscall.EINTR {
		return ErrTimeout
	}
	if e != 0 {
		return e
	}
	if err := c.bufferCall(vidiocDQBuf, 0); err != nil {
		if err == syscall.EAGAIN {
			return ErrTimeout
		}
		return err // ENODEV: unplugged
	}
	i := uint32(c.buf[0])
	used := uint32(c.buf[1])
	flags := uint32(c.buf[1] >> 32)
	if int(i) >= len(c.bufs) {
		return os.ErrInvalid
	}
	if b := c.bufs[i]; flags&bufFlagError == 0 && int(used) >= c.stride*(c.H-1)+2*c.W && int(used) <= len(b) {
		use(b[:used], c.stride)
	}
	return c.bufferCall(vidiocQBuf, i)
}

// Close turns the camera off.
func (c *Camera) Close() {
	off := new(uint32)
	*off = bufVideoCapture
	ioctl(c.fd, vidiocStreamOff, unsafe.Pointer(off))
	for _, b := range c.bufs {
		syscall.Munmap(b)
	}
	c.bufs = nil
	syscall.Close(c.fd)
}

// ToI420 splits YUYV into the planes y (w*h), u and v (w/2*h/2 each).
func ToI420(yuyv []byte, stride, w, h int, y, u, v []byte) {
	for r := 0; r < h; r++ {
		in := yuyv[r*stride:][:2*w]
		out := y[r*w:][:w]
		if r&1 != 0 {
			for x := range out {
				out[x] = in[2*x]
			}
			continue
		}
		uo, vo := u[r/2*(w/2):][:w/2], v[r/2*(w/2):][:w/2]
		for x := range uo {
			p := in[4*x:][:4]
			out[2*x], out[2*x+1] = p[0], p[2]
			uo[x], vo[x] = p[1], p[3]
		}
	}
}
