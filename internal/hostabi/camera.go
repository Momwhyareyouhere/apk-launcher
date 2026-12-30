package hostabi

import (
	"fmt"
	"os"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"apk-launcher/internal/webcam"
)

// The NDK camera (libcamera2ndk) and the part of AImageReader that receives
// its pictures, on top of the PC's webcams. A guest finds them only after
// UseCamera; otherwise libcamera2ndk.so does not exist, as on a device without
// the camera2 NDK, and no camera is touched.
//
// The webcam runs only while a capture session repeats a request. One guest
// thread per session reads it, fills the reader's images and makes the
// callbacks.

const (
	acameraOK                    = 0
	acameraErrorInvalidParameter = -10001
	acameraErrorMetadataNotFound = -10004
	acameraErrorSessionClosed    = -10007
	acameraErrorStreamConfigure  = -10009

	acameraDeviceErrorInUse = 1 // ERROR_CAMERA_IN_USE of onError
	acameraDeviceErrorOpen  = 4 // ERROR_CAMERA_DEVICE

	amediaErrorInvalidParameter  = -10004
	amediaImgReaderNoBuffer      = -30001
	amediaImgReaderMaxAcquired   = -30002
	imageFormatYUV420            = 0x23
	tagControlAeTargetFps        = 0x10005
	tagControlAeAvailableFps     = 0x10014
	tagLensFacing                = 0x80005
	tagRequestCapabilities       = 0xc000c
	tagScalerStreamConfigs       = 0xd000a
	tagScalerMinFrameDurations   = 0xd000b
	tagScalerStallDurations      = 0xd000c
	tagSensorOrientation         = 0xe000e
	tagSensorTimestamp           = 0xe0010
	tagSensorActiveArray         = 0xf0000
	tagInfoHardwareLevel         = 0x150000
	metaByte, metaInt32, metaI64 = 0, 1, 3
)

var debugCamera = os.Getenv("RBXRT_DEBUG_CAMERA") != ""

func cameraLog(format string, args ...any) {
	if debugCamera {
		fmt.Fprintf(os.Stderr, "hostabi: camera: "+time.Now().UTC().Format("15:04:05.000 ")+format+"\n", args...)
	}
}

// HasCamera reports whether there is a webcam to use.
func HasCamera() bool { return len(cameraDevices(false)) > 0 }

