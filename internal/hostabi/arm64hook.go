//go:build arm64emu

package hostabi

import (
	"encoding/binary"
	"fmt"
	"os"
	"syscall"
	"unsafe"

	"apk-launcher/internal/arm64emu"
)

const arm64HookBase = 1 << 40

var arm64Hooks []func(x *[31]uint64, sp uintptr)

// Arm64Hook has f called whenever the emulated code enters the function at fn
// (for diagnostics), with its registers. f must not call emulated code. The
// first four instructions move to a piece of code of their own, which jumps
// back; so this must not happen while they run, and does not work when one of
// the four is a branch or reads relative to its own address (except adrp).
func Arm64Hook(fn uintptr, f func(x *[31]uint64, sp uintptr)) error {
	old := unsafe.Slice((*uint32)(unsafe.Pointer(fn)), 4)
	arm64Hooks = append(arm64Hooks, f)
	id := arm64HookBase + len(arm64Hooks) - 1
	code := []uint32{0xaa1e03f1} // mov x17, x30
	type literal struct {
		at    int
		reg   uint32
		value uint64
	}
	var lits []literal
	load := func(reg uint32, value uint64) {
		lits = append(lits, literal{len(code), reg, value})
		code = append(code, 0)
	}
	load(16, uint64(arm64Stub(id, fmt.Sprintf("hook %d", id-arm64HookBase))))
	code = append(code, 0xd63f0200, 0xaa1103fe) // blr x16; mov x30, x17
	for i, in := range old {
		switch {
		case in&0xfffff01f == 0xd503201f: // a hint, such as paciasp
			code = append(code, in)
		case in&0x9f000000 == 0x90000000: // adrp
			imm := int64(int32(in<<8)>>13)<<2 | int64(in>>29&3)
			load(in&31, uint64(int64(fn+uintptr(4*i))&^0xfff+imm<<12))
		case in&0x1c000000 == 0x14000000, in&0x3b000000 == 0x18000000, in&0x9f000000 == 0x10000000:
			return fmt.Errorf("instruction %d of the function (%08x) cannot be moved", i, in)
		default:
			code = append(code, in)
		}
	}
	load(16, uint64(fn+16))
	code = append(code, 0xd61f0200) // br x16
	if len(code)%2 != 0 {
		code = append(code, 0xd503201f) // nop
	}
	b := make([]byte, 0, 256)
	for _, l := range lits {
		code[l.at] = 0x58000000 | uint32(len(code)-l.at)<<5 | l.reg // ldr x, literal
		code = append(code, uint32(l.value), uint32(l.value>>32))
	}
	for _, in := range code {
		b = binary.LittleEndian.AppendUint32(b, in)
	}
	page := os.Getpagesize()
	mem, err := syscall.Mmap(-1, 0, page, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_PRIVATE|syscall.MAP_ANON)
	if err != nil {
		return err
	}
	copy(mem, b)
	start := fn &^ uintptr(page-1)
	if _, _, e := syscall.Syscall(syscall.SYS_MPROTECT, start, (fn+16-start+uintptr(page)-1)&^uintptr(page-1), 7); e != 0 {
		return e
	}
	to := uint64(uintptr(unsafe.Pointer(&mem[0])))
	old[0], old[1], old[2], old[3] = 0x58000050, 0xd61f0200, uint32(to), uint32(to>>32) // ldr x16, +8; br x16
	arm64emu.JITFlush()
	return nil
}
