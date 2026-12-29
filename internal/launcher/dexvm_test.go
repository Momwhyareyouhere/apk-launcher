package launcher

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Of the packaged and the downloaded dexvm, the newer one runs.
func TestNewestDexvm(t *testing.T) {
	put := func(dir, version string) string {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, text := range map[string]string{"dexvm": "x", "framework.dex": "x", "DEXVM_VERSION": version} {
			p := filepath.Join(dir, name)
			os.Remove(p)
			if text == "" {
				continue
			}
			if err := os.WriteFile(p, []byte(text), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return filepath.Join(dir, "dexvm")
	}
	t.Setenv("APK_LAUNCHER_DEXVM", "")
	root := t.TempDir()
	runtimeDir = t.TempDir()
	defer func() { runtimeDir = "" }()
	in := &Instance{Name: "a", dir: filepath.Join(root, "a")}
	in.App.Runner = RunnerDexvm
	downloads := filepath.Join(arm64Dir(root), "bin")
	for _, c := range []struct {
		packaged, downloaded string
		wantPackaged         bool
	}{
		{"200 abc", "", true}, // a download from before there was a DEXVM_VERSION
		{"200 abc", "100 def", true},
		{"200 abc", "300 def", false},
		{"200 abc", "200 abc", false},
	} {
		packaged, want := put(runtimeDir, c.packaged), put(downloads, c.downloaded)
		if c.wantPackaged {
			want = packaged
		}
		cmd, err := Command(in)
		if err != nil {
			t.Fatal(err)
		}
		if cmd.Path != want {
			t.Errorf("packaged %q, downloaded %q: runs %s, want %s", c.packaged, c.downloaded, cmd.Path, want)
		}
		if !slices.Contains(cmd.Env, "DEXVM_DATA="+in.DataDir()) {
			t.Error("dexvm is not told where the app's data is")
		}
	}
}
