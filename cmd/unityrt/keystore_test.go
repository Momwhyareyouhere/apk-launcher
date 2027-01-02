package main

import (
	"bytes"
	"os"
	"testing"
)

func TestKeyStore(t *testing.T) {
	dir := t.TempDir() + "/keystore"
	k := &keyStore{dir: dir}
	plain := []byte("70 gems")
	if _, err := k.decrypt("a", plain); err == nil {
		t.Error("decrypting without a key worked")
	}
	sealed, err := k.encrypt("a", plain)
	if err != nil || bytes.Contains(sealed, plain) {
		t.Fatalf("encrypt: %v, %q", err, sealed)
	}
	// Another start of the game must be able to read it.
	got, err := (&keyStore{dir: dir}).decrypt("a", sealed)
	if err != nil || !bytes.Equal(got, plain) {
		t.Errorf("decrypt = %q, %v", got, err)
	}
	if fi, err := os.Stat(k.path("a")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("key file: %v, %v", fi, err)
	}
	k.encrypt("b", plain)
	if _, err := k.decrypt("b", sealed); err == nil {
		t.Error("another alias's key opened it")
	}
	sealed[len(sealed)-1] ^= 1
	if _, err := k.decrypt("a", sealed); err == nil {
		t.Error("changed data was accepted")
	}
	if !k.revoke("a") || k.revoke("a") {
		t.Error("revoke should work once")
	}
}