// UseCamera gives the guest the webcams. Call it before the guest is loaded.
func UseCamera() {
	virtualLibs = append(virtualLibs, "libcamera2ndk.so")
	reg := func(name string, fn any) { hostFuncs[name] = fn }

	reg("ACameraManager_create", goCameraManagerCreate)
	reg("ACameraManager_delete", goAMediaVoid)
	reg("ACameraManager_getCameraIdList", goCameraIDList)
	reg("ACameraManager_deleteCameraIdList", goCameraIDListDelete)
	reg("ACameraManager_registerAvailabilityCallback", goCameraOK)
	reg("ACameraManager_unregisterAvailabilityCallback", goCameraOK)
	reg("ACameraManager_getCameraCharacteristics", goCameraCharacteristics)
	reg("ACameraManager_openCamera", goCameraOpen)

	reg("ACameraMetadata_getConstEntry", goCameraMetaEntry)
	reg("ACameraMetadata_getAllTags", goCameraMetaTags)
	reg("ACameraMetadata_free", goCameraMetaFree)

	reg("ACameraDevice_close", goCameraClose)
	reg("ACameraDevice_getId", goCameraDeviceID)
	reg("ACameraDevice_createCaptureRequest", goCameraRequestNew)
	reg("ACameraDevice_createCaptureSession", goCameraSessionNew)

	reg("ACameraOutputTarget_create", goCameraWindowHolder)
	reg("ACameraOutputTarget_free", goCameraHolderFree)
	reg("ACaptureSessionOutput_create", goCameraWindowHolder)
	reg("ACaptureSessionOutput_free", goCameraHolderFree)
	reg("ACaptureSessionOutputContainer_create", goCameraContainerNew)
	reg("ACaptureSessionOutputContainer_free", goCameraContainerFree)
	reg("ACaptureSessionOutputContainer_add", goCameraContainerAdd)
	reg("ACaptureSessionOutputContainer_remove", goCameraContainerRemove)

	reg("ACaptureRequest_addTarget", goCameraRequestAdd)
	reg("ACaptureRequest_removeTarget", goCameraRequestRemove)
	reg("ACaptureRequest_free", goCameraRequestFree)
	reg("ACaptureRequest_setEntry_i32", goCameraRequestSetI32)
	for _, t := range []string{"u8", "float", "i64", "double", "rational"} {
		reg("ACaptureRequest_setEntry_"+t, goCameraOK) // focus and the like: a webcam decides itself
	}

	reg("ACameraCaptureSession_setRepeatingRequest", goCameraRepeat)
	reg("ACameraCaptureSession_stopRepeating", goCameraStopRepeating)
	reg("ACameraCaptureSession_close", goCameraSessionClose)

	reg("AImageReader_new", goImageReaderNew)
	reg("AImageReader_newWithUsage", goImageReaderNewWithUsage)
	reg("AImageReader_delete", goImageReaderDelete)
	reg("AImageReader_getWindow", goImageReaderWindow)
	reg("AImageReader_setImageListener", goImageReaderListener)
	reg("AImageReader_setBufferRemovedListener", goCameraOK)
	reg("AImageReader_acquireNextImage", goImageReaderNext)
	reg("AImageReader_acquireLatestImage", goImageReaderLatest)
	reg("AImage_delete", goImageDelete)
	reg("AImage_deleteAsync", goImageDelete)
	reg("AImage_getWidth", goImageWidth)
	reg("AImage_getHeight", goImageHeight)
	reg("AImage_getFormat", goImageFormat)
	reg("AImage_getTimestamp", goImageTimestamp)
	reg("AImage_getCropRect", goImageCrop)
	reg("AImage_getNumberOfPlanes", goImagePlanes)
	reg("AImage_getPlanePixelStride", goImagePixelStride)
	reg("AImage_getPlaneRowStride", goImageRowStride)
	reg("AImage_getPlaneData", goImagePlaneData)
}

//go:noinline
func goCameraOK(a, b, c, d uintptr) int { return acameraOK }

func putInt32(p uintptr, v int32) {
	if p != 0 {
		*(*int32)(unsafe.Pointer(p)) = v
	}
}

// --- cameras and what they can do -----------------------------------------

var camera struct {
	sync.Mutex
	found   []webcam.Device
	idLists map[uintptr][]uintptr
	ids     map[int]uintptr // camera number -> its C string
}

func cameraDevices(refresh bool) []webcam.Device {
	camera.Lock()
	defer camera.Unlock()
	if refresh || camera.found == nil {
		camera.found = webcam.List()
	}
	return camera.found
}

// cameraID is camera n's name for the guest, "0" for the first.
func cameraID(n int) uintptr {
	camera.Lock()
	defer camera.Unlock()
	if camera.ids == nil {
		camera.ids = map[int]uintptr{}
	}
	if camera.ids[n] == 0 {
		camera.ids[n] = cstringConst(strconv.Itoa(n))
	}
	return camera.ids[n]
}

func cameraByID(id uintptr) (webcam.Device, bool) {
	if id == 0 {
		return webcam.Device{}, false
	}
	devices := cameraDevices(false)
	n, err := strconv.Atoi(cstr(id))
	if err != nil || n < 0 || n >= len(devices) {
		return webcam.Device{}, false
	}
	return devices[n], true
}

//go:noinline
func goCameraManagerCreate() uintptr { return uintptr(unsafe.Pointer(&camera)) }

// ACameraIdList { int numCameras; const char** cameraIds; }
//
//go:noinline
func goCameraIDList(m, out uintptr) int {
	if out == 0 {
		return acameraErrorInvalidParameter
	}
	devices := cameraDevices(true)
	cameraLog("%d cameras", len(devices))
	ids := make([]uintptr, len(devices)+1)
	for i := range devices {
		ids[i] = cameraID(i)
	}
	list := []uintptr{uintptr(len(devices)), addrOf(&ids[0])}
	p := addrOf(&list[0])
	camera.Lock()
	if camera.idLists == nil {
		camera.idLists = map[uintptr][]uintptr{}
	}
	camera.idLists[p] = list
	camera.idLists[p+1] = ids
	camera.Unlock()
	stPtr(out, p)
	return acameraOK
}

