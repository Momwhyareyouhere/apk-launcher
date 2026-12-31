//go:build arm64emu

package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode/utf16"
	"unsafe"

	"apk-launcher/internal/hostabi"
)

// UNITYRT_TRACE_CALLS="throw,0x201b74:1" (il2cpp games in the ARM64 mode)
// prints every exception thrown, also those a game keeps to itself, and every
// call of the functions at these offsets from il2cpp_init, as the inspector
// prints them; with ":n" the text in argument n. After each come the places
// it was called from, found on the stack: some of them can be old.
func init() { traceCalls = traceArm64Calls }

func traceArm64Calls() bool {
	spec := os.Getenv("UNITYRT_TRACE_CALLS")
	base := hostabi.Arm64Symbol("il2cpp_init")
	if spec == "" || base == 0 {
		return spec == ""
	}
	callers := func(lr uint64, sp uintptr) string {
		b := make([]byte, 8*256)
		s := []string{}
		add := func(v uint64) {
			if d := int64(v) - int64(base); d > 0 && d < 0x4000000 && len(s) < 14 {
				s = append(s, fmt.Sprintf("+%#x", d))
			}
		}
		add(lr)
		if readSelf(sp, b) {
			for i := 0; i < len(b); i += 8 {
				add(*(*uint64)(unsafe.Pointer(&b[i])))
			}
		}
		return strings.Join(s, " ")
	}
	for _, f := range strings.Split(spec, ",") {
		at, arg, hasArg := strings.Cut(f, ":")
		n, _ := strconv.Atoi(arg)
		fn := uintptr(0)
		if at == "throw" {
			fn = hostabi.Arm64Symbol("__cxa_throw")
		} else if off, err := strconv.ParseInt(at, 0, 64); err == nil {
			fn = base + uintptr(off)
		}
		err := fmt.Errorf("no such function")
		if fn != 0 {
			err = hostabi.Arm64Hook(fn, func(x *[31]uint64, sp uintptr) {
				what := ""
				if at == "throw" {
					ex := peek(uintptr(x[0]))
					class := peek(ex)
					what = peekText(peek(class+24)) + "." + peekText(peek(class+16)) + ": " + csText(peek(ex+24))
				} else if hasArg && n < 8 {
					what = strconv.Quote(csText(uintptr(x[n])))
				} else {
					what = fmt.Sprintf("%#x %#x %#x", x[0], x[1], x[2])
				}
				fmt.Fprintf(os.Stderr, "unityrt: call %s: %s  from %s\n", at, what, callers(x[30], sp))
			})
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "unityrt: UNITYRT_TRACE_CALLS: %s: %v\n", at, err)
		}
	}
	return true
}

// peek reads a pointer, 0 where there is no memory.
func peek(p uintptr) uintptr {
	b := make([]byte, 8)
	if p == 0 || !readSelf(p, b) {
		return 0
	}
	return *(*uintptr)(unsafe.Pointer(&b[0]))
}

func peekText(p uintptr) string {
	b := make([]byte, 64)
	if p == 0 || !readSelf(p, b) {
		return "?"
	}
	s, _, _ := strings.Cut(string(b), "\x00")
	return s
}

// csText is a C# string's text: its length is at 16, the UTF-16 text at 20.
func csText(p uintptr) string {
	n := min(uint32(peek(p+16)), 500)
	b := make([]byte, 2*n+2)
	if p == 0 || !readSelf(p+20, b) {
		return "(no text)"
	}
	return string(utf16.Decode(unsafe.Slice((*uint16)(unsafe.Pointer(&b[0])), n)))
}
