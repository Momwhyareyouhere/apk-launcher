package main

import (
	"fmt"
	"math"
	"os"
	"syscall"

	"apk-launcher/internal/hostabi"
)

// Crossy Road (Hipster Whale) asks Java classes of its own for the free disk
// space, and stops at an alert when there is none; for a clock that the user
// cannot set back; and for its alerts.
func seedCrossy(dir string) {
	call := hostabi.SetFakeMethodCallFunc
	const disk = "com/dikra/diskutils/DiskUtils" // in MB
	space := func(blocks func(st *syscall.Statfs_t) uint64) func(uintptr, string, [3]uintptr) uintptr {
		return func(uintptr, string, [3]uintptr) uintptr {
			var st syscall.Statfs_t
			if err := syscall.Statfs(dir, &st); err != nil {
				return 0
			}
			return uintptr(min(blocks(&st)*uint64(st.Bsize)>>20, math.MaxInt32))
		}
	}
	call(disk, "availableSpace", space(func(st *syscall.Statfs_t) uint64 { return st.Bavail }))
	call(disk, "totalSpace", space(func(st *syscall.Statfs_t) uint64 { return st.Blocks }))
	call(disk, "busySpace", space(func(st *syscall.Statfs_t) uint64 { return st.Blocks - st.Bfree }))

	const hw = "com/hipsterwhale/hwutils/HWUtils"
	call(hw, "ShowAlert", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		title, _ := hostabi.JavaStringValue(a[0])
		text, _ := hostabi.JavaStringValue(a[1])
		fmt.Fprintf(os.Stderr, "game: alert: %s: %s\n", title, text)
		return 0
	})
	hostabi.SetFakeMethodResult(hw, "CheckHasAndroidPermission", 0)
	hostabi.SetFakeMethodResult(hw, "ShouldShowRequestPermissionRationale", 0)
	hostabi.SetFakeMethodResult(hw, "GetTheme", 0)

	const clock = "com/vasilij/unbiasedtime/UnbiasedTime" // the PC's clock is right
	hostabi.SetFakeMethodResult(clock, "vtcTimestampOffset", 0)
	hostabi.SetFakeMethodResult(clock, "vtcUsingDeviceTime", 1)
	call(clock, "vtcUptime", func(uintptr, string, [3]uintptr) uintptr { return uintptr(monotonicNanos() / 1e9) })
	for _, m := range []string{"vtcOnSessionStart", "vtcOnSessionEnd"} {
		hostabi.SetFakeMethodResult(clock, m, 0)
	}
}