//go:noinline
func goCameraIDListDelete(p uintptr) {
	camera.Lock()
	delete(camera.idLists, p)
	delete(camera.idLists, p+1)
	camera.Unlock()
}

type cameraEntry struct {
	kind uint8
	n    uint32
	data uintptr
	keep any
}

type cameraMeta struct {
	tags    []uint32
	entries map[uint32]cameraEntry
}

func metaSet[T uint8 | int32 | int64](m *cameraMeta, tag uint32, kind uint8, v ...T) {
	if m.entries == nil {
		m.entries = map[uint32]cameraEntry{}
	}
	m.tags = append(m.tags, tag)
	m.entries[tag] = cameraEntry{kind, uint32(len(v)), addrOf(&v[0]), v}
}

var cameraMetas handles[cameraMeta]

//go:noinline
func goCameraCharacteristics(mgr, id, out uintptr) int {
	d, ok := cameraByID(id)
	if !ok || out == 0 {
		return acameraErrorInvalidParameter
	}
	m := &cameraMeta{}
	var configs []int32
	var frame, stall []int64
	for _, s := range d.Sizes {
		configs = append(configs, imageFormatYUV420, int32(s.W), int32(s.H), 0)
		frame = append(frame, imageFormatYUV420, int64(s.W), int64(s.H), 33333333)
		stall = append(stall, imageFormatYUV420, int64(s.W), int64(s.H), 0)
	}
	metaSet[int32](m, tagControlAeAvailableFps, metaInt32, 15, 30, 30, 30)
	metaSet[uint8](m, tagLensFacing, metaByte, 0) // front: it looks at the user
	metaSet[uint8](m, tagRequestCapabilities, metaByte, 0)
	metaSet(m, tagScalerStreamConfigs, metaInt32, configs...)
	metaSet(m, tagScalerMinFrameDurations, metaI64, frame...)
	metaSet(m, tagScalerStallDurations, metaI64, stall...)
	metaSet[int32](m, tagSensorOrientation, metaInt32, 0)
	metaSet(m, tagSensorActiveArray, metaInt32, 0, 0, int32(d.Sizes[0].W), int32(d.Sizes[0].H))
	metaSet[uint8](m, tagInfoHardwareLevel, metaByte, 0)
	stPtr(out, cameraMetas.add(m))
	return acameraOK
}

// ACameraMetadata_const_entry { uint32 tag; uint8 type; uint32 count; const void* data; }
//
//go:noinline
func goCameraMetaEntry(h, tag, out uintptr) int {
	m := cameraMetas.get(h)
	if m == nil || out == 0 {
		return acameraErrorInvalidParameter
	}
	e, ok := m.entries[uint32(tag)]
	if !ok {
		cameraLog("no metadata %#x", uint32(tag))
		return acameraErrorMetadataNotFound
	}
	*(*uint32)(unsafe.Pointer(out)) = uint32(tag)
	*(*uint8)(unsafe.Pointer(out + 4)) = e.kind
	*(*uint32)(unsafe.Pointer(out + 8)) = e.n
	stPtr(out+16, e.data)
	return acameraOK
}

//go:noinline
func goCameraMetaTags(h, n, tags uintptr) int {
	m := cameraMetas.get(h)
	if m == nil || len(m.tags) == 0 {
		return acameraErrorInvalidParameter
	}
	putInt32(n, int32(len(m.tags)))
	if tags != 0 {
		stPtr(tags, addrOf(&m.tags[0]))
	}
	return acameraOK
}

//go:noinline
func goCameraMetaFree(h uintptr) { cameraMetas.take(h) }

// --- outputs and requests -------------------------------------------------

type cameraHolder struct{ window uintptr }

