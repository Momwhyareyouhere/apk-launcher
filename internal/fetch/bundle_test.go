package fetch

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	armEngine = "lib/arm64-v8a/libroblox.so"
	pcEngine  = "lib/x86_64/libroblox.so"
)

// testSigner signs small APKs with the v2 scheme.
type testSigner struct {
	key  *ecdsa.PrivateKey
	cert []byte
}

func newSigner(t *testing.T) *testSigner {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"},
		NotBefore: time.Unix(0, 0), NotAfter: time.Now().Add(time.Hour)}
	cert, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return &testSigner{key, cert}
}

func (s *testSigner) sha() string {
	h := sha256.Sum256(s.cert)
	return hex.EncodeToString(h[:])
}

func le32(v int) []byte { return binary.LittleEndian.AppendUint32(nil, uint32(v)) }
func le64(v int) []byte { return binary.LittleEndian.AppendUint64(nil, uint64(v)) }
func cat(b ...[]byte) []byte {
	return bytes.Join(b, nil)
}
func prefixed(b ...[]byte) []byte {
	all := cat(b...)
	return append(le32(len(all)), all...)
}

// testZip returns a zip file with the entries (name, content, name, content ...).
func testZip(t *testing.T, entries ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i := 0; i < len(entries); i += 2 {
		w, err := zw.Create(entries[i])
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(entries[i+1]))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// testManifest is a binary AndroidManifest.xml with only a <manifest> element.
func testManifest(pkg, split string, code int) string {
	pool := []string{"manifest", "package", "versionCode", "versionName", "split", pkg, "9.9", split}
	var offs, data []byte
	for _, s := range pool {
		offs = append(offs, le32(len(data))...)
		data = append(data, byte(len(s)), byte(len(s)))
		data = append(append(data, s...), 0)
	}
	for len(data)%4 != 0 {
		data = append(data, 0)
	}
	chunk := func(typ, hdr int, body []byte) []byte {
		return cat(le32(typ|hdr<<16), le32(8+len(body)), body)
	}
	strs := chunk(0x0001, 28, cat(le32(len(pool)), le32(0), le32(1<<8), le32(28+len(offs)), le32(0), offs, data))
	attr := func(name, typ, value int) []byte {
		return cat(le32(-1), le32(name), le32(-1), le32(8|typ<<24), le32(value))
	}
	attrs := cat(attr(1, 3, 5), attr(2, 0x10, code), attr(3, 3, 6))
	n := 3
	if split != "" {
		attrs = append(attrs, attr(4, 3, 7)...)
		n++
	}
	start := chunk(0x0102, 16, cat(le32(1), le32(-1), le32(-1), le32(0), le32(20|20<<16), le32(n), le32(0), attrs))
	return string(chunk(0x0003, 8, cat(strs, start)))
}

// apk builds a signed APK; extra is more entries (name, content ...).
func (s *testSigner) apk(t *testing.T, split string, code int, extra ...string) []byte {
	t.Helper()
	z := testZip(t, append([]string{"AndroidManifest.xml", testManifest(Package, split, code)}, extra...)...)
	eocd := z[len(z)-22:]
	cd := int(binary.LittleEndian.Uint32(eocd[16:]))
	contents, dir := z[:cd], z[cd:len(z)-22]

	var chunks []byte // all sections are far below the 1 MB chunk size
	for _, sec := range [][]byte{contents, dir, eocd} {
		h := sha256.Sum256(cat([]byte{0xa5}, le32(len(sec)), sec))
		chunks = append(chunks, h[:]...)
	}
	digest := sha256.Sum256(cat([]byte{0x5a}, le32(3), chunks))

	const ecdsaSHA256 = 0x0201
	signed := cat(prefixed(prefixed(le32(ecdsaSHA256), prefixed(digest[:]))), prefixed(prefixed(s.cert)), prefixed())
	h := sha256.Sum256(signed)
	sig, err := ecdsa.SignASN1(rand.Reader, s.key, h[:])
	if err != nil {
		t.Fatal(err)
	}
	pub, err := x509.MarshalPKIXPublicKey(&s.key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	v2 := prefixed(prefixed(prefixed(signed), prefixed(prefixed(le32(ecdsaSHA256), prefixed(sig))), prefixed(pub)))
	pair := cat(le64(4+len(v2)), le32(0x7109871a), v2)
	size := le64(len(pair) + 24)
	block := cat(size, pair, size, []byte("APK Sig Block 42"))
	end := cat(eocd[:16], le32(cd+len(block)), eocd[20:])
	return cat(contents, block, dir, end)
}

func writeFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func bundleOf(t *testing.T, base, split []byte) []byte {
	t.Helper()
	return testZip(t, "manifest.json", "{}", "com.roblox.client.apk", string(base), "config.arm64_v8a.apk", string(split))
}

func TestInstallBundle(t *testing.T) {
	s := newSigner(t)
	base, split := s.apk(t, "", 7), s.apk(t, "config.arm64_v8a", 7, armEngine, "engine")
	dest := filepath.Join(t.TempDir(), "instance", "base.apk")
	r, err := InstallBundle(writeFile(t, "a.xapk", bundleOf(t, base, split)), dest, armEngine, "", []string{s.sha()})
	if err != nil {
		t.Fatal(err)
	}
	if r.VersionCode != 7 || r.VersionName != "9.9" || r.SplitPath != SplitPath(dest, armEngine) {
		t.Fatalf("result = %+v", r)
	}
	if got, _ := os.ReadFile(dest); !bytes.Equal(got, base) {
		t.Error("base.apk is not the bundle's base")
	}
	if got, _ := os.ReadFile(r.SplitPath); !bytes.Equal(got, split) {
		t.Error("the split APK is not the bundle's")
	}
	if entries, _ := os.ReadDir(filepath.Dir(dest)); len(entries) != 2 {
		t.Errorf("temporary files left behind: %v", entries)
	}
	if err := CheckSplit(dest, r.SplitPath, []string{s.sha()}); err != nil {
		t.Errorf("CheckSplit: %v", err)
	}
}

// Whatever is wrong with a bundle, the installed client stays as it was.
func TestInstallBundleRejectsAndKeepsPrevious(t *testing.T) {
	s, evil := newSigner(t), newSigner(t)
	base, split := s.apk(t, "", 7), s.apk(t, "config.arm64_v8a", 7, armEngine, "engine")
	tampered := bytes.Replace(split, []byte("AndroidManifest"), []byte("AndroidManifesT"), 1) // the local header only
	if bytes.Equal(tampered, split) {
		t.Fatal("nothing tampered with")
	}
	for name, tc := range map[string]struct {
		bundle []byte
		want   string
	}{
		"tampered engine":       {bundleOf(t, base, tampered), "arm64-v8a APK is not a genuine Roblox APK"},
		"engine by someone":     {bundleOf(t, base, evil.apk(t, "config.arm64_v8a", 7, armEngine, "evil")), "arm64-v8a APK is not a genuine Roblox APK"},
		"base by someone":       {bundleOf(t, evil.apk(t, "", 7), split), "base APK is not a genuine Roblox APK"},
		"engine of another one": {bundleOf(t, base, s.apk(t, "config.arm64_v8a", 6, armEngine, "old")), "does not belong"},
		"other processor":       {bundleOf(t, base, s.apk(t, "config.armeabi_v7a", 7, "lib/armeabi-v7a/libroblox.so", "x")), "not for arm64-v8a (only for armeabi-v7a)"},
		"no base":               {testZip(t, "config.arm64_v8a.apk", string(split)), "no base APK"},
		"two bases":             {bundleOf(t, base, base), "more than one base"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			dest := filepath.Join(dir, "base.apk")
			os.WriteFile(dest, []byte("old base"), 0o644)
			os.WriteFile(SplitPath(dest, armEngine), []byte("old split"), 0o644)
			_, err := InstallBundle(writeFile(t, "a.xapk", tc.bundle), dest, armEngine, "", []string{s.sha()})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			b, _ := os.ReadFile(dest)
			p, _ := os.ReadFile(SplitPath(dest, armEngine))
			if string(b) != "old base" || string(p) != "old split" {
				t.Error("a rejected bundle replaced the installed client")
			}
			if entries, _ := os.ReadDir(dir); len(entries) != 2 {
				t.Errorf("temporary files left behind: %v", entries)
			}
		})
	}
}

// The mirror from 2.750 on: the APK has no engine, the ARM64 bundle exists and
// the x86_64 one is gone. With and without partial downloads.
func TestDownloadSplitApp(t *testing.T) {
	s := newSigner(t)
	base, split := s.apk(t, "", 7), s.apk(t, "config.arm64_v8a", 7, armEngine, "engine")
	bundle := bundleOf(t, base, split)
	for _, ranges := range []bool{true, false} {
		whole := 0 // complete downloads of the APK without an engine
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/apk":
				if r.Header.Get("Range") == "" {
					whole++
				}
				if ranges {
					http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(base))
				} else {
					w.Write(base)
				}
			case "/arm/7":
				w.Write(bundle)
			default:
				http.Error(w, "gone", http.StatusGone)
			}
		}))
		defer srv.Close()
		get := func(dest, engine, abi string) (*Result, error) {
			return Download(context.Background(), dest, Options{URL: srv.URL + "/apk", Trusted: []string{s.sha()}, Engine: engine,
				BundleURL: func(code int64) string { return srv.URL + "/" + abi + "/" + big.NewInt(code).String() }})
		}
		dest := filepath.Join(t.TempDir(), "base.apk")
		r, err := get(dest, armEngine, "arm")
		if err != nil {
			t.Fatalf("ranges %v: %v", ranges, err)
		}
		if r.SplitPath == "" || r.Size != int64(len(bundle)) {
			t.Errorf("ranges %v: result = %+v", ranges, r)
		}
		if ranges && whole != 0 {
			t.Error("the APK without an engine was downloaded completely")
		}

		// an installed client survives an update the mirror has no engine for
		os.WriteFile(dest, []byte("old"), 0o644)
		var none *NoEngineError
		if _, err := get(dest, pcEngine, "pc"); !errors.As(err, &none) || none.ABI != "x86_64" || none.Version != "9.9" {
			t.Errorf("ranges %v: err = %v, want a NoEngineError", ranges, err)
		}
		if got, _ := os.ReadFile(dest); string(got) != "old" {
			t.Errorf("ranges %v: the installed client was replaced", ranges)
		}
	}
}

