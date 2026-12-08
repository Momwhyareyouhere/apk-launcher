package hostabi

import (
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// Wayland input counters, reported every 2 s under RBXRT_DEBUG_INPUT: they
// tell whether the compositor still sends the window input events, whether
// the connection is still read, and whether it has failed (for the "app stops
// responding after leaving a game" hunt).
var wlStats struct {
	pumps, readOK, readFail                  atomic.Int64
	ptrEnter, ptrLeave, ptrMotion, ptrButton atomic.Int64
	kbEnter, kbLeave, key                    atomic.Int64
	once                                     sync.Once
}

func wlStatsStart() {
	if !debugInput() {
		return
	}
	wlStats.once.Do(func() {
		go func() {
			fnErr := hostDlsym(wl.client, "wl_display_get_error")
			for range time.Tick(2 * time.Second) {
				e := int64(-1)
				if fnErr != 0 && pumpMu.TryLock() {
					e = int64(int32(callHostC(fnErr, &[9]uintptr{wl.display})))
					pumpMu.Unlock()
				}
				fmt.Fprintf(os.Stderr, "rbxrt: wlstats: pumps=%d read=%d/%d-failed ptr enter=%d leave=%d motion=%d button=%d kb enter=%d leave=%d key=%d display-error=%d queued=%d\n",
					wlStats.pumps.Swap(0), wlStats.readOK.Swap(0), wlStats.readFail.Swap(0),
					wlStats.ptrEnter.Swap(0), wlStats.ptrLeave.Swap(0), wlStats.ptrMotion.Swap(0), wlStats.ptrButton.Swap(0),
					wlStats.kbEnter.Swap(0), wlStats.kbLeave.Swap(0), wlStats.key.Swap(0), e, queuedInput())
			}
		}()
	})
}

func queuedInput() int {
	input.mu.Lock()
	defer input.mu.Unlock()
	return len(input.events)
}
