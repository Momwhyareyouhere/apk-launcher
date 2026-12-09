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
//	<root>/<name>/run.pid         while it runs
package launcher

import (
	"archive/zip"
	"bytes"
	"fmt"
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
	Label       string   `json:"label,omitempty"` // only when the manifest has it as plain text
	Bundle      bool     `json:"bundle,omitempty"`
	ABIs        []string `json:"abis,omitempty"` // processors its native code is for
	Runner      Runner   `json:"runner"`
	// Note says what may not work, for the user ("only ARM code" ...).
	Note string `json:"note,omitempty"`
}

// robloxPackage is the Roblox client's package: rbxrt runs it (and checks its
// signature itself before every start).
const robloxPackage = "com.roblox.client"

// IsBundle tells app bundles (.apkm, .apks, .xapk: base.apk and split APKs in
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

	// the APKs to look at: the file itself, or a bundle's base.apk and splits
	type part struct {
		name string
		zr   *zip.Reader
	}
	var parts []part
	bundle := false
	if findEntry(&z.Reader, "AndroidManifest.xml") != nil {
		parts = append(parts, part{"base.apk", &z.Reader})
	} else {
		bundle = true
		for _, e := range z.File {
			if strings.Contains(e.Name, "/") || !strings.HasSuffix(e.Name, ".apk") {
				continue
			}
			zr, err := innerZip(f, e)
			if err != nil {
				return nil, fmt.Errorf("%s in %s: %w", e.Name, filepath.Base(p), err)
			}
			if e.Name == "base.apk" {
				parts = append([]part{{e.Name, zr}}, parts...)
			} else {
				parts = append(parts, part{e.Name, zr})
			}
		}
		if len(parts) == 0 || parts[0].name != "base.apk" {
			return nil, fmt.Errorf("%s has no AndroidManifest.xml and no base.apk: not an Android app", filepath.Base(p))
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
	info.Label = plainLabel(m)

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
	case len(unity) > 0:
		info.Runner = RunnerUnityrt
		if !unity["x86_64"] {
			info.Note = "this Unity game has no x86_64 libraries; unityrt needs them"
		}
	default:
		info.Runner = RunnerDexvm
		if len(abis) > 0 && !abis["arm64-v8a"] {
			info.Note = "its native code is not for ARM64, which is the only kind dexvm runs (through arm64emu)"
		} else if len(abis) > 0 {
			info.Note = "has native ARM64 code: it runs through arm64emu, more slowly"
		}
	}
	return info, nil
}

// plainLabel is the application's android:label when it is written out in
// the manifest; a reference to a string resource (the usual case) gives "".
func plainLabel(m *apk.Manifest) string {
	for _, e := range m.Elements {
		if e.Name != "application" {
			continue
		}
		for _, a := range e.Attrs {
			if a.Name == "label" && a.Type == 0x03 && !strings.HasPrefix(a.Value, "@") {
				return a.Value
			}
		}
	}
	return ""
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

// innerZip opens an APK stored inside a bundle. Bundles store their APKs
// uncompressed, so it is read in place; a compressed one is read into memory.
func innerZip(f *os.File, e *zip.File) (*zip.Reader, error) {
	if e.Method == zip.Store {
		off, err := e.DataOffset()
		if err != nil {
			return nil, err
		}
		return zip.NewReader(io.NewSectionReader(f, off, int64(e.UncompressedSize64)), int64(e.UncompressedSize64))
	}
	if e.UncompressedSize64 > 1<<30 {
		return nil, fmt.Errorf("compressed and too big to read")
	}
	r, err := e.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	return zip.NewReader(bytes.NewReader(b), int64(len(b)))
}
