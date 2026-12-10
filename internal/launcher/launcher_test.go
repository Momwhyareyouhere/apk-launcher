package launcher

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	app := filepath.Join(dir, "game.apk")
	if err := os.WriteFile(app, []byte("not really an apk"), 0o644); err != nil {
		t.Fatal(err)
	}
	return &Store{Root: filepath.Join(dir, "instances")}, app
}

var testInfo = &AppInfo{Package: "com.example.game", VersionName: "1.0", Runner: RunnerDexvm}

func TestNames(t *testing.T) {
	for _, ok := range []string{"vector", "roblox-alt", "a", "My.Game_2"} {
		if err := CheckName(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "-x", ".hidden", "a/b", "..", "with space", strings.Repeat("x", 65)} {
		if CheckName(bad) == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	s, app := testStore(t)
	if n := s.SuggestName("com.nekki.vector"); n != "vector" {
		t.Errorf("SuggestName = %q", n)
	}
	if n := s.SuggestName("com.roblox.client"); n != "roblox" {
		t.Errorf("SuggestName(roblox) = %q", n)
	}
	if _, err := s.Create("vector", app, testInfo); err != nil {
		t.Fatal(err)
	}
	if n := s.SuggestName("com.nekki.vector"); n != "vector-2" {
		t.Errorf("SuggestName with vector taken = %q", n)
	}
}

func TestStore(t *testing.T) {
	s, app := testStore(t)
	in, err := s.Create("game", app, testInfo)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(in.AppPath()); err != nil || string(b) != "not really an apk" {
		t.Fatalf("app file: %q, %v", b, err)
	}
	if _, err := s.Create("game", app, testInfo); err == nil {
		t.Error("a second instance with the same name was made")
	}
	os.WriteFile(filepath.Join(in.DataDir(), "save.txt"), []byte("level 3"), 0o644)

	c, err := s.Clone("game", "game-alt")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(c.DataDir(), "save.txt")); string(b) != "level 3" {
		t.Errorf("clone's data: %q", b)
	}
	// the clone's data is its own
	os.WriteFile(filepath.Join(c.DataDir(), "save.txt"), []byte("level 9"), 0o644)
	if b, _ := os.ReadFile(filepath.Join(in.DataDir(), "save.txt")); string(b) != "level 3" {
		t.Errorf("changing the clone changed the original: %q", b)
	}

	list, err := s.List()
	if err != nil || len(list) != 2 || list[0].Name != "game" || list[1].Name != "game-alt" {
		t.Fatalf("List = %v, %v", list, err)
	}
	if list[1].App.Package != "com.example.game" {
		t.Errorf("clone's app: %+v", list[1].App)
	}

	// clearing the clone's data leaves the app and the original's data
	if err := s.ClearData("game-alt"); err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(c.DataDir()); len(ents) != 0 {
		t.Errorf("data left after ClearData: %v", ents)
	}
	if _, err := os.Stat(c.AppPath()); err != nil {
		t.Errorf("ClearData removed the app: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(in.DataDir(), "save.txt")); string(b) != "level 3" {
		t.Errorf("ClearData of the clone changed the original: %q", b)
	}
	if ents, _ := os.ReadDir(c.Dir()); len(ents) != 4 { // app data logs instance.json
		t.Errorf("instance folder after ClearData: %v", ents)
	}

	// importing an old data folder moves it in, only into empty data
	old := filepath.Join(t.TempDir(), "old-instance")
	os.MkdirAll(filepath.Join(old, "files"), 0o755)
	os.WriteFile(filepath.Join(old, "files", "progress"), []byte("12 stars"), 0o644)
	if err := s.ImportData("game", old); err == nil {
		t.Errorf("ImportData into an instance with data worked")
	}
	if err := s.ImportData("game-alt", old); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(c.DataDir(), "files", "progress")); string(b) != "12 stars" {
		t.Errorf("imported data: %q", b)
	}
	if _, err := os.Stat(old); err == nil {
		t.Errorf("the old folder is still there after the move")
	}

	if err := s.Rename("game-alt", "second"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get("game-alt"); !errors.Is(err, ErrNotFound) {
		t.Errorf("old name still there: %v", err)
	}
	if r, err := s.Get("second"); err != nil || r.Name != "second" {
		t.Fatalf("renamed: %v, %v", r, err)
	}
	if err := s.Remove("second"); err != nil {
		t.Fatal(err)
	}
	list, _ = s.List()
	if len(list) != 1 {
		t.Errorf("after remove: %d instances", len(list))
	}
	ents, _ := os.ReadDir(s.Root)
	if len(ents) != 1 {
		t.Errorf("leftovers in the store: %v", ents)
	}
}

// A fake runner: a shell script standing in for dexvm.
func fakeRunner(t *testing.T, script string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "dexvm")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APK_LAUNCHER_DEXVM", p)
}

func TestRun(t *testing.T) {
	s, app := testStore(t)
	in, err := s.Create("game", app, testInfo)
	if err != nil {
		t.Fatal(err)
	}
	fakeRunner(t, `echo "args: $*"; pwd`)
	var out bytes.Buffer
	p, err := Start(in, &out, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Wait(); err != nil {
		t.Fatal(err)
	}
	if cmd, _ := Command(in); !containsEnv(cmd.Env, "APK_LAUNCHER_TITLE=game") {
		t.Errorf("no window title in the runner's environment")
	}
	want := "args: --apk " + in.AppPath()
	if !strings.Contains(out.String(), want) || !strings.Contains(out.String(), in.DataDir()) {
		t.Errorf("output %q, want %q and the data folder", out.String(), want)
	}
	log, _ := os.ReadFile(in.LogPath())
	if !strings.Contains(string(log), want) || !strings.Contains(string(log), "ended") {
		t.Errorf("log: %q", log)
	}
	if Running(in) {
		t.Error("still running after it ended")
	}

	// a second run keeps the first one's log as last.log.1
	if p, err = Start(in, nil, false); err != nil {
		t.Fatal(err)
	}
	p.Wait()
	if _, err := os.Stat(in.LogPath() + ".1"); err != nil {
		t.Errorf("no last.log.1: %v", err)
	}
}

func TestStop(t *testing.T) {
	s, app := testStore(t)
	in, err := s.Create("game", app, testInfo)
	if err != nil {
		t.Fatal(err)
	}
	fakeRunner(t, `exec sleep 30`)
	p, err := Start(in, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if !Running(in) {
		t.Fatal("not running after Start")
	}
	if _, err := Start(in, nil, false); err == nil {
		t.Error("started twice")
	}
	if err := s.Remove("game"); err == nil {
		t.Error("removed while running")
	}
	start := time.Now()
	if err := Stop(in, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("did not end after Stop")
	}
	if Running(in) {
		t.Error("running after Stop")
	}
	if time.Since(start) > 4*time.Second {
		t.Errorf("Stop took %v", time.Since(start))
	}
}

func TestInspectRejects(t *testing.T) {
	_, app := testStore(t)
	if _, err := Inspect(app); err == nil {
		t.Error("a text file passed as an APK")
	}
}

func containsEnv(env []string, kv string) bool {
	for _, e := range env {
		if e == kv {
			return true
		}
	}
	return false
}

func TestArm64Mode(t *testing.T) {
	s := &Store{Root: filepath.Join(t.TempDir(), "instances")}
	apkPath := filepath.Join(t.TempDir(), "roblox.apk")
	os.WriteFile(apkPath, []byte("not really an apk"), 0o644)
	roblox := &AppInfo{Package: robloxPackage, Runner: RunnerRbxrt, ABIs: []string{"x86_64", "arm64-v8a"}}
	in, err := s.Create("roblox", apkPath, roblox)
	if err != nil {
		t.Fatal(err)
	}
	if in.Arm64 {
		t.Errorf("a Roblox with x86_64 libraries starts in the ARM64 mode")
	}
	armOnly := &AppInfo{Package: robloxPackage, Runner: RunnerRbxrt, ABIs: []string{"arm64-v8a"}}
	if in2, _ := s.Create("roblox-arm", apkPath, armOnly); in2 == nil || !in2.Arm64 {
		t.Errorf("an ARM64-only Roblox is not in the ARM64 mode")
	}

	// switching: only where there is a choice
	t.Setenv("APK_LAUNCHER_RBXRT_ARM64", "")
	if in, err = s.SetArm64("roblox", true); err != nil || !in.Arm64 {
		t.Fatalf("SetArm64 on: %v", err)
	}
	if _, err := Command(in); !errors.Is(err, ErrArm64NotSetUp) {
		t.Errorf("starting without the emulator: %v", err)
	}
	fake := filepath.Join(t.TempDir(), "rbxrt-arm64")
	os.WriteFile(fake, []byte("#!/bin/sh\n"), 0o755)
	t.Setenv("APK_LAUNCHER_RBXRT_ARM64", fake)
	cmd, err := Command(in)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(cmd.Args[1:3], " "); got != "arm64 "+in.DataDir() {
		t.Errorf("ARM64 start: %v", cmd.Args)
	}
	unity, _ := s.Create("game", apkPath, &AppInfo{Package: "x.y", Runner: RunnerUnityrt, ABIs: []string{"arm64-v8a"}})
	if _, err := s.SetArm64(unity.Name, true); err == nil {
		t.Errorf("a Unity game was switched to the ARM64 mode")
	}
	if in, _ = s.SetArm64("roblox", false); in.Arm64 {
		t.Errorf("SetArm64 off did not stick")
	}
}
