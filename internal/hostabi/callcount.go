package hostabi

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"
)

// Call counters for the host functions the engine calls through Go thunks
// (RBXRT_DEBUG_CALLS=1): every five seconds, the most called ones per second.
// They show which functions are worth binding directly (direct.go).

var debugCalls = os.Getenv("RBXRT_DEBUG_CALLS") != ""

type callCounter struct {
	name string
	n    *uint64
	last uint64
}

var callCounters []*callCounter // appended under symMu

// countCall puts a counter in front of the code at target:
//
//	movabsq $counter, %r11; lock incq (%r11); movabsq $target, %r11; jmpq *%r11
func countCall(name string, target uintptr) uintptr {
	c := &callCounter{name: name, n: new(uint64)}
	if callCounters = append(callCounters, c); len(callCounters) == 1 {
		go reportCalls()
	}
	b := codeArena(32)
	copy(b, movR11Prefix)
	put64(b[2:], uintptr(unsafe.Pointer(c.n)))
	copy(b[10:], []byte{0xF0, 0x49, 0xFF, 0x03})
	copy(b[14:], movR11Prefix)
	put64(b[16:], target)
	copy(b[24:], []byte{0x41, 0xFF, 0xE3})
	return uintptr(unsafe.Pointer(&b[0]))
}

func reportCalls() {
	const every = 5
	for {
		time.Sleep(every * time.Second)
		type row struct {
			name string
			n    uint64
		}
		var rows []row
		symMu.Lock()
		for _, c := range callCounters {
			if v := atomic.LoadUint64(c.n); v != c.last {
				rows = append(rows, row{c.name, v - c.last})
				c.last = v
			}
		}
		symMu.Unlock()
		sort.Slice(rows, func(i, j int) bool { return rows[i].n > rows[j].n })
		var b strings.Builder
		for i, r := range rows {
			if i == 40 {
				break
			}
			fmt.Fprintf(&b, " %s=%d", r.name, r.n/every)
		}
		fmt.Fprintf(os.Stderr, "rbxrt: calls per second:%s\n", b.String())
	}
}
