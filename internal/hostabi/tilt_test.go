package hostabi

import (
	"testing"
	"unsafe"
)

func TestTilt(t *testing.T) {
	saved := tilt
	defer func() { tilt = saved }()
	if goASensorManagerGetDefaultSensor(0, sensorAccelerometer) != 0 {
		t.Error("a sensor without UseTilt")
	}
	UseTilt()
	s := goASensorManagerGetDefaultSensor(0, sensorAccelerometer)
	if s == 0 || goASensorManagerGetDefaultSensor(0, 4) != 0 || goASensorEventQueueEnable(0, s) != 0 {
		t.Fatal("no accelerometer, or another sensor too")
	}
	buf := make([]uint64, 2*sensorEventSize/8)
	p := uintptr(unsafe.Pointer(&buf[0]))
	if goASensorEventQueueGetEvents(0, p, 2) != 0 {
		t.Error("an event before the phone was tilted")
	}
	tilt.angle, tilt.waiting = 30, true
	if goASensorEventQueueHasEvents(0) != 1 || goASensorEventQueueGetEvents(0, p, 2) != 1 || goASensorEventQueueHasEvents(0) != 0 {
		t.Error("the event does not come exactly once")
	}
	f := *(*[3]float32)(unsafe.Pointer(p + 24))
	if f[0] > -4.8 || f[0] < -5 || f[1] < 7 || *(*int32)(unsafe.Pointer(p + 8)) != sensorAccelerometer {
		t.Errorf("tilted 30 degrees to the right: %v", f)
	}
}