type cameraContainer struct{ outputs []uintptr }

type cameraRequest struct {
	targets []uintptr // cameraHolder handles
	fps     int
}

var (
	cameraHolders    handles[cameraHolder]
	cameraContainers handles[cameraContainer]
	cameraRequests   handles[cameraRequest]
)

func without(l []uintptr, v uintptr) []uintptr {
	for i, x := range l {
		if x == v {
			return append(l[:i:i], l[i+1:]...)
		}
	}
	return l
}

//go:noinline
func goCameraWindowHolder(window, out uintptr) int {
	if out == 0 {
		return acameraErrorInvalidParameter
	}
	stPtr(out, cameraHolders.add(&cameraHolder{window}))
	return acameraOK
}

//go:noinline
func goCameraHolderFree(h uintptr) { cameraHolders.take(h) }

//go:noinline
func goCameraContainerNew(out uintptr) int {
	if out == 0 {
		return acameraErrorInvalidParameter
	}
	stPtr(out, cameraContainers.add(&cameraContainer{}))
	return acameraOK
}

//go:noinline
func goCameraContainerFree(h uintptr) { cameraContainers.take(h) }

//go:noinline
func goCameraContainerAdd(h, output uintptr) int {
	c := cameraContainers.get(h)
	if c == nil {
		return acameraErrorInvalidParameter
	}
	c.outputs = append(c.outputs, output)
	return acameraOK
}

//go:noinline
func goCameraContainerRemove(h, output uintptr) int {
	c := cameraContainers.get(h)
	if c == nil {
		return acameraErrorInvalidParameter
	}
	c.outputs = without(c.outputs, output)
	return acameraOK
}

//go:noinline
func goCameraRequestNew(device, template, out uintptr) int {
	if cameraOpened.get(device) == nil || out == 0 {
		return acameraErrorInvalidParameter
	}
	stPtr(out, cameraRequests.add(&cameraRequest{fps: 30}))
	return acameraOK
}

//go:noinline
func goCameraRequestAdd(h, target uintptr) int {
	r := cameraRequests.get(h)
	if r == nil {
		return acameraErrorInvalidParameter
	}
	r.targets = append(r.targets, target)
	return acameraOK
}

//go:noinline
func goCameraRequestRemove(h, target uintptr) int {
	r := cameraRequests.get(h)
	if r == nil {
		return acameraErrorInvalidParameter
	}
	r.targets = without(r.targets, target)
	return acameraOK
}

//go:noinline
func goCameraRequestFree(h uintptr) { cameraRequests.take(h) }

//go:noinline
func goCameraRequestSetI32(h, tag, count, data uintptr) int {
	r := cameraRequests.get(h)
	if r == nil {
		return acameraErrorInvalidParameter
	}
	if uint32(tag) == tagControlAeTargetFps && uint32(count) == 2 && data != 0 {
		if v := int(ld32(data + 4)); v > 0 && v <= 60 {
			r.fps = v
		}
	}
	return acameraOK
}

// --- an open camera and its session ---------------------------------------

type cameraDevice struct {
	id        uintptr
	cam       webcam.Device
	callbacks [3]uintptr // context, onDisconnected, onError
	session   *cameraSession
}

type cameraSession struct {
	mu        sync.Mutex
	dev       *cameraDevice
	device    uintptr
	handle    uintptr
	callbacks [4]uintptr // context, onClosed, onReady, onActive
	closed    bool
	run       *cameraRun
}

// cameraRun is one repeating request: a thread reading the camera.
type cameraRun struct {
	stop chan struct{}
	done chan struct{}
}

var (
	cameraOpened   handles[cameraDevice]
	cameraSessions handles[cameraSession]
)

//go:noinline
func goCameraOpen(mgr, id, callbacks, out uintptr) int {
	d, ok := cameraByID(id)
	if !ok || out == 0 {
		return acameraErrorInvalidParameter
	}
	n, _ := strconv.Atoi(cstr(id))
	dev := &cameraDevice{id: cameraID(n), cam: d}
	if callbacks != 0 {
		dev.callbacks = *(*[3]uintptr)(unsafe.Pointer(callbacks))
	}
	stPtr(out, cameraOpened.add(dev))
	cameraLog("opened %s (%s)", d.Path, d.Name)
	return acameraOK
}

