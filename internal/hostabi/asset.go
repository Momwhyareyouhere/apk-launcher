package hostabi

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// This file implements the Android NDK asset API (android/asset_manager.h) on
// top of the Roblox APK itself. On Android the framework hands the native code
// an AAssetManager bound to the APK's assets/, and the engine reads its content
// (shaders, fonts, models) through it. We stand in for the framework: the
// manager reads the same assets out of the APK listed in RBXRT_APK, or, if
// RBXRT_ASSETS names a directory, off the filesystem.
//
// Asset names are resolved in the NDK's namespace, so "content/foo" refers to
// "assets/content/foo" in the APK. Both spellings are tried.
//
// Memory note: the GC is off (see gcinhibit.go), so nothing here may hold an
// asset in a Go slice: a game opens thousands. As on Android, an uncompressed
// asset is a mapping of the APK itself and a compressed one is unpacked into a
// mapping of its own; both go away with AAsset_close.

// AAsset open modes (android/asset_manager.h).
const (
	aAssetModeUnknown   = 0
	aAssetModeRandom    = 1
	aAssetModeStreaming = 2
	aAssetModeBuffer    = 3
)

// sysMemfdCreate is memfd_create(2) on x86-64.
const sysMemfdCreate = 319

// mfdCloexec is MFD_CLOEXEC.
const mfdCloexec = 0x0001

var debugAsset = os.Getenv("RBXRT_DEBUG_ASSET") != ""

// aAsset is one open asset. Its bytes are mapped on first use (load);
// AAsset_read and AAsset_seek walk pos through them.
type aAsset struct {
	name string
	size int
	pos  int

	file   string    // the file the asset lies in as it is, or ""
	offset int64     // where in file
	entry  *zip.File // otherwise the compressed entry

	once   sync.Once
	region []byte // the mapping, which starts on a page
	data   []byte // the asset in it
}

// load maps the asset and returns its bytes, nil when that fails.
func (a *aAsset) load() []byte {
	a.once.Do(func() {
		if a.size == 0 {
			return
		}
		var err error
		if a.file != "" {
			err = a.mapFile()
		} else {
			err = a.unpack()
		}
		if err != nil {
			a.unmap()
			fmt.Fprintf(os.Stderr, "rbxrt: AAsset: %s: %v\n", a.name, err)
		}
	})
	return a.data
}

func (a *aAsset) mapFile() error {
	f, err := os.Open(a.file)
	if err != nil {
		return err
	}
	defer f.Close()
	skip := int(a.offset % int64(os.Getpagesize()))
	a.region, err = syscall.Mmap(int(f.Fd()), a.offset-int64(skip), skip+a.size,
		syscall.PROT_READ, syscall.MAP_PRIVATE)
	if err != nil {
		return err
	}
	a.data = a.region[skip:]
	return nil
}

func (a *aAsset) unpack() error {
	rc, err := a.entry.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	a.region, err = syscall.Mmap(-1, 0, a.size,
		syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_PRIVATE|syscall.MAP_ANON)
	if err != nil {
		return err
	}
	if _, err := io.ReadFull(rc, a.region); err != nil {
		return err
	}
	// The end of the entry is where zip compares its checksum.
	var end [1]byte
	if n, err := rc.Read(end[:]); n != 0 || err != io.EOF {
		return fmt.Errorf("does not end where it should: %v", err)
	}
	a.data = a.region
	return nil
}

func (a *aAsset) unmap() {
	if a.region != nil {
		syscall.Munmap(a.region)
	}
	a.region, a.data = nil, nil
}

// aAssetManager is the process-wide asset source. It is a singleton because the
// guest only ever holds the one the framework gave it.
type aAssetManager struct {
	mu      sync.Mutex
	apk     *zip.ReadCloser
	apkPath string
	entries map[string]*zip.File
	dir     string
	missing map[string]bool
	found   map[string]*aAsset // by the name the engine used; see open
}

var (
	assetMu      sync.Mutex
	assetMgr     *aAssetManager
	assetMgrAddr uintptr
	assetOpen            = map[uintptr]*aAsset{}
	assetNext    uintptr = 0x4000000
)

