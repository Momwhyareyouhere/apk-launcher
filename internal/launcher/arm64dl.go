package launcher

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"apk-launcher/internal/sha2"
)

// Updating the ARM64 emulator by download: every arm64emu release on GitHub
// carries the programs that contain the emulator, ready built (by
// packaging/arm64emu-release.sh):
//
//	arm64emu-programs-x86_64.tar.gz         rbxrt-arm64, unityrt-arm64, dexvm, framework.dex, INFO
//	arm64emu-programs-x86_64.tar.gz.sha256  its checksum
//
// Arm64Download fetches the newest one into <root>/../arm64/bin. Nothing is
// built, so it works in the Flatpak and in an AppImage on any PC.

// Arm64Asset is the file of a release with the programs.
const Arm64Asset = "arm64emu-programs-x86_64.tar.gz"

// arm64Programs are the files the download brings (INFO: the arm64emu
// commit, its date and its first line, one per line).
var arm64Programs = []string{"rbxrt-arm64", "dexvm", "framework.dex", "INFO"}

// arm64OptionalPrograms: files that only newer releases bring.
var arm64OptionalPrograms = []string{"unityrt-arm64", "DEXVM_VERSION"}

// the GitHub API's answer for a release (the parts used)
type ghRelease struct {
	TagName   string    `json:"tag_name"`
	Published time.Time `json:"published_at"`
	Assets    []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
		Size int64  `json:"size"`
	} `json:"assets"`
}

var httpClient = &http.Client{Timeout: 10 * time.Minute}

func httpGet(url string) (*http.Response, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "apk-launcher")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return resp, nil
}

// latestArm64Release is the newest arm64emu release
// ($APK_LAUNCHER_ARM64EMU_RELEASES: another GitHub API URL for it).
func latestArm64Release() (*ghRelease, error) {
	url := strings.Replace(Arm64Repo, "https://github.com/", "https://api.github.com/repos/", 1) + "/releases/latest"
	if u := os.Getenv("APK_LAUNCHER_ARM64EMU_RELEASES"); u != "" {
		url = u
	}
	resp, err := httpGet(url)
	if err != nil {
		return nil, fmt.Errorf("asking GitHub for the newest arm64emu: %w", err)
	}
	defer resp.Body.Close()
	var r ghRelease
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, fmt.Errorf("GitHub's answer: %w", err)
	}
	return &r, nil
}

// Arm64Download sets up the emulator, or updates it, from the newest arm64emu
// release; progress goes to w. The old version is replaced only once the new
// one is complete and its checksum is right.
func (s *Store) Arm64Download(w io.Writer) error {
	fmt.Fprintf(w, "== asking GitHub for the newest arm64emu\n")
	rel, err := latestArm64Release()
	if err != nil {
		return err
	}
	var url, sumURL string
	var size int64
	for _, a := range rel.Assets {
		switch a.Name {
		case Arm64Asset:
			url, size = a.URL, a.Size
		case Arm64Asset + ".sha256":
			sumURL = a.URL
		}
	}
	if url == "" || sumURL == "" {
		return fmt.Errorf("the newest arm64emu release (%s) has no ready-built programs", rel.TagName)
	}
	fmt.Fprintf(w, "release %s\n", rel.TagName)

	resp, err := httpGet(sumURL)
	if err != nil {
		return fmt.Errorf("downloading the checksum: %w", err)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	if err != nil {
		return err
	}
	want := strings.ToLower(strings.Fields(string(b) + " ")[0])
	if len(want) != 64 {
		return fmt.Errorf("the release's checksum file is not a SHA-256")
	}

	base := s.Arm64Dir()
	if err := os.MkdirAll(base, 0o755); err != nil {
		return err
	}
	bin := filepath.Join(base, "bin")
	fresh := bin + ".new"
	os.RemoveAll(fresh)
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(fresh)
		}
	}()
	if err := os.MkdirAll(fresh, 0o755); err != nil {
		return err
	}

	fmt.Fprintf(w, "\n== downloading the programs (%.1f MB)\n", float64(size)/(1<<20))
	resp, err = httpGet(url)
	if err != nil {
		return fmt.Errorf("downloading: %w", err)
	}
	defer resp.Body.Close()
	tmp := filepath.Join(fresh, ".download")
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	h := sha2.New256()
	pw := &progressWriter{w: w, total: size, next: time.Now()}
	_, err = io.Copy(io.MultiWriter(f, h, pw), resp.Body)
	f.Close()
	if err != nil {
		return fmt.Errorf("downloading: %w", err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("the download is damaged (its checksum is wrong): try again")
	}
	fmt.Fprintf(w, "checksum right\n")

	fmt.Fprintf(w, "\n== unpacking\n")
	if err := untarPrograms(tmp, fresh); err != nil {
		return err
	}
	os.Remove(tmp)
	for _, name := range arm64Programs {
		if _, err := os.Stat(filepath.Join(fresh, name)); err != nil {
			return fmt.Errorf("the release has no %s", name)
		}
	}

	// INFO's time decides whether this or the package's is used (packageNewer):
	// the release's, since GitHub can answer with one older than the package.
	if !rel.Published.IsZero() {
		if err := os.Chtimes(filepath.Join(fresh, "INFO"), rel.Published, rel.Published); err != nil {
			return err
		}
	}

	fmt.Fprintf(w, "\n== replacing the old version\n")
	old := bin + ".old"
	os.RemoveAll(old)
	if _, err := os.Stat(bin); err == nil {
		if err := os.Rename(bin, old); err != nil {
			return err
		}
	}
	if err := os.Rename(fresh, bin); err != nil {
		os.Rename(old, bin) // put the old one back
		return err
	}
	ok = true
	os.RemoveAll(old)
	// a clone from building it before is no longer what runs
	os.RemoveAll(filepath.Join(base, "arm64emu"))
	os.RemoveAll(filepath.Join(base, "src"))
	st := s.Arm64Status()
	fmt.Fprintf(w, "arm64emu %s (%s) is set up\n", st.Commit, st.Date)
	if bundled("rbxrt-arm64") != "" && packageNewer(s.Root) {
		fmt.Fprintf(w, "this launcher brings a newer one than the download: it uses its own\n")
	}
	return nil
}

