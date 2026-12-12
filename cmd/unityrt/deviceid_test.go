package main

import (
	"math"
	"strconv"
	"testing"
)

func TestDeviceID(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	id1, err := deviceID(a)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := deviceID(a); err != nil || again != id1 {
		t.Fatalf("the id of a folder changed: %x, then %x (%v)", id1, again, err)
	}
	id2, err := deviceID(b)
	if err != nil || id2 == id1 {
		t.Fatalf("two folders have the same id %x (%v)", id1, err)
	}
	if len(androidID(id1)) != 16 {
		t.Fatalf("android_id %q is not 16 digits", androidID(id1))
	}
	// Nekki's game parses its id as hexadecimal and throws when it is longer
	for _, id := range []uint64{1, id1, id2, math.MaxInt64} {
		if n := nekkiID(id); len(n) != 16 {
			t.Fatalf("nekkiID %q is not 16 digits", n)
		} else if _, err := strconv.ParseUint(n, 16, 64); err != nil {
			t.Fatal(err)
		}
	}
}
