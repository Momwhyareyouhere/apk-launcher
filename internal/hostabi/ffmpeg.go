package hostabi

import (
	"fmt"
	"os"
	"sync"
	"unsafe"
)

// The PC's FFmpeg, loaded when a game first opens a video: it reads the file
// and decodes it behind the NDK's AMediaExtractor and AMediaCodec
// (mediaplay.go). Its functions are called by name; the few struct fields that
// have no function are read at offsets measured from the headers of FFmpeg 4.4,
// 5.1, 6.1, 7.1, 8.0 and 9 (libavformat 58 to 63).

const (
	avErrorAgain = -11
	avErrorEOF   = -541478725

	avMediaVideo, avMediaAudio = 0, 1

	avFormatNbStreams, avFormatStreams = 44, 48 // AVFormatContext

	avParType, avParCodecID = 0, 4 // AVCodecParameters

	avPacketPts, avPacketData, avPacketSize, avPacketStream, avPacketFlags = 8, 24, 32, 36, 40

	avFrameData, avFrameLinesize, avFrameExtData, avFrameWidth, avFrameHeight = 0, 64, 96, 104, 108
	avFrameSamples, avFrameFormat, avFramePts                                 = 112, 116, 136

	// AVSampleFormat
	avSampleS16, avSampleFlt, avSampleS16P, avSampleFltP = 1, 3, 6, 8
)

// avLayout is where the fields that moved between versions are.
type avLayout struct {
	par, timeBase, duration, frameRate, disposition uintptr // AVStream
	width, height, space, rng, rate, channels       uintptr // AVCodecParameters
}

var avLayouts = map[int]avLayout{
	58: {208, 24, 40, 80, 56, 56, 60, 88, 76, 116, 112},
	59: {208, 16, 32, 72, 48, 56, 60, 88, 76, 116, 112},
	60: {16, 32, 48, 88, 64, 56, 60, 88, 76, 116, 148},
	61: {16, 32, 48, 88, 64, 72, 76, 112, 100, 152, 132},
	62: {16, 32, 48, 88, 64, 72, 76, 112, 100, 152, 132},
	63: {16, 32, 48, 88, 64, 72, 76, 112, 100, 152, 132},
}

var ffmpeg struct {
	once sync.Once
	ok   bool
	avLayout
	fn map[string]uintptr
}

// ffmpegReady loads FFmpeg on first use and reports whether there is one.
func ffmpegReady() bool {
	f := &ffmpeg
	f.once.Do(func() {
		names := [4][]string{
			{"avformat_open_input", "avformat_find_stream_info", "avformat_close_input", "av_read_frame", "avformat_seek_file"},
			{"avcodec_find_decoder", "avcodec_alloc_context3", "avcodec_free_context", "avcodec_parameters_to_context",
				"avcodec_parameters_alloc", "avcodec_parameters_copy", "avcodec_parameters_free", "avcodec_open2",
				"avcodec_send_packet", "avcodec_receive_frame", "avcodec_flush_buffers", "avcodec_get_name",
				"av_packet_alloc", "av_packet_free", "av_packet_unref", "av_new_packet"},
			{"av_frame_alloc", "av_frame_free", "av_opt_set", "av_opt_set_int", "av_get_pix_fmt", "av_log_set_level", "av_dict_set", "av_dict_free"},
			{"sws_alloc_context", "sws_init_context", "sws_freeContext", "sws_scale", "sws_getCoefficients", "sws_setColorspaceDetails"},
		}
		for v := 63; v >= 58; v-- { // the versions of a release belong together
			libs := [4]string{fmt.Sprintf("libavformat.so.%d", v), fmt.Sprintf("libavcodec.so.%d", v),
				fmt.Sprintf("libavutil.so.%d", v-2), fmt.Sprintf("libswscale.so.%d", v-53)}
			fn := map[string]uintptr{}
			for i, lib := range libs {
				h := hostDlopen(lib, rtldNow)
				if h == 0 {
					fn = nil
					break
				}
				for _, n := range names[i] {
					fn[n] = hostDlsym(h, n)
				}
			}
			complete := fn != nil
			for _, a := range fn {
				complete = complete && a != 0
			}
			if complete {
				f.fn, f.avLayout, f.ok = fn, avLayouts[v], true
				ff("av_log_set_level", 16) // AV_LOG_ERROR
				return
			}
		}
		fmt.Fprintln(os.Stderr, "hostabi: video: no FFmpeg on this PC (libavformat 58 to 63): videos do not play")
	})
	return f.ok
}

// ff calls one of FFmpeg's functions.
func ff(name string, args ...uintptr) uintptr {
	var a [9]uintptr
	copy(a[:], args)
	return callHostC(ffmpeg.fn[name], &a)
}

// ffFree calls a function that takes the address of a pointer, frees what it
// points to and clears it. The pointer is in memory that does not move, which a
// local variable's (on a Go stack) could.
func ffFree(name string, p uintptr) {
	cell := freeCells.Get().(*uintptr)
	*cell = p
	ff(name, uintptr(unsafe.Pointer(cell)))
	freeCells.Put(cell)
}

var freeCells = sync.Pool{New: func() any { return new(uintptr) }}

func ld32(p uintptr) int32       { return *(*int32)(unsafe.Pointer(p)) }
func ldPtr(p uintptr) uintptr    { return *(*uintptr)(unsafe.Pointer(p)) }
func ldI64(p uintptr) int64      { return *(*int64)(unsafe.Pointer(p)) }
func addrOf[T any](p *T) uintptr { return uintptr(unsafe.Pointer(p)) }
