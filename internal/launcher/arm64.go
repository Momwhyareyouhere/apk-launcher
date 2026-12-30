package launcher

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// The ARM64 mode: apps whose native code is for ARM64 run in arm64emu, the
// emulator. apk-launcher keeps its own copy of it, next to the instances:
//
//	<root>/../arm64/arm64emu/        a clone of the arm64emu repository
//	<root>/../arm64/bin/rbxrt-arm64    rbxrt built with it (Roblox's ARM64 mode)
//	<root>/../arm64/bin/unityrt-arm64  unityrt built with it (Unity games
//	                                   with only ARM libraries)
//
// Setting it up (and updating it) downloads the programs that contain it,
// ready built, from the newest arm64emu release (Arm64Download, arm64dl.go):
// rbxrt-arm64, unityrt-arm64 and dexvm (dexvm runs an app's ARM64 libraries
// through JNI).
// BuildArm64 instead clones the newest arm64emu and builds them here, for
// working on arm64emu itself. Either way the old copy is replaced only once
// the new one is complete.

// Arm64Repo is where arm64emu comes from ($APK_LAUNCHER_ARM64EMU_REPO
// overrides it).
const Arm64Repo = "https://github.com/Momwhyareyouhere/arm64emu"

// ErrArm64NotSetUp: the instance is in ARM64 mode, but the emulator is not
// set up yet (Arm64Download does that).
// LauncherRepo is apk-launcher's own source, for building rbxrt-arm64 when
// no source is at hand (an AppImage).
const LauncherRepo = "https://github.com/Momwhyareyouhere/apk-launcher"

var ErrArm64NotSetUp = errors.New("the ARM64 emulator is not set up yet")

// Arm64Dir is the folder of the launcher's own arm64emu and its programs.
func (s *Store) Arm64Dir() string { return arm64Dir(s.Root) }

func arm64Dir(root string) string { return filepath.Join(filepath.Dir(root), "arm64") }

func arm64Runner(root string) string { return filepath.Join(arm64Dir(root), "bin", "rbxrt-arm64") }

func arm64UnityRunner(root string) string {
	return filepath.Join(arm64Dir(root), "bin", "unityrt-arm64")
}

// arm64Program is the program to run for one of the emulator's: the downloaded
// one, or the package's when there is none or the package is newer. (Until
// 0.1.17 a download stayed in use forever, also after launcher updates.)
func arm64Program(root, name string) string {
	own := filepath.Join(arm64Dir(root), "bin", name)
	if p := bundled(name); p != "" && (!isExecutable(own) || packageNewer(root)) {
		return p
	}
	return own
}

// packageNewer says whether this package was built after the emulator was
// downloaded. One that was built here from source has no INFO file and stays.
func packageNewer(root string) bool {
	st, err := os.Stat(filepath.Join(arm64Dir(root), "bin", "INFO"))
	return err == nil && st.ModTime().Unix() < packageBuilt()
}

// Arm64Status says whether the emulator is set up, and which version.
type Arm64Status struct {
	Installed bool
	Commit    string // short commit id
	Date      string // the commit's date (YYYY-MM-DD)
	Subject   string // its first line
}

func (s *Store) Arm64Status() Arm64Status {
	fromPackage := packageNewer(s.Root) && bundled("rbxrt-arm64") != ""
	if c, d, subj, ok := downloadedArm64Info(s.Root); ok && !fromPackage && isExecutable(arm64Runner(s.Root)) {
		return Arm64Status{Installed: true, Commit: c, Date: d, Subject: subj}
	}
	dir := filepath.Join(s.Arm64Dir(), "arm64emu")
	st := Arm64Status{Installed: isExecutable(arm64Runner(s.Root))}
	out, err := exec.Command("git", "-C", dir, "log", "-1", "--format=%h%n%cs%n%s").Output()
	if err == nil {
		lines := strings.SplitN(strings.TrimSpace(string(out)), "\n", 3)
		if len(lines) == 3 {
			st.Commit, st.Date, st.Subject = lines[0], lines[1], lines[2]
		}
	} else {
		st.Installed = false
	}
	if fromPackage || !st.Installed && bundled("rbxrt-arm64") != "" {
		from := "this AppImage"
		if os.Getenv("FLATPAK_ID") != "" {
			from = "this Flatpak"
		}
		st = Arm64Status{Installed: true, Commit: bundledArm64Version(), Subject: "the version " + from + " came with"}
	}
	return st
}

