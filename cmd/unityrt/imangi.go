package main

import (
	"archive/zip"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
	"unsafe"

	"apk-launcher/internal/hostabi"
)

// Temple Run 2 (Imangi) lets its Java side unpack its tables of settings:
// ImangiXLSHelper takes one text or a list, works in the background and sends
// the result to the game object of the same name. Without the answer the game
// stays at "Loading".

func seedImangi(dir, apkPath string) {
	str, call := hostabi.NewJavaString, hostabi.SetFakeMethodCallFunc
	const util = "com/imangi/imangiutilities/"
	files, external := filepath.Join(dir, "files"), filepath.Join(dir, "external")
	for method, v := range map[string]string{"GetInternalPersistantDataPath": files, "GetExternalPersistantDataPath": external,
		"GetFileProviderName": ""} {
		hostabi.SetFakeMethodResult(util+"ImangiFileSystem", method, str(v))
	}
	for method, root := range map[string]string{"GetInternalFullPath": files, "GetExternalFullPath": external} {
		call(util+"ImangiFileSystem", method, func(_ uintptr, _ string, a [3]uintptr) uintptr {
			folder, _ := hostabi.JavaStringValue(a[0])
			name, _ := hostabi.JavaStringValue(a[1])
			return str(root + "/" + folder + "/" + name)
		})
	}
	hostabi.SetFakeMethodResult(util+"ImangiLocale", "GetCurrentLocale", str(`{"Cc":"US","Cc3":"USA","La":"en","TZ":"UTC"}`)) // as seedLocale
	if m := apkManifest(apkPath); m != nil {
		for _, class := range []string{util + "ImangiUtilitiesHelper", "com/imangi/plugincore/ImangiPluginAndroidHelpers"} {
			hostabi.SetFakeMethodResult(class, "GetAppPackageName", str(m.Package))
			hostabi.SetFakeMethodResult(class, "GetAppVersionCode", uintptr(m.VersionCode))
			hostabi.SetFakeMethodResult(class, "IsUiThread", 0) // Unity's thread is another one on a phone
		}
	}

	// Google Play Games: signing in fails, as without Play services
	const play = "com/imangi/googleplayservices/UnityGooglePlayServicesBridge"
	hostabi.SetFakeMethodResult(play, "GetSignInError", str(""))
	hostabi.SetFakeMethodResult(play, "GetLocalPlayerInfo", str("{}"))
	for _, method := range []string{"Authenticate", "AttemptAutomaticAuthentication"} {
		call(play, method, func(uintptr, string, [3]uintptr) uintptr {
			world.main.post(0, func() {
				unitySendMessage("ImangiGooglePlayServicesManager", "OnSignInFailed", `{"errorMessage":"NO_GOOGLE_GAME_HELPER"}`)
			})
			return 0
		})
	}

	// The game's own log
	for _, level := range []string{"Log", "Warn", "Error"} {
		call(util+"ImangiAndroidLog", level, func(_ uintptr, _ string, a [3]uintptr) uintptr {
			if text, _ := hostabi.JavaStringValue(a[0]); level != "Log" || os.Getenv("UNITYRT_LOG") != "" {
				fmt.Fprintf(os.Stderr, "game: %s: %.600s\n", level, text)
			}
			return 0
		})
	}
	call(util+"ImangiAndroidLog", "SetTag", func(uintptr, string, [3]uintptr) uintptr { return 0 })

	const helper = util + "ImangiXLSHelper"
	var tables imangiTables
	parse := func(method, done string, f func(string) (string, error)) {
		call(helper, method, func(_ uintptr, _ string, a [3]uintptr) uintptr {
			packed, _ := hostabi.JavaStringValue(a[0])
			go func() {
				if tables.keys == nil {
					tables.keys = appTexts(apkPath, "L"+helper+";")
				}
				text, err := f(packed)
				if err != nil { // the game gets an empty text then, as from its own helper
					fmt.Fprintf(os.Stderr, "unityrt: the game's settings: %v\n", err)
				}
				world.main.post(0, func() { unitySendMessage("ImangiXLSHelper", done, text) })
			}()
			return 0
		})
	}
	parse("Parse", "OnParseComplete", tables.open)
	parse("ParseList", "OnParseListComplete", tables.openList)
}

// imangiTables opens the packed tables. The key comes from a text in the
// app's code; which one shows when it opens the first table.
type imangiTables struct {
	keys []string
	key  []byte
}

// open unpacks one table: base64 of the start block (24 letters) and of the
// AES-CBC data.
func (t *imangiTables) open(packed string) (string, error) {
	if len(packed) < 24 {
		return "", fmt.Errorf("a table is too short")
	}
	iv, err := base64.StdEncoding.DecodeString(packed[:24])
	if err != nil {
		return "", err
	}
	data, err := base64.StdEncoding.DecodeString(packed[24:])
	if err != nil {
		return "", err
	}
	if len(iv) != aes.BlockSize || len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return "", fmt.Errorf("a table has a wrong size")
	}
	if t.key != nil {
		if text, ok := openTable(t.key, iv, data); ok {
			return text, nil
		}
		return "", fmt.Errorf("a table does not open")
	}
	for _, k := range t.keys {
		key := imangiKey(k)
		if text, ok := openTable(key, iv, data); ok {
			t.key = key
			return text, nil
		}
	}
	return "", fmt.Errorf("no text in the app opens a table")
}

