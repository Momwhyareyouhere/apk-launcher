package launcher

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Running as an AppImage: the programs come inside it, in a folder that the
// AppImage mounts only while apk-launcher runs. Games keep running after the
// launcher's window closes, so they cannot run from there: InstallBundled
// copies the bundled programs to <root>/../runtime once per version, and
// FindRunner then takes them from that copy.

// runtimeDir is set when the bundled programs are in use.
var runtimeDir string

// bundledFiles are the programs (and files) an AppImage brings along.
var bundledFiles = []string{"rbxrt", "unityrt", "rbxrt-arm64", "unityrt-arm64", "dexvm", "framework.dex", "DEXVM_VERSION", "VERSION", "ARM64EMU_VERSION"}

// InstallBundled copies the programs next to apk-launcher into the
// launcher's runtime folder, when apk-launcher runs from an AppImage
// ($APPIMAGE set, the programs next to it with a VERSION file).
func (s *Store) InstallBundled() error {
	if os.Getenv("APPIMAGE") == "" {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	src := filepath.Dir(exe)
	version, err := os.ReadFile(filepath.Join(src, "VERSION"))
	if err != nil {
		return nil // not a packaged build
	}
	dst := filepath.Join(filepath.Dir(s.Root), "runtime")
	if have, err := os.ReadFile(filepath.Join(dst, "VERSION")); err == nil && bytes.Equal(have, version) {
		runtimeDir = dst
		return nil
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	for _, f := range bundledFiles {
		from := filepath.Join(src, f)
		if _, err := os.Stat(from); err != nil {
			continue
		}
		// copy beside, then rename: a running game keeps its old program
		tmp := filepath.Join(dst, "."+f+".new")
		if err := copyFile(from, tmp); err != nil {
			return fmt.Errorf("copying %s: %w", f, err)
		}
		if err := os.Rename(tmp, filepath.Join(dst, f)); err != nil {
			return err
		}
	}
	runtimeDir = dst
	return nil
}

// packagedDir is where a packaged build's programs are: the AppImage's copy,
// or the folder of apk-launcher itself when a VERSION file is next to it (a
// Flatpak's /app/bin, which stays while games run). "" for a source build.
func packagedDir() string {
	if runtimeDir != "" {
		return runtimeDir
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	dir := filepath.Dir(exe)
	if _, err := os.Stat(filepath.Join(dir, "VERSION")); err != nil {
		return ""
	}
	return dir
}

// bundled is the packaged program name, or "" when there is none.
func bundled(name string) string {
	dir := packagedDir()
	if dir == "" {
		return ""
	}
	p := filepath.Join(dir, name)
	if isExecutable(p) {
		return p
	}
	return ""
}

// packageBuilt is when this package was built (seconds since 1970): the last
// part of its VERSION. 0 for a source build.
func packageBuilt() int64 {
	dir := packagedDir()
	if dir == "" {
		return 0
	}
	b, _ := os.ReadFile(filepath.Join(dir, "VERSION"))
	v := string(bytes.TrimSpace(b))
	n, _ := strconv.ParseInt(v[strings.LastIndexByte(v, '-')+1:], 10, 64)
	return n
}

// bundledArm64Version is the arm64emu commit an AppImage was built with.
func bundledArm64Version() string {
	dir := packagedDir()
	if dir == "" {
		return ""
	}
	b, _ := os.ReadFile(filepath.Join(dir, "ARM64EMU_VERSION"))
	return string(bytes.TrimSpace(b))
}
