package main

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"apk-launcher/internal/hostabi"
)

// Java I/O with real behaviour, for what Unity reads through JNI: the APK as a
// java.util.zip.ZipFile, files of its assets/ folder (AssetManager.open), the
// streams both give, and the helpers Unity reads a whole stream with
// (java.util.Scanner) or builds text with (java.lang.StringBuilder).

var javaIO struct {
	sync.Mutex
	apk     *zip.ReadCloser
	files   map[string]*zip.File // name in the APK -> entry
	entries map[uintptr]*zip.File
	streams map[uintptr]*javaStream
	text    map[uintptr]*strings.Builder
}

type javaStream struct {
	data []byte
	pos  int
}

var traceIO = os.Getenv("UNITYRT_TRACE_IO") != ""

// javaFilePaths: java.io.File objects the runtime made (javaFile) -> path.
// A File the engine made itself takes its path from its constructor:
// File(String path) or File(File parent, String child).
var javaFilePaths sync.Map

func filePath(obj uintptr) string {
	if p, ok := javaFilePaths.Load(obj); ok {
		return p.(string)
	}
	a := hostabi.ConstructorArgs(obj)
	if s, ok := hostabi.JavaStringValue(a[0]); ok {
		if child, ok := hostabi.JavaStringValue(a[1]); ok {
			return filepath.Join(s, child) // File(String parent, String child)
		}
		return s
	}
	if parent, ok := javaFilePaths.Load(a[0]); ok {
		return filepath.Join(parent.(string), jstr(a[1]))
	}
	if a[0] != 0 {
		return filepath.Join(filePath(a[0]), jstr(a[1]))
	}
	return ""
}

func seedJavaFile() {
	str := hostabi.NewJavaString
	answer := func(name string, f func(path string, sig string, a [3]uintptr) uintptr) {
		hostabi.SetFakeMethodCallFunc("java/io/File", name, func(obj uintptr, sig string, a [3]uintptr) uintptr {
			p := filePath(obj)
			v := f(p, sig, a)
			ioLog("File(%q).%s -> %#x", p, name, v)
			return v
		})
	}
	bool01 := func(b bool) uintptr {
		if b {
			return 1
		}
		return 0
	}
	for _, m := range []string{"getPath", "getAbsolutePath", "getCanonicalPath", "toString"} {
		answer(m, func(p, _ string, _ [3]uintptr) uintptr { return str(p) })
	}
	answer("getName", func(p, _ string, _ [3]uintptr) uintptr { return str(filepath.Base(p)) })
	answer("getParent", func(p, _ string, _ [3]uintptr) uintptr { return str(filepath.Dir(p)) })
	answer("getParentFile", func(p, _ string, _ [3]uintptr) uintptr {
		f := hostabi.NewFakeObject("java/io/File")
		javaFilePaths.Store(f, filepath.Dir(p))
		return f
	})
	answer("exists", func(p, _ string, _ [3]uintptr) uintptr { _, err := os.Stat(p); return bool01(err == nil) })
	answer("isDirectory", func(p, _ string, _ [3]uintptr) uintptr {
		st, err := os.Stat(p)
		return bool01(err == nil && st.IsDir())
	})
	answer("isFile", func(p, _ string, _ [3]uintptr) uintptr {
		st, err := os.Stat(p)
		return bool01(err == nil && st.Mode().IsRegular())
	})
	answer("canRead", func(p, _ string, _ [3]uintptr) uintptr { _, err := os.Stat(p); return bool01(err == nil) })
	answer("canWrite", func(p, _ string, _ [3]uintptr) uintptr { _, err := os.Stat(p); return bool01(err == nil) })
	answer("length", func(p, _ string, _ [3]uintptr) uintptr {
		if st, err := os.Stat(p); err == nil {
			return uintptr(st.Size())
		}
		return 0
	})
	answer("mkdir", func(p, _ string, _ [3]uintptr) uintptr { return bool01(os.Mkdir(p, 0o755) == nil) })
	answer("mkdirs", func(p, _ string, _ [3]uintptr) uintptr { return bool01(os.MkdirAll(p, 0o755) == nil) })
	answer("delete", func(p, _ string, _ [3]uintptr) uintptr { return bool01(os.Remove(p) == nil) })
	answer("getFreeSpace", func(string, string, [3]uintptr) uintptr { return 8 << 30 })
	answer("getUsableSpace", func(string, string, [3]uintptr) uintptr { return 8 << 30 })
	answer("getTotalSpace", func(string, string, [3]uintptr) uintptr { return 32 << 30 })
}

