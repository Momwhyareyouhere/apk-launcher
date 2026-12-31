package hostabi

import (
	"math"
	"time"
	"unsafe"
)

// The accelerometer, for a game that is steered by tilting the phone. A PC
// has none, so there is one only after UseTilt; keys or a stick tilt it.

var tilt struct {
	on       bool
	enabled  bool    // the game listens
	callback uintptr // of the game's event queue: callback(fd, events, data)
	data     uintptr
	angle    float64 // to the right, in degrees
	waiting  bool    // an event the game has not read yet
}

const (
	sensorAccelerometer = 1 // ASENSOR_TYPE_ACCELEROMETER
	sensorEventSize     = 104
	gravity             = 9.81
)

var (
	tiltSensor uint64 // its address is the sensor's handle
	tiltName   = []byte("Keyboard tilt\x00")
	tiltVendor = []byte("PC\x00")
)

func tiltHandle() uintptr { return uintptr(unsafe.Pointer(&tiltSensor)) }

// UseTilt gives the phone an accelerometer. Before the game starts.
func UseTilt() { tilt.on = true }

// Tilt holds the phone at an angle, in degrees to the right (negative: to the
// left), and tells the game. Once a frame, on the game's thread.
func Tilt(angle float64) {
	if !tilt.enabled || tilt.callback == 0 {
		return
	}
	tilt.angle, tilt.waiting = angle, true
	CallGuestInt3(tilt.callback, 0, 1, tilt.data) // ALOOPER_EVENT_INPUT
	tilt.waiting = false
}

// tiltForce is what the sensor of an upright phone measures, held a bit
// tilted back as in a hand: x to its right, y up, z out of the screen.
func tiltForce(angle float64) [3]float32 {
	sin, cos := math.Sincos(angle * math.Pi / 180)
	return [3]float32{float32(-gravity * sin), float32(gravity * cos * 0.866), float32(gravity * cos * 0.5)}
}

//go:noinline
func goASensorManagerGetDefaultSensor(manager, kind uintptr) uintptr {
	if tilt.on && uint32(kind) == sensorAccelerometer {
		return tiltHandle()
	}
	return 0
}

//go:noinline
func goASensorEventQueueHasEvents(queue uintptr) int {
	if tilt.waiting {
		return 1
	}
	return 0
}

//go:noinline
func goASensorEventQueueGetEvents(queue, events, count uintptr) int {
	if !tilt.waiting || events == 0 || count == 0 {
		return 0
	}
	tilt.waiting = false
	e := unsafe.Slice((*byte)(unsafe.Pointer(events)), sensorEventSize)
	clear(e)
	*(*int32)(unsafe.Pointer(events)) = sensorEventSize         // version
	*(*int32)(unsafe.Pointer(events + 4)) = 1                   // sensor
	*(*int32)(unsafe.Pointer(events + 8)) = sensorAccelerometer // type
	*(*int64)(unsafe.Pointer(events + 16)) = time.Since(tiltStart).Nanoseconds() + 1
	*(*[3]float32)(unsafe.Pointer(events + 24)) = tiltForce(tilt.angle)
	return 1
}

var tiltStart = time.Now()

//go:noinline
func goASensorEventQueueEnable(queue, sensor uintptr) int {
	if !tilt.on || sensor != tiltHandle() {
		return -1
	}
	tilt.enabled = true
	return 0
}

//go:noinline
func goASensorEventQueueDisable(queue, sensor uintptr) int {
	if sensor == tiltHandle() {
		tilt.enabled = false
	}
	return 0
}

//go:noinline
func goASensorEventQueueSetRate(queue, sensor, micros uintptr) int {
	if !tilt.on || sensor != tiltHandle() {
		return -1
	}
	return 0
}

//go:noinline
func goASensorGetType(sensor uintptr) int {
	if sensor == tiltHandle() {
		return sensorAccelerometer
	}
	return 0
}

//go:noinline
func goASensorGetName(sensor uintptr) uintptr { return uintptr(unsafe.Pointer(&tiltName[0])) }

//go:noinline
func goASensorGetVendor(sensor uintptr) uintptr { return uintptr(unsafe.Pointer(&tiltVendor[0])) }