// untarPrograms unpacks the release's programs (only those, flat) into dir.
func untarPrograms(file, dir string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(bufio.NewReader(f))
	if err != nil {
		return fmt.Errorf("unpacking: %w", err)
	}
	tr := tar.NewReader(gz)
	wanted := map[string]bool{}
	for _, n := range append(arm64Programs, arm64OptionalPrograms...) {
		wanted[n] = true
	}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("unpacking: %w", err)
		}
		name := filepath.Base(hdr.Name)
		if hdr.Typeflag != tar.TypeReg || !wanted[name] {
			continue // nothing but the known files, and never a path elsewhere
		}
		mode := os.FileMode(0o644)
		if name == "rbxrt-arm64" || name == "unityrt-arm64" || name == "dexvm" {
			mode = 0o755
		}
		out, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, io.LimitReader(tr, 512<<20))
		out.Close()
		if err != nil {
			return fmt.Errorf("unpacking %s: %w", name, err)
		}
	}
}

// progressWriter prints how far a download is, a few times a second at most.
type progressWriter struct {
	w           io.Writer
	total, done int64
	next        time.Time
}

func (p *progressWriter) Write(b []byte) (int, error) {
	p.done += int64(len(b))
	if now := time.Now(); now.After(p.next) || p.done == p.total {
		p.next = now.Add(500 * time.Millisecond)
		if p.total > 0 {
			fmt.Fprintf(p.w, "%.1f of %.1f MB\n", float64(p.done)/(1<<20), float64(p.total)/(1<<20))
		}
	}
	return len(b), nil
}

// downloadedArm64Info is the INFO of downloaded programs: commit, date, first line.
func downloadedArm64Info(root string) (commit, date, subject string, ok bool) {
	b, err := os.ReadFile(filepath.Join(arm64Dir(root), "bin", "INFO"))
	if err != nil {
		return "", "", "", false
	}
	lines := strings.SplitN(strings.TrimSpace(string(b)), "\n", 3)
	for len(lines) < 3 {
		lines = append(lines, "")
	}
	return lines[0], lines[1], lines[2], true
}

// dexvmDate is when the packaged dexvm's last commit was made (seconds since
// 1970), from the DEXVM_VERSION file next to it: "<seconds> <commit>". 0
// without that file (packages before 0.1.6 have none).
func dexvmDate(prog string) int64 {
	b, err := os.ReadFile(filepath.Join(filepath.Dir(prog), "DEXVM_VERSION"))
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseInt(strings.Fields(string(b) + " 0")[0], 10, 64)
	return n
}

// downloadedDexvm is dexvm from the downloaded programs, or "".
func downloadedDexvm(root string) string {
	p := filepath.Join(arm64Dir(root), "bin", "dexvm")
	if isExecutable(p) {
		if _, err := os.Stat(filepath.Join(arm64Dir(root), "bin", "framework.dex")); err == nil {
			return p
		}
	}
	return ""
}
