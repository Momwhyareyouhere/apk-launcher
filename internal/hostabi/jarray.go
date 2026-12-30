package hostabi

import (
	"sync"
	"unsafe"
)

// Java byte arrays, and Object[] (the engine hands Java a String[] of cookies). The engine moves text across JNI as byte[]: it turns a
// Java String into UTF-8 with String.getBytes("UTF-8") and reads the result
// with GetArrayLength/GetByteArrayElements, and it hands Java text the other
// way with NewByteArray/SetByteArrayRegion (e.g. a text box's contents for
// showKeyboard). Without arrays every such string arrives empty.
//
// An array is a handle like the other Java objects here; its bytes live in a
// Go slice that never moves, so GetByteArrayElements can return a pointer
// straight into it (isCopy = false, and Release is a no-op).

// JNI table indices for the byte[] subset.
const (
	jniArrGetLength           = 171
	jniArrNewObject           = 172
	jniArrGetObjectElement    = 173
	jniArrSetObjectElement    = 174
	jniArrNewByte             = 176
	jniArrGetByteElements     = 184
	jniArrReleaseByteElements = 192
	jniArrGetByteRegion       = 200
	jniArrSetByteRegion       = 208
	jniArrGetCritical         = 222 // Get and ReleasePrimitiveArrayCritical
	jniArrReleaseCritical     = 223
)

var jniArrays = struct {
	sync.Mutex
	m    map[uintptr][]byte
	objs map[uintptr][]uintptr // object arrays (e.g. String[])
	next uintptr
}{m: map[uintptr][]byte{}, objs: map[uintptr][]uintptr{}, next: 0x3000000}

// newObjectArray creates an Object[] of n elements, each set to init.
func newObjectArray(n int, init uintptr) uintptr {
	a := make([]uintptr, n)
	for i := range a {
		a[i] = init
	}
	jniArrays.Lock()
	defer jniArrays.Unlock()
	h := jniArrays.next
	jniArrays.next += 16
	jniArrays.objs[h] = a
	return h
}

// ObjectArrayElements returns the elements of an Object[] the engine passed
// to Java (nil if h is not a known object array).
func ObjectArrayElements(h uintptr) []uintptr {
	jniArrays.Lock()
	defer jniArrays.Unlock()
	return append([]uintptr(nil), jniArrays.objs[h]...)
}

// newByteArray creates a byte[] holding a copy of b and returns its handle.
func newByteArray(b []byte) uintptr { return newPrimArray(b, 1) }

// Primitive arrays keep their bytes; arrElem records the element size of the
// ones that are not byte/boolean arrays (2 char/short, 4 int/float, 8
// long/double), so lengths count elements.
var arrElem = map[uintptr]int{} // guarded by jniArrays

// primSizes: element sizes of boolean, byte, char, short, int, long, float, double
var primSizes = [8]int{1, 1, 2, 2, 4, 8, 4, 8}

func newPrimArray(b []byte, size int) uintptr {
	c := make([]byte, len(b), len(b)+8) // spare room: never a zero-size allocation
	copy(c, b)
	jniArrays.Lock()
	defer jniArrays.Unlock()
	h := jniArrays.next
	jniArrays.next += 16
	jniArrays.m[h] = c
	if size > 1 {
		arrElem[h] = size
	}
	return h
}

func elemSize(h uintptr) int {
	jniArrays.Lock()
	defer jniArrays.Unlock()
	if n, ok := arrElem[h]; ok {
		return n
	}
	return 1
}

// NewIntArray makes a Java int[] with these values.
func NewIntArray(v []int32) uintptr {
	b := make([]byte, 4*len(v))
	for i, x := range v {
		*(*int32)(unsafe.Pointer(&b[4*i])) = x
	}
	return newPrimArray(b, 4)
}

// IntArrayElements returns the elements of an int[] (nil if h is none).
func IntArrayElements(h uintptr) []int32 {
	b, _ := byteArray(h)
	v := make([]int32, len(b)/4)
	for i := range v {
		v[i] = *(*int32)(unsafe.Pointer(&b[4*i]))
	}
	return v
}

