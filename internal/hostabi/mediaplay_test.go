package hostabi

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
	"unsafe"
)

// testClip makes a 2-second video (30 pictures a second, a 440 Hz tone) with the ffmpeg
// program, or skips the test where there is none.
func testClip(t *testing.T, name string, codecArgs ...string) string {
	if dir := os.Getenv("TEST_CLIPS"); dir != "" && ffmpegReady() { // ready made, for a sandbox without the program
		return filepath.Join(dir, name)
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil || !ffmpegReady() {
		t.Skip("no FFmpeg")
	}
	out := filepath.Join(t.TempDir(), name)
	args := append([]string{"-v", "error", "-f", "lavfi", "-i", "testsrc2=s=320x180:r=30:d=2", "-f", "lavfi", "-i", "sine=440:d=2"}, codecArgs...)
	if b, err := exec.Command("ffmpeg", append(args, out)...).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg cannot make the clip: %v %s", err, b)
	}
	return out
}

type testBufferInfo struct {
	offset, size int32
	pts          int64
	flags        uint32
}

// playTrack runs one track through extractor and codec as a player does.
func playTrack(t *testing.T, x uintptr, track int, seek int64) (pts []int64, bytes, loud int) {
	f := goExtractorTrackFormat(x, uintptr(track))
	defer goAMediaFormatDelete(f)
	mime := mediaFormatOf(f).strs["mime"]
	c := goCodecNew(uintptr(unsafe.Pointer(&mime[0])))
	if c == 0 {
		t.Fatalf("no codec for %s", mime)
	}
	defer goCodecDelete(c)
	if r := goCodecConfigure(c, f, 0, 0, 0); r != 0 {
		t.Fatalf("configure: %d", r)
	}
	if r := goCodecStart(c); r != 0 {
		t.Fatalf("start: %d", r)
	}
	goExtractorSelect(x, uintptr(track))
	if r := goExtractorSeek(x, uintptr(seek), 0); r != 0 {
		t.Fatalf("seek: %d", r)
	}
	info := new(testBufferInfo)
	sent := false
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); {
		if !sent {
			if i := goCodecDequeueInput(c, 0); i >= 0 {
				buf := goCodecInputBuffer(c, uintptr(i), 0)
				n := goExtractorRead(x, buf, uintptr(len(codecs.get(c).inputs[i])))
				if n < 0 {
					goCodecQueueInput(c, uintptr(i), 0, 0, 0, codecFlagEndOfStream)
					sent = true
				} else {
					goCodecQueueInput(c, uintptr(i), 0, uintptr(n), uintptr(goExtractorTime(x)), 0)
					goExtractorAdvance(x)
				}
			}
		}
		i := goCodecDequeueOutput(c, uintptr(unsafe.Pointer(info)), 1000)
		if i < 0 {
			continue
		}
		if info.flags&codecFlagEndOfStream != 0 {
			return
		}
		pts = append(pts, info.pts)
		if b := goCodecOutputBuffer(c, uintptr(i), 0); b != 0 {
			bytes += int(info.size)
			for _, v := range unsafe.Slice((*int16)(unsafe.Pointer(b)), info.size/2) {
				loud = max(loud, int(v))
			}
		}
		if r := goCodecRelease(c, uintptr(i), 0); r != 0 {
			t.Fatalf("release: %d", r)
		}
	}
	t.Fatal("the end of the stream never came")
	return
}

func checkClip(t *testing.T, x uintptr) {
	n := int(goExtractorTrackCount(x))
	if n != 2 {
		t.Fatalf("%d tracks, want 2", n)
	}
	for i := 0; i < n; i++ {
		f := goExtractorTrackFormat(x, uintptr(i))
		m := mediaFormatOf(f)
		if d := m.longs["durationUs"]; d < 1900000 || d > 2200000 {
			t.Errorf("track %d: %d us long", i, d)
		}
		video := m.ints["width"] != 0
		if video && (m.ints["width"] != 320 || m.ints["height"] != 180 || m.ints["frame-rate"] != 30) {
			t.Errorf("video format %v", m.ints)
		}
		if !video && (m.ints["sample-rate"] < 44100 || m.ints["channel-count"] != 1) {
			t.Errorf("sound format %v", m.ints)
		}
		goAMediaFormatDelete(f)
	}
}

func openClip(t *testing.T, path string) uintptr {
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := f.Stat()
	x := goExtractorNew()
	if r := goExtractorSetFd(x, f.Fd(), 0, uintptr(st.Size())); r != 0 {
		t.Fatalf("setDataSourceFd: %d", r)
	}
	f.Close() // the extractor has its own
	return x
}

func testPlay(t *testing.T, path string) {
	x := openClip(t, path)
	checkClip(t, x)
	goExtractorDelete(x)
	for track := 0; track < 2; track++ {
		x := openClip(t, path) // each with one track selected
		pts, bytes, loud := playTrack(t, x, track, 0)
		if bytes == 0 { // the pictures
			if len(pts) != 60 {
				t.Errorf("%d pictures, want 60", len(pts))
			}
			for i, p := range pts {
				if want := int64(i) * 1000000 / 30; p < want-2000 || p > want+2000 {
					t.Fatalf("picture %d at %d us, want %d", i, p, want)
				}
			}
		} else if bytes < 44100*2*19/10 || loud < 1000 {
			t.Errorf("%d bytes of sound, loudest %d", bytes, loud)
		}
		goExtractorDelete(x)
	}
}

