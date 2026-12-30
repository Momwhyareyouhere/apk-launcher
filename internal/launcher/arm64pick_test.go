package launcher

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The newer of the downloaded and the packaged emulator runs.
func TestArm64Program(t *testing.T) {
	root := filepath.Join(t.TempDir(), "instances")
	own, pkg := filepath.Join(arm64Dir(root), "bin"), t.TempDir()
	write := func(p, s string) {
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(s), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := runtimeDir
	runtimeDir = pkg
	defer func() { runtimeDir = old }()
	write(filepath.Join(pkg, "rbxrt-arm64"), "")
	write(filepath.Join(pkg, "VERSION"), "aaaaaaa-bbbbbbb-ccccccc-2000\n")
	write(filepath.Join(pkg, "ARM64EMU_VERSION"), "bbbbbbb\n")
	s := &Store{Root: root}
	check := func(what, dir, commit string) {
		t.Helper()
		if p := arm64Program(root, "rbxrt-arm64"); filepath.Dir(p) != dir {
			t.Errorf("%s: runs %s", what, p)
		}
		if st := s.Arm64Status(); !st.Installed || st.Commit != commit {
			t.Errorf("%s: status %+v", what, st)
		}
	}
	check("nothing downloaded", pkg, "bbbbbbb")
	info := filepath.Join(own, "INFO")
	write(filepath.Join(own, "rbxrt-arm64"), "")
	write(info, "ddddddd\n2026-01-01\ntext\n")
	os.Chtimes(info, time.Unix(1000, 0), time.Unix(1000, 0))
	check("an old download", pkg, "bbbbbbb")
	os.Chtimes(info, time.Unix(3000, 0), time.Unix(3000, 0))
	check("a newer download", own, "ddddddd")
}