// sourceDir finds a project's source: next to apk-launcher's program, or
// one folder up ($APK_LAUNCHER_<NAME>_SRC overrides it). marker is a file
// only that project has.
func sourceDir(env, sibling, marker string) (string, error) {
	if d := os.Getenv(env); d != "" {
		if _, err := os.Stat(filepath.Join(d, marker)); err != nil {
			return "", fmt.Errorf("%s=%s has no %s", env, d, marker)
		}
		return d, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	exe, _ = filepath.EvalSymlinks(exe)
	dir := filepath.Dir(exe)
	for _, d := range []string{dir, filepath.Join(dir, "..", sibling)} {
		if _, err := os.Stat(filepath.Join(d, marker)); err == nil {
			return filepath.Clean(d), nil
		}
	}
	return "", fmt.Errorf("cannot find the %s source (set %s)", sibling, env)
}

// BuildArm64 builds the emulator from the newest source: it clones
// arm64emu, builds it and the programs that contain it, and then replaces the
// old copy. Progress goes to w. It takes a few minutes, and needs git, Go,
// make and a C compiler (Arm64Download needs none of them).
func (s *Store) BuildArm64(w io.Writer) error {
	if os.Getenv("FLATPAK_ID") != "" {
		return fmt.Errorf("a Flatpak cannot build programs: use Update (apk-launcher arm64 update), which downloads them ready built")
	}
	base := s.Arm64Dir()
	if err := os.MkdirAll(filepath.Join(base, "bin"), 0o755); err != nil {
		return err
	}
	src, err := sourceDir("APK_LAUNCHER_SRC", "apk-launcher", "build-arm64.sh")
	if err != nil {
		// an AppImage has no source with it: fetch apk-launcher's too
		// (building still needs Go, git and a C compiler on this PC)
		for _, tool := range []string{"git", "go", "cc", "make"} {
			if _, err := exec.LookPath(tool); err != nil {
				return fmt.Errorf("updating builds arm64emu, which needs %s: install git, Go, make and a C compiler (gcc)", tool)
			}
		}
		src = filepath.Join(base, "src", "apk-launcher")
		os.RemoveAll(src)
		fmt.Fprintf(w, "\n== downloading apk-launcher's source (to build rbxrt-arm64)\n")
		cmd := exec.Command("git", "clone", "--depth", "1", LauncherRepo, src)
		cmd.Stdout, cmd.Stderr = w, w
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("downloading apk-launcher's source: %w", err)
		}
	}
	repo := Arm64Repo
	if r := os.Getenv("APK_LAUNCHER_ARM64EMU_REPO"); r != "" {
		repo = r
	}
	emu := filepath.Join(base, "arm64emu")
	fresh := emu + ".new"
	runner := arm64Runner(s.Root)
	newRunner := runner + ".new"
	unity := arm64UnityRunner(s.Root)
	newUnity := unity + ".new"
	os.RemoveAll(fresh)
	os.Remove(newRunner)
	os.Remove(newUnity)
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(fresh)
			os.Remove(newRunner)
			os.Remove(newUnity)
		}
	}()

	run := func(step string, dir string, env []string, name string, args ...string) error {
		fmt.Fprintf(w, "\n== %s\n", step)
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), env...)
		cmd.Stdout, cmd.Stderr = w, w
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s: %w", step, err)
		}
		return nil
	}
	if err := run("downloading arm64emu", base, nil, "git", "clone", "--depth", "1", repo, fresh); err != nil {
		return err
	}
	if err := run("building rbxrt-arm64 with it", src, []string{"ARM64EMU=" + fresh, "OUT=" + newRunner}, "sh", "./build-arm64.sh"); err != nil {
		return err
	}
	// unityrt-arm64 and dexvm are optional: without them the ARM64 mode of
	// Roblox still works (an older apk-launcher source cannot build the first)
	unityErr := run("building unityrt-arm64 with it", src, []string{"ARM64EMU=" + fresh, "CMD=unityrt", "OUT=" + newUnity}, "sh", "./build-arm64.sh")
	dexvm, dexErr := sourceDir("APK_LAUNCHER_DEXVM_SRC", "dexvm", "jninames.h")
	if dexErr == nil {
		dexErr = run("building dexvm with it", dexvm, nil, "nice", "make", "-j2", "ARM64EMU="+fresh, "dexvm")
	}

	// the new copy works: it replaces the old one (a downloaded INFO would
	// name the version it replaces)
	fmt.Fprintf(w, "\n== replacing the old version\n")
	os.Remove(filepath.Join(base, "bin", "INFO"))
	os.Remove(filepath.Join(base, "bin", "dexvm"))
	if err := os.Rename(newRunner, runner); err != nil {
		return err
	}
	if unityErr == nil {
		if err := os.Rename(newUnity, unity); err != nil {
			return err
		}
	} else {
		os.Remove(unity) // built with the old emulator
	}
	if err := os.RemoveAll(emu); err != nil {
		return err
	}
	if err := os.Rename(fresh, emu); err != nil {
		return err
	}
	ok = true
	st := s.Arm64Status()
	fmt.Fprintf(w, "arm64emu %s (%s) is set up\n", st.Commit, st.Date)
	if dexErr != nil {
		fmt.Fprintf(w, "(dexvm was not rebuilt: %v)\n", dexErr)
	}
	if unityErr != nil {
		fmt.Fprintf(w, "(unityrt-arm64 was not built: %v)\n", unityErr)
	}
	return nil
}

