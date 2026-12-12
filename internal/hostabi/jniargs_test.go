package hostabi

import (
	"math"
	"testing"
	"unsafe"
)

func TestJNIParamKinds(t *testing.T) {
	for sig, want := range map[string]string{
		"()V": "\x00\x00\x00", "(Ljava/lang/String;F)V": "LF\x00", "([I[[Ljava/lang/String;D)V": "[[D", "(IJZF)V": "IJZ", "": "\x00\x00\x00",
	} {
		if k := jniParamKinds(sig); string(k[:]) != want {
			t.Errorf("%s: %q, want %q", sig, k, want)
		}
	}
}

// putFloat(String, float) through a va_list: the float is in the vector part
// of the register save area, as a double, and the next integer argument is
// not displaced by it.
func TestJNICallArgsFloat(t *testing.T) {
	var regs [22]uint64 // 6 integer registers, then 8 vector registers of 16 bytes
	regs[3], regs[4] = 0x1234, 77
	regs[6] = math.Float64bits(0.5)
	list := [3]uint64{24 | 48<<32, 0, uint64(uintptr(unsafe.Pointer(&regs[0])))}
	got := jniCallArgs(1, "(Ljava/lang/String;FI)V", uintptr(unsafe.Pointer(&list[0])), 0, 0)
	if got[0] != 0x1234 || math.Float32frombits(uint32(got[1])) != 0.5 || got[2] != 77 {
		t.Errorf("va_list: %#x", got)
	}
	jv := [3]uint64{0x1234, uint64(math.Float32bits(0.5)), 77}
	got = jniCallArgs(2, "(Ljava/lang/String;FI)V", uintptr(unsafe.Pointer(&jv[0])), 0, 0)
	if got[0] != 0x1234 || math.Float32frombits(uint32(got[1])) != 0.5 || got[2] != 77 {
		t.Errorf("jvalues: %#x", got)
	}
	if got = jniCallArgs(0, "(Ljava/lang/String;FI)V", 1, 2, 3); got != [3]uintptr{1, 0, 2} {
		t.Errorf("registers: %v", got)
	}
}

// What Unity's engine does with every text for Java: new String(bytes, "UTF-8").
func TestNewStringFromBytes(t *testing.T) {
	class := FindClassHandle("java/lang/String")
	name, sig := []byte("<init>\x00"), []byte("([BLjava/lang/String;)V\x00")
	ctor := jniEnvFn(33, 0, class, uintptr(unsafe.Pointer(&name[0])), uintptr(unsafe.Pointer(&sig[0])), 0, 0) // GetMethodID
	jv := [2]uintptr{NewByteArray([]byte("STORY_02 ü")), NewJavaString("UTF-8")}
	s := jniEnvFn(jniNewObjectA, 0, class, ctor, uintptr(unsafe.Pointer(&jv[0])), 0, 0)
	if v, ok := JavaStringValue(s); !ok || v != "STORY_02 ü" {
		t.Errorf("new String(bytes) = %q, %v", v, ok)
	}
	u := []uint16{'a', 0xfc, 0xd83d, 0xde00}
	if v, _ := JavaStringValue(jniNewStringFromUTF16(uintptr(unsafe.Pointer(&u[0])), len(u))); v != "aü😀" {
		t.Errorf("NewString = %q", v)
	}
}
