// Package fetch downloads the Roblox Android client from a public mirror and
// accepts it only once it is proven genuine.
//
// The mirror is untrusted transport. A download is written to a temporary
// file next to its destination, checked against the advertised length, and
// then verified with internal/apk: whole-file integrity under the APK
// Signature Scheme v2/v3 (the signed content digests cover every byte) and the
// signing certificate pinned to Roblox's. Only a file that passes is renamed
// into place, so a failed, truncated or tampered download never replaces a
// good APK. A split app's parts are each checked the same way (bundle.go).
package fetch

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"apk-launcher/internal/apk"
	"apk-launcher/internal/sha2"
)

// Package is the Roblox client's Android package name.
const Package = "com.roblox.client"

// MirrorURL returns the APKPure download URL for the latest build of pkg. The
// "nc" parameter asks for a build carrying the x86_64 native libraries. Up to
// 2.748 the mirror answers with the universal APK, which has every ABI; newer
// versions are split, and this is the base APK without native code (bundle.go).
func MirrorURL(pkg string) string {
	return "https://d.apkpure.net/b/APK/" + pkg + "?version=latest&nc=x86_64"
}

// LastUniversal is the version code of 2.748.1527, the last Roblox that came as
// one APK with the engine for every processor type. The mirror has no x86_64
// part for the split versions after it, but still has this one.
const LastUniversal = 22294

// UniversalURL returns the mirror's URL for that version.
func UniversalURL(pkg string) string {
	return fmt.Sprintf("https://d.apkpure.net/b/APK/%s?versionCode=%d&nc=x86_64", pkg, LastUniversal)
}

// Result describes an accepted download.
type Result struct {
	Path         string            // where the verified APK now is
	SplitPath    string            // the split APK with the engine; "" if the engine is in Path
	Size         int64             // bytes downloaded
	SHA256       string            // hex digest of the downloaded file
	VersionName  string            // from the APK's manifest, e.g. "2.748.1527"
	VersionCode  int64             // from the APK's manifest
	MirrorName   string            // the file name the mirror offered
	Verification *apk.Verification // signature scheme and certificate
}

// Options controls a download.
type Options struct {
	// URL overrides MirrorURL(Package).
	URL string
	// Client is the HTTP client; nil uses one with a generous timeout.
	Client *http.Client
	// Progress, if set, is called as bytes arrive (total is -1 if unknown).
	Progress func(done, total int64)
	// Package is the expected package name; empty means Package.
	Package string
	// Engine is the library the download must bring ("lib/x86_64/libroblox.so"):
	// in the APK itself, or in a split APK next to it (SplitPath). Without it,
	// Download fails with a NoEngineError. "" does not check.
	Engine string
	// Fallback, if set, is the URL of an older APK to take when the latest
	// version has no Engine. It never replaces a newer client that has it.
	Fallback string
	// BundleURL overrides the package's BundleURL (tests only).
	BundleURL func(versionCode int64) string
	// Trusted overrides the pinned certificate list (tests only).
	Trusted []string
}

// userAgent identifies the tool generically; nothing about the user is sent.
const userAgent = "rbxrt"

// Download fetches the latest Roblox APK to dest (or, if that lacks the engine,
// the one at o.Fallback). dest is replaced only by a verified APK.
func Download(ctx context.Context, dest string, o Options) (*Result, error) {
	r, err := downloadAPK(ctx, dest, o)
	var none *NoEngineError
	if o.Fallback == "" || !errors.As(err, &none) {
		return r, err
	}
	have := installedVersion(dest, o.Engine)
	o.URL = o.Fallback
	if have > 0 {
		client := o.Client
		if client == nil {
			client = http.DefaultClient
		}
		remote, lookErr := lookAtRemote(ctx, client, o.URL, o.Engine)
		if lookErr != nil {
			return nil, err
		}
		if have >= remote.versionCode {
			return nil, fmt.Errorf("the installed version is as new as any the mirror has with this engine: %w", err)
		}
	}
	return downloadAPK(ctx, dest, o)
}

// installedVersion is the version code of the client at dest if it has the
// engine (in it or in its split APK), else 0.
func installedVersion(dest, engine string) int64 {
	a, err := apk.OpenArchive(dest)
	if err != nil {
		return 0
	}
	has := a.Has(engine)
	a.Close()
	if !has {
		if _, err := os.Stat(SplitPath(dest, engine)); err != nil {
			return 0
		}
	}
	m, err := readManifest(dest)
	if err != nil {
		return 0
	}
	return m.VersionCode
}

