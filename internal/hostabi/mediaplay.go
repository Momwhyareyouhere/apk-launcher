package hostabi

import (
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"sync"
	"time"
	"unsafe"
)

// Playing videos: AMediaExtractor, AMediaDataSource and a decoding AMediaCodec
// on the PC's FFmpeg (ffmpeg.go), as Unity's video player uses them. The
// extractor hands out a file's packets, the codec turns them into 16-bit sound
// in its output buffers, or into pictures that go to the surface it was
// configured with (videosurface.go). Only programs that call UseVideo have
// them; Roblox keeps the answers of a device without codecs (media.go).

const (
	amediaErrorUnknown      = -10000
	amediaErrorEndOfStream  = -10005 // none in the NDK for extractors; only tested for != 0
	codecInfoFormatChanged  = -2
	codecFlagEndOfStream    = 4
	codecInputs             = 4
	codecMaxFrames          = 4 // decoded and not yet given back
	mediaSampleFlagSync     = 1
	audioPCM16              = 2 // AudioFormat.ENCODING_PCM_16BIT
	colorFormatYUV420Planar = 19
	noTime                  = math.MinInt64 // AV_NOPTS_VALUE
)

// UseVideo gives the game the media functions that play videos. Call it before
// its libraries are loaded.
func UseVideo() {
	reg := func(name string, fn any) { hostFuncs[name] = fn }
	reg("AMediaExtractor_new", goExtractorNew)
	reg("AMediaExtractor_delete", goExtractorDelete)
	reg("AMediaExtractor_setDataSource", goExtractorSetPath)
	reg("AMediaExtractor_setDataSourceFd", goExtractorSetFd)
	reg("AMediaExtractor_setDataSourceCustom", goExtractorSetCustom)
	reg("AMediaExtractor_getTrackCount", goExtractorTrackCount)
	reg("AMediaExtractor_getTrackFormat", goExtractorTrackFormat)
	reg("AMediaExtractor_selectTrack", goExtractorSelect)
	reg("AMediaExtractor_seekTo", goExtractorSeek)
	reg("AMediaExtractor_advance", goExtractorAdvance)
	reg("AMediaExtractor_readSampleData", goExtractorRead)
	reg("AMediaExtractor_getSampleTime", goExtractorTime)
	reg("AMediaExtractor_getSampleTrackIndex", goExtractorTrack)

	reg("AMediaDataSource_new", goDataSourceNew)
	reg("AMediaDataSource_delete", goDataSourceDelete)
	reg("AMediaDataSource_setUserdata", goDataSourceUserdata)
	reg("AMediaDataSource_setReadAt", goDataSourceReadAt)
	reg("AMediaDataSource_setGetSize", goDataSourceGetSize)
	reg("AMediaDataSource_setClose", goDataSourceClose)

	reg("AMediaCodec_createDecoderByType", goCodecNew)
	reg("AMediaCodec_delete", goCodecDelete)
	reg("AMediaCodec_configure", goCodecConfigure)
	reg("AMediaCodec_start", goCodecStart)
	reg("AMediaCodec_stop", goCodecStop)
	reg("AMediaCodec_flush", goCodecFlush)
	reg("AMediaCodec_dequeueInputBuffer", goCodecDequeueInput)
	reg("AMediaCodec_getInputBuffer", goCodecInputBuffer)
	reg("AMediaCodec_queueInputBuffer", goCodecQueueInput)
	reg("AMediaCodec_dequeueOutputBuffer", goCodecDequeueOutput)
	reg("AMediaCodec_getOutputBuffer", goCodecOutputBuffer)
	reg("AMediaCodec_getOutputFormat", goCodecOutputFormat)
	reg("AMediaCodec_releaseOutputBuffer", goCodecRelease)
	reg("AMediaCodec_setOutputSurface", goCodecSetSurface)
	useVideoSurfaces()
}

var debugMedia = os.Getenv("RBXRT_DEBUG_MEDIA") != ""

func mediaLog(format string, args ...any) {
	if debugMedia {
		fmt.Fprintf(os.Stderr, "hostabi: video: "+format+"\n", args...)
	}
}

