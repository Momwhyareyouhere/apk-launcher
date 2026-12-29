package hostabi

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// The NDK thermal API (libandroid, API 30+), which the engine looks up with
// dlsym to scale its work back when the device runs hot. It is answered from
// the host's real sensors: every Linux thermal zone that has a critical trip
// point (/sys/class/thermal). Headroom is the hottest zone's temperature as a
// fraction of its critical temperature, so 1.0 means "at the throttling
// limit", which is how Android defines it.

// AThermalStatus values.
const (
	thermalStatusNone     = 0
	thermalStatusLight    = 1
	thermalStatusModerate = 2
	thermalStatusSevere   = 3
	thermalStatusCritical = 4
)

var thermalManager [8]byte // AThermal_acquireManager needs a non-null handle

func init() {
	reg := func(name string, fn any) { hostFuncs[name] = fn }
	reg("AThermal_acquireManager", goAThermalAcquireManager)
	reg("AThermal_releaseManager", goAThermalReleaseManager)
	reg("AThermal_getCurrentThermalStatus", goAThermalGetCurrentThermalStatus)
	reg("AThermal_getThermalHeadroom", goAThermalGetThermalHeadroom)
	reg("AThermal_getThermalHeadroomThresholds", goAThermalGetHeadroomThresholds)
}

// thermalZone is a sensor with a critical trip point, its file kept open.
type thermalZone struct {
	fd   int
	crit float32 // thousandths of a degree
}

var thermal struct {
	mu    sync.Mutex
	found bool
	zones []thermalZone
	buf   [32]byte
	read  time.Time
	value float32
	ok    bool
}

// thermalMaxAge is how long a reading is good for: the engine asks more often
// than the temperature changes.
const thermalMaxAge = 2 * time.Second

// thermalHeadroom returns the hottest zone's temp/critical, and false when
// the host exposes no zone with a critical trip point.
func thermalHeadroom() (float32, bool) {
	t := &thermal
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.read.IsZero() && time.Since(t.read) < thermalMaxAge {
		return t.value, t.ok
	}
	if !t.found {
		t.found, t.zones = true, thermalZones()
	}
	t.read, t.value, t.ok = time.Now(), 0, false
	for _, z := range t.zones {
		n, err := syscall.Pread(z.fd, t.buf[:], 0)
		if err != nil {
			continue
		}
		if h := float32(leadingInt(t.buf[:n])) / z.crit; !t.ok || h > t.value {
			t.value, t.ok = h, true
		}
	}
	return t.value, t.ok
}

// thermalZones opens the zones that have a critical trip point.
func thermalZones() []thermalZone {
	var zones []thermalZone
	dirs, _ := filepath.Glob("/sys/class/thermal/thermal_zone*")
	for _, d := range dirs {
		low := int64(0) // the lowest critical trip point
		trips, _ := filepath.Glob(filepath.Join(d, "trip_point_*_type"))
		for _, t := range trips {
			b, err := os.ReadFile(t)
			if err != nil || strings.TrimSpace(string(b)) != "critical" {
				continue
			}
			b, _ = os.ReadFile(strings.TrimSuffix(t, "_type") + "_temp")
			if c := leadingInt(b); c > 0 && (low == 0 || c < low) {
				low = c
			}
		}
		if low == 0 {
			continue
		}
		fd, err := syscall.Open(filepath.Join(d, "temp"), syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
		if err == nil {
			zones = append(zones, thermalZone{fd, float32(low)})
		}
	}
	return zones
}

// leadingInt is the decimal number b starts with.
func leadingInt(b []byte) int64 {
	n, neg := int64(0), false
	for i, c := range b {
		if i == 0 && c == '-' {
			neg = true
			continue
		}
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int64(c-'0')
	}
	if neg {
		return -n
	}
	return n
}

//go:noinline
func goAThermalAcquireManager() uintptr { return uintptr(unsafe.Pointer(&thermalManager[0])) }

//go:noinline
func goAThermalReleaseManager(m uintptr) {}

//go:noinline
func goAThermalGetCurrentThermalStatus(m uintptr) int {
	h, ok := thermalHeadroom()
	switch {
	case !ok || h < 0.85:
		return thermalStatusNone
	case h < 0.95:
		return thermalStatusLight
	case h < 1.0:
		return thermalStatusModerate
	case h < 1.05:
		return thermalStatusSevere
	}
	return thermalStatusCritical
}

// getThermalHeadroom(manager, forecastSeconds) -> float; NaN when unknown, as
// on Android. The forecast is the current value: the host has no model.
//
//go:noinline
func goAThermalGetThermalHeadroom(m, forecastSeconds uintptr) float32 {
	if h, ok := thermalHeadroom(); ok {
		return h
	}
	return float32(math.NaN())
}

// Device-specific headroom thresholds are not known: ENOSYS, as an Android
// device without them reports.
//
//go:noinline
func goAThermalGetHeadroomThresholds(m, out, size uintptr) int {
	return 38 // ENOSYS
}
