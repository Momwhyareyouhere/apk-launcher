#!/bin/sh
# Builds the programs of a release (the AppImage and the Flatpak use it):
# apk-launcher, rbxrt, unityrt, rbxrt-arm64 and unityrt-arm64 (with arm64emu)
# and dexvm (with framework.dex), into $PROGRAMS (default dist/programs).
#
# - arm64emu and dexvm are built from their last commit (git archive of
#   ../arm64emu and ../dexvm, or $ARM64EMU and $DEXVM): what is released is
#   what is on GitHub, and their own folders are left alone
# - every C file gets packaging/compat/glibc-compat.h: the programs need no
#   glibc newer than 2.34, so they run on older Linux systems and in the
#   Flatpak runtime; the end of this script checks that
# - no build paths in the programs (-trimpath, strip)
#
# Needs Go, make, a C compiler, SDL2/cairo and WebKitGTK 4.1 headers, javac and
# the Android SDK's d8 (for dexvm's framework). Light on purpose: 2 jobs, low priority.
set -e
cd "$(dirname "$0")/.."
ROOT=$PWD
EMU_SRC=$(cd "${ARM64EMU:-../arm64emu}" && pwd)
DEXVM_SRC=$(cd "${DEXVM:-../dexvm}" && pwd)
DIST=${DIST:-$ROOT/dist}
OUT=${PROGRAMS:-$DIST/programs}
SRC=$DIST/src
export CC="cc -include $ROOT/packaging/compat/glibc-compat.h"
VERSION="$(git describe --always --dirty)-$(git -C "$EMU_SRC" rev-parse --short HEAD)-$(git -C "$DEXVM_SRC" rev-parse --short HEAD)"

rm -rf "$OUT" "$SRC"
mkdir -p "$OUT" "$SRC/arm64emu" "$SRC/dexvm"
git -C "$EMU_SRC" archive HEAD | tar -x -C "$SRC/arm64emu"
git -C "$DEXVM_SRC" archive HEAD | tar -x -C "$SRC/dexvm"

echo "== the launcher and its runners"
for p in apk-launcher rbxrt unityrt; do
	nice go build -p 2 -trimpath -ldflags "-s -w" -o "$OUT/$p" "./cmd/$p"
done
echo "== rbxrt-web (web pages inside Roblox)"
$CC -O2 -Wall -o "$OUT/rbxrt-web" webview/rbxrt-web.c $(pkg-config --cflags --libs webkit2gtk-4.1)
strip "$OUT/rbxrt-web"
echo "== rbxrt-arm64 (with arm64emu)"
ARM64EMU="$SRC/arm64emu" OUT="$OUT/rbxrt-arm64" ./build-arm64.sh
strip "$OUT/rbxrt-arm64"
echo "== unityrt-arm64 (with arm64emu)"
ARM64EMU="$SRC/arm64emu" CMD=unityrt OUT="$OUT/unityrt-arm64" ./build-arm64.sh
strip "$OUT/unityrt-arm64"
echo "== dexvm"
nice make -C "$SRC/dexvm" -j2 ARM64EMU="$SRC/arm64emu" CC="$CC" dexvm framework.dex
cp "$SRC/dexvm/dexvm" "$SRC/dexvm/framework.dex" "$OUT/"
strip "$OUT/dexvm"
git -C "$EMU_SRC" rev-parse --short HEAD > "$OUT/ARM64EMU_VERSION"
git -C "$DEXVM_SRC" log -1 --format='%ct %h' > "$OUT/DEXVM_VERSION"   # the launcher runs the newest dexvm it has
echo "$VERSION-$(date +%s)" > "$OUT/VERSION"

echo "== checking"
bad=0
for f in apk-launcher rbxrt rbxrt-web unityrt rbxrt-arm64 unityrt-arm64 dexvm; do
	need=$(objdump -T "$OUT/$f" | grep -o 'GLIBC_2\.[0-9]*' | sort -t. -k2 -n | tail -1)
	echo "$f needs $need"
	case "$need" in GLIBC_2.3[5-9] | GLIBC_2.[4-9]*) bad=1 ;; esac
	if strings -a "$OUT/$f" | grep -q "/home/"; then
		echo "$f contains a /home/ path"
		bad=1
	fi
done
[ "$bad" = 0 ] || { echo "the programs are not ready for a release"; exit 1; }
echo "programs in $OUT"
