package launcher

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var backupInfoGame = &AppInfo{Package: "com.example.game", VersionName: "1.0", Runner: RunnerUnityrt}

func put(t *testing.T, in *Instance, rel, text string) {
	t.Helper()
	p := filepath.Join(in.DataDir(), rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func has(t *testing.T, in *Instance, rel, want string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(in.DataDir(), rel))
	if want == "" {
		if err == nil {
			t.Errorf("%s is there: %q", rel, b)
		}
		return
	}
	if err != nil || string(b) != want {
		t.Errorf("%s = %q, %v; want %q", rel, b, err, want)
	}
}

func backupGame(t *testing.T) (*Store, *Instance, string) {
	t.Helper()
	s, app := testStore(t)
	in, err := s.Create("game", app, backupInfoGame)
	if err != nil {
		t.Fatal(err)
	}
	put(t, in, "external/profile/save", "level 5")
	put(t, in, "shared_prefs/p.json", "coins 100")
	put(t, in, "device_id", "abc")
	put(t, in, "lib/arm64-v8a/libgame.so", "code")
	put(t, in, "cache/x", "cached")
	put(t, in, "apks/base.apk", "unpacked bundle")
	put(t, in, "external/il2cpp/meta", "unpacked")
	return s, in, app
}

func TestBackupRestore(t *testing.T) {
	s, in, app := backupGame(t)
	if l, err := s.Backups(in); err != nil || len(l) != 0 {
		t.Fatalf("before any: %v, %v", l, err)
	}
	old := time.Now().Add(-48 * time.Hour).Truncate(2 * time.Second)
	os.Chtimes(filepath.Join(in.DataDir(), "device_id"), old, old)
	b, err := s.Backup("game")
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(b.Path); err != nil || st.Mode().Perm() != 0o600 || st.Size() != b.Size {
		t.Errorf("backup file: %v, %v", st, err)
	}
	z, err := zip.OpenReader(b.Path)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range z.File {
		if strings.Contains(f.Name, "lib/") || strings.Contains(f.Name, "apks") || strings.Contains(f.Name, "cache") || strings.Contains(f.Name, "il2cpp") {
			t.Errorf("%s is in the backup", f.Name)
		}
	}
	z.Close()

	// play on, then go back
	put(t, in, "external/profile/save", "level 9")
	put(t, in, "external/profile/later", "new file")
	put(t, in, "lib/arm64-v8a/libgame.so", "code 2")
	before, err := s.Restore("game", b.Path)
	if err != nil {
		t.Fatal(err)
	}
	has(t, in, "external/profile/save", "level 5")
	has(t, in, "external/profile/later", "")
	has(t, in, "shared_prefs/p.json", "coins 100")
	has(t, in, "lib/arm64-v8a/libgame.so", "code 2")
	has(t, in, "cache/x", "cached")
	has(t, in, "apks/base.apk", "unpacked bundle")
	has(t, in, "external/il2cpp/meta", "unpacked")
	if st, err := os.Stat(filepath.Join(in.DataDir(), "device_id")); err != nil || !st.ModTime().Equal(old) {
		t.Errorf("device_id's time: %v, want %v", st.ModTime(), old)
	}
	if before == nil || !before.Auto {
		t.Fatalf("no backup of what was replaced: %+v", before)
	}
	ents, _ := os.ReadDir(in.Dir())
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".") {
			t.Errorf("left behind: %s", e.Name())
		}
	}
	// and forward again
	if _, err := s.Restore("game", before.Path); err != nil {
		t.Fatal(err)
	}
	has(t, in, "external/profile/save", "level 9")
	has(t, in, "external/profile/later", "new file")

	// backups outlive the instance, and serve another one of the same app
	if err := s.Remove("game"); err != nil {
		t.Fatal(err)
	}
	in2, err := s.Create("again", app, backupInfoGame)
	if err != nil {
		t.Fatal(err)
	}
	if latest, err := s.FindBackup(in2, "latest"); err != nil || latest.Path != b.Path {
		t.Fatalf("latest: %+v, %v", latest, err)
	}
	if before, err := s.Restore("again", b.Path); err != nil || before != nil {
		t.Fatalf("into an empty instance: %+v, %v", before, err)
	}
	has(t, in2, "external/profile/save", "level 5")
}

func TestBackupKeepsFewAutomatic(t *testing.T) {
	s, in, _ := backupGame(t)
	b, err := s.Backup("game")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < keepAuto+2; i++ {
		if _, err := s.Restore("game", b.Path); err != nil {
			t.Fatal(err)
		}
	}
	l, err := s.Backups(in)
	if err != nil || len(l) != keepAuto+1 || l[len(l)-1].Path != b.Path {
		t.Errorf("%d backups, %v; want %d and the user's own among them", len(l), err, keepAuto+1)
	}
}

func TestBackupRefuses(t *testing.T) {
	s, in, app := backupGame(t)
	b, err := s.Backup("game")
	if err != nil {
		t.Fatal(err)
	}
	// a running game
	lock, err := lockRun(in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Backup("game"); err == nil || !strings.Contains(err.Error(), "running") {
		t.Errorf("backup of a running game: %v", err)
	}
	if _, err := s.Restore("game", b.Path); err == nil || !strings.Contains(err.Error(), "running") {
		t.Errorf("restore into a running game: %v", err)
	}
	lock.Close()
	// another app
	other := *backupInfoGame
	other.Package = "com.example.other"
	if _, err := s.Create("other", app, &other); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Restore("other", b.Path); err == nil {
		t.Error("another app's backup was accepted")
	}
	if _, err := s.Backup("other"); err == nil {
		t.Error("a backup of nothing was made")
	}
	// Roblox
	if _, err := s.Create("roblox", app, &AppInfo{Package: robloxPackage, Runner: RunnerRbxrt}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Backup("roblox"); err == nil {
		t.Error("Roblox was backed up")
	}

	// damaged and hostile files change nothing
	dir := t.TempDir()
	raw, _ := os.ReadFile(b.Path)
	cut := filepath.Join(dir, "cut.zip")
	os.WriteFile(cut, raw[:len(raw)/2], 0o600)
	bad := []string{cut}
	for i, name := range []string{"data/../../evil", "data//abs", "data/a/../../../evil", `data/..\evil`} {
		p := filepath.Join(dir, "bad"+string(rune('0'+i))+".zip")
		f, _ := os.Create(p)
		z := zip.NewWriter(f)
		w, _ := z.Create(backupInfoFile)
		w.Write([]byte(`{"package":"com.example.game"}`))
		w, _ = z.Create(name)
		w.Write([]byte("evil"))
		z.Close()
		f.Close()
		bad = append(bad, p)
	}
	for _, p := range bad {
		if _, err := s.Restore("game", p); err == nil {
			t.Errorf("%s was restored", filepath.Base(p))
		}
	}
	has(t, in, "external/profile/save", "level 5")
	if l, _ := s.Backups(in); len(l) != 1 {
		t.Errorf("%d backups after refused restores, want 1", len(l))
	}
}
