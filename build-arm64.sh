#!/bin/sh
# Builds rbxrt-arm64: rbxrt with the ARM64 mode (`rbxrt-arm64 arm64 <instance>`).
#
# 1. builds the emulator library in ../arm64emu (libarm64emu.a)
# 2. writes its checksum into internal/arm64emu/libstamp.go: Go's build cache
#    does not look at C libraries named in #cgo LDFLAGS, so without this a
#    changed emulator would not be linked in
# 3. builds rbxrt with the arm64emu build tag
#
# Light on purpose (small machine): 2 jobs, low priority.
set -e
cd "$(dirname "$0")"
EMU=../arm64emu
nice make -C "$EMU" -j2 libarm64emu.a
sum=$(sha256sum "$EMU/libarm64emu.a" | cut -c1-16)
cat > internal/arm64emu/libstamp.go <<GO
//go:build arm64emu

package arm64emu

// Written by build-arm64.sh: the checksum of libarm64emu.a. Go relinks a
// program only when a package's compiled output changes, so the checksum is
// used (LibStamp is printed by rbxrt arm64): a changed emulator changes this
// package and gets linked in.
var LibStamp = "$sum"
GO
nice go build -p 2 -tags arm64emu -o rbxrt-arm64 ./cmd/rbxrt
echo "built rbxrt-arm64 (emulator $sum)"
