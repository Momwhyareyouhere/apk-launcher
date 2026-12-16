package fetch

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"apk-launcher/internal/apk"
)

// Since 2.750 Roblox comes as a split app: a base APK without native code, and
// one APK per processor type (ABI) with the engine in it. The mirror packs the
// base and one of them into a bundle (.xapk). An instance then has two files:
//
//	base.apk          the app, as before
//	split.<abi>.apk   the engine for that ABI
//
// Both are signed by Roblox; both are verified before anything is replaced,
// and again before every start (cmd/rbxrt).

// EngineABI is the ABI in an engine's path ("lib/x86_64/libroblox.so": x86_64).
func EngineABI(engine string) string { return filepath.Base(filepath.Dir(engine)) }

// SplitPath is where the split APK with the engine belongs, next to base.
func SplitPath(base, engine string) string {
	return filepath.Join(filepath.Dir(base), "split."+EngineABI(engine)+".apk")
}

// BundleURL returns the mirror's URL for one version of pkg as a bundle with
// the native code for abi. It needs the version code: for "latest" the mirror
// ignores the ABI and serves the 32-bit ARM bundle.
func BundleURL(pkg string, versionCode int64, abi string) string {
	return fmt.Sprintf("https://d.apkpure.net/b/XAPK/%s?versionCode=%d&nc=%s", pkg, versionCode, url.QueryEscape(abi))
}

// NoEngineError says that a genuine Roblox app was found, but without native
// code for the wanted processor type.
type NoEngineError struct {
	ABI     string
	Version string   // the app's version, if known
	Has     []string // the ABIs that are there instead
}

func (e *NoEngineError) Error() string {
	s := "Roblox"
	if e.Version != "" {
		s += " " + e.Version
	}
	s += " is there, but not for " + e.ABI
	if len(e.Has) > 0 {
		s += " (only for " + strings.Join(e.Has, ", ") + ")"
	}
	return s
}

// part is one APK of a bundle, unpacked to a temporary file.
type part struct {
	path     string
	manifest *apk.Manifest
	split    string // the split's name; "" for the base
	abis     []string
	engine   bool
}

// InstallBundle takes the base APK and the split with the engine out of an app
// bundle (.xapk, .apkm, .apks) and puts them at dest and SplitPath(dest,
// engine). The files there are replaced only once both parts are verified and
// belong together.
func InstallBundle(bundle, dest, engine, pkg string, trusted []string) (*Result, error) {
	if pkg == "" {
		pkg = Package
	}
	zr, err := zip.OpenReader(bundle)
	if err != nil {
		return nil, fmt.Errorf("the bundle is not a zip file: %w", err)
	}
	defer zr.Close()
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	var temps []string
	defer func() {
		for _, t := range temps {
			os.Remove(t) // the ones moved into place are gone from here
		}
	}()

	var base, split *part
	have := map[string]bool{}
	for _, f := range zr.File {
		if strings.Contains(f.Name, "/") || !strings.HasSuffix(f.Name, ".apk") {
			continue
		}
		tmp, err := unpackTemp(f, dir)
		if err != nil {
			return nil, fmt.Errorf("unpack %s: %w", f.Name, err)
		}
		temps = append(temps, tmp)
		p, err := readPart(tmp, engine)
		if err != nil {
			return nil, fmt.Errorf("%s in the bundle: %w", f.Name, err)
		}
		for _, a := range p.abis {
			have[a] = true
		}
		if p.split == "" {
			if base != nil {
				return nil, errors.New("the bundle has more than one base APK")
			}
			base = p
		} else if p.engine {
			split = p
		}
	}
	if base == nil {
		return nil, errors.New("the bundle has no base APK")
	}
	if base.manifest.Package != pkg {
		return nil, fmt.Errorf("the bundle is %q, not %s", base.manifest.Package, pkg)
	}
	if base.engine {
		split = nil // a universal APK in a bundle: nothing else is needed
	} else if split == nil {
		var abis []string
		for a := range have {
			abis = append(abis, a)
		}
		sort.Strings(abis)
		return nil, &NoEngineError{ABI: EngineABI(engine), Version: base.manifest.VersionName, Has: abis}
	}

	v, err := apk.Verify(base.path, trusted)
	if err != nil {
		return nil, fmt.Errorf("the bundle's base APK is not a genuine Roblox APK: %w", err)
	}
	r := &Result{Path: dest, VersionName: base.manifest.VersionName, VersionCode: base.manifest.VersionCode, Verification: v}
	if split != nil {
		if _, err := apk.Verify(split.path, trusted); err != nil {
			return nil, fmt.Errorf("the bundle's %s APK is not a genuine Roblox APK: %w", EngineABI(engine), err)
		}
		if err := sameApp(base.manifest, split.manifest); err != nil {
			return nil, err
		}
		r.SplitPath = SplitPath(dest, engine)
		if err := os.Rename(split.path, r.SplitPath); err != nil {
			return nil, err
		}
	}
	if err := os.Rename(base.path, dest); err != nil {
		return nil, err
	}
	if split == nil {
		os.Remove(SplitPath(dest, engine)) // of an older version
	}
	return r, nil
}

