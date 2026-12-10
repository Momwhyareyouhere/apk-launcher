#!/bin/sh
# Builds rbxrt-arm64: rbxrt with the ARM64 mode (`rbxrt-arm64 arm64 <instance>`).
#
# 1. builds the emulator library (libarm64emu.a) in $ARM64EMU, by default
#    ../arm64emu (apk-launcher passes its own copy)
# 2. writes its checksum into internal/arm64emu/libstamp.go: Go's build cache
#    does not look at C libraries named in the link flags, so without this a
#    changed emulator would not be linked in
# 3. builds rbxrt with the arm64emu build tag, as $OUT (default rbxrt-arm64)
#
# Light on purpose (small machine): 2 jobs, low priority.
set -e
cd "$(dirname "$0")"
EMU=$(cd "${ARM64EMU:-../arm64emu}" && pwd)
OUT=${OUT:-rbxrt-arm64}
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
CGO_CFLAGS="${CGO_CFLAGS:--O2 -g} -I$EMU" CGO_LDFLAGS="${CGO_LDFLAGS:--O2 -g} $EMU/libarm64emu.a" \
	nice go build -p 2 -trimpath -tags arm64emu -o "$OUT" ./cmd/rbxrt
echo "built $OUT (emulator $sum)"
