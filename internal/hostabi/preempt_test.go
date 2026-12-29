package hostabi

import (
	"runtime"
	"syscall"
	"testing"
	"time"
)

// A thread with precise timers must not keep the long slack that the program is
// restarted with, or the engine's short sleeps come far too late.
func TestPreciseTimers(t *testing.T) {
	done := make(chan uintptr)
	go func() {
		runtime.LockOSThread() // never released: the thread ends with its slack
		setTimerSlack(lazyTimerSlack)
		PreciseTimers()
		slack, _, _ := syscall.RawSyscall(syscall.SYS_PRCTL, 30 /* PR_GET_TIMERSLACK */, 0, 0)
		done <- slack
	}()
	if got := time.Duration(<-done); got != preciseTimerSlack {
		t.Errorf("timer slack %v, want %v", got, preciseTimerSlack)
	}
}
