package sha2

import (
	"bytes"
	"crypto/sha256"
	"math/rand"
	"testing"
)

func TestSameAsGo(t *testing.T) {
	if !hasSHA {
		t.Skip("no SHA instructions")
	}
	r := rand.New(rand.NewSource(1))
	data := make([]byte, 1<<20+77)
	r.Read(data)
	check := func(p []byte, pieces bool) {
		d := new(digest)
		d.Reset()
		for q := p; len(q) > 0; {
			n := len(q)
			if pieces {
				n = 1 + r.Intn(min(len(q), 200))
			}
			d.Write(q[:n])
			q = q[n:]
			if pieces && r.Intn(8) == 0 {
				d.Sum(nil) // must not disturb what follows
			}
		}
		if want := sha256.Sum256(p); !bytes.Equal(d.Sum(nil), want[:]) {
			t.Fatalf("%d bytes (pieces: %v): %x, want %x", len(p), pieces, d.Sum(nil), want)
		}
	}
	for n := 0; n <= 300; n++ {
		check(data[n:2*n], false)
		check(data[n:2*n], true)
	}
	for i := 0; i < 200; i++ {
		a := r.Intn(len(data))
		check(data[a:a+r.Intn(len(data)-a)], i%2 == 0)
	}
	check(data, false)
}

func benchmark(b *testing.B, h interface{ Write([]byte) (int, error) }) {
	p := make([]byte, 1<<20)
	b.SetBytes(1 << 20)
	for i := 0; i < b.N; i++ {
		h.Write(p)
	}
}
func BenchmarkGo(b *testing.B)   { benchmark(b, sha256.New()) }
func BenchmarkHere(b *testing.B) { benchmark(b, New256()) }