//go:noinline
func goCameraDeviceID(h uintptr) uintptr {
	if d := cameraOpened.get(h); d != nil {
		return d.id
	}
	return 0
}

//go:noinline
func goCameraClose(h uintptr) int {
	d := cameraOpened.take(h)
	if d == nil {
		return acameraErrorInvalidParameter
	}
	if d.session != nil {
		d.session.close()
	}
	cameraLog("closed %s", d.cam.Path)
	return acameraOK
}

// readerOf is the image reader behind an output.
func readerOf(holder uintptr) *imageReader {
	if h := cameraHolders.get(holder); h != nil {
		return imageReaders.get(h.window)
	}
	return nil
}

//go:noinline
func goCameraSessionNew(device, container, callbacks, out uintptr) int {
	d, c := cameraOpened.get(device), cameraContainers.get(container)
	if d == nil || c == nil || out == 0 {
		return acameraErrorInvalidParameter
	}
	for _, o := range c.outputs {
		r := readerOf(o)
		fits := false
		for _, s := range d.cam.Sizes {
			fits = fits || r != nil && s.W == r.w && s.H == r.h
		}
		if !fits {
			cameraLog("a session with an output that is no camera size")
			return acameraErrorStreamConfigure
		}
	}
	if d.session != nil { // a new session replaces the old one
		d.session.close()
	}
	s := &cameraSession{dev: d, device: device}
	if callbacks != 0 {
		s.callbacks = *(*[4]uintptr)(unsafe.Pointer(callbacks))
	}
	d.session = s
	s.handle = cameraSessions.add(s)
	stPtr(out, s.handle)
	return acameraOK
}

func (s *cameraSession) tell(i int) {
	if fn := s.callbacks[i]; fn != 0 {
		CallGuestInt3(fn, s.callbacks[0], s.handle, 0)
	}
}

func (s *cameraSession) halt() {
	s.mu.Lock()
	r := s.run
	s.run = nil
	s.mu.Unlock()
	if r != nil {
		close(r.stop)
		// After this the guest frees what the callbacks use. Not forever: it
		// may hold a lock that a callback under way is waiting for.
		select {
		case <-r.done:
		case <-time.After(time.Second):
			cameraLog("the camera thread is still busy")
		}
	}
}

func (s *cameraSession) close() {
	s.mu.Lock()
	was := s.closed
	s.closed = true
	s.mu.Unlock()
	if !was {
		s.halt()
	}
}

//go:noinline
func goCameraSessionClose(h uintptr) {
	if s := cameraSessions.take(h); s != nil {
		s.close()
		s.tell(1)
	}
}

//go:noinline
func goCameraStopRepeating(h uintptr) int {
	s := cameraSessions.get(h)
	if s == nil {
		return acameraErrorSessionClosed
	}
	cameraLog("the guest stops the camera")
	s.halt()
	return acameraOK
}

// setRepeatingRequest(session, captureCallbacks*, n, ACaptureRequest**, int* sequence)
//
//go:noinline
func goCameraRepeat(h, callbacks, n, requests, sequence uintptr) int {
	s := cameraSessions.get(h)
	if s == nil {
		return acameraErrorSessionClosed
	}
	if int32(n) < 1 || requests == 0 {
		return acameraErrorInvalidParameter
	}
	request := ldPtr(requests)
	r := cameraRequests.get(request)
	if r == nil {
		return acameraErrorInvalidParameter
	}
	var readers []*imageReader
	for _, t := range r.targets {
		if ir := readerOf(t); ir != nil {
			readers = append(readers, ir)
		}
	}
	if len(readers) == 0 {
		return acameraErrorInvalidParameter
	}
	s.halt()
	run := &cameraRun{make(chan struct{}), make(chan struct{})}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return acameraErrorSessionClosed
	}
	s.run = run
	s.mu.Unlock()
	putInt32(sequence, 1)
	var cb [8]uintptr // context, then the ACameraCaptureSession_captureCallbacks
	if callbacks != 0 {
		cb = *(*[8]uintptr)(unsafe.Pointer(callbacks))
	}
	fps := r.fps
	GoGuestThread(func() {
		defer close(run.done)
		s.capture(run, readers, request, cb, fps)
	})
	return acameraOK
}

