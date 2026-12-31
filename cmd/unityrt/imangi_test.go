package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/binary"
	"testing"
)

func packTable(key []byte, text string) string {
	iv := []byte("0123456789abcdef")
	pad := aes.BlockSize - len(text)%aes.BlockSize
	data := append([]byte(text), bytes.Repeat([]byte{byte(pad)}, pad)...)
	block, _ := aes.NewCipher(key)
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(data, data)
	return base64.StdEncoding.EncodeToString(iv) + base64.StdEncoding.EncodeToString(data)
}

func packList(items ...string) string {
	n, longest := len(items), 0
	for _, s := range items {
		longest = max(longest, len(s)+4)
	}
	b := make([]byte, 1+n*longest)
	b[0] = byte(n)
	for i, s := range items {
		for k, c := range append(binary.BigEndian.AppendUint32(nil, uint32(len(s))), s...) {
			b[1+i+k*n] = c
		}
	}
	return base64.StdEncoding.EncodeToString(b)
}

func TestImangiTables(t *testing.T) {
	key := imangiKey("the right text")
	tables := imangiTables{keys: []string{"a wrong text", "the right text", "another one"}}
	got, err := tables.openList(packList(packTable(key, `{"a":"<1>"}`), packTable(key, "a longer text, ä, of more than one block"), "damaged"))
	want := `["{\"a\":\"<1>\"}","a longer text, ä, of more than one block",null]`
	if err != nil || got != want {
		t.Errorf("openList: %q, %v; want %q", got, err, want)
	}
	for _, bad := range []string{"", "!", base64.StdEncoding.EncodeToString([]byte{2, 0, 0}),
		base64.StdEncoding.EncodeToString([]byte{1, 0xff, 0xff, 0xff, 0xff, 1})} {
		if _, err := tables.openList(bad); err == nil {
			t.Errorf("openList(%q) gave no error", bad)
		}
	}
}
