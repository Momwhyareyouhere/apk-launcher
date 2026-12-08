package hostabi

import (
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

// Leave trace (RBXRT_TRACE_LEAVE=1): from the moment the engine logs
// onGameLeaveBegin, print the first Java calls it makes, so the log shows
// what the app is asked to do when a game is left and what it never answers.
var (
	traceLeave      = os.Getenv("RBXRT_TRACE_LEAVE") != ""
	leaveTraceOn    atomic.Bool
	leaveTraceCount atomic.Int64
	leaveTraceStart atomic.Int64 // unix nanoseconds
)

const leaveTraceMax = 600

// leaveTraceLog switches the trace on when the engine reports a game leave.
func leaveTraceLog(msg string) {
	if traceLeave && strings.Contains(msg, "onGameLeaveBegin") && !leaveTraceOn.Load() {
		leaveTraceStart.Store(time.Now().UnixNano())
		leaveTraceOn.Store(true)
		writeStderrRaw("rbxrt: leave-trace: started\n")
	}
}

// leaveTraceCall prints one Java call while the trace is on.
func leaveTraceCall(kind, cls string, m jniMember) {
	if !leaveTraceOn.Load() {
		return
	}
	n := leaveTraceCount.Add(1)
	if n > leaveTraceMax {
		return
	}
	ms := (time.Now().UnixNano() - leaveTraceStart.Load()) / 1e6
	fmt.Fprintf(os.Stderr, "rbxrt: leave-trace +%dms %s %s.%s%s\n", ms, kind, cls, m.name, m.sig)
	if n == leaveTraceMax {
		fmt.Fprintf(os.Stderr, "rbxrt: leave-trace: limit of %d calls reached\n", leaveTraceMax)
	}
}