// handles gives Go objects addresses the game can hold.
type handles[T any] struct {
	sync.Mutex
	m map[uintptr]*T
}

func (h *handles[T]) add(v *T) uintptr {
	h.Lock()
	defer h.Unlock()
	if h.m == nil {
		h.m = map[uintptr]*T{}
	}
	p := uintptr(unsafe.Pointer(v))
	h.m[p] = v
	return p
}

func (h *handles[T]) get(p uintptr) *T {
	h.Lock()
	defer h.Unlock()
	return h.m[p]
}

func (h *handles[T]) take(p uintptr) *T {
	h.Lock()
	defer h.Unlock()
	v := h.m[p]
	delete(h.m, p)
	return v
}

// --- AMediaDataSource -----------------------------------------------------

type dataSource struct{ user, readAt, size, close uintptr }

var dataSources handles[dataSource]

func goDataSourceNew() uintptr { return dataSources.add(&dataSource{}) }
func goDataSourceDelete(h uintptr) {
	dataSources.take(h)
}
func goDataSourceUserdata(h, v uintptr) {
	if d := dataSources.get(h); d != nil {
		d.user = v
	}
}
func goDataSourceReadAt(h, v uintptr) {
	if d := dataSources.get(h); d != nil {
		d.readAt = v
	}
}
func goDataSourceGetSize(h, v uintptr) {
	if d := dataSources.get(h); d != nil {
		d.size = v
	}
}
func goDataSourceClose(h, v uintptr) {
	if d := dataSources.get(h); d != nil {
		d.close = v
	}
}

// file copies what the source reads into a file that is already deleted.
func (d *dataSource) file() (*os.File, error) {
	if d.readAt == 0 {
		return nil, fmt.Errorf("the data source has no readAt")
	}
	f, err := os.CreateTemp("", "video-*")
	if err != nil {
		return nil, err
	}
	os.Remove(f.Name())
	buf := make([]byte, 1<<18)
	for at := int64(0); ; {
		n := int64(CallGuestInt8(d.readAt, d.user, uintptr(at), addrOf(&buf[0]), uintptr(len(buf)), 0, 0, 0, 0))
		if n <= 0 || n > int64(len(buf)) {
			return f, nil
		}
		if _, err := f.Write(buf[:n]); err != nil {
			f.Close()
			return nil, err
		}
		at += n
	}
}

// --- AMediaExtractor ------------------------------------------------------

type mediaTrack struct {
	stream   uintptr // AVStream
	par      uintptr // its AVCodecParameters
	mime     string
	selected bool
}

type extractor struct {
	mu     sync.Mutex
	ctx    uintptr // AVFormatContext
	file   *os.File
	tracks []mediaTrack
	byID   map[int32]int // stream index -> track
	pkt    uintptr       // AVPacket, the current sample
	have   bool
	end    bool
}

var extractors handles[extractor]

func goExtractorNew() uintptr {
	if !ffmpegReady() {
		return 0
	}
	return extractors.add(&extractor{pkt: ff("av_packet_alloc")})
}

