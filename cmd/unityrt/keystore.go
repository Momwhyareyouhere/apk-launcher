package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"apk-launcher/internal/hostabi"
)

// keyStore stands in for Android's key store: one AES-256 key per alias, each
// in its own file that only the user can read. Data is sealed with AES-GCM,
// with the nonce in front.
type keyStore struct {
	dir string
	mu  sync.Mutex
}

func (k *keyStore) path(alias string) string {
	sum := sha256.Sum256([]byte(alias))
	return filepath.Join(k.dir, hex.EncodeToString(sum[:16])+".key")
}

// cipher returns the cipher of alias, with a new key if it has none and create
// is set.
func (k *keyStore) cipher(alias string, create bool) (cipher.AEAD, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	key, err := os.ReadFile(k.path(alias))
	if errors.Is(err, os.ErrNotExist) && create {
		key = make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return nil, err
		}
		if err = os.MkdirAll(k.dir, 0o700); err != nil {
			return nil, err
		}
		tmp := k.path(alias) + ".new"
		if err = os.WriteFile(tmp, key, 0o600); err == nil {
			err = os.Rename(tmp, k.path(alias))
		}
	}
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (k *keyStore) encrypt(alias string, data []byte) ([]byte, error) {
	c, err := k.cipher(alias, true)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, c.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return c.Seal(nonce, nonce, data, nil), nil
}

func (k *keyStore) decrypt(alias string, data []byte) ([]byte, error) {
	c, err := k.cipher(alias, false)
	if err != nil {
		return nil, err
	}
	if len(data) < c.NonceSize() {
		return nil, errors.New("the data is too short")
	}
	return c.Open(nil, data[:c.NonceSize()], data[c.NonceSize():], nil)
}

func (k *keyStore) revoke(alias string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return os.Remove(k.path(alias)) == nil
}

// seedKeyStore answers class, a game's wrapper around Android's key store.
func seedKeyStore(dir, class string) {
	k := &keyStore{dir: filepath.Join(dir, "keystore")}
	hostabi.SetFakeMethodResult(class, "isKeyStoreAvailable", 1)
	use := func(method string, f func(string, []byte) ([]byte, error)) {
		hostabi.SetFakeMethodCallFunc(class, method, func(_ uintptr, _ string, a [3]uintptr) uintptr {
			alias, _ := hostabi.JavaStringValue(a[0])
			out, err := f(alias, hostabi.ByteArrayBytes(a[1]))
			if err != nil {
				os.Stderr.WriteString("unityrt: key store: " + method + ": " + err.Error() + "\n")
				return 0
			}
			return hostabi.NewByteArray(out)
		})
	}
	use("encrypt", k.encrypt)
	use("decrypt", k.decrypt)
	hostabi.SetFakeMethodCallFunc(class, "revokeKey", func(_ uintptr, _ string, a [3]uintptr) uintptr {
		if alias, _ := hostabi.JavaStringValue(a[0]); k.revoke(alias) {
			return 1
		}
		return 0
	})
}