func ioLog(format string, args ...any) {
	if traceIO {
		fmt.Fprintf(os.Stderr, "unityrt: java io: "+format+"\n", args...)
	}
}

// newStream makes a java.io.InputStream that reads data.
func newStream(data []byte) uintptr {
	s := hostabi.NewFakeObject("java/io/InputStream")
	javaIO.Lock()
	javaIO.streams[s] = &javaStream{data: data}
	javaIO.Unlock()
	return s
}

func readEntry(f *zip.File) []byte {
	r, err := f.Open()
	if err != nil {
		return nil
	}
	defer r.Close()
	data, _ := io.ReadAll(r)
	return data
}

func jstr(h uintptr) string {
	s, _ := hostabi.JavaStringValue(h)
	return s
}

func seedJavaIO(apkPath string) error {
	z, err := zip.OpenReader(apkPath)
	if err != nil {
		return err
	}
	javaIO.apk = z
	javaIO.files = map[string]*zip.File{}
	for _, f := range z.File {
		javaIO.files[f.Name] = f
	}
	javaIO.entries = map[uintptr]*zip.File{}
	javaIO.streams = map[uintptr]*javaStream{}
	javaIO.text = map[uintptr]*strings.Builder{}
	seedJavaFile()

	// ---- java.util.zip.ZipFile: every one Unity opens is the APK
	hostabi.SetFakeMethodCallFunc("java/util/zip/ZipFile", "getEntry", func(obj uintptr, sig string, a [3]uintptr) uintptr {
		name := jstr(a[0])
		f, ok := javaIO.files[name]
		ioLog("ZipFile.getEntry(%q): %v", name, ok)
		if !ok {
			return 0
		}
		e := hostabi.NewFakeObject("java/util/zip/ZipEntry")
		javaIO.Lock()
		javaIO.entries[e] = f
		javaIO.Unlock()
		return e
	})
	hostabi.SetFakeMethodCallFunc("java/util/zip/ZipFile", "getInputStream", func(obj uintptr, sig string, a [3]uintptr) uintptr {
		javaIO.Lock()
		f := javaIO.entries[a[0]]
		javaIO.Unlock()
		if f == nil {
			return 0
		}
		ioLog("ZipFile.getInputStream(%q)", f.Name)
		return newStream(readEntry(f))
	})
	hostabi.SetFakeMethodCallFunc("java/util/zip/ZipFile", "close", func(uintptr, string, [3]uintptr) uintptr { return 0 })
	entry := func(obj uintptr) *zip.File {
		javaIO.Lock()
		defer javaIO.Unlock()
		return javaIO.entries[obj]
	}
	hostabi.SetFakeMethodCallFunc("java/util/zip/ZipEntry", "getName", func(obj uintptr, _ string, _ [3]uintptr) uintptr {
		if f := entry(obj); f != nil {
			return hostabi.NewJavaString(f.Name)
		}
		return 0
	})
	hostabi.SetFakeMethodCallFunc("java/util/zip/ZipEntry", "getSize", func(obj uintptr, _ string, _ [3]uintptr) uintptr {
		if f := entry(obj); f != nil {
			return uintptr(f.UncompressedSize64)
		}
		return 0
	})
	hostabi.SetFakeMethodCallFunc("java/util/zip/ZipEntry", "getCompressedSize", func(obj uintptr, _ string, _ [3]uintptr) uintptr {
		if f := entry(obj); f != nil {
			return uintptr(f.CompressedSize64)
		}
		return 0
	})
	hostabi.SetFakeMethodCallFunc("java/util/zip/ZipEntry", "getMethod", func(obj uintptr, _ string, _ [3]uintptr) uintptr {
		if f := entry(obj); f != nil {
			return uintptr(f.Method)
		}
		return 0
	})

	// ---- AssetManager.open(name): a file of the APK's assets/ folder
	hostabi.SetFakeMethodCallFunc("android/content/res/AssetManager", "open", func(obj uintptr, sig string, a [3]uintptr) uintptr {
		name := jstr(a[0])
		f, ok := javaIO.files["assets/"+name]
		ioLog("AssetManager.open(%q): %v", name, ok)
		if !ok {
			return 0 // Java would throw FileNotFoundException
		}
		b := readEntry(f)
		if name == "bin/Data/boot.config" {
			b = append(b, bootConfigExtra(string(b))...)
		}
		return newStream(b)
	})

	// ---- java.io.InputStream
	stream := func(obj uintptr) *javaStream {
		javaIO.Lock()
		defer javaIO.Unlock()
		return javaIO.streams[obj]
	}
	hostabi.SetFakeMethodCallFunc("java/io/InputStream", "read", func(obj uintptr, sig string, a [3]uintptr) uintptr {
		s := stream(obj)
		if s == nil {
			return ^uintptr(0)
		}
		if sig == "()I" {
			if s.pos >= len(s.data) {
				return ^uintptr(0) // -1: the end
			}
			s.pos++
			return uintptr(s.data[s.pos-1])
		}
		off, n := 0, len(s.data)
		if sig == "([BII)I" {
			off, n = int(int32(a[1])), int(int32(a[2]))
		} else {
			n = len(hostabi.ByteArrayBytes(a[0]))
		}
		if s.pos >= len(s.data) {
			return ^uintptr(0)
		}
		if n > len(s.data)-s.pos {
			n = len(s.data) - s.pos
		}
		got := hostabi.WriteByteArray(a[0], off, s.data[s.pos:s.pos+n])
		s.pos += got
		return uintptr(got)
	})
	hostabi.SetFakeMethodCallFunc("java/io/InputStream", "available", func(obj uintptr, _ string, _ [3]uintptr) uintptr {
		if s := stream(obj); s != nil {
			return uintptr(len(s.data) - s.pos)
		}
		return 0
	})
	hostabi.SetFakeMethodCallFunc("java/io/InputStream", "skip", func(obj uintptr, _ string, a [3]uintptr) uintptr {
		s := stream(obj)
		if s == nil {
			return 0
		}
		n := int(int64(a[0]))
		if n > len(s.data)-s.pos {
			n = len(s.data) - s.pos
		}
		s.pos += n
		return uintptr(n)
	})
	hostabi.SetFakeMethodCallFunc("java/io/InputStream", "close", func(uintptr, string, [3]uintptr) uintptr { return 0 })

	// ---- java.util.Scanner(stream).useDelimiter("\\A").next(): the whole stream as text
	scannerText := func(obj uintptr) (string, bool) {
		s := stream(hostabi.ConstructorArgs(obj)[0])
		if s == nil || s.pos >= len(s.data) {
			return "", false
		}
		t := string(s.data[s.pos:])
		s.pos = len(s.data)
		return t, true
	}
	hostabi.SetFakeMethodCallFunc("java/util/Scanner", "useDelimiter", func(obj uintptr, _ string, _ [3]uintptr) uintptr { return obj })
	hostabi.SetFakeMethodCallFunc("java/util/Scanner", "hasNext", func(obj uintptr, _ string, _ [3]uintptr) uintptr {
		if s := stream(hostabi.ConstructorArgs(obj)[0]); s != nil && s.pos < len(s.data) {
			return 1
		}
		return 0
	})
	hostabi.SetFakeMethodCallFunc("java/util/Scanner", "next", func(obj uintptr, _ string, _ [3]uintptr) uintptr {
		if t, ok := scannerText(obj); ok {
			return hostabi.NewJavaString(t)
		}
		return hostabi.NewJavaString("")
	})
	hostabi.SetFakeMethodCallFunc("java/util/Scanner", "close", func(uintptr, string, [3]uintptr) uintptr { return 0 })

	// ---- java.lang.StringBuilder
	builder := func(obj uintptr) *strings.Builder {
		javaIO.Lock()
		defer javaIO.Unlock()
		b, ok := javaIO.text[obj]
		if !ok {
			b = &strings.Builder{}
			if s, ok := hostabi.JavaStringValue(hostabi.ConstructorArgs(obj)[0]); ok {
				b.WriteString(s) // new StringBuilder(String)
			}
			javaIO.text[obj] = b
		}
		return b
	}
	hostabi.SetFakeMethodCallFunc("java/lang/StringBuilder", "append", func(obj uintptr, sig string, a [3]uintptr) uintptr {
		b := builder(obj)
		switch {
		case strings.HasPrefix(sig, "(Ljava/lang/String;)"), strings.HasPrefix(sig, "(Ljava/lang/CharSequence;)"), strings.HasPrefix(sig, "(Ljava/lang/Object;)"):
			if s, ok := hostabi.JavaStringValue(a[0]); ok {
				b.WriteString(s)
			} else if a[0] == 0 {
				b.WriteString("null")
			}
		case strings.HasPrefix(sig, "(I)"), strings.HasPrefix(sig, "(J)"):
			fmt.Fprintf(b, "%d", int64(a[0]))
		case strings.HasPrefix(sig, "(C)"):
			b.WriteRune(rune(a[0]))
		case strings.HasPrefix(sig, "(Z)"):
			b.WriteString(map[bool]string{true: "true", false: "false"}[a[0]&0xff != 0])
		}
		return obj
	})
	hostabi.SetFakeMethodCallFunc("java/lang/StringBuilder", "toString", func(obj uintptr, _ string, _ [3]uintptr) uintptr {
		return hostabi.NewJavaString(builder(obj).String())
	})
	hostabi.SetFakeMethodCallFunc("java/lang/StringBuilder", "length", func(obj uintptr, _ string, _ [3]uintptr) uintptr {
		return uintptr(len([]rune(builder(obj).String())))
	})
	// ---- android.app.AlertDialog: Unity shows its fatal errors in one. The
	// text goes to the terminal; the builder methods chain.
	for _, m := range []string{"setTitle", "setMessage"} {
		m := m
		hostabi.SetFakeMethodCallFunc("android/app/AlertDialog$Builder", m, func(obj uintptr, sig string, a [3]uintptr) uintptr {
			text, _ := hostabi.JavaStringValue(a[0])
			fmt.Fprintf(os.Stderr, "unityrt: dialog %s: %s\n", strings.TrimPrefix(m, "set"), text)
			return obj
		})
	}
	return nil
}

// bootConfigExtra adds to Unity's settings what fits the runner. Unity
// starts about 20 worker threads, and in the emulator their looking for work
// costs more than they help: one of each kind is enough, unless the game sets
// a number itself. (Chosen while the emulator ran one thread at a time; more
// has not been tried since.)
func bootConfigExtra(config string) string {
	if emulatorSymbol == nil {
		return ""
	}
	extra := "\n"
	for _, key := range []string{"job-worker-count", "background-job-worker-count", "gc-helper-count"} {
		if !strings.Contains("\n"+config, "\n"+key+"=") {
			extra += key + "=1\n"
		}
	}
	return extra
}
