#!/bin/sh
# Builds rbxrt-arm64: rbxrt with the ARM64 mode (`rbxrt-arm64 arm64 <instance>`),
# or with CMD=unityrt unityrt-arm64 (Unity games with only ARM libraries).
#
# 1. builds the emulator library (libarm64emu.a) in $ARM64EMU, by default
#    ../arm64emu (apk-launcher passes its own copy)
# 2. passes its checksum to the program (-ldflags -X): Go's build cache does
#    not look at C libraries named in the link flags, so without this a
#    changed emulator would not be linked in
# 3. builds $CMD (default rbxrt) with the arm64emu build tag, as $OUT
#    (default $CMD-arm64)
#
# Light on purpose (small machine): 2 jobs, low priority.
set -e
cd "$(dirname "$0")"
EMU=$(cd "${ARM64EMU:-../arm64emu}" && pwd)
CMD=${CMD:-rbxrt}
OUT=${OUT:-$CMD-arm64}
nice make -C "$EMU" -j2 CC="${CC:-cc}" libarm64emu.a
sum=$(sha256sum "$EMU/libarm64emu.a" | cut -c1-16)
CGO_CFLAGS="${CGO_CFLAGS:--O2 -g} -I$EMU" CGO_LDFLAGS="${CGO_LDFLAGS:--O2 -g} $EMU/libarm64emu.a" \
	nice go build -p 2 -trimpath -tags arm64emu -ldflags "-X apk-launcher/internal/arm64emu.LibStamp=$sum" -o "$OUT" "./cmd/$CMD"
echo "built $OUT (emulator $sum)"
