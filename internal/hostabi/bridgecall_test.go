package hostabi

import (
	"math"
	"math/rand"
	"reflect"
	"testing"
	"unsafe"
)

var bridgeSink [4]uint64

// Each shape gets registers full of junk around its arguments and must answer
// as an ordinary call through reflect does.
func TestBridgeCall(t *testing.T) {
	fns := []any{
		func() {}, func() int { return -5 }, func(a uintptr) { bridgeSink[0] = uint64(a) },
		func(a, b uintptr) int { return int(a) - int(b) },
		func(a int32) int32 { return -a }, func(a int16, b int8) int16 { return a + int16(b) },
		func(a uint8) uint8 { return a + 1 }, func(a uint32) uint32 { return ^a }, func(a int8) int8 { return a },
		func(a bool) bool { return !a }, func(p unsafe.Pointer) uintptr { return uintptr(p) },
		func(a float32) float32 { return a * 2 }, func(a, b float64) float64 { return a - b },
		func(a uintptr, f float32, g float64) float64 { return float64(a&0xff) + float64(f)*g },
		func(a float32, b int32) int { return int(a) + int(b) },
		func(a, b, c, d, e, f, g, h, i uintptr) uintptr {
			return a ^ b<<1 ^ c<<2 ^ d<<3 ^ e<<4 ^ f<<5 ^ g<<6 ^ h<<7 ^ i<<8
		},
		bridgeMixed9,
	}
	rnd := rand.New(rand.NewSource(1))
	for n, fn := range fns {
		b, ok := newBridgeFn("f", fn)
		if !ok {
			t.Fatalf("%d: %T does not fit", n, fn)
		}
		v := reflect.ValueOf(fn)
		for range 200 {
			var ints [bridgeInts]uintptr
			var floats [bridgeFloats]float64
			for i := range ints {
				ints[i] = uintptr(rnd.Uint64())
			}
			for i := range floats {
				floats[i] = rnd.NormFloat64() * 1000
			}
			var in []reflect.Value
			ni, nf := 0, 0
			for i := 0; i < v.Type().NumIn(); i++ {
				a := reflect.New(v.Type().In(i)).Elem()
				switch a.Kind() {
				case reflect.Float32:
					f := rnd.Float32() * 100
					a.SetFloat(float64(f))
					floats[nf] = math.Float64frombits(uint64(math.Float32bits(f)) | uint64(rnd.Uint32())<<32)
					nf++
				case reflect.Float64:
					a.SetFloat(floats[nf])
					nf++
				case reflect.Bool:
					ints[ni] = ints[ni]&^0xff | ints[ni]>>9&1
					a.SetBool(ints[ni]&1 != 0)
					ni++
				case reflect.UnsafePointer:
					ints[ni] = uintptr(unsafe.Pointer(&bridgeSink))
					a.SetPointer(unsafe.Pointer(&bridgeSink))
					ni++
				default:
					if a.CanInt() {
						a.SetInt(int64(ints[ni]) << (64 - a.Type().Bits()) >> (64 - a.Type().Bits()))
					} else {
						a.SetUint(uint64(ints[ni]) << (64 - a.Type().Bits()) >> (64 - a.Type().Bits()))
					}
					ni++
				}
				in = append(in, a)
			}
			got, want := b.call(&ints, &floats), uint64(0)
			out := v.Call(in)
			if len(out) == 0 {
				continue
			}
			switch r := out[0]; {
			case r.Kind() == reflect.Float32:
				want = uint64(math.Float32bits(float32(r.Float())))
			case r.CanFloat():
				want = math.Float64bits(r.Float())
			case r.CanInt():
				want = uint64(r.Int())
			case r.Kind() == reflect.Bool:
				if r.Bool() {
					want = 1
				}
			default:
				want = r.Uint()
			}
			if got != want {
				t.Fatalf("%d: %T gave %#x, want %#x", n, fn, got, want)
			}
		}
		var ints [bridgeInts]uintptr
		var floats [bridgeFloats]float64
		if a := testing.AllocsPerRun(100, func() { b.call(&ints, &floats) }); a != 0 {
			t.Errorf("%T allocates %v times a call", fn, a)
		}
	}
}

//go:noinline
func bridgeMixed9(a int32, f float32, b uintptr, g float64, c uint8, d int64, e bool, h int16, i uint32) int32 {
	if !e {
		return int32(h)
	}
	return a + int32(f) + int32(b) - int32(g) + int32(c) + int32(d) + int32(i)
}
