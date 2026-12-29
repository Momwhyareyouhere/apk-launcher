package launcher

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// FindRunner locates a runner's program: $APK_LAUNCHER_<RUNNER> if set
// (APK_LAUNCHER_DEXVM=/path/to/dexvm), else next to this program (and for
// dexvm in a dexvm folder beside this program's folder, as when both
// projects are checked out side by side), else on $PATH.
func FindRunner(r Runner) (string, error) {
	name := string(r)
	if p := os.Getenv("APK_LAUNCHER_" + strings.ToUpper(name)); p != "" {
		if isExecutable(p) {
			return p, nil
		}
		return "", fmt.Errorf("APK_LAUNCHER_%s=%s is not a program", strings.ToUpper(name), p)
	}
	if p := bundled(name); p != "" { // from the AppImage
		return p, nil
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		cands := []string{filepath.Join(dir, name)}
		if r == RunnerDexvm {
			cands = append(cands, filepath.Join(dir, "..", "dexvm", "dexvm"))
		}
		for _, c := range cands {
			if isExecutable(c) {
				return filepath.Clean(c), nil
			}
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("cannot find the %s program: build it next to apk-launcher, put it on $PATH or set APK_LAUNCHER_%s", name, strings.ToUpper(name))
}

func isExecutable(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular() && st.Mode().Perm()&0o111 != 0
}

// Command is how an instance is started: the runner and its arguments, run
// in the instance's data folder.
func Command(in *Instance) (*exec.Cmd, error) {
	if in.Arm64 && in.App.Runner == RunnerRbxrt {
		return arm64Command(in)
	}
	if in.Arm64 && in.App.Runner == RunnerUnityrt {
		return arm64UnityCommand(in)
	}
	prog, err := FindRunner(in.App.Runner)
	if in.App.Runner == RunnerDexvm && os.Getenv("APK_LAUNCHER_DEXVM") == "" {
		// dexvm contains the emulator too: an update may have brought a newer one
		if p := downloadedDexvm(filepath.Dir(in.dir)); p != "" && !(err == nil && prog == bundled("dexvm") && dexvmDate(prog) > dexvmDate(p)) {
			prog, err = p, nil
		}
	}
	if err != nil {
		return nil, err
	}
	var args []string
	switch in.App.Runner {
	case RunnerRbxrt:
		// rbxrt keeps the client as base.apk in its folder; the first run
		// brings it there (and checks it, as rbxrt does every start)
		args = []string{"run", in.DataDir()}
		if _, err := os.Stat(filepath.Join(in.DataDir(), "base.apk")); err != nil {
			args = append(args, "--apk", in.AppPath())
		}
	case RunnerUnityrt:
		args = []string{"run", in.AppPath(), "--dir", in.DataDir(), "--seconds", "0"}
	case RunnerDexvm:
		args = []string{"--apk", in.AppPath()}
	default:
		return nil, fmt.Errorf("%s: unknown runner %q", in.Name, in.App.Runner)
	}
	cmd := finish(in, prog, args)
	if in.App.Runner == RunnerDexvm {
		// where dexvm keeps the app's settings (SharedPreferences)
		cmd.Env = append(cmd.Env, "DEXVM_DATA="+in.DataDir())
	}
	return cmd, nil
}

// arm64Command starts Roblox in the ARM64 mode: rbxrt-arm64, which the
// launcher builds with its own arm64emu.
func arm64Command(in *Instance) (*exec.Cmd, error) {
	prog := arm64Runner(filepath.Dir(in.dir))
	if !isExecutable(prog) {
		if p := bundled("rbxrt-arm64"); p != "" { // the AppImage's, until an update
			prog = p
		}
	}
	if p := os.Getenv("APK_LAUNCHER_RBXRT_ARM64"); p != "" {
		prog = p
	}
	if !isExecutable(prog) {
		return nil, ErrArm64NotSetUp
	}
	args := []string{"arm64", in.DataDir()}
	if _, err := os.Stat(filepath.Join(in.DataDir(), "base.apk")); err != nil {
		args = append(args, "--apk", in.AppPath())
	}
	cmd := finish(in, prog, args)
	// emulated, starting takes minutes: rbxrt's checks for a hung start
	// would end it too early; and it runs until its window is closed
	cmd.Env = append(cmd.Env, "RBXRT_BOOT_WATCHDOG=900", "RBXRT_LAUNCH_HOLD_SECS=31536000")
	return cmd, nil
}

// arm64UnityCommand starts a Unity game that has only ARM libraries:
// unityrt-arm64, unityrt with the emulator, which runs their arm64-v8a ones.
func arm64UnityCommand(in *Instance) (*exec.Cmd, error) {
	prog := arm64UnityRunner(filepath.Dir(in.dir))
	if !isExecutable(prog) {
		if p := bundled("unityrt-arm64"); p != "" { // the AppImage's, until an update
			prog = p
		}
	}
	if p := os.Getenv("APK_LAUNCHER_UNITYRT_ARM64"); p != "" {
		prog = p
	}
	if !isExecutable(prog) {
		return nil, ErrArm64NotSetUp
	}
	return finish(in, prog, []string{"run", in.AppPath(), "--dir", in.DataDir(), "--seconds", "0"}), nil
}

func finish(in *Instance, prog string, args []string) *exec.Cmd {
	cmd := exec.Command(prog, append(args, in.Args...)...)
	cmd.Dir = in.DataDir()
	// the game window's title: the instance's name (rbxrt and unityrt read it)
	cmd.Env = append(os.Environ(), "APK_LAUNCHER_TITLE="+in.WindowTitle())
	cmd.Env = append(append(cmd.Env, drawSizeEnv(in)...), in.Env...)
	// the window for Roblox's own web pages (the sign-in's security check);
	// the downloaded rbxrt-arm64 has none beside it
	if p := bundled("rbxrt-web"); p != "" && os.Getenv("RBXRT_WEB") == "" {
		cmd.Env = append(cmd.Env, "RBXRT_WEB="+p)
	}
	return cmd
}

// Process is a started instance.
type Process struct {
	Instance *Instance
	Cmd      *exec.Cmd
	log      *os.File
	done     chan struct{}
	err      error
}

// Wait waits for the instance to end and says how it ended (nil: exit code 0).
func (p *Process) Wait() error {
	<-p.done
	return p.err
}

// Done is closed when the instance has ended.
func (p *Process) Done() <-chan struct{} { return p.done }

// Start runs an instance. Its output goes to logs/last.log (the run before
// moves to last.log.1), and to also when also is not nil (a terminal).
// With detach the runner gets its own session: it keeps running when the
// launcher ends, and Ctrl-C in the launcher's terminal does not reach it.
func Start(in *Instance, also io.Writer, detach bool) (*Process, error) {
	if Running(in) {
		return nil, fmt.Errorf("%s is running already", in.Name)
	}
	cmd, err := Command(in)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(in.LogPath()), 0o755); err != nil {
		return nil, err
	}
	os.Rename(in.LogPath(), in.LogPath()+".1")
	log, err := os.Create(in.LogPath())
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(log, "apk-launcher: %s, %s\n", time.Now().Format(time.RFC3339), strings.Join(cmd.Args, " "))
	var out io.Writer = log
	if also != nil {
		out = io.MultiWriter(log, also)
	}
	cmd.Stdout, cmd.Stderr = out, out
	if detach {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	}
	if err := cmd.Start(); err != nil {
		log.Close()
		return nil, err
	}
	if err := writePid(in, cmd.Process.Pid); err != nil {
		cmd.Process.Kill()
		log.Close()
		return nil, err
	}
	p := &Process{Instance: in, Cmd: cmd, log: log, done: make(chan struct{})}
	go func() {
		p.err = cmd.Wait()
		fmt.Fprintf(log, "apk-launcher: ended %s: %s\n", time.Now().Format(time.RFC3339), exitText(p.err))
		log.Close()
		os.Remove(pidPath(in))
		close(p.done)
	}()
	return p, nil
}

func exitText(err error) string {
	var ee *exec.ExitError
	switch {
	case err == nil:
		return "exit code 0"
	case errors.As(err, &ee):
		return ee.ProcessState.String()
	}
	return err.Error()
}

// ---- whether an instance runs: run.pid holds its process id and start
// time, so a recycled process id is not mistaken for it

func pidPath(in *Instance) string { return filepath.Join(in.dir, "run.pid") }

func writePid(in *Instance, pid int) error {
	st, err := startTime(pid)
	if err != nil {
		return err
	}
	return os.WriteFile(pidPath(in), []byte(fmt.Sprintf("%d %d\n", pid, st)), 0o644)
}

// startTime is when a process started, in clock ticks since boot
// (/proc/<pid>/stat, field 22).
func startTime(pid int) (uint64, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, err
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')') // the name in (...) may hold spaces
	if i < 0 {
		return 0, fmt.Errorf("odd /proc/%d/stat", pid)
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 20 {
		return 0, fmt.Errorf("odd /proc/%d/stat", pid)
	}
	return strconv.ParseUint(f[19], 10, 64) // field 22 is the 20th after the name
}

// Pid is the process id of a running instance, or 0.
func Pid(in *Instance) int {
	b, err := os.ReadFile(pidPath(in))
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) != 2 {
		return 0
	}
	pid, err1 := strconv.Atoi(f[0])
	want, err2 := strconv.ParseUint(f[1], 10, 64)
	if err1 != nil || err2 != nil {
		return 0
	}
	if st, err := startTime(pid); err != nil || st != want {
		os.Remove(pidPath(in)) // it ended without the launcher seeing it
		return 0
	}
	return pid
}

// Running says whether an instance runs now.
func Running(in *Instance) bool { return Pid(in) != 0 }

// Stop ends a running instance: first as closing its window does (SIGINT),
// then, if it is still there after the grace time, with SIGKILL.
func Stop(in *Instance, grace time.Duration) error {
	pid := Pid(in)
	if pid == 0 {
		return fmt.Errorf("%s is not running", in.Name)
	}
	syscall.Kill(pid, syscall.SIGINT)
	deadline := time.Now().Add(grace)
	for time.Now().Before(deadline) {
		if Pid(in) == 0 {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	if Pid(in) == 0 {
		return nil
	}
	syscall.Kill(pid, syscall.SIGKILL)
	for i := 0; i < 50 && Pid(in) != 0; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	return nil
}
