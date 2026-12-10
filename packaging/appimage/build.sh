#!/bin/sh
# Builds apk-launcher as an AppImage: one file with the launcher and all its
# runners (rbxrt, unityrt, rbxrt-arm64, dexvm).
#
#   packaging/appimage/build.sh          -> dist/APK_Launcher-x86_64.AppImage
#
# Needs: Go, make, a C compiler, javac + d8 for dexvm's framework, the
# arm64emu and dexvm sources next to this repository (../arm64emu,
# ../dexvm; or ARM64EMU= and DEXVM=), and appimagetool to pack it. Without
# appimagetool it stops after preparing dist/AppDir.
#
# The AppImage uses the PC's own graphics and sound libraries (OpenGL,
# X11/Wayland, SDL2, cairo, PulseAudio), which every Linux desktop has.
# Light on purpose (small machine): 2 jobs, low priority.
set -e
cd "$(dirname "$0")/../.."
ROOT=$PWD
EMU=$(cd "${ARM64EMU:-../arm64emu}" && pwd)
DEXVM=$(cd "${DEXVM:-../dexvm}" && pwd)
DIST=${DIST:-$ROOT/dist}
APPDIR=$DIST/AppDir
BIN=$APPDIR/usr/bin

rm -rf "$APPDIR"
mkdir -p "$BIN" "$APPDIR/usr/share/applications" "$APPDIR/usr/share/icons/hicolor/256x256/apps"

echo "== the launcher and its runners"
for p in apk-launcher rbxrt unityrt; do
	nice go build -p 2 -trimpath -o "$BIN/$p" "./cmd/$p"
done
echo "== rbxrt-arm64 (with arm64emu)"
ARM64EMU="$EMU" OUT="$BIN/rbxrt-arm64" ./build-arm64.sh
git -C "$EMU" rev-parse --short HEAD > "$BIN/ARM64EMU_VERSION"
echo "== dexvm"
nice make -C "$DEXVM" -j2 ARM64EMU="$EMU" dexvm framework.dex
cp "$DEXVM/dexvm" "$DEXVM/framework.dex" "$BIN/"
# the version: the programs are copied out of the AppImage once per version
echo "$(git describe --always --dirty)-$(cat "$BIN/ARM64EMU_VERSION")-$(git -C "$DEXVM" rev-parse --short HEAD)-$(date +%s)" > "$BIN/VERSION"
strip "$BIN/dexvm" 2>/dev/null || true

echo "== desktop entry and icon"
cp cmd/apk-launcher/icon.png "$APPDIR/apk-launcher.png"
cp cmd/apk-launcher/icon.png "$APPDIR/usr/share/icons/hicolor/256x256/apps/apk-launcher.png"
ln -s apk-launcher.png "$APPDIR/.DirIcon"
cat > "$APPDIR/apk-launcher.desktop" <<DESKTOP
[Desktop Entry]
Type=Application
Name=APK Launcher
Comment=Run Android apps and games on Linux
Exec=apk-launcher
Icon=apk-launcher
Categories=Game;Utility;
Terminal=false
DESKTOP
cp "$APPDIR/apk-launcher.desktop" "$APPDIR/usr/share/applications/"
cat > "$APPDIR/AppRun" <<'APPRUN'
#!/bin/sh
HERE="$(dirname "$(readlink -f "$0")")"
exec "$HERE/usr/bin/apk-launcher" "$@"
APPRUN
chmod +x "$APPDIR/AppRun"

TOOL=${APPIMAGETOOL:-$(command -v appimagetool || true)}
if [ -z "$TOOL" ]; then
	echo "dist/AppDir is ready; install appimagetool (or set APPIMAGETOOL=) to pack it"
	exit 0
fi
echo "== packing"
ARCH=x86_64 nice "$TOOL" --no-appstream "$APPDIR" "$DIST/APK_Launcher-x86_64.AppImage"
ls -la "$DIST/APK_Launcher-x86_64.AppImage"
