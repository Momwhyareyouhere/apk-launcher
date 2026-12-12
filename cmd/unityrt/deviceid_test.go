package main

import (
	"math"
	"os"
	"path/filepath"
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

// A save from version 0.1.2 is encrypted with the ids of that version.
func TestOldSavesKeepTheirID(t *testing.T) {
	dir := t.TempDir()
	// empty folders are no save: unityrt makes them before it asks for the id
	os.MkdirAll(filepath.Join(dir, "external"), 0o755)
	if id, err := deviceID(dir); err != nil || id == oldID {
		t.Fatalf("a new folder got the old id (%v)", err)
	}
	os.Remove(filepath.Join(dir, "device_id"))
	os.MkdirAll(filepath.Join(dir, "external", "gamedata"), 0o755)
	for range 2 {
		id, err := deviceID(dir)
		if err != nil || androidID(id) != "756e697479727430" || nekkiID(id) != "1311768467294899" {
			t.Fatalf("old folder: %s %s (%v)", androidID(id), nekkiID(id), err)
		}
	}
}
