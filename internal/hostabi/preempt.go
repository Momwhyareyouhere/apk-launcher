package hostabi

import (
	"os"
	"strings"
	"syscall"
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
	// Only returns on failure; then the program runs on as it is.
	_ = syscall.Exec(exe, os.Args, os.Environ())
}
