package apk

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
)

// An app bundle (.xapk, .apkm, .apks) is a zip with the app's base APK and its
// split APKs. The base is called base.apk by some stores and by its package
// name by others (com.roblox.client.apk), so its manifest tells: every split's
// names the split, the base's does not.

// SplitName is the split's name from its manifest; "" in a base APK.
func (m *Manifest) SplitName() string {
	for _, e := range m.Elements {
		if e.Name != "manifest" {
			continue
		}
		for _, a := range e.Attrs {
			if a.Name == "split" {
				return a.Value
			}
		}
	}
	return ""
}

// BundleAPKs lists the APKs in a bundle.
func BundleAPKs(z *zip.Reader) []*zip.File {
	var out []*zip.File
	for _, f := range z.File {
		if !strings.Contains(f.Name, "/") && strings.HasSuffix(f.Name, ".apk") {
			out = append(out, f)
		}
	}
	return out
}

// BundleBase finds the base APK of the bundle z, which is read from r.
func BundleBase(r io.ReaderAt, z *zip.Reader) (*zip.File, error) {
	var base *zip.File
	for _, f := range BundleAPKs(z) {
		if f.Name == "base.apk" {
			return f, nil
		}
		inner, err := InnerZip(r, f)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name, err)
		}
		m, err := zipManifest(inner)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name, err)
		}
		if m.SplitName() != "" {
			continue
		}
		if base != nil {
			return nil, fmt.Errorf("more than one base APK: %s and %s", base.Name, f.Name)
		}
		base = f
	}
	if base == nil {
		return nil, errors.New("no base APK")
	}
	return base, nil
}

// InnerZip opens an APK stored inside a bundle, which is read from r. Bundles
// store their APKs uncompressed, so it is read in place; a compressed one is
// read into memory.
func InnerZip(r io.ReaderAt, f *zip.File) (*zip.Reader, error) {
	if f.Method == zip.Store {
		off, err := f.DataOffset()
		if err != nil {
			return nil, err
		}
		size := int64(f.UncompressedSize64)
		return zip.NewReader(io.NewSectionReader(r, off, size), size)
	}
	if f.UncompressedSize64 > 1<<30 {
		return nil, errors.New("compressed and too big to read")
	}
	in, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer in.Close()
	b, err := io.ReadAll(in)
	if err != nil {
		return nil, err
	}
	return zip.NewReader(bytes.NewReader(b), int64(len(b)))
}

func zipManifest(z *zip.Reader) (*Manifest, error) {
	for _, f := range z.File {
		if f.Name != "AndroidManifest.xml" {
			continue
		}
		in, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer in.Close()
		data, err := io.ReadAll(io.LimitReader(in, 64<<20))
		if err != nil {
			return nil, err
		}
		return ParseManifest(data)
	}
	return nil, errors.New("no AndroidManifest.xml")
}
