#!/bin/sh
# Publishes a release of arm64emu (../arm64emu) on GitHub with the programs
# that contain it, ready built, for apk-launcher's ARM64 Update to download
# (internal/launcher/arm64dl.go):
#
#   arm64emu-programs-x86_64.tar.gz         rbxrt-arm64, unityrt-arm64, dexvm, framework.dex, DEXVM_VERSION, INFO
#   arm64emu-programs-x86_64.tar.gz.sha256
#
# They are built by packaging/build.sh (arm64emu and dexvm at their last
# commit, portable: glibc 2.34). arm64emu's last commit must be on GitHub;
# the release is named after it (build-<commit>). Needs gh, logged in.
set -e
cd "$(dirname "$0")/.."
ROOT=$PWD
EMU=$(cd "${ARM64EMU:-../arm64emu}" && pwd)
REPO=Momwhyareyouhere/arm64emu
ASSET=arm64emu-programs-x86_64.tar.gz

git -C "$EMU" fetch -q origin
FULL=$(git -C "$EMU" rev-parse HEAD)
git -C "$EMU" merge-base --is-ancestor "$FULL" origin/HEAD ||
	{ echo "arm64emu's last commit is not on GitHub yet: push it first"; exit 1; }
SHORT=$(git -C "$EMU" rev-parse --short=7 HEAD)
TAG=build-$SHORT
# The programs also change with apk-launcher: the same emulator again gets a
# number (build-<commit>-2).
N=1
while gh release view "$TAG" -R "$REPO" >/dev/null 2>&1; do
	N=$((N + 1)); TAG=build-$SHORT-$N
done

if [ -z "$SKIP_PROGRAMS" ]; then
	packaging/build.sh
fi
P=$ROOT/dist/programs
[ "$(cat "$P/ARM64EMU_VERSION")" = "$SHORT" ] ||
	{ echo "dist/programs has arm64emu $(cat "$P/ARM64EMU_VERSION"), not $SHORT: build again"; exit 1; }

OUT=$ROOT/dist/arm64emu-release
rm -rf "$OUT" && mkdir -p "$OUT/files"
cp "$P/rbxrt-arm64" "$P/unityrt-arm64" "$P/dexvm" "$P/framework.dex" "$P/DEXVM_VERSION" "$OUT/files/"
git -C "$EMU" log -1 --format='%h%n%cs%n%s' --abbrev=7 > "$OUT/files/INFO"
for f in "$OUT"/files/*; do        # nothing of the build machine in them
	if strings -a "$f" | grep -q '/home/'; then echo "$f contains a /home/ path"; exit 1; fi
done
tar -C "$OUT/files" --owner=0 --group=0 --numeric-owner -czf "$OUT/$ASSET" rbxrt-arm64 unityrt-arm64 dexvm framework.dex DEXVM_VERSION INFO
(cd "$OUT" && sha256sum "$ASSET" > "$ASSET.sha256")
SUM=$(cut -d' ' -f1 "$OUT/$ASSET.sha256")

gh release create "$TAG" -R "$REPO" --latest --target "$FULL" --title "arm64emu $SHORT" \
	"$OUT/$ASSET" "$OUT/$ASSET.sha256" --notes "$(cat <<NOTES
$(git -C "$EMU" log -1 --format=%s)

The programs that contain arm64emu, ready built for x86-64 Linux (glibc 2.34 or newer): \`rbxrt-arm64\` (Roblox's ARM64 mode), \`unityrt-arm64\` (Unity games with only ARM libraries) and \`dexvm\` with its \`framework.dex\`. [APK Launcher](https://github.com/Momwhyareyouhere/apk-launcher) downloads them with **ARM64 → Update**, in the Flatpak and the AppImage alike.

SHA-256 of $ASSET: \`$SUM\`
NOTES
)"
echo "published: https://github.com/$REPO/releases/tag/$TAG"
