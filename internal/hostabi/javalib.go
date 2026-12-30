package hostabi

import (
	"fmt"
	"os"
	"sync"
)

// System.load and System.loadLibrary: load the library and run its JNI_OnLoad,
// where it gets its JavaVM and registers its natives.

// librarySymbolArm64 is LibrarySymbol in the ARM64 mode.
var librarySymbolArm64 func(path, name string) uintptr

var javaLibraries struct {
	sync.Mutex
	loaded map[string]bool
}

// LoadJavaLibrary loads a native library as Java does, once.
func LoadJavaLibrary(path string) error {
	javaLibraries.Lock()
	seen := javaLibraries.loaded[path]
	if javaLibraries.loaded == nil {
		javaLibraries.loaded = map[string]bool{}
	}
	javaLibraries.loaded[path] = true
	javaLibraries.Unlock()
	if seen {
		return nil
	}
	if _, err := os.Stat(path); err != nil {
		return err
	}
	var onLoad uintptr
	if librarySymbolArm64 != nil {
		onLoad = librarySymbolArm64(path, "JNI_OnLoad")
	} else {
		if dlHooks.Open == nil {
			return fmt.Errorf("the loader is not ready")
		}
		h := dlHooks.Open(path, rtldNow)
		if h == 0 {
			return fmt.Errorf("%s does not load", path)
		}
		onLoad = dlHooks.Sym(h, "JNI_OnLoad")
	}
	if onLoad != 0 {
		CallGuestInt3(onLoad, JavaVM(), 0, 0)
	}
	return nil
}

// NoteJavaLibrary marks a library whose JNI_OnLoad the runner calls itself.
func NoteJavaLibrary(path string) {
	javaLibraries.Lock()
	defer javaLibraries.Unlock()
	if javaLibraries.loaded == nil {
		javaLibraries.loaded = map[string]bool{}
	}
	javaLibraries.loaded[path] = true
}
