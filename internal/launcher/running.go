package launcher

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Whether an instance runs. Two files in its folder say so:
//
//	run.lock  locked (flock) by the runner for as long as it lives. Every
//	          launcher sees that, also from another sandbox.
//	run.pid   the runner's process id and start time (so a recycled process id
//	          is not mistaken for it), for signals.
//
// Each start of a Flatpak is a sandbox with its own process ids: a launcher that
// was closed and opened again cannot see or signal a game that the one before
// started. There a helper stays beside the game and passes signals on from
// run.stop, a named pipe (see StopHelper).

func pidPath(in *Instance) string  { return filepath.Join(in.dir, "run.pid") }
func lockPath(in *Instance) string { return filepath.Join(in.dir, "run.lock") }
func stopPath(dir string) string   { return filepath.Join(dir, "run.stop") }

// lockRun takes the instance's lock. The runner inherits the file, and with it
// the lock.
func lockRun(in *Instance) (*os.File, error) {
	f, err := os.OpenFile(lockPath(in), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	// a launcher that is just looking (locked) holds it for a moment
	for i := 0; ; i++ {
		if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
			return f, nil
		}
		if i == 20 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.Close()
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil, fmt.Errorf("%s is running already", in.Name)
	}
	return nil, err
}

func locked(in *Instance) bool {
	f, err := os.Open(lockPath(in))
	if err != nil {
		return false
	}
	defer f.Close() // unlocks
	return errors.Is(syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB), syscall.EWOULDBLOCK)
}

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

// Pid is the process id of a running instance, or 0 if it does not run or runs
// in another sandbox (see Running).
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
		return 0
	}
	return pid
}

// Running says whether an instance runs now, in this sandbox or another.
func Running(in *Instance) bool { return locked(in) || Pid(in) != 0 }

// Stop ends a running instance: first as closing its window does (SIGINT),
// then, if it is still there after the grace time, with SIGKILL.
func Stop(in *Instance, grace time.Duration) error {
	if !Running(in) {
		return fmt.Errorf("%s is not running", in.Name)
	}
	if err := signalRun(in, syscall.SIGINT); err != nil {
		return err
	}
	if waitEnd(in, grace) {
		return nil
	}
	if err := signalRun(in, syscall.SIGKILL); err != nil {
		return err
	}
	if !waitEnd(in, 5*time.Second) {
		return fmt.Errorf("%s does not end", in.Name)
	}
	return nil
}

func waitEnd(in *Instance, d time.Duration) bool {
	for end := time.Now().Add(d); Running(in); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			return false
		}
	}
	return true
}

func signalRun(in *Instance, sig syscall.Signal) error {
	if pid := Pid(in); pid != 0 {
		syscall.Kill(pid, sig)
		return nil
	}
	if !locked(in) {
		return nil // it has just ended
	}
	// O_NONBLOCK: fails at once when no helper has the pipe open
	f, err := os.OpenFile(stopPath(in.dir), os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err == nil {
		_, err = f.Write([]byte{byte(sig)})
		f.Close()
	}
	if err != nil {
		if !locked(in) {
			return nil
		}
		return fmt.Errorf("%s was started from another launcher window: close the game's own window to end it", in.Name)
	}
	return nil
}

// inFlatpak says whether this program runs in a Flatpak's sandbox.
func inFlatpak() bool {
	if os.Getenv("FLATPAK_ID") != "" {
		return true
	}
	_, err := os.Stat("/.flatpak-info")
	return err == nil
}

// StopHelperCommand is the launcher's command, not for users, that runs StopHelper.
const StopHelperCommand = "stop-helper"

func startStopHelper(in *Instance, pid int) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, StopHelperCommand, in.dir, strconv.Itoa(pid))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // outlives the launcher, as the game does
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

// StopHelper sends process pid the signals that launchers in other sandboxes
// write to the pipe in the instance's folder, until the process ends. It sleeps
// all the while.
func StopHelper(dir string, pid int) error {
	pidfd, _, e := syscall.RawSyscall(434 /* SYS_PIDFD_OPEN */, uintptr(pid), 0, 0)
	if e == syscall.ESRCH {
		return nil // ended already
	}
	if e != 0 {
		return e
	}
	defer syscall.Close(int(pidfd))
	path := stopPath(dir)
	os.Remove(path)
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		return err
	}
	defer os.Remove(path)
	// open for writing too, or it would report an end after every writer
	fifo, err := syscall.Open(path, syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fifo)
	ep, err := syscall.EpollCreate1(syscall.EPOLL_CLOEXEC)
	if err != nil {
		return err
	}
	defer syscall.Close(ep)
	for _, fd := range []int{int(pidfd), fifo} {
		if err := syscall.EpollCtl(ep, syscall.EPOLL_CTL_ADD, fd, &syscall.EpollEvent{Events: syscall.EPOLLIN, Fd: int32(fd)}); err != nil {
			return err
		}
	}
	for {
		var ev [2]syscall.EpollEvent
		n, err := syscall.EpollWait(ep, ev[:], -1)
		if err != nil && err != syscall.EINTR {
			return err
		}
		for i := 0; i < n; i++ {
			if ev[i].Fd == int32(pidfd) {
				return nil // the game has ended
			}
			var b [16]byte
			k, _ := syscall.Read(fifo, b[:])
			for _, s := range b[:max(k, 0)] {
				if sig := syscall.Signal(s); sig == syscall.SIGINT || sig == syscall.SIGKILL {
					syscall.RawSyscall6(424 /* SYS_PIDFD_SEND_SIGNAL */, pidfd, uintptr(sig), 0, 0, 0, 0)
				}
			}
		}
	}
}
