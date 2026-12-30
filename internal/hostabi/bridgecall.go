package hostabi

import (
	"math"
	"reflect"
	"unsafe"
)

// bridgeFn is a host function as the ARM64 mode calls it: with its arguments
// as raw 64-bit values. reflect's Call allocates memory on every call, which is
// never freed here (gcinhibit.go), and a game makes these calls all the time:
// 75 MB a minute in Subway Surfers.
//
// call uses Go's own calling convention on amd64 instead: whole numbers and
// pointers go in 9 registers and floats in 15 others, each kind in its own
// order. So every function that needs no stack arguments can be called as one
// with 9 whole numbers and 8 floats; it reads only the registers it knows, and
// of those only as many bits as its types have.
type bridgeFn struct {
	name string
	word unsafe.Pointer // what a func variable holds
	in   []reflect.Kind
	out  reflect.Kind // reflect.Invalid: no result
}

const (
	bridgeInts   = 9
	bridgeFloats = 8
)

type (
	bridgeIntFn = func(a, b, c, d, e, f, g, h, i uintptr, s, t, u, v, w, x, y, z float64) uintptr
	bridgeFltFn = func(a, b, c, d, e, f, g, h, i uintptr, s, t, u, v, w, x, y, z float64) float64
)

// newBridgeFn prepares fn. ok is false if it needs more arguments than fit.
func newBridgeFn(name string, fn any) (b *bridgeFn, ok bool) {
	v := reflect.ValueOf(fn)
	t := v.Type()
	b = &bridgeFn{name: name}
	b.word = (*[2]unsafe.Pointer)(unsafe.Pointer(&fn))[1] // a func in an interface: the variable's own value
	ints, floats := 0, 0
	for i := 0; i < t.NumIn(); i++ {
		k := t.In(i).Kind()
		b.in = append(b.in, k)
		if k == reflect.Float32 || k == reflect.Float64 {
			floats++
		} else {
			ints++
		}
	}
	if t.NumOut() > 0 {
		b.out = t.Out(0).Kind()
	}
	return b, ints <= bridgeInts && floats <= bridgeFloats
}

// call runs the function. A float32 argument is the low half of its slot. The
// result is what the C side expects in x0 or v0: whole numbers extended to 64
// bits by their type's sign, a float32 in the low half.
func (b *bridgeFn) call(i *[bridgeInts]uintptr, f *[bridgeFloats]float64) uint64 {
	if b.out == reflect.Float32 || b.out == reflect.Float64 {
		fn := *(*bridgeFltFn)(unsafe.Pointer(&b.word))
		r := math.Float64bits(fn(i[0], i[1], i[2], i[3], i[4], i[5], i[6], i[7], i[8], f[0], f[1], f[2], f[3], f[4], f[5], f[6], f[7]))
		if b.out == reflect.Float32 {
			r = uint64(uint32(r))
		}
		return r
	}
	fn := *(*bridgeIntFn)(unsafe.Pointer(&b.word))
	r := fn(i[0], i[1], i[2], i[3], i[4], i[5], i[6], i[7], i[8], f[0], f[1], f[2], f[3], f[4], f[5], f[6], f[7])
	switch b.out { // the unused upper bits of a register can hold anything
	case reflect.Int32:
		return uint64(int64(int32(r)))
	case reflect.Int16:
		return uint64(int64(int16(r)))
	case reflect.Int8:
		return uint64(int64(int8(r)))
	case reflect.Uint32:
		return uint64(uint32(r))
	case reflect.Uint16:
		return uint64(uint16(r))
	case reflect.Uint8, reflect.Bool:
		return uint64(uint8(r))
	}
	return uint64(r)
}
