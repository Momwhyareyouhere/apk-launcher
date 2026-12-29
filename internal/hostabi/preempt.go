package hostabi

import (
	"os"
	"strings"
	"syscall"
	"time"
)

// WithoutAsyncPreemption restarts the program with Go's asynchronous
// preemption off, unless it already is. Call it first thing in main.
//
// A guest thread waiting in the kernel looks to Go's scheduler like a goroutine
// that has been computing for too long, so the scheduler sent each of the
// engine's dozens of sleeping threads a signal about a hundred times a second:
// half a CPU core on an idle start page, and as many interrupted waits. The
// signals have no use here: the garbage collector is off (gcinhibit.go) and
// guest code cannot be preempted by them. Go reads the setting only at start.
func WithoutAsyncPreemption() {
	const off = "asyncpreemptoff=1"
	have := os.Getenv("GODEBUG")
	if strings.Contains(have, "asyncpreemptoff=") {
		PreciseTimers() // this is the restarted program
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if have != "" {
		have += ","
	}
	os.Setenv("GODEBUG", have+off)
	setTimerSlack(lazyTimerSlack)
	// Only returns on failure; then the program runs on as it is.
	_ = syscall.Exec(exe, os.Args, os.Environ())
}

// Timer slack is how late the kernel may end a thread's timed waits, to wake up
// for several at once. A new thread has that of the thread that made it, and a
// program the one it was started with.
//
// Go's monitor thread is why it matters here. It looks every 20 microseconds
// whether a goroutine is stuck in a system call, and rests only once all are
// idle. Guest threads wait in the kernel without telling Go, so it never
// rested: 6000 wake-ups a second for nothing.
// Each pass also marks the guest threads that have waited for 10 ms for
// preemption, which sends their next host call through the scheduler.
// Nothing here depends on it being quick, as there are far more Ps than threads
// (GOMAXPROCS in main). The program is therefore restarted with a long slack,
// which the monitor inherits, and every thread that needs good timers asks for
// them with PreciseTimers.
const (
	lazyTimerSlack    = 100 * time.Millisecond
	preciseTimerSlack = 50 * time.Microsecond // Linux's default

	prSetTimerSlack = 29
)

func setTimerSlack(d time.Duration) {
	syscall.RawSyscall(syscall.SYS_PRCTL, prSetTimerSlack, uintptr(d), 0)
}

// PreciseTimers gives the calling OS thread, and those it makes, normal timers.
// Lock the goroutine to its thread first.
func PreciseTimers() { setTimerSlack(preciseTimerSlack) }