func goExtractorDelete(h uintptr) int {
	x := extractors.take(h)
	if x == nil {
		return amediaErrorInvalidObject
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.close()
	ff("av_packet_free", addrOf(&x.pkt))
	return amediaOK
}

func (x *extractor) close() {
	if x.ctx != 0 {
		ff("avformat_close_input", addrOf(&x.ctx))
	}
	if x.file != nil {
		x.file.Close()
		x.file = nil
	}
	x.tracks, x.have, x.end = nil, false, false
}

var avMimes = map[string]string{
	"h264": "video/avc", "hevc": "video/hevc", "vp8": "video/x-vnd.on2.vp8", "vp9": "video/x-vnd.on2.vp9",
	"av1": "video/av01", "mpeg4": "video/mp4v-es", "h263": "video/3gpp", "mpeg2video": "video/mpeg2",
	"aac": "audio/mp4a-latm", "mp3": "audio/mpeg", "vorbis": "audio/vorbis", "opus": "audio/opus", "flac": "audio/flac",
	"amr_nb": "audio/3gpp", "amr_wb": "audio/amr-wb", "pcm_s16le": "audio/raw",
}

// open opens url, which this file made: never text from the game as it is, for
// FFmpeg reads more kinds of names than files and web addresses.
func (x *extractor) open(url string) int {
	x.mu.Lock()
	defer x.mu.Unlock()
	file := x.file
	x.file = nil
	x.close()
	x.file = file
	if r := int32(ff("avformat_open_input", addrOf(&x.ctx), CString(url), 0, 0)); r < 0 {
		x.ctx = 0
		fmt.Fprintf(os.Stderr, "hostabi: video: cannot open %s (FFmpeg error %d)\n", url, r)
		return amediaErrorUnknown
	}
	ff("avformat_find_stream_info", x.ctx, 0)
	x.byID = map[int32]int{}
	list := ldPtr(x.ctx + avFormatStreams)
	for i := int32(0); i < ld32(x.ctx+avFormatNbStreams); i++ {
		st := ldPtr(list + uintptr(i)*8)
		par := ldPtr(st + ffmpeg.par)
		kind := ld32(par + avParType)
		mime := avMimes[cstr(ff("avcodec_get_name", uintptr(uint32(ld32(par+avParCodecID)))))]
		cover := ld32(st+ffmpeg.disposition)&0x400 != 0 // AV_DISPOSITION_ATTACHED_PIC
		if mime == "" || cover || kind != avMediaVideo && kind != avMediaAudio {
			continue
		}
		x.byID[i] = len(x.tracks)
		x.tracks = append(x.tracks, mediaTrack{stream: st, par: par, mime: mime})
	}
	mediaLog("opened %s: %d tracks", url, len(x.tracks))
	return amediaOK
}

func goExtractorSetPath(h, path uintptr) int {
	x := extractors.get(h)
	if x == nil || path == 0 {
		return amediaErrorInvalidObject
	}
	p := cstr(path)
	switch {
	case strings.HasPrefix(p, "http://"), strings.HasPrefix(p, "https://"):
		return x.open(p)
	case strings.HasPrefix(p, "file://"):
		p = p[len("file://"):]
	}
	return x.open("file:" + p)
}

// setDataSourceFd(extractor, fd, offset, length): a part of a file, such as a
// clip inside a game's archive.
func goExtractorSetFd(h, fd, offset, length uintptr) int {
	x := extractors.get(h)
	if x == nil {
		return amediaErrorInvalidObject
	}
	file, err := os.Open(fmt.Sprintf("/proc/self/fd/%d", int32(fd))) // the caller may close its own
	if err != nil {
		return amediaErrorUnknown
	}
	st, err := file.Stat()
	if err != nil {
		file.Close()
		return amediaErrorUnknown
	}
	start, end := int64(offset), int64(offset)+int64(length)
	if end > st.Size() || end < start {
		end = st.Size()
	}
	return x.openPart(file, start, end)
}

func (x *extractor) openPart(file *os.File, start, end int64) int {
	x.mu.Lock()
	x.close()
	x.file = file
	x.mu.Unlock()
	return x.open(fmt.Sprintf("subfile,,start,%d,end,%d,,:file:/proc/self/fd/%d", start, end, file.Fd()))
}

func goExtractorSetCustom(h, source uintptr) int {
	x, d := extractors.get(h), dataSources.get(source)
	if x == nil || d == nil {
		return amediaErrorInvalidObject
	}
	f, err := d.file()
	if err != nil {
		fmt.Fprintf(os.Stderr, "hostabi: video: %v\n", err)
		return amediaErrorUnknown
	}
	size, _ := f.Seek(0, io.SeekEnd)
	return x.openPart(f, 0, size)
}

func goExtractorTrackCount(h uintptr) uintptr {
	if x := extractors.get(h); x != nil {
		return uintptr(len(x.tracks))
	}
	return 0
}

func goExtractorTrackFormat(h, i uintptr) uintptr {
	x := extractors.get(h)
	if x == nil || i >= uintptr(len(x.tracks)) {
		return 0
	}
	t := x.tracks[i]
	fh := goAMediaFormatNew()
	f := mediaFormatOf(fh)
	f.setString("mime", t.mime)
	num, den := int64(ld32(t.stream+ffmpeg.timeBase)), int64(ld32(t.stream+ffmpeg.timeBase+4))
	if d := ldI64(t.stream + ffmpeg.duration); d > 0 && den != 0 {
		f.longs["durationUs"] = d * num * 1000000 / den
	} else if d := containerDuration(x.ctx); d > 0 {
		f.longs["durationUs"] = d
	}
	if ld32(t.par+avParType) == avMediaVideo {
		f.ints["width"], f.ints["height"] = ld32(t.par+ffmpeg.width), ld32(t.par+ffmpeg.height)
		if n, d := ld32(t.stream+ffmpeg.frameRate), ld32(t.stream+ffmpeg.frameRate+4); n > 0 && d > 0 {
			f.ints["frame-rate"] = int32(math.Round(float64(n) / float64(d)))
		}
		f.ints["max-input-size"] = int32(inputSize(f.ints["width"], f.ints["height"]))
	} else {
		f.ints["sample-rate"], f.ints["channel-count"] = ld32(t.par+ffmpeg.rate), ld32(t.par+ffmpeg.channels)
	}
	// The codec gets this format, or a copy of it by handle, and needs what the
	// NDK's keys do not say.
	f.par = ff("avcodec_parameters_alloc")
	ff("avcodec_parameters_copy", f.par, t.par)
	return fh
}

// containerDuration is AVFormatContext.duration (microseconds); WebM files
// have no duration per track.
func containerDuration(ctx uintptr) int64 {
	off := uintptr(104)
	switch ffmpeg.avLayout {
	case avLayouts[58]:
		off = 1096
	case avLayouts[59], avLayouts[60]:
		off = 72
	}
	return ldI64(ctx + off)
}

func goExtractorSelect(h, i uintptr) int {
	x := extractors.get(h)
	if x == nil || i >= uintptr(len(x.tracks)) {
		return amediaErrorInvalidObject
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.tracks[i].selected = true
	return amediaOK
}

// next reads up to the next packet of a selected track, unless there is one.
func (x *extractor) next() bool {
	for !x.have && !x.end && x.ctx != 0 {
		if int32(ff("av_read_frame", x.ctx, x.pkt)) < 0 {
			x.end = true
			break
		}
		if t, ok := x.byID[ld32(x.pkt+avPacketStream)]; ok && x.tracks[t].selected {
			x.have = true
			break
		}
		ff("av_packet_unref", x.pkt)
	}
	return x.have
}

func (x *extractor) drop() {
	if x.have {
		ff("av_packet_unref", x.pkt)
		x.have = false
	}
}

func goExtractorAdvance(h uintptr) uintptr {
	x := extractors.get(h)
	if x == nil {
		return 0
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.next()
	x.drop()
	if x.next() {
		return 1
	}
	return 0
}

func goExtractorRead(h, buf, size uintptr) int {
	x := extractors.get(h)
	if x == nil {
		return -1
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if !x.next() {
		return -1
	}
	n := uintptr(ld32(x.pkt + avPacketSize))
	if n > size {
		fmt.Fprintf(os.Stderr, "hostabi: video: a sample of %d bytes does not fit the game's buffer (%d)\n", n, size)
		return amediaErrorUnknown
	}
	if n > 0 {
		copy(unsafe.Slice((*byte)(unsafe.Pointer(buf)), n), unsafe.Slice((*byte)(unsafe.Pointer(ldPtr(x.pkt+avPacketData))), n))
	}
	return int(n)
}

func goExtractorTime(h uintptr) int {
	x := extractors.get(h)
	if x == nil {
		return -1
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if !x.next() {
		return -1
	}
	t := x.tracks[x.byID[ld32(x.pkt+avPacketStream)]]
	pts := ldI64(x.pkt + avPacketPts)
	if pts == noTime {
		pts = ldI64(x.pkt + avPacketPts + 8) // dts
	}
	num, den := int64(ld32(t.stream+ffmpeg.timeBase)), int64(ld32(t.stream+ffmpeg.timeBase+4))
	if pts == noTime || den == 0 {
		return 0
	}
	return int(max(pts*num*1000000/den, 0))
}

func goExtractorTrack(h uintptr) int {
	x := extractors.get(h)
	if x == nil {
		return -1
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if !x.next() {
		return -1
	}
	return x.byID[ld32(x.pkt+avPacketStream)]
}

// seekTo(extractor, microseconds, mode): 0 previous, 1 next, 2 closest key
// frame.
func goExtractorSeek(h, us, mode uintptr) int {
	x := extractors.get(h)
	if x == nil || x.ctx == 0 {
		return amediaErrorInvalidObject
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.drop()
	x.end = false
	lo, hi := int64(math.MinInt64), int64(math.MaxInt64)
	switch mode {
	case 0:
		hi = int64(us)
	case 1:
		lo = int64(us)
	}
	stream := -1
	r := int32(ff("avformat_seek_file", x.ctx, uintptr(stream), uintptr(lo), us, uintptr(hi), 0))
	if r < 0 { // no key frame on that side
		r = int32(ff("avformat_seek_file", x.ctx, uintptr(stream), 1<<63, us, 1<<63-1, 0))
	}
	mediaLog("seek to %d us, mode %d: %d", int64(us), mode, r)
	if r < 0 {
		return amediaErrorUnknown
	}
	return amediaOK
}

// --- AMediaCodec ----------------------------------------------------------

type codecFrame struct {
	used  bool
	end   bool    // the end of the stream
	out   bool    // the game has it
	frame uintptr // AVFrame of a picture
	pts   int64
	pcm   []byte // sound; its memory is used again, as nothing collects it
}

type codec struct {
	mu      sync.Mutex
	mime    string
	par     uintptr // AVCodecParameters
	ctx     uintptr // AVCodecContext, while started
	video   bool
	surface *videoSurface

	inputs    [codecInputs][]byte
	inputBusy [codecInputs]bool
	waiting   []uintptr // packets the decoder has not taken; 0 is the end
	frames    [codecMaxFrames]codecFrame
	order     []int // indexes of frames not yet handed out, oldest first
	ended     bool

	formatSent    bool
	width, height int32
	rate, chans   int32
}

var codecs handles[codec]

func inputSize(w, h int32) int { return max(int(w)*int(h)*3/2, 1<<18) }

func goCodecNew(mime uintptr) uintptr {
	m := cstr(mime)
	if !ffmpegReady() {
		return 0
	}
	for _, known := range avMimes {
		if known == m {
			return codecs.add(&codec{mime: m, video: strings.HasPrefix(m, "video/")})
		}
	}
	fmt.Fprintf(os.Stderr, "hostabi: video: no decoder for %s\n", m)
	return 0
}

func goCodecDelete(h uintptr) int {
	c := codecs.take(h)
	if c == nil {
		return amediaErrorInvalidObject
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.close()
	if c.par != 0 {
		ff("avcodec_parameters_free", addrOf(&c.par))
	}
	return amediaOK
}

// configure(codec, format, surface, crypto, flags)
func goCodecConfigure(h, format, window, crypto, flags uintptr) int {
	c, f := codecs.get(h), mediaFormatOf(format)
	if c == nil || f == nil || f.par == 0 {
		return amediaErrorInvalidObject
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.par == 0 {
		c.par = ff("avcodec_parameters_alloc")
	}
	ff("avcodec_parameters_copy", c.par, f.par)
	c.width, c.height = f.ints["width"], f.ints["height"]
	c.rate, c.chans = f.ints["sample-rate"], f.ints["channel-count"]
	c.surface = videoSurfaceOf(window)
	mediaLog("codec %s: %dx%d, %d Hz, %d channels, window %#x (known: %v)", c.mime, c.width, c.height, c.rate, c.chans, window, c.surface != nil)
	return amediaOK
}

func goCodecSetSurface(h, window uintptr) int {
	c := codecs.get(h)
	if c == nil {
		return amediaErrorInvalidObject
	}
	c.mu.Lock()
	c.surface = videoSurfaceOf(window)
	c.mu.Unlock()
	return amediaOK
}

func goCodecStart(h uintptr) int {
	c := codecs.get(h)
	if c == nil {
		return amediaErrorInvalidObject
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.par == 0 {
		return amediaErrorInvalidObject
	}
	if c.ctx != 0 {
		return amediaOK
	}
	dec := ff("avcodec_find_decoder", uintptr(uint32(ld32(c.par+avParCodecID))))
	if dec == 0 {
		fmt.Fprintf(os.Stderr, "hostabi: video: this PC's FFmpeg cannot decode %s\n", c.mime)
		return amediaErrorUnsupported
	}
	c.ctx = ff("avcodec_alloc_context3", dec)
	ff("avcodec_parameters_to_context", c.ctx, c.par)
	ff("av_opt_set", c.ctx, CString("threads"), CString("2"), 0)
	if r := int32(ff("avcodec_open2", c.ctx, dec, 0)); r < 0 {
		fmt.Fprintf(os.Stderr, "hostabi: video: the decoder for %s does not start (%d)\n", c.mime, r)
		ff("avcodec_free_context", addrOf(&c.ctx))
		return amediaErrorUnknown
	}
	size := 1 << 16
	if c.video {
		size = inputSize(c.width, c.height)
	}
	for i := range c.inputs {
		if len(c.inputs[i]) < size {
			c.inputs[i] = make([]byte, size)
		}
	}
	return amediaOK
}

// clear forgets everything in flight.
func (c *codec) clear() {
	for _, p := range c.waiting {
		if p != 0 {
			ffFree("av_packet_free", p)
		}
	}
	for i := range c.frames {
		if c.frames[i].frame != 0 {
			ffFree("av_frame_free", c.frames[i].frame)
		}
		c.frames[i] = codecFrame{pcm: c.frames[i].pcm[:0]}
	}
	c.waiting, c.order, c.ended = c.waiting[:0], c.order[:0], false
	c.inputBusy = [codecInputs]bool{}
}

func (c *codec) close() {
	c.clear()
	if c.ctx != 0 {
		ff("avcodec_free_context", addrOf(&c.ctx))
	}
}

func goCodecStop(h uintptr) int {
	c := codecs.get(h)
	if c == nil {
		return amediaErrorInvalidObject
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.close()
	c.formatSent = false
	return amediaOK
}

func goCodecFlush(h uintptr) int {
	c := codecs.get(h)
	if c == nil {
		return amediaErrorInvalidObject
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clear()
	if c.ctx != 0 {
		ff("avcodec_flush_buffers", c.ctx)
	}
	return amediaOK
}

func goCodecDequeueInput(h, timeout uintptr) int {
	c := codecs.get(h)
	if c == nil {
		return amediaErrorInvalidObject
	}
	for end := time.Now().Add(mediaWait(timeout)); ; {
		c.mu.Lock()
		if c.ctx != 0 {
			c.decode()
			for i := range c.inputBusy {
				if !c.inputBusy[i] && len(c.waiting) < codecInputs {
					c.inputBusy[i] = true
					c.mu.Unlock()
					return i
				}
			}
		}
		c.mu.Unlock()
		if !time.Now().Before(end) {
			return amediacodecTryAgainLater
		}
		kernelSleep(time.Millisecond)
	}
}

// mediaWait is how long a dequeue may wait: microseconds, negative for ever
// (a second here; callers ask again).
func mediaWait(us uintptr) time.Duration {
	if int64(us) < 0 {
		return time.Second
	}
	return min(time.Duration(us)*time.Microsecond, time.Second)
}

func goCodecInputBuffer(h, i, size uintptr) uintptr {
	c := codecs.get(h)
	if c == nil || i >= codecInputs || len(c.inputs[i]) == 0 {
		return 0
	}
	if size != 0 {
		*(*uintptr)(unsafe.Pointer(size)) = uintptr(len(c.inputs[i]))
	}
	return addrOf(&c.inputs[i][0])
}

// queueInputBuffer(codec, index, offset, size, time, flags)
func goCodecQueueInput(h, i, offset, size, pts, flags uintptr) int {
	c := codecs.get(h)
	if c == nil || i >= codecInputs {
		return amediaErrorInvalidObject
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ctx == 0 || offset+size > uintptr(len(c.inputs[i])) {
		return amediaErrorInvalidObject
	}
	if size > 0 {
		p := ff("av_packet_alloc")
		if int32(ff("av_new_packet", p, size)) < 0 {
			return amediaErrorUnknown
		}
		copy(unsafe.Slice((*byte)(unsafe.Pointer(ldPtr(p+avPacketData))), size), c.inputs[i][offset:])
		*(*int64)(unsafe.Pointer(p + avPacketPts)) = int64(pts)
		c.waiting = append(c.waiting, p)
	}
	if uint32(flags)&codecFlagEndOfStream != 0 {
		c.waiting = append(c.waiting, 0)
	}
	c.inputBusy[i] = false
	c.decode()
	return amediaOK
}

// decode moves data through the decoder as far as there is room.
func (c *codec) decode() {
	for {
		moved := false
		for slot := range c.frames {
			if c.frames[slot].used || c.ended {
				continue
			}
			fr := ff("av_frame_alloc")
			r := int32(ff("avcodec_receive_frame", c.ctx, fr))
			if r == avErrorEOF {
				c.ended = true
			}
			if r < 0 {
				ffFree("av_frame_free", fr)
				if !c.ended {
					break
				}
				fr = 0
			}
			f := codecFrame{used: true, end: fr == 0, pcm: c.frames[slot].pcm[:0]}
			if fr != 0 {
				f.pts = ldI64(fr + avFramePts)
				if c.video {
					f.frame = fr
				} else {
					f.pcm = c.pcm(fr, f.pcm)
					ffFree("av_frame_free", fr)
				}
			}
			c.frames[slot] = f
			c.order = append(c.order, slot)
			moved = true
		}
		for len(c.waiting) > 0 {
			p := c.waiting[0]
			if r := int32(ff("avcodec_send_packet", c.ctx, p)); r == avErrorAgain {
				break
			} else if r < 0 {
				mediaLog("%s: a packet does not decode (%d)", c.mime, r)
			}
			if p != 0 {
				ffFree("av_packet_free", p)
			}
			c.waiting = append(c.waiting[:0], c.waiting[1:]...)
			moved = true
		}
		if !moved {
			return
		}
	}
}

// pcm is a sound frame as interleaved 16-bit samples, in out if it fits.
func (c *codec) pcm(fr uintptr, out []byte) []byte {
	n, ch := int(ld32(fr+avFrameSamples)), int(c.chans)
	if n*ch == 0 {
		return out[:0]
	}
	if cap(out) < n*ch*2 {
		out = make([]byte, n*ch*2)
	}
	out = out[:n*ch*2]
	clear(out)
	planes := ldPtr(fr + avFrameExtData)
	sample := func(v float32) int16 { return int16(max(-32768, min(32767, math.Round(float64(v)*32768)))) }
	dst := unsafe.Slice((*int16)(unsafe.Pointer(unsafe.SliceData(out))), n*ch)
	switch format := ld32(fr + avFrameFormat); format {
	case avSampleS16:
		copy(dst, unsafe.Slice((*int16)(unsafe.Pointer(ldPtr(planes))), n*ch))
	case avSampleFlt:
		for i, v := range unsafe.Slice((*float32)(unsafe.Pointer(ldPtr(planes))), n*ch) {
			dst[i] = sample(v)
		}
	case avSampleS16P, avSampleFltP:
		for k := 0; k < ch; k++ {
			p := ldPtr(planes + uintptr(k)*8)
			if format == avSampleS16P {
				for i, v := range unsafe.Slice((*int16)(unsafe.Pointer(p)), n) {
					dst[i*ch+k] = v
				}
				continue
			}
			for i, v := range unsafe.Slice((*float32)(unsafe.Pointer(p)), n) {
				dst[i*ch+k] = sample(v)
			}
		}
	default:
		mediaLog("sound format %d is not known: silence", format)
	}
	return out
}

// dequeueOutputBuffer(codec, *{int32 offset, size; int64 time; uint32 flags}, timeout)
func goCodecDequeueOutput(h, info, timeout uintptr) int {
	c := codecs.get(h)
	if c == nil {
		return amediaErrorInvalidObject
	}
	for end := time.Now().Add(mediaWait(timeout)); ; {
		c.mu.Lock()
		if c.ctx != 0 {
			c.decode()
			if len(c.order) > 0 {
				defer c.mu.Unlock()
				return c.output(info)
			}
		}
		c.mu.Unlock()
		if !time.Now().Before(end) {
			return amediacodecTryAgainLater
		}
		kernelSleep(time.Millisecond)
	}
}

func (c *codec) output(info uintptr) int {
	i := c.order[0]
	f := &c.frames[i]
	if f.frame != 0 {
		if w, h := ld32(f.frame+avFrameWidth), ld32(f.frame+avFrameHeight); w != c.width || h != c.height {
			c.width, c.height, c.formatSent = w, h, false
		}
	}
	if !c.formatSent {
		c.formatSent = true
		return codecInfoFormatChanged
	}
	c.order = append(c.order[:0], c.order[1:]...)
	f.out = true
	size, flags := int32(len(f.pcm)), uint32(0)
	if f.frame != 0 {
		size = c.width * c.height * 3 / 2
	} else if f.end {
		flags = codecFlagEndOfStream
	}
	*(*struct {
		offset, size int32
		pts          int64
		flags        uint32
	})(unsafe.Pointer(info)) = struct {
		offset, size int32
		pts          int64
		flags        uint32
	}{0, size, f.pts, flags}
	return i
}

func (c *codec) taken(i uintptr) *codecFrame {
	if i >= codecMaxFrames || !c.frames[i].out {
		return nil
	}
	return &c.frames[i]
}

func goCodecOutputBuffer(h, i, size uintptr) uintptr {
	c := codecs.get(h)
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	f := c.taken(i)
	if f == nil || len(f.pcm) == 0 { // pictures only go to the surface
		return 0
	}
	if size != 0 {
		*(*uintptr)(unsafe.Pointer(size)) = uintptr(len(f.pcm))
	}
	return addrOf(&f.pcm[0])
}

func goCodecOutputFormat(h uintptr) uintptr {
	c := codecs.get(h)
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	fh := goAMediaFormatNew()
	f := mediaFormatOf(fh)
	if c.video {
		f.setString("mime", "video/raw")
		f.ints["width"], f.ints["height"] = c.width, c.height
		f.ints["stride"], f.ints["slice-height"] = c.width, c.height
		f.ints["color-format"] = colorFormatYUV420Planar
		f.ints["crop-left"], f.ints["crop-top"] = 0, 0
		f.ints["crop-right"], f.ints["crop-bottom"] = c.width-1, c.height-1
	} else {
		f.setString("mime", "audio/raw")
		f.ints["sample-rate"], f.ints["channel-count"], f.ints["pcm-encoding"] = c.rate, c.chans, audioPCM16
	}
	return fh
}

// releaseOutputBuffer(codec, index, render)
func goCodecRelease(h, i, render uintptr) int {
	c := codecs.get(h)
	if c == nil {
		return amediaErrorInvalidObject
	}
	c.mu.Lock()
	f := c.taken(i)
	if f == nil {
		c.mu.Unlock()
		return amediaErrorInvalidObject
	}
	frame, pts, surface, par := f.frame, f.pts, c.surface, c.par
	*f = codecFrame{pcm: f.pcm[:0]}
	c.mu.Unlock()
	if frame != 0 {
		if render&0xff != 0 && surface != nil {
			surface.show(frame, pts, ld32(par+ffmpeg.space), ld32(par+ffmpeg.rng))
		}
		ffFree("av_frame_free", frame)
	}
	return amediaOK
}
