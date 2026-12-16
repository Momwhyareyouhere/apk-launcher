package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

// The base APK counts whatever it is called, also with "arm" in its name; of
// the splits only those for this PC are unpacked.
func TestUnpackBundle(t *testing.T) {
	apks := filepath.Join("..", "..", "internal", "apk", "testdata")
	base, err := os.ReadFile(filepath.Join(apks, "v2only.apk")) // any APK without a split name
	if err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(t.TempDir(), "game.xapk")
	f, err := os.Create(bundle)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, n := range []string{"base.apk", "split_config.arm64_v8a.apk", "split_config.x86_64.apk", "split_config.en.apk"} {
		w, _ := zw.CreateHeader(&zip.FileHeader{Name: n, Method: zip.Store})
		w.Write(base)
	}
	zw.Close()
	f.Close()
	if !isBundle(bundle) || isBundle(filepath.Join(apks, "v2only.apk")) {
		t.Error("isBundle does not tell a bundle from an APK")
	}
	got, err := unpackBundle(bundle, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || filepath.Base(got[0]) != "base.apk" || filepath.Base(got[1]) != "split_config.x86_64.apk" {
		t.Errorf("unpacked %v", got)
	}

	// an .xapk: the base APK has the package's name
	bundle = filepath.Join(t.TempDir(), "farm.xapk")
	f, err = os.Create(bundle)
	if err != nil {
		t.Fatal(err)
	}
	zw = zip.NewWriter(f)
	w, _ := zw.Create("com.example.farm.apk")
	w.Write(base)
	zw.Close()
	f.Close()
	if !isBundle(bundle) {
		t.Error("an .xapk is not taken for a bundle")
	}
	got, err = unpackBundle(bundle, t.TempDir())
	if err != nil || len(got) != 1 || filepath.Base(got[0]) != "com.example.farm.apk" {
		t.Errorf("unpacked %v, %v", got, err)
	}
}
