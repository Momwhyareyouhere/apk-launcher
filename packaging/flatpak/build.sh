#!/bin/sh
# Builds apk-launcher as a Flatpak bundle: dist/APK_Launcher.flatpak
#
#   packaging/flatpak/build.sh
#   flatpak install --user dist/APK_Launcher.flatpak
#
# It packs the programs of packaging/build.sh (built on the PC, for glibc
# 2.34 and newer) on the GNOME runtime, which has every library they use
# (OpenGL, X11/Wayland, SDL2, cairo, PulseAudio); nothing is compiled inside
# Flatpak, so only that runtime has to be installed (RUNTIME and BRANCH
# choose another). Installing the bundle fetches the runtime from Flathub
# when it is missing.
#
# The sandbox may use the network, the screen, sound and the GPU, read
# ~/Downloads (to add APKs) and use ~/.local/share/apk-launcher, so it has
# the same apps as the AppImage.
set -e
cd "$(dirname "$0")/../.."
ROOT=$PWD
export DIST=${DIST:-$ROOT/dist}
ID=io.github.momwhyareyouhere.apklauncher
RUNTIME=${RUNTIME:-org.gnome.Platform}
BRANCH=${BRANCH:-50}
B=$DIST/flatpak/build
REPO=$DIST/flatpak/repo

[ -n "$SKIP_PROGRAMS" ] || "$ROOT/packaging/build.sh"

echo "== the Flatpak"
rm -rf "$B"
# the runtime is the "SDK" too: nothing is built inside the sandbox
flatpak build-init "$B" "$ID" "$RUNTIME" "$RUNTIME" "$BRANCH"
F=$B/files
mkdir -p "$F/bin" "$F/share/applications" "$F/share/icons/hicolor/256x256/apps" "$F/share/metainfo"
cp "$DIST/programs/"* "$F/bin/"
cp cmd/apk-launcher/icon.png "$F/share/icons/hicolor/256x256/apps/$ID.png"
cat > "$F/share/applications/$ID.desktop" <<DESKTOP
[Desktop Entry]
Type=Application
Name=APK Launcher
Comment=Run Android apps and games on Linux
Exec=apk-launcher
Icon=$ID
Categories=Game;
Terminal=false
DESKTOP
cat > "$F/share/metainfo/$ID.metainfo.xml" <<XML
<?xml version="1.0" encoding="UTF-8"?>
<component type="desktop-application">
  <id>$ID</id>
  <name>APK Launcher</name>
  <summary>Run Android apps and games on Linux</summary>
  <metadata_license>CC0-1.0</metadata_license>
  <project_license>GPL-3.0-or-later</project_license>
  <description>
    <p>Runs Android apps and games on Linux without Android: Unity games,
    Roblox, and simple Java apps, each with its own data. ARM64 code runs
    in a built-in emulator.</p>
  </description>
  <launchable type="desktop-id">$ID.desktop</launchable>
  <url type="homepage">https://github.com/Momwhyareyouhere/apk-launcher</url>
  <content_rating type="oars-1.1"/>
</component>
XML
flatpak build-finish "$B" --command=apk-launcher \
	--share=network --share=ipc \
	--socket=x11 --socket=wayland --socket=pulseaudio --device=dri --device=input \
	--filesystem=xdg-download:ro --filesystem=~/.local/share/apk-launcher:create

echo "== packing"
rm -rf "$REPO"
flatpak build-export "$REPO" "$B" stable
flatpak build-bundle "$REPO" "$DIST/APK_Launcher.flatpak" "$ID" stable \
	--runtime-repo=https://dl.flathub.org/repo/flathub.flatpakrepo
ls -la "$DIST/APK_Launcher.flatpak"