func (r *cameraRun) stopped() bool {
	select {
	case <-r.stop:
		return true
	default:
		return false
	}
}

// capture runs the camera until the run is stopped or the camera is gone.
func (s *cameraSession) capture(run *cameraRun, readers []*imageReader, request uintptr, cb [8]uintptr, fps int) {
	const started, completed, sequenceDone = 1, 3, 5
	d := s.dev
	cam, err := webcam.Open(d.cam.Path, readers[0].w, readers[0].h, fps)
	if err != nil {
		fmt.Fprintf(os.Stderr, "camera: %v\n", err)
		if fn := d.callbacks[2]; fn != 0 {
			why := uintptr(acameraDeviceErrorOpen)
			if errno, ok := unwrapErrno(err); ok && errno == syscall.EBUSY {
				why = acameraDeviceErrorInUse
			}
			CallGuestInt3(fn, d.callbacks[0], s.device, why)
		}
		return
	}
	var frames uintptr
	fmt.Printf("camera: %s is on (%dx%d)\n", d.cam.Name, cam.W, cam.H)
	defer func() {
		cam.Close()
		fmt.Printf("camera: %s is off after %d pictures\n", d.cam.Name, frames)
	}()
	s.tell(3)

	stamp := new(int64)
	result := &cameraMeta{tags: []uint32{tagSensorTimestamp},
		entries: map[uint32]cameraEntry{tagSensorTimestamp: {metaI64, 1, addrOf(stamp), stamp}}}
	resultH := cameraMetas.add(result)
	defer cameraMetas.take(resultH)

	fill := func(yuyv []byte, stride int) {
		for _, r := range readers {
			if r.w == cam.W && r.h == cam.H {
				r.put(yuyv, stride, *stamp)
			}
		}
	}
	for silent := 0; !run.stopped(); {
		*stamp = monotonicNanos()
		if err := cam.Next(200, fill); err == webcam.ErrTimeout {
			if silent++; silent == 25 { // 5 s
				fmt.Fprintln(os.Stderr, "camera: no picture for 5 seconds")
			}
			continue
		} else if err != nil {
			fmt.Fprintf(os.Stderr, "camera: %v\n", err)
			if fn := d.callbacks[1]; fn != 0 && !run.stopped() {
				CallGuestInt3(fn, d.callbacks[0], s.device, 0)
			}
			return
		}
		silent = 0
		if frames++; frames == 1 {
			cameraLog("the first picture")
		}
		if run.stopped() {
			break
		}
		if cb[started] != 0 {
			CallGuestInt8(cb[started], cb[0], s.handle, request, uintptr(*stamp), 0, 0, 0, 0)
		}
		for _, r := range readers {
			r.announce()
		}
		if cb[completed] != 0 && !run.stopped() {
			CallGuestInt8(cb[completed], cb[0], s.handle, request, resultH, 0, 0, 0, 0)
		}
	}
	if cb[sequenceDone] != 0 {
		CallGuestInt8(cb[sequenceDone], cb[0], s.handle, 1, frames, 0, 0, 0, 0)
	}
	s.tell(2)
}

func unwrapErrno(err error) (syscall.Errno, bool) {
	for err != nil {
		if e, ok := err.(syscall.Errno); ok {
			return e, true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			break
		}
		err = u.Unwrap()
	}
	return 0, false
}

func monotonicNanos() int64 {
	var ts syscall.Timespec
	syscall.Syscall(syscall.SYS_CLOCK_GETTIME, 1, uintptr(unsafe.Pointer(&ts)), 0)
	return ts.Nano()
}

// --- AImageReader and AImage ----------------------------------------------

const (
	imageFree = iota
	imageReady
	imageAcquired
)

