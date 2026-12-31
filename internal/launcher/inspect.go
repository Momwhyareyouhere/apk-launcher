// Package launcher keeps installed apps as instances and starts them with the
// runner that fits: rbxrt (Roblox), unityrt (Unity games) or dexvm (Java apps,
// with ARM64 native code through arm64emu).
//
// An instance is one app with its own data. Several instances of the same app
// (two accounts, say) are separate folders and may run at the same time:
//
//	<root>/<name>/instance.json   what it is and how to start it
//	<root>/<name>/app/<file>      the APK or bundle (hard-linked if possible)
//	<root>/<name>/data/           the runner's folder: the app's files
//	<root>/<name>/logs/           the output of the last two runs
//	<root>/<name>/run.lock        locked while it runs (see running.go)
//	<root>/<name>/run.pid         its process
package launcher

import (
	"archive/zip"
	"fmt"
	"image"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"apk-launcher/internal/apk"
)

// Runner names the program that runs an app.
type Runner string

const (
	RunnerRbxrt   Runner = "rbxrt"   // the Roblox client
	RunnerUnityrt Runner = "unityrt" // Unity games with x86_64 libraries
	RunnerDexvm   Runner = "dexvm"   // Java apps, native ARM64 code through arm64emu
)

// AppInfo is what Inspect learns from an APK or app bundle.
type AppInfo struct {
	Package     string   `json:"package"`
	VersionName string   `json:"versionName,omitempty"`
	VersionCode int64    `json:"versionCode,omitempty"`
	Label       string   `json:"label,omitempty"` // the name a phone shows under the icon
	Bundle      bool     `json:"bundle,omitempty"`
	ABIs        []string `json:"abis,omitempty"` // processors its native code is for
	Runner      Runner   `json:"runner"`
	// Note says what may not work, for the user ("only ARM code" ...).
	Note string `json:"note,omitempty"`

	icon image.Image // the app's icon, saved as icon.png when it is added
}

// robloxPackage is the Roblox client's package: rbxrt runs it (and checks its
// signature itself before every start).
const robloxPackage = "com.roblox.client"

// IsBundle tells app bundles (.apkm, .apks, .xapk: a base APK and split APKs in
// one zip) from plain APKs, by name.
func IsBundle(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".apkm", ".apks", ".xapk":
		return true
	}
	return false
}

// Inspect reads an APK or app bundle: its package and version, the
// processors its native code is for, and which runner fits it.
func Inspect(p string) (*AppInfo, error) {
	z, err := zip.OpenReader(p)
	if err != nil {
		return nil, fmt.Errorf("%s is not an APK or app bundle: %w", filepath.Base(p), err)
	}
	defer z.Close()

	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	// the APKs to look at: the file itself, or a bundle's base APK and splits
	var parts []part
	bundle := false
	if findEntry(&z.Reader, "AndroidManifest.xml") != nil {
		parts = append(parts, part{"base.apk", &z.Reader})
	} else {
		bundle = true
		base, err := apk.BundleBase(f, &z.Reader)
		if err != nil {
			return nil, fmt.Errorf("%s is not an Android app: no AndroidManifest.xml, and as an app bundle: %w", filepath.Base(p), err)
		}
		for _, e := range apk.BundleAPKs(&z.Reader) {
			zr, err := apk.InnerZip(f, e)
			if err != nil {
				return nil, fmt.Errorf("%s in %s: %w", e.Name, filepath.Base(p), err)
			}
			if e == base {
				parts = append([]part{{e.Name, zr}}, parts...)
			} else {
				parts = append(parts, part{e.Name, zr})
			}
		}
	}

	raw, err := readEntry(parts[0].zr, "AndroidManifest.xml")
	if err != nil {
		return nil, fmt.Errorf("reading the manifest: %w", err)
	}
	m, err := apk.ParseManifest(raw)
	if err != nil {
		return nil, fmt.Errorf("reading the manifest: %w", err)
	}
	info := &AppInfo{Package: m.Package, VersionName: m.VersionName, VersionCode: m.VersionCode, Bundle: bundle}
	info.Label, info.icon = appIdentity(parts, m)

	// native libraries, per processor: lib/<abi>/<name>.so in any part
	abis := map[string]bool{}
	unity := map[string]bool{} // ABIs with libunity.so
	for _, pt := range parts {
		for _, e := range pt.zr.File {
			dir, file := path.Split(e.Name)
			if !strings.HasPrefix(dir, "lib/") || !strings.HasSuffix(file, ".so") {
				continue
			}
			abi := strings.Trim(strings.TrimPrefix(dir, "lib/"), "/")
			abis[abi] = true
			if file == "libunity.so" {
				unity[abi] = true
			}
		}
	}
	for _, a := range []string{"x86_64", "arm64-v8a", "x86", "armeabi-v7a", "armeabi"} {
		if abis[a] {
			info.ABIs = append(info.ABIs, a)
		}
	}

	switch {
	case info.Package == robloxPackage:
		info.Runner = RunnerRbxrt
		if !abis["x86_64"] && abis["arm64-v8a"] {
			info.Note = "only ARM64 libraries: it runs in the ARM64 mode (the emulator, much more slowly)"
		}
	case len(unity) > 0:
		info.Runner = RunnerUnityrt
		if !unity["x86_64"] {
			info.Note = unityArm64Note
			if !unity["arm64-v8a"] {
				info.Note = unity32BitNote
			}
		}
	default:
		info.Runner = RunnerDexvm
		if len(abis) > 0 && !abis["arm64-v8a"] {
			info.Note = "its native code is not for ARM64, which is the only kind dexvm runs (through arm64emu)"
		} else if len(abis) > 0 {
			info.Note = "has native ARM64 code: it runs through arm64emu, more slowly"
		}
		if bundle {
			info.Note = "dexvm cannot open app bundles yet: use a plain .apk of this app"
		}
	}
	return info, nil
}

func findEntry(z *zip.Reader, name string) *zip.File {
	for _, e := range z.File {
		if e.Name == name {
			return e
		}
	}
	return nil
}

func readEntry(z *zip.Reader, name string) ([]byte, error) {
	e := findEntry(z, name)
	if e == nil {
		return nil, fmt.Errorf("no %s", name)
	}
	r, err := e.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(io.LimitReader(r, 64<<20))
}

// unityArm64Note is the note of a Unity game with ARM64 but no x86_64
// libraries, unity32BitNote of one with only 32-bit libraries;
// oldUnityArm64Note the one from before unityrt had the ARM64 mode.
const (
	unityArm64Note    = "no x86_64 libraries: it runs in the ARM64 mode (the emulator, more slowly)"
	unity32BitNote    = "only 32-bit libraries: it cannot run here, look for the arm64-v8a version of this app"
	oldUnityArm64Note = "this Unity game has no x86_64 libraries; unityrt needs them"
)