// Without the engine in the latest version, the fallback comes; but it never
// replaces a newer client that has the engine.
func TestDownloadFallback(t *testing.T) {
	s := newSigner(t)
	latest, universal := s.apk(t, "", 9), s.apk(t, "", 7, pcEngine, "engine")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(latest))
		case "/universal":
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(universal))
		default:
			http.Error(w, "gone", http.StatusGone)
		}
	}))
	defer srv.Close()
	o := Options{URL: srv.URL + "/latest", Fallback: srv.URL + "/universal", Trusted: []string{s.sha()}, Engine: pcEngine,
		BundleURL: func(int64) string { return srv.URL + "/gone" }}
	dest := filepath.Join(t.TempDir(), "base.apk")
	for _, c := range []struct {
		name  string
		have  []byte // the client before
		split []byte
		want  []byte
	}{
		{"nothing installed", nil, nil, universal},
		{"newer without the engine", latest, nil, universal},
		{"older with the engine", s.apk(t, "", 5, pcEngine, "engine"), nil, universal},
		{"newer with the engine in a split", latest, []byte("split"), latest},
	} {
		os.Remove(dest)
		os.Remove(SplitPath(dest, pcEngine))
		if c.have != nil {
			os.WriteFile(dest, c.have, 0o644)
		}
		if c.split != nil {
			os.WriteFile(SplitPath(dest, pcEngine), c.split, 0o644)
		}
		_, err := Download(context.Background(), dest, o)
		if kept := bytes.Equal(c.want, latest); kept != (err != nil) {
			t.Errorf("%s: err = %v", c.name, err)
		}
		if got, _ := os.ReadFile(dest); !bytes.Equal(got, c.want) {
			t.Errorf("%s: the wrong client is installed", c.name)
		}
	}
}

// A universal APK needs no bundle, and an old split APK must not stay behind.
func TestDownloadUniversalAPK(t *testing.T) {
	s := newSigner(t)
	universal := s.apk(t, "", 8, pcEngine, "engine", armEngine, "engine")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(universal))
	}))
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "base.apk")
	os.WriteFile(SplitPath(dest, pcEngine), []byte("old"), 0o644)
	r, err := Download(context.Background(), dest, Options{URL: srv.URL, Trusted: []string{s.sha()}, Engine: pcEngine})
	if err != nil {
		t.Fatal(err)
	}
	if r.SplitPath != "" {
		t.Errorf("SplitPath = %q", r.SplitPath)
	}
	if _, err := os.Stat(SplitPath(dest, pcEngine)); !os.IsNotExist(err) {
		t.Error("the old split APK is still there")
	}
}