// assetManager returns the process asset source, opening RBXRT_APK once.
func assetManager() *aAssetManager {
	assetMu.Lock()
	defer assetMu.Unlock()
	if assetMgr != nil {
		return assetMgr
	}
	m := &aAssetManager{entries: map[string]*zip.File{}, missing: map[string]bool{},
		found: map[string]*aAsset{}}
	if apk := os.Getenv("RBXRT_APK"); apk != "" {
		zr, err := zip.OpenReader(apk)
		if err != nil {
			fmt.Fprintf(os.Stderr, "rbxrt: AAssetManager: open %s: %v\n", apk, err)
		} else {
			m.apk, m.apkPath = zr, apk
			for _, f := range zr.File {
				m.entries[f.Name] = f
			}
		}
	}
	m.dir = os.Getenv("RBXRT_ASSETS")
	if m.apk == nil && m.dir == "" {
		fmt.Fprintf(os.Stderr, "rbxrt: AAssetManager: no asset source (set RBXRT_APK or RBXRT_ASSETS); asset opens will fail\n")
	}
	assetMgr = m
	assetMgrAddr = uintptr(unsafe.Pointer(m))
	return m
}

// candidates lists the archive names a guest asset path may denote.
func assetCandidates(name string) []string {
	name = strings.TrimPrefix(name, "/")
	c := []string{name}
	// The engine's rbxasset:// URIs are opened without the content/ prefix,
	// while the APK stores those resources below assets/content/.
	if !strings.HasPrefix(name, "content/") {
		c = append(c, "content/"+name)
	}
	if !strings.HasPrefix(name, "assets/") {
		c = append(c, "assets/"+name)
		if !strings.HasPrefix(name, "content/") {
			c = append(c, "assets/content/"+name)
		}
	}
	if p := path.Join("assets", name); p != c[len(c)-1] {
		c = append(c, p)
	}
	return c
}

// open finds an asset. The engine opens the same ones over and over, so where a
// name was found, or that it was not, is remembered. name may be guest memory.
func (m *aAssetManager) open(name string) *aAsset {
	m.mu.Lock()
	at := m.found[name]
	missing := m.missing[name]
	m.mu.Unlock()
	if at != nil {
		return &aAsset{name: at.name, size: at.size, file: at.file, offset: at.offset, entry: at.entry}
	}
	if missing && !debugAsset {
		return nil
	}
	name = strings.Clone(name)
	a := m.find(name)
	if a != nil {
		m.mu.Lock()
		m.found[name] = &aAsset{name: a.name, size: a.size, file: a.file, offset: a.offset, entry: a.entry}
		m.mu.Unlock()
	}
	return a
}

func (m *aAssetManager) find(name string) *aAsset {
	for _, c := range assetCandidates(name) {
		if m.dir != "" {
			file := filepath.Join(m.dir, c)
			if st, err := os.Stat(file); err == nil && st.Mode().IsRegular() {
				return &aAsset{name: c, size: int(st.Size()), file: file}
			}
		}
		if f := m.entries[c]; f != nil {
			a := &aAsset{name: c, size: int(f.UncompressedSize64), entry: f}
			if f.Method == zip.Store {
				if off, err := f.DataOffset(); err == nil {
					a.file, a.offset = m.apkPath, off
				}
			}
			return a
		}
	}
	m.mu.Lock()
	seen := m.missing[name]
	if !seen {
		m.missing[name] = true
	}
	m.mu.Unlock()
	if !seen {
		fmt.Fprintf(os.Stderr, "rbxrt: AAssetManager_open: asset %q not found%s\n", name, m.sourceSuffix())
	} else if debugAsset {
		fmt.Fprintf(os.Stderr, "rbxrt: AAssetManager_open: asset %q not found (repeat)\n", name)
	}
	return nil
}

func (m *aAssetManager) sourceSuffix() string {
	if m.apk != nil {
		return ""
	}
	return " (no asset source configured)"
}

func assetAt(h uintptr) *aAsset {
	assetMu.Lock()
	defer assetMu.Unlock()
	return assetOpen[h]
}

// --- NDK entry points ----------------------------------------------------

//go:noinline
func goAAssetManagerFromJava(env, obj uintptr) uintptr {
	m := assetManager()
	if debugAsset {
		fmt.Fprintf(os.Stderr, "rbxrt: AAssetManager_fromJava(env=%#x obj=%#x) -> %#x\n", env, obj, assetMgrAddr)
	}
	return uintptr(unsafe.Pointer(m))
}

//go:noinline
func goAAssetManagerOpen(mgr, name, mode uintptr) uintptr {
	m := assetManager()
	a := m.open(guestStr(name))
	if a == nil {
		return 0
	}
	assetMu.Lock()
	h := assetNext
	assetNext += 16
	assetOpen[h] = a
	assetMu.Unlock()
	if debugAsset {
		fmt.Fprintf(os.Stderr, "rbxrt: AAssetManager_open(%q mode=%d) -> %#x (%d bytes, resolved %q)\n",
			cstr(name), int(mode), h, a.size, a.name)
	}
	return h
}

//go:noinline
func goAAssetGetLength(h uintptr) uintptr {
	a := assetAt(h)
	if a == nil {
		return 0
	}
	return uintptr(a.size)
}