type cameraImage struct {
	reader  *imageReader
	state   int
	order   uint64
	stamp   int64
	y, u, v []byte
}

// imageReader is a queue of YUV pictures. All its memory is made at the start.
type imageReader struct {
	mu       sync.Mutex
	calling  sync.Mutex // held while the listener runs
	handle   uintptr
	w, h     int
	max      int
	images   []*cameraImage
	order    uint64
	listener [2]uintptr // context, onImageAvailable
	deleted  bool
}

var (
	imageReaders handles[imageReader]
	images       handles[cameraImage]
)

//go:noinline
func goImageReaderNew(w, h, format, maxImages, out uintptr) int {
	if out == 0 {
		return amediaErrorInvalidParameter
	}
	stPtr(out, 0)
	iw, ih, n := int(int32(w)), int(int32(h)), int(int32(maxImages))
	if int32(format) != imageFormatYUV420 {
		cameraLog("no image reader for format %#x", int32(format))
		return amediaErrorUnsupported
	}
	if iw < 2 || ih < 2 || iw > 4096 || ih > 4096 || n < 1 || n > 64 {
		return amediaErrorInvalidParameter
	}
	r := &imageReader{w: iw, h: ih, max: n}
	for i := 0; i < n+1; i++ { // one more, for the picture being taken
		c := ((iw + 1) / 2) * ((ih + 1) / 2)
		m := &cameraImage{reader: r, y: make([]byte, iw*ih), u: make([]byte, c), v: make([]byte, c)}
		r.images = append(r.images, m)
		images.add(m)
	}
	r.handle = imageReaders.add(r)
	stPtr(out, r.handle)
	cameraLog("image reader %dx%d, %d images", iw, ih, n)
	return amediaOK
}

//go:noinline
func goImageReaderNewWithUsage(w, h, format, usage, maxImages, out uintptr) int {
	return goImageReaderNew(w, h, format, maxImages, out)
}

//go:noinline
func goImageReaderDelete(h uintptr) {
	r := imageReaders.take(h)
	if r == nil {
		return
	}
	r.mu.Lock()
	r.deleted = true
	r.mu.Unlock()
	for i := 0; i < 500 && !r.calling.TryLock(); i++ { // a listener under way, as in halt
		time.Sleep(time.Millisecond)
	}
	for _, m := range r.images {
		images.take(addrOf(m))
	}
}

// The reader stands for its own window.
//
//go:noinline
func goImageReaderWindow(h, out uintptr) int {
	if out == 0 {
		return amediaErrorInvalidParameter
	}
	stPtr(out, 0)
	if imageReaders.get(h) == nil {
		return amediaErrorInvalidObject
	}
	stPtr(out, h)
	return amediaOK
}

//go:noinline
func goImageReaderListener(h, listener uintptr) int {
	r := imageReaders.get(h)
	if r == nil {
		return amediaErrorInvalidObject
	}
	var l [2]uintptr
	if listener != 0 {
		l = *(*[2]uintptr)(unsafe.Pointer(listener))
	}
	r.mu.Lock()
	r.listener = l
	r.mu.Unlock()
	return amediaOK
}

// pick finds the oldest or newest image in a state.
func (r *imageReader) pick(state int, newest bool) *cameraImage {
	var best *cameraImage
	for _, m := range r.images {
		if m.state == state && (best == nil || (m.order > best.order) == newest) {
			best = m
		}
	}
	return best
}

func (r *imageReader) put(yuyv []byte, stride int, stamp int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := r.pick(imageFree, false)
	if m == nil { // the guest is behind: the oldest waiting picture goes
		if m = r.pick(imageReady, false); m == nil {
			return
		}
	}
	webcam.ToI420(yuyv, stride, r.w, r.h, m.y, m.u, m.v)
	r.order++
	m.state, m.order, m.stamp = imageReady, r.order, stamp
}

func (r *imageReader) announce() {
	r.calling.Lock()
	defer r.calling.Unlock()
	r.mu.Lock()
	l, ok := r.listener, !r.deleted && r.pick(imageReady, true) != nil
	r.mu.Unlock()
	if ok && l[1] != 0 {
		CallGuestInt3(l[1], l[0], r.handle, 0)
	}
}

