package apk

import "testing"

// A UTF-8 string in a string pool has two lengths in front: UTF-16 units,
// then UTF-8 bytes. Both matter once a name is not plain ASCII.
func TestDecodeUTF8String(t *testing.T) {
	for _, s := range []string{"", "Vector", "Ünity Café", "игра 🎮"} {
		u16 := 0
		for _, r := range s {
			u16++
			if r > 0xffff {
				u16++
			}
		}
		b := []byte{byte(u16), byte(len(s))}
		b = append(append(b, s...), 0)
		if got := decodeUTF8String(b); got != s {
			t.Errorf("decodeUTF8String(%q) = %q", s, got)
		}
	}
	// a length over 127 takes two bytes
	long := string(make([]byte, 300))
	b := append([]byte{0x81, 0x2c, 0x81, 0x2c}, long...)
	if got := decodeUTF8String(b); len(got) != 300 {
		t.Errorf("300-byte string decoded to %d bytes", len(got))
	}
}
