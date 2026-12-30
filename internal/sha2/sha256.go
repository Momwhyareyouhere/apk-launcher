// Package sha2 is SHA-256 that is also fast on processors with SHA
// instructions but without AVX (Intel's small cores: Pentium Silver, Celeron N).
// Go's crypto/sha256 uses the SHA instructions only together with AVX and is
// about ten times slower there, which took seconds of every Roblox start: its
// APK's signature covers 240 MB.
package sha2

import (
	"crypto/sha256"
	"encoding/binary"
	"hash"
)

//go:noescape
func blocks(h *[8]uint32, p *byte, n int)

func cpuid(leaf, sub uint32) (a, b, c, d uint32)

var hasSHA, hasAVX = detect()

func detect() (sha, avx bool) {
	max, _, _, _ := cpuid(0, 0)
	if max < 7 {
		return false, false
	}
	_, _, c1, _ := cpuid(1, 0)
	_, b7, _, _ := cpuid(7, 0)
	ssse3, sse41 := c1>>9&1 == 1, c1>>19&1 == 1
	return b7>>29&1 == 1 && ssse3 && sse41, c1>>28&1 == 1
}

// New256 is sha256.New, by whichever way is fast on this processor.
func New256() hash.Hash {
	if hasSHA && !hasAVX {
		d := new(digest)
		d.Reset()
		return d
	}
	return sha256.New()
}

type digest struct {
	h   [8]uint32
	buf [64]byte
	n   int    // bytes in buf
	len uint64 // bytes in all
}

func (d *digest) Size() int      { return 32 }
func (d *digest) BlockSize() int { return 64 }
func (d *digest) Reset() {
	*d = digest{h: [8]uint32{0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a, 0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19}}
}

func (d *digest) Write(p []byte) (int, error) {
	total := len(p)
	d.len += uint64(total)
	if d.n > 0 {
		k := copy(d.buf[d.n:], p)
		d.n += k
		p = p[k:]
		if d.n < 64 {
			return total, nil
		}
		blocks(&d.h, &d.buf[0], 1)
		d.n = 0
	}
	if n := len(p) / 64; n > 0 {
		blocks(&d.h, &p[0], n)
		p = p[n*64:]
	}
	d.n = copy(d.buf[:], p)
	return total, nil
}

// Sum appends the hash; d can go on being written to.
func (d *digest) Sum(in []byte) []byte {
	c := *d
	var pad [72]byte
	pad[0] = 0x80
	n := 64 - (c.n+9)%64 // zeros up to the length, which ends a block
	if n == 64 {
		n = 0
	}
	binary.BigEndian.PutUint64(pad[1+n:], c.len*8)
	c.Write(pad[:9+n])
	for _, w := range c.h {
		in = binary.BigEndian.AppendUint32(in, w)
	}
	return in
}