// openList unpacks a list: base64 of the count n, then n texts side by side
// (the first byte of each, the second byte of each, ...), a big-endian length
// before each. The result is a JSON array.
func (t *imangiTables) openList(packed string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(packed)
	if err != nil || len(b) == 0 {
		return "", fmt.Errorf("the list of tables is damaged")
	}
	n := int(b[0])
	texts := make([]*string, n)
	for i := range texts {
		column := func(from, count int) []byte {
			if count < 0 || count > len(b) || count > 0 && 1+i+(from+count-1)*n >= len(b) {
				return nil
			}
			out := make([]byte, count)
			for k := range out {
				out[k] = b[1+i+(from+k)*n]
			}
			return out
		}
		size := column(0, 4)
		if size == nil {
			return "", fmt.Errorf("the list of tables ends early")
		}
		item := column(4, int(binary.BigEndian.Uint32(size)))
		if item == nil {
			return "", fmt.Errorf("the list of tables ends early")
		}
		text, err := t.open(string(item))
		if err != nil {
			fmt.Fprintf(os.Stderr, "unityrt: the game's settings, table %d: %v\n", i, err)
			continue // null in the list
		}
		texts[i] = &text
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(texts); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.String()), nil
}

// imangiKey makes the AES key: bytes 18 to 33 of the SHA-512 sum, written as
// Java's BigInteger does (no zeros in front, one if the first bit is set).
func imangiKey(text string) []byte {
	sum := sha512.Sum512([]byte(text))
	b := bytes.TrimLeft(sum[:], "\x00")
	if len(b) > 0 && b[0]&0x80 != 0 {
		b = append([]byte{0}, b...)
	}
	key := make([]byte, 16)
	if len(b) > 18 {
		copy(key, b[18:])
	}
	return key
}

func openTable(key, iv, data []byte) (string, bool) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", false
	}
	// the last block first: a wrong key shows in its padding
	const size = aes.BlockSize
	before := iv
	if len(data) > size {
		before = data[len(data)-2*size : len(data)-size]
	}
	last := make([]byte, size)
	cipher.NewCBCDecrypter(block, before).CryptBlocks(last, data[len(data)-size:])
	pad := int(last[size-1])
	if pad == 0 || pad > size || !bytes.Equal(last[size-pad:], bytes.Repeat([]byte{byte(pad)}, pad)) {
		return "", false
	}
	out := make([]byte, len(data))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, data)
	out = out[:len(out)-pad]
	return string(out), utf8.Valid(out)
}

// appTexts gives the texts of the app's code file (classes*.dex) that has
// this class.
func appTexts(apkPath, class string) []string {
	z, err := zip.OpenReader(apkPath)
	if err != nil {
		return nil
	}
	defer z.Close()
	for _, f := range z.File {
		if !strings.HasPrefix(f.Name, "classes") || !strings.HasSuffix(f.Name, ".dex") {
			continue
		}
		r, err := f.Open()
		if err != nil {
			continue
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil || !bytes.Contains(b, []byte(class)) {
			continue
		}
		return dexTexts(b, 32, 256)
	}
	return nil
}

// dexTexts reads the text table of a DEX file: the texts of min to max letters.
func dexTexts(b []byte, min, max int) []string {
	if len(b) < 0x70 {
		return nil
	}
	count, table := int(binary.LittleEndian.Uint32(b[0x38:])), int(binary.LittleEndian.Uint32(b[0x3c:]))
	var out []string
	for i := 0; i < count && table+i*4+4 <= len(b); i++ {
		at := int(binary.LittleEndian.Uint32(b[table+i*4:]))
		if at >= len(b) {
			break
		}
		n, used := binary.Uvarint(b[at:])
		if used <= 0 || int(n) < min || int(n) > max {
			continue
		}
		rest := b[at+used:]
		if end := bytes.IndexByte(rest, 0); end >= 0 {
			out = append(out, string(rest[:end]))
		}
	}
	return out
}

// sentText keeps the texts of the last message in memory while the game
// reads them.
var sentText [3][]byte

// unitySendMessage calls a method of a game object by its name, as
// UnityPlayer.UnitySendMessage in Java. On the main thread.
func unitySendMessage(object, method, text string) {
	fn := exported("UnitySendMessage")
	if fn == 0 {
		fmt.Fprintln(os.Stderr, "unityrt: this Unity has no UnitySendMessage")
		return
	}
	var p [3]uintptr
	for i, s := range []string{object, method, text} {
		sentText[i] = append([]byte(s), 0)
		p[i] = uintptr(unsafe.Pointer(&sentText[i][0]))
	}
	hostabi.CallGuestInt3(fn, p[0], p[1], p[2])
}
