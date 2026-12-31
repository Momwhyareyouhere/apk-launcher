package launcher

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testTarball(t *testing.T, files map[string]string) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(body))
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

// a fake GitHub: the release, its programs and their checksum
func fakeReleases(t *testing.T, tarball []byte, sum string) *httptest.Server {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			fmt.Fprintf(w, `{"tag_name":"build-abc1234","published_at":"2026-12-10T12:00:00Z","assets":[
				{"name":%q,"browser_download_url":"%s/programs","size":%d},
				{"name":%q,"browser_download_url":"%s/sum","size":64}]}`,
				Arm64Asset, srv.URL, len(tarball), Arm64Asset+".sha256", srv.URL)
		case "/programs":
			w.Write(tarball)
		case "/sum":
			fmt.Fprintf(w, "%s  %s\n", sum, Arm64Asset)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("APK_LAUNCHER_ARM64EMU_RELEASES", srv.URL+"/latest")
	return srv
}

func TestArm64Download(t *testing.T) {
	s, _ := testStore(t)
	files := map[string]string{
		"rbxrt-arm64":   "#!/bin/sh\necho new\n",
		"dexvm":         "#!/bin/sh\necho dexvm\n",
		"framework.dex": "dex",
		"INFO":          "abc1234\n2026-12-10\nJIT stage 2\n",
		"../evil":       "must not be written",
	}
	tarball := testTarball(t, files)
	h := sha256.Sum256(tarball)
	fakeReleases(t, tarball, hex.EncodeToString(h[:]))

	if err := s.Arm64Download(io.Discard); err != nil {
		t.Fatal(err)
	}
	st := s.Arm64Status()
	if !st.Installed || st.Commit != "abc1234" || st.Date != "2026-12-10" || st.Subject != "JIT stage 2" {
		t.Fatalf("status after the download: %+v", st)
	}
	if _, err := os.Stat(filepath.Join(s.Arm64Dir(), "evil")); err == nil {
		t.Fatal("a path from the archive was written outside the programs' folder")
	}
	if p := downloadedDexvm(s.Root); p == "" {
		t.Fatal("the downloaded dexvm is not used")
	}

	// a damaged download: an error, and the version from before stays
	fakeReleases(t, tarball, strings.Repeat("0", 64))
	err := s.Arm64Download(io.Discard)
	if err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("a wrong checksum gave %v", err)
	}
	if st := s.Arm64Status(); st.Commit != "abc1234" {
		t.Fatalf("the old version is gone after a failed update: %+v", st)
	}
	if _, err := os.Stat(filepath.Join(s.Arm64Dir(), "bin.new")); err == nil {
		t.Fatal("a failed update left bin.new behind")
	}
}

// GitHub can answer with a release older than the package (its answers are
// cached for a while): the package's emulator stays in use.
func TestArm64DownloadOlderThanPackage(t *testing.T) {
	s, _ := testStore(t)
	tarball := testTarball(t, map[string]string{
		"rbxrt-arm64": "old", "dexvm": "old", "framework.dex": "dex", "INFO": "abc1234\n2026-12-10\ntext\n",
	})
	h := sha256.Sum256(tarball)
	fakeReleases(t, tarball, hex.EncodeToString(h[:]))
	pkg, old := t.TempDir(), runtimeDir
	runtimeDir = pkg
	defer func() { runtimeDir = old }()
	os.WriteFile(filepath.Join(pkg, "rbxrt-arm64"), nil, 0o755)
	published := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC).Unix()
	for _, c := range []struct {
		built int64
		own   bool
	}{{published + 60, false}, {published - 60, true}} {
		os.WriteFile(filepath.Join(pkg, "VERSION"), []byte(fmt.Sprintf("a-b-c-%d\n", c.built)), 0o644)
		var out bytes.Buffer
		if err := s.Arm64Download(&out); err != nil {
			t.Fatal(err)
		}
		if own := filepath.Dir(arm64Program(s.Root, "rbxrt-arm64")) != pkg; own != c.own {
			t.Errorf("package built at %+d s: the download is used: %v", c.built-published, own)
		}
		if said := strings.Contains(out.String(), "it uses its own"); said == c.own {
			t.Errorf("wrong message:\n%s", out.String())
		}
	}
}
