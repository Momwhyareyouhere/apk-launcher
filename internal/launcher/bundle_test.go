package launcher

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// binManifest is a binary AndroidManifest.xml with only a <manifest> element.
func binManifest(pkg, split string) string {
	le := func(v ...int) (b []byte) {
		for _, x := range v {
			b = binary.LittleEndian.AppendUint32(b, uint32(x))
		}
		return b
	}
	chunk := func(typ, hdr int, body []byte) []byte { return append(le(typ|hdr<<16, 8+len(body)), body...) }
	pool := []string{"manifest", "package", "split", pkg, split}
	var offs, data []byte
	for _, s := range pool {
		offs = append(offs, le(len(data))...)
		data = append(append(append(data, byte(len(s)), byte(len(s))), s...), 0)
	}
	for len(data)%4 != 0 {
		data = append(data, 0)
	}
	strs := chunk(1, 28, append(append(le(len(pool), 0, 1<<8, 28+len(offs), 0), offs...), data...))
	n, attrs := 1, le(-1, 1, -1, 8|3<<24, 3)
	if split != "" {
		n, attrs = 2, append(attrs, le(-1, 2, -1, 8|3<<24, 4)...)
	}
	start := chunk(0x0102, 16, append(le(1, -1, -1, 0, 20|20<<16, n, 0), attrs...))
	return string(chunk(3, 8, append(strs, start...)))
}

// zipOf builds a zip (name, content, name, content ...), stored or compressed.
func zipOf(t *testing.T, method uint16, entries ...string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i := 0; i < len(entries); i += 2 {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: entries[i], Method: method})
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(entries[i+1]))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestInspectBundle(t *testing.T) {
	apkOf := func(pkg, split string, lib ...string) string {
		e := []string{"AndroidManifest.xml", binManifest(pkg, split)}
		for _, l := range lib {
			e = append(e, l, "x")
		}
		return zipOf(t, zip.Deflate, e...)
	}
	base := apkOf(robloxPackage, "")
	arm := apkOf(robloxPackage, "config.arm64_v8a", "lib/arm64-v8a/libroblox.so")
	write := func(content string) string {
		p := filepath.Join(t.TempDir(), "app.xapk")
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for name, content := range map[string]string{
		"named by package":  zipOf(t, zip.Store, "com.roblox.client.apk", base, "config.arm64_v8a.apk", arm, "manifest.json", "{}"),
		"split comes first": zipOf(t, zip.Store, "config.arm64_v8a.apk", arm, "com.roblox.client.apk", base),
		"compressed":        zipOf(t, zip.Deflate, "com.roblox.client.apk", base, "config.arm64_v8a.apk", arm),
		"base.apk":          zipOf(t, zip.Store, "split_config.arm64_v8a.apk", arm, "base.apk", base),
	} {
		s := &Store{Root: filepath.Join(t.TempDir(), "instances")}
		in, err := s.Add(write(content), "")
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if in.App.Package != robloxPackage || !in.App.Bundle || in.App.Runner != RunnerRbxrt || !in.Arm64 {
			t.Errorf("%s: %+v, ARM64 %v", name, in.App, in.Arm64)
		}
	}
	for want, content := range map[string]string{
		"no base APK":            zipOf(t, zip.Store, "config.arm64_v8a.apk", arm),
		"more than one base APK": zipOf(t, zip.Store, "a.apk", base, "b.apk", base),
		"not an Android app":     zipOf(t, zip.Store, "notes.txt", "x"),
	} {
		if _, err := Inspect(write(content)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
	}
}