// SetArm64 turns an instance's ARM64 mode on or off. Only Roblox has one to
// choose: dexvm runs ARM64 libraries by itself, and a Unity game runs in it
// exactly when it has no x86_64 libraries.
func (s *Store) SetArm64(name string, on bool) (*Instance, error) {
	in, err := s.Get(name)
	if err != nil {
		return nil, err
	}
	if !on && OnlyArm64(in) {
		return nil, fmt.Errorf("%s has only ARM libraries: it runs only in the ARM64 mode", name)
	}
	if on && !CanArm64(in) {
		switch in.App.Runner {
		case RunnerDexvm:
			return nil, fmt.Errorf("%s runs with dexvm, which uses the ARM64 emulator by itself when the app has ARM64 code", name)
		case RunnerUnityrt:
			return nil, fmt.Errorf("%s has x86_64 libraries, which unityrt runs natively: Unity games use the ARM64 mode only when they have none", name)
		default:
			return nil, fmt.Errorf("%s has no ARM64 libraries", name)
		}
	}
	in.Arm64 = on
	return in, s.Save(in)
}

// CanArm64 says whether an instance can be switched to the ARM64 mode.
func CanArm64(in *Instance) bool {
	if in.App.Runner != RunnerRbxrt {
		return false
	}
	for _, a := range in.App.ABIs {
		if a == "arm64-v8a" {
			return true
		}
	}
	return false
}

// OnlyArm64 says whether an instance can only run in the ARM64 mode.
func OnlyArm64(in *Instance) bool { return needsArm64(&in.App) }

// needsArm64 is true for an app that can only run in the ARM64 mode: Roblox
// or a Unity game with ARM64 libraries but no x86_64 ones.
func needsArm64(info *AppInfo) bool {
	if info.Runner != RunnerRbxrt && info.Runner != RunnerUnityrt {
		return false
	}
	has := map[string]bool{}
	for _, a := range info.ABIs {
		has[a] = true
	}
	return has["arm64-v8a"] && !has["x86_64"]
}
