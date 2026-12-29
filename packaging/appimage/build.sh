#!/bin/sh
# Builds apk-launcher as an AppImage: one file with the launcher and all its
# runners (rbxrt with rbxrt-web, unityrt, rbxrt-arm64, unityrt-arm64, dexvm).
#
#   packaging/appimage/build.sh          -> dist/APK_Launcher-x86_64.AppImage
#
# The programs come from packaging/build.sh (see there for what it needs);
# appimagetool packs them. Without appimagetool it stops after preparing
# dist/AppDir.
#
# The AppImage uses the PC's own graphics and sound libraries (OpenGL,
# X11/Wayland, SDL2, cairo, PulseAudio), which every Linux desktop has, and
# WebKitGTK 4.1 for rbxrt-web only, the window for Roblox's web pages.
# Light on purpose (small machine): 2 jobs, low priority.
set -e
cd "$(dirname "$0")/../.."
ROOT=$PWD
export DIST=${DIST:-$ROOT/dist}
APPDIR=$DIST/AppDir
BIN=$APPDIR/usr/bin

rm -rf "$APPDIR"
mkdir -p "$BIN" "$APPDIR/usr/share/applications" "$APPDIR/usr/share/icons/hicolor/256x256/apps"

"$ROOT/packaging/build.sh"
cp "$DIST/programs/"* "$BIN/"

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
Categories=Game;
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