func TestPlayMP4(t *testing.T) {
	testPlay(t, testClip(t, "a.mp4", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac"))
}

func TestPlayWebM(t *testing.T) {
	testPlay(t, testClip(t, "a.webm", "-c:v", "libvpx", "-b:v", "500k", "-c:a", "libvorbis"))
}

// A clip inside a larger file, as games keep them in their archives.
func TestPlayPartOfFile(t *testing.T) {
	clip, err := os.ReadFile(testClip(t, "a.mp4", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac"))
	if err != nil {
		t.Fatal(err)
	}
	const before = 12345
	p := filepath.Join(t.TempDir(), "archive")
	os.WriteFile(p, append(append(make([]byte, before), clip...), make([]byte, 999)...), 0o600)
	f, _ := os.Open(p)
	defer f.Close()
	x := goExtractorNew()
	defer goExtractorDelete(x)
	if r := goExtractorSetFd(x, f.Fd(), before, uintptr(len(clip))); r != 0 {
		t.Fatalf("setDataSourceFd: %d", r)
	}
	checkClip(t, x)
	pts, _, _ := playTrack(t, x, 0, 1500000) // from the key frame before 1.5 s
	if len(pts) == 0 || pts[0] > 1500000 {
		t.Errorf("after a seek to 1.5 s: %d pictures from %v", len(pts), pts)
	}
}

func TestBrokenVideo(t *testing.T) {
	if !ffmpegReady() {
		t.Skip("no FFmpeg")
	}
	p := filepath.Join(t.TempDir(), "x.mp4")
	os.WriteFile(p, []byte("this is not a video"), 0o600)
	f, _ := os.Open(p)
	defer f.Close()
	x := goExtractorNew()
	defer goExtractorDelete(x)
	if goExtractorSetFd(x, f.Fd(), 0, 19) == 0 {
		t.Error("opened")
	}
	if goExtractorTrackCount(x) != 0 || goExtractorTime(x) != -1 {
		t.Error("a broken video has tracks")
	}
}

// The same through the entry points an x86-64 game calls, on its stack.
func TestPlayAsGame(t *testing.T) {
	path := testClip(t, "a.mp4", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac")
	fn := map[string]uintptr{}
	for name, f := range map[string]any{"new": goExtractorNew, "path": goExtractorSetPath, "format": goExtractorTrackFormat,
		"select": goExtractorSelect, "read": goExtractorRead, "time": goExtractorTime, "advance": goExtractorAdvance,
		"codec": goCodecNew, "configure": goCodecConfigure, "start": goCodecStart, "in": goCodecDequeueInput,
		"inbuf": goCodecInputBuffer, "queue": goCodecQueueInput, "out": goCodecDequeueOutput, "release": goCodecRelease,
		"delete": goCodecDelete, "close": goExtractorDelete} {
		fn[name] = mkThunk(funcAddr(f))
	}
	arenaMakeExec()
	call := func(name string, a ...uintptr) int {
		var b [8]uintptr
		copy(b[:], a)
		return CallGuestInt8(fn[name], b[0], b[1], b[2], b[3], b[4], b[5], b[6], b[7])
	}
	x := uintptr(call("new"))
	if r := call("path", x, CString(path)); r != 0 {
		t.Fatalf("setDataSource: %d", r)
	}
	f := uintptr(call("format", x, 0))
	c := uintptr(call("codec", CString("video/avc")))
	if call("configure", c, f, 0, 0, 0) != 0 || call("start", c) != 0 || call("select", x, 0) != 0 {
		t.Fatal("the codec does not start")
	}
	info := new(testBufferInfo)
	pictures, sent, last := 0, false, int64(-1)
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); {
		if i := call("in", c, 0); i >= 0 && !sent {
			n := call("read", x, uintptr(call("inbuf", c, uintptr(i), 0)), 1<<18)
			if sent = n < 0; sent {
				call("queue", c, uintptr(i), 0, 0, 0, codecFlagEndOfStream)
			} else {
				call("queue", c, uintptr(i), 0, uintptr(n), uintptr(call("time", x)), 0)
				call("advance", x)
			}
		}
		i := call("out", c, uintptr(unsafe.Pointer(info)), 1000)
		if i < 0 {
			continue
		}
		if info.flags&codecFlagEndOfStream != 0 {
			break
		}
		if info.pts <= last {
			t.Errorf("picture at %d us after one at %d", info.pts, last)
		}
		last = info.pts
		pictures++
		call("release", c, uintptr(i), 0)
	}
	call("delete", c)
	call("close", x)
	if pictures != 60 {
		t.Errorf("%d pictures, want 60", pictures)
	}
}