func byteArray(h uintptr) ([]byte, bool) {
	jniArrays.Lock()
	defer jniArrays.Unlock()
	b, ok := jniArrays.m[h]
	return b, ok
}

// NewByteArray creates a Java byte[] holding a copy of b.
func NewByteArray(b []byte) uintptr { return newByteArray(b) }

// WriteByteArray copies data into a byte[] at offset off, as a Java method
// filling the guest's array would; it returns how many bytes fit.
func WriteByteArray(h uintptr, off int, data []byte) int {
	jniArrays.Lock()
	defer jniArrays.Unlock()
	b, ok := jniArrays.m[h]
	if !ok || off < 0 || off > len(b) {
		return 0
	}
	return copy(b[off:], data)
}

// ByteArrayBytes returns a copy of a byte[] the engine passed to Java (nil if
// h is not a known array).
func ByteArrayBytes(h uintptr) []byte {
	b, _ := byteArray(h)
	return append([]byte(nil), b...)
}

// jniArrayFn implements the array range of the JNI table (171..214) for byte
// arrays. Other element types keep the old behaviour: a null/zero result.
func jniArrayFn(id, a1, a2, a3, a4 uintptr) uintptr {
	switch id {
	case jniArrGetLength:
		if b, ok := byteArray(a1); ok {
			return uintptr(len(b) / elemSize(a1))
		}
		jniArrays.Lock()
		o, ok := jniArrays.objs[a1]
		jniArrays.Unlock()
		if ok {
			return uintptr(len(o))
		}
	case jniArrNewObject: // (length, elementClass, initialElement)
		if int32(a1) >= 0 {
			return newObjectArray(int(int32(a1)), a3)
		}
	case jniArrGetObjectElement, jniArrSetObjectElement: // (array, index[, value])
		jniArrays.Lock()
		defer jniArrays.Unlock()
		o, i := jniArrays.objs[a1], int(int32(a2))
		if i < 0 || i >= len(o) {
			return 0
		}
		if id == jniArrGetObjectElement {
			return o[i]
		}
		o[i] = a3
	case 175, jniArrNewByte, 177, 178, 179, 180, 181, 182: // New<Prim>Array(length)
		if int32(a1) >= 0 {
			size := primSizes[id-175]
			return newPrimArray(make([]byte, int(int32(a1))*size), size)
		}
	case 183, jniArrGetByteElements, 185, 186, 187, 188, 189, 190, jniArrGetCritical:
		if b, ok := byteArray(a1); ok {
			if a2 != 0 {
				st8(a2, 0) // isCopy = JNI_FALSE
			}
			if len(b) == 0 {
				return uintptr(unsafe.Pointer(unsafe.SliceData(b[:1])))
			}
			return uintptr(unsafe.Pointer(&b[0]))
		}
	case 191, jniArrReleaseByteElements, 193, 194, 195, 196, 197, 198, jniArrReleaseCritical:
		return 0
	case 199, jniArrGetByteRegion, 201, 202, 203, 204, 205, 206,
		207, jniArrSetByteRegion, 209, 210, 211, 212, 213, 214: // (array, start, len, buf)
		b, ok := byteArray(a1)
		size := elemSize(a1)
		start, n := int(int32(a2))*size, int(int32(a3))*size
		if !ok || start < 0 || n < 0 || start+n > len(b) || n == 0 {
			return 0
		}
		buf := unsafe.Slice((*byte)(unsafe.Pointer(a4)), n)
		if id <= 206 {
			copy(buf, b[start:start+n])
		} else {
			copy(b[start:start+n], buf)
		}
	}
	return 0
}

// jniStringGetBytes answers String.getBytes(...) on a string handle: its
// UTF-8 bytes, which is what the engine asks for ("UTF-8"), as a byte[].
func jniStringGetBytes(h uintptr) (uintptr, bool) {
	jniMu.Lock()
	s, ok := jniStrings[h]
	jniMu.Unlock()
	if !ok {
		return 0, false
	}
	if n := len(s); n > 0 && s[n-1] == 0 {
		s = s[:n-1]
	}
	return newByteArray(s), true
}