// CheckSplit verifies the split APK at path and that it belongs to base.
func CheckSplit(base, path string, trusted []string) error {
	if _, err := apk.Verify(path, trusted); err != nil {
		return err
	}
	b, err := readManifest(base)
	if err != nil {
		return err
	}
	s, err := readManifest(path)
	if err != nil {
		return err
	}
	return sameApp(b, s)
}

func sameApp(base, split *apk.Manifest) error {
	if base.Package != split.Package || base.VersionCode != split.VersionCode {
		return fmt.Errorf("the engine's APK (%s, code %d) does not belong to the base APK (%s, code %d)",
			split.Package, split.VersionCode, base.Package, base.VersionCode)
	}
	return nil
}

func unpackTemp(f *zip.File, dir string) (string, error) {
	in, err := f.Open()
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.CreateTemp(dir, ".download-*.apk")
	if err != nil {
		return "", err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Chmod(0o644) // CreateTemp makes it 0600
	}
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(out.Name())
		return "", err
	}
	return out.Name(), nil
}

func readPart(path, engine string) (*part, error) {
	m, err := readManifest(path)
	if err != nil {
		return nil, err
	}
	a, err := apk.OpenArchive(path)
	if err != nil {
		return nil, err
	}
	defer a.Close()
	return &part{path: path, manifest: m, split: splitName(m), abis: nativeABIs(a.Entries()), engine: a.Has(engine)}, nil
}

// splitName is the manifest's split="..." ("" in a base APK).
func splitName(m *apk.Manifest) string {
	for _, e := range m.Elements {
		if e.Name != "manifest" {
			continue
		}
		for _, at := range e.Attrs {
			if at.Name == "split" {
				return at.Value
			}
		}
	}
	return ""
}

func nativeABIs(entries []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, n := range entries {
		p := strings.Split(n, "/")
		if len(p) == 3 && p[0] == "lib" && strings.HasSuffix(n, ".so") && !seen[p[1]] {
			seen[p[1]] = true
			out = append(out, p[1])
		}
	}
	return out
}

// remoteAPK is what a look at an APK on the mirror shows, without downloading
// it. It only decides what to download: nothing in it is trusted.
type remoteAPK struct {
	hasEngine   bool
	versionCode int64
	versionName string
}

// lookAtRemote reads an APK's file list and manifest with a few partial
// downloads. An error means "cannot tell" (a server without range requests).
func lookAtRemote(ctx context.Context, client *http.Client, url, engine string) (*remoteAPK, error) {
	r := &rangeReader{ctx: ctx, client: client, url: url, blocks: map[int64][]byte{}}
	if err := r.open(); err != nil {
		return nil, err
	}
	zr, err := zip.NewReader(r, r.size)
	if err != nil {
		return nil, err
	}
	var out remoteAPK
	for _, f := range zr.File {
		switch f.Name {
		case engine:
			out.hasEngine = true
		case "AndroidManifest.xml":
			in, err := f.Open()
			if err != nil {
				return nil, err
			}
			data, err := io.ReadAll(io.LimitReader(in, 16<<20))
			in.Close()
			if err != nil {
				return nil, err
			}
			m, err := apk.ParseManifest(data)
			if err != nil {
				return nil, err
			}
			out.versionCode, out.versionName = m.VersionCode, m.VersionName
		}
	}
	if out.versionCode == 0 {
		return nil, errors.New("no version code in the APK on the mirror")
	}
	return &out, nil
}

// rangeReader reads a file on a server in blocks, through range requests.
type rangeReader struct {
	ctx    context.Context
	client *http.Client
	url    string
	size   int64
	blocks map[int64][]byte
}

const rangeBlock = 512 << 10

func (r *rangeReader) get(from, to int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(r.ctx, http.MethodGet, r.url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, to))
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusPartialContent {
		resp.Body.Close()
		return nil, fmt.Errorf("no partial downloads: HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

func (r *rangeReader) open() error {
	resp, err := r.get(0, 0)
	if err != nil {
		return err
	}
	resp.Body.Close()
	cr := resp.Header.Get("Content-Range") // bytes 0-0/103210402
	r.size, err = strconv.ParseInt(cr[strings.LastIndexByte(cr, '/')+1:], 10, 64)
	if err != nil {
		return fmt.Errorf("unknown size: Content-Range %q", cr)
	}
	r.url = resp.Request.URL.String() // where the redirects ended: the rest comes from the same file
	return nil
}

func (r *rangeReader) ReadAt(p []byte, off int64) (int, error) {
	n := 0
	for n < len(p) {
		if off >= r.size {
			return n, io.EOF
		}
		k := off / rangeBlock
		b, ok := r.blocks[k]
		if !ok {
			from := k * rangeBlock
			to := min(from+rangeBlock, r.size) - 1
			resp, err := r.get(from, to)
			if err != nil {
				return n, err
			}
			b = make([]byte, to-from+1)
			_, err = io.ReadFull(resp.Body, b)
			resp.Body.Close()
			if err != nil {
				return n, err
			}
			r.blocks[k] = b
		}
		c := copy(p[n:], b[off-k*rangeBlock:])
		n += c
		off += int64(c)
	}
	return n, nil
}