func downloadAPK(ctx context.Context, dest string, o Options) (*Result, error) {
	pkg := o.Package
	if pkg == "" {
		pkg = Package
	}
	url := o.URL
	if url == "" {
		url = MirrorURL(pkg)
	}
	client := o.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Minute}
	}
	trusted := o.Trusted
	if trusted == nil {
		var err error
		if trusted, err = apk.TrustedCertificates(); err != nil {
			return nil, err
		}
	}

	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return nil, err
	}

	// Without the engine in the APK, only the bundle is worth downloading
	if o.Engine != "" {
		if remote, err := lookAtRemote(ctx, client, url, o.Engine); err == nil && !remote.hasEngine {
			return downloadBundle(ctx, client, dest, pkg, trusted, remote.versionCode, remote.versionName, o)
		}
	}

	d, err := downloadTemp(ctx, client, url, filepath.Dir(dest), o.Progress)
	if err != nil {
		return nil, err
	}
	defer os.Remove(d.path) // gone already if it was moved to dest
	if err := checkSingleAPK(d.path); err != nil {
		return nil, err
	}
	v, err := apk.Verify(d.path, trusted)
	if err != nil {
		return nil, fmt.Errorf("downloaded file is not a genuine Roblox APK: %w", err)
	}
	m, err := readManifest(d.path)
	if err != nil {
		return nil, err
	}
	if m.Package != pkg {
		return nil, fmt.Errorf("downloaded APK is %q, not %s", m.Package, pkg)
	}
	if o.Engine != "" {
		a, err := apk.OpenArchive(d.path)
		if err != nil {
			return nil, err
		}
		has := a.Has(o.Engine)
		a.Close()
		if !has {
			return downloadBundle(ctx, client, dest, pkg, trusted, m.VersionCode, m.VersionName, o)
		}
	}
	if err := os.Rename(d.path, dest); err != nil {
		return nil, err
	}
	if o.Engine != "" {
		os.Remove(SplitPath(dest, o.Engine)) // of an older version
	}
	return &Result{
		Path:         dest,
		Size:         d.size,
		SHA256:       d.sha256,
		VersionName:  m.VersionName,
		VersionCode:  m.VersionCode,
		MirrorName:   d.name,
		Verification: v,
	}, nil
}

// downloadBundle fetches one version as a bundle with the engine's ABI and
// installs the two APKs it needs from it.
func downloadBundle(ctx context.Context, client *http.Client, dest, pkg string, trusted []string, code int64, version string, o Options) (*Result, error) {
	abi := EngineABI(o.Engine)
	url := BundleURL(pkg, code, abi)
	if o.BundleURL != nil {
		url = o.BundleURL(code)
	}
	d, err := downloadTemp(ctx, client, url, filepath.Dir(dest), o.Progress)
	var status *statusError
	if errors.As(err, &status) && (status.code == http.StatusNotFound || status.code == http.StatusGone) {
		return nil, &NoEngineError{ABI: abi, Version: version}
	}
	if err != nil {
		return nil, err
	}
	defer os.Remove(d.path)
	r, err := InstallBundle(d.path, dest, o.Engine, pkg, trusted)
	if err != nil {
		return nil, err
	}
	r.Size, r.SHA256, r.MirrorName = d.size, d.sha256, d.name
	return r, nil
}

// statusError is an answer other than 200 OK.
type statusError struct {
	url  string
	code int
}

func (e *statusError) Error() string { return fmt.Sprintf("download: %s: HTTP %d", e.url, e.code) }

type tempFile struct {
	path, sha256, name string
	size               int64
}

// downloadTemp downloads url to a temporary file in dir, complete or not at all.
func downloadTemp(ctx context.Context, client *http.Client, url, dir string, progress func(done, total int64)) (*tempFile, error) {
	tmp, err := os.CreateTemp(dir, ".download-*.apk")
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		tmp.Close()
		if !keep {
			os.Remove(tmp.Name())
		}
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &statusError{url, resp.StatusCode}
	}

	h := sha2.New256()
	var body io.Reader = resp.Body
	if progress != nil {
		body = &progressReader{r: resp.Body, total: resp.ContentLength, fn: progress}
	}
	n, err := io.Copy(io.MultiWriter(tmp, h), body)
	if err != nil {
		return nil, fmt.Errorf("download: %w", err)
	}
	if resp.ContentLength >= 0 && n != resp.ContentLength {
		return nil, fmt.Errorf("download: truncated: got %d of %d bytes", n, resp.ContentLength)
	}
	if err := tmp.Chmod(0o644); err != nil { // CreateTemp makes it 0600
		return nil, err
	}
	if err := tmp.Sync(); err != nil {
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	keep = true
	return &tempFile{path: tmp.Name(), sha256: hex.EncodeToString(h.Sum(nil)), name: dispositionName(resp), size: n}, nil
}

// checkSingleAPK rejects an XAPK bundle (a zip of split APKs), which the
// mirror serves for some apps: rbxrt runs a single universal APK.
func checkSingleAPK(path string) error {
	a, err := apk.OpenArchive(path)
	if err != nil {
		return fmt.Errorf("downloaded file is not an APK: %w", err)
	}
	defer a.Close()
	if a.Has("AndroidManifest.xml") {
		return nil
	}
	for _, e := range a.Entries() {
		if strings.HasSuffix(e, ".apk") {
			return errors.New("the mirror served an XAPK bundle (split APKs); rbxrt needs the universal APK")
		}
	}
	return errors.New("downloaded archive has no AndroidManifest.xml")
}

func readManifest(path string) (*apk.Manifest, error) {
	a, err := apk.OpenArchive(path)
	if err != nil {
		return nil, err
	}
	defer a.Close()
	data, err := a.Read("AndroidManifest.xml")
	if err != nil {
		return nil, err
	}
	return apk.ParseManifest(data)
}

func dispositionName(resp *http.Response) string {
	if _, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); err == nil {
		return params["filename"]
	}
	return ""
}

type progressReader struct {
	r     io.Reader
	done  int64
	total int64
	fn    func(done, total int64)
	last  time.Time
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.done += int64(n)
	if now := time.Now(); err != nil || now.Sub(p.last) > 250*time.Millisecond {
		p.last = now
		p.fn(p.done, p.total)
	}
	return n, err
}