//go:noinline
func goAAssetGetBuffer(h uintptr) uintptr {
	a := assetAt(h)
	if a == nil {
		return 0
	}
	data := a.load()
	if len(data) == 0 {
		return 0
	}
	return uintptr(unsafe.Pointer(&data[0]))
}

//go:noinline
func goAAssetRead(h, buf, count uintptr) int {
	a := assetAt(h)
	if a == nil {
		return -1
	}
	data := a.load()
	if len(data) < a.size {
		return -1
	}
	n := copy(unsafe.Slice((*byte)(unsafe.Pointer(buf)), int(count)), data[a.pos:])
	a.pos += n
	return n
}

//go:noinline
func goAAssetSeek(h, offset, whence uintptr) int64 {
	a := assetAt(h)
	if a == nil {
		return -1
	}
	off := int64(offset)
	switch int(whence) {
	case 0: // SEEK_SET
		a.pos = int(off)
	case 1: // SEEK_CUR
		a.pos += int(off)
	case 2: // SEEK_END
		a.pos = a.size + int(off)
	default:
		return -1
	}
	if a.pos < 0 {
		a.pos = 0
	}
	if a.pos > a.size {
		a.pos = a.size
	}
	return int64(a.pos)
}

//go:noinline
func goAAssetGetRemainingLength(h uintptr) uintptr {
	a := assetAt(h)
	if a == nil {
		return 0
	}
	rem := a.size - a.pos
	if rem < 0 {
		rem = 0
	}
	return uintptr(int64(rem))
}

//go:noinline
func goAAssetClose(h uintptr) {
	assetMu.Lock()
	a := assetOpen[h]
	delete(assetOpen, h)
	assetMu.Unlock()
	if a != nil {
		a.unmap()
	}
}

// goAAssetOpenFileDescriptor returns a descriptor of an anonymous file with a
// copy of the asset, which goes away when the engine closes it. Android hands
// out the APK and the asset's place in it, but Roblox reads its shader pack
// from there to the end of the file: the rest of the APK too.
//
//go:noinline
func goAAssetOpenFileDescriptor(h, outStart, outLength uintptr) int {
	a := assetAt(h)
	if a == nil {
		return -1
	}
	data := a.load()
	if len(data) < a.size {
		return -1
	}
	fd := memfdFromBytes(a.name, data)
	if fd < 0 {
		return -1
	}
	if outStart != 0 {
		st64(outStart, 0)
	}
	if outLength != 0 {
		st64(outLength, uint64(a.size))
	}
	if debugAsset {
		fmt.Fprintf(os.Stderr, "rbxrt: AAsset_openFileDescriptor(%q) -> fd=%d len=%d\n", a.name, fd, a.size)
	}
	return fd
}

// memfdFromBytes creates an anonymous file holding b and returns its descriptor.
func memfdFromBytes(name string, b []byte) int {
	nb := append([]byte(name), 0)
	fd := rawSysNoEnter(sysMemfdCreate, uintptr(unsafe.Pointer(&nb[0])), mfdCloexec, 0)
	if int64(fd) < 0 {
		setErrno(int32(-int64(fd)))
		fmt.Fprintf(os.Stderr, "rbxrt: memfd_create: errno=%d\n", -int64(fd))
		return -1
	}
	for len(b) > 0 {
		n := rawSysNoEnter(1, fd, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
		if int64(n) < 0 {
			setErrno(int32(-int64(n)))
			rawSysNoEnter(3, fd, 0, 0)
			return -1
		}
		b = b[int(n):]
	}
	rawSysNoEnter(8, fd, 0, 0)
	return int(fd)
}

func init() {
	hostFuncs["AAssetManager_fromJava"] = goAAssetManagerFromJava
	hostFuncs["AAssetManager_open"] = goAAssetManagerOpen
	hostFuncs["AAsset_getLength"] = goAAssetGetLength
	hostFuncs["AAsset_getLength64"] = goAAssetGetLength
	hostFuncs["AAsset_getRemainingLength"] = goAAssetGetRemainingLength
	hostFuncs["AAsset_getBuffer"] = goAAssetGetBuffer
	hostFuncs["AAsset_isAllocated"] = func(h uintptr) int { return 1 }
	hostFuncs["AAsset_read"] = goAAssetRead
	hostFuncs["AAsset_seek"] = goAAssetSeek
	hostFuncs["AAsset_close"] = goAAssetClose
	hostFuncs["AAsset_openFileDescriptor"] = goAAssetOpenFileDescriptor
	hostFuncs["AAsset_openFileDescriptor64"] = goAAssetOpenFileDescriptor
}