func (r *imageReader) acquire(out uintptr, latest bool) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	held := 0
	for _, m := range r.images {
		if m.state == imageAcquired {
			held++
		}
	}
	if held >= r.max {
		return amediaImgReaderMaxAcquired
	}
	m := r.pick(imageReady, latest)
	if m == nil {
		return amediaImgReaderNoBuffer
	}
	m.state = imageAcquired
	if latest {
		for _, old := range r.images {
			if old.state == imageReady {
				old.state = imageFree
			}
		}
	}
	stPtr(out, addrOf(m))
	return amediaOK
}

//go:noinline
func goImageReaderNext(h, out uintptr) int {
	return acquireImage(h, out, false)
}

//go:noinline
func goImageReaderLatest(h, out uintptr) int {
	return acquireImage(h, out, true)
}

func acquireImage(h, out uintptr, latest bool) int {
	if out == 0 {
		return amediaErrorInvalidParameter
	}
	stPtr(out, 0)
	r := imageReaders.get(h)
	if r == nil {
		return amediaErrorInvalidObject
	}
	return r.acquire(out, latest)
}

//go:noinline
func goImageDelete(h, fence uintptr) {
	if m := images.get(h); m != nil {
		m.reader.mu.Lock()
		m.state = imageFree
		m.reader.mu.Unlock()
	}
}

func imageInt(h, out uintptr, f func(*cameraImage) int32) int {
	m := images.get(h)
	if m == nil || out == 0 {
		return amediaErrorInvalidObject
	}
	putInt32(out, f(m))
	return amediaOK
}

//go:noinline
func goImageWidth(h, out uintptr) int {
	return imageInt(h, out, func(m *cameraImage) int32 { return int32(m.reader.w) })
}

//go:noinline
func goImageHeight(h, out uintptr) int {
	return imageInt(h, out, func(m *cameraImage) int32 { return int32(m.reader.h) })
}

//go:noinline
func goImageFormat(h, out uintptr) int {
	return imageInt(h, out, func(*cameraImage) int32 { return imageFormatYUV420 })
}

//go:noinline
func goImagePlanes(h, out uintptr) int {
	return imageInt(h, out, func(*cameraImage) int32 { return 3 })
}

//go:noinline
func goImageTimestamp(h, out uintptr) int {
	m := images.get(h)
	if m == nil || out == 0 {
		return amediaErrorInvalidObject
	}
	*(*int64)(unsafe.Pointer(out)) = m.stamp
	return amediaOK
}

// AImageCropRect { int32 left, top, right, bottom; }
//
//go:noinline
func goImageCrop(h, out uintptr) int {
	m := images.get(h)
	if m == nil || out == 0 {
		return amediaErrorInvalidObject
	}
	*(*[4]int32)(unsafe.Pointer(out)) = [4]int32{0, 0, int32(m.reader.w), int32(m.reader.h)}
	return amediaOK
}

//go:noinline
func goImagePixelStride(h, plane, out uintptr) int {
	if uint32(plane) > 2 {
		return amediaErrorInvalidParameter
	}
	return imageInt(h, out, func(*cameraImage) int32 { return 1 })
}

//go:noinline
func goImageRowStride(h, plane, out uintptr) int {
	m := images.get(h)
	if m == nil || out == 0 {
		return amediaErrorInvalidObject
	}
	switch uint32(plane) {
	case 0:
		putInt32(out, int32(m.reader.w))
	case 1, 2:
		putInt32(out, int32(m.reader.w/2))
	default:
		return amediaErrorInvalidParameter
	}
	return amediaOK
}

//go:noinline
func goImagePlaneData(h, plane, data, length uintptr) int {
	m := images.get(h)
	if m == nil || data == 0 || uint32(plane) > 2 {
		return amediaErrorInvalidObject
	}
	p := [3][]byte{m.y, m.u, m.v}[uint32(plane)]
	stPtr(data, addrOf(&p[0]))
	putInt32(length, int32(len(p)))
	return amediaOK
}
