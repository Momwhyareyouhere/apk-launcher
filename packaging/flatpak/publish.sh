#!/bin/sh
# Publishes the Flatpak built by packaging/flatpak/build.sh to a Flatpak
# repository on GitHub Pages, so people can add it once and get updates:
#
#   flatpak remote-add --user apk-launcher \
#       https://momwhyareyouhere.github.io/apk-launcher-flatpak/apk-launcher.flatpakrepo
#   flatpak install --user apk-launcher io.github.momwhyareyouhere.apklauncher
#
# $SITE is a clone of the Pages repository (default ../apk-launcher-flatpak).
# The repository is signed with the GPG key "APK Launcher Flatpak repository"
# ($GPG_KEY to use another), which only the publisher's PC has; Flatpak
# checks every download against its public half, which the .flatpakrepo
# file carries. The new version is committed and pushed.
# Keep a copy of the secret key somewhere else too: without it nobody who has
# the repository gets updates. (The first key was lost with its PC; this one is
# from 2026-12-16, and the page says how to switch to it.)
set -e
cd "$(dirname "$0")/../.."
ROOT=$PWD
DIST=${DIST:-$ROOT/dist}
SITE=$(cd "${SITE:-../apk-launcher-flatpak}" && pwd)
ID=io.github.momwhyareyouhere.apklauncher
URL=${URL:-https://momwhyareyouhere.github.io/apk-launcher-flatpak}
KEY=${GPG_KEY:-$(gpg --list-keys --with-colons "APK Launcher Flatpak repository" | awk -F: '/^fpr/ {print $10; exit}')}
[ -n "$KEY" ] || { echo "no signing key: see the top of this script"; exit 1; }
[ -d "$DIST/flatpak/build" ] || { echo "build it first: packaging/flatpak/build.sh"; exit 1; }

echo "== adding the new version to the repository"
[ -d "$SITE/repo" ] || ostree init --mode=archive-z2 --repo="$SITE/repo"
# git does not keep empty folders: a fresh clone lacks some that ostree needs
mkdir -p "$SITE/repo/refs/heads" "$SITE/repo/refs/mirrors" "$SITE/repo/refs/remotes" "$SITE/repo/tmp" "$SITE/repo/extensions" "$SITE/repo/state"
flatpak build-export --gpg-sign="$KEY" "$SITE/repo" "$DIST/flatpak/build" stable
flatpak build-update-repo --gpg-sign="$KEY" --generate-static-deltas --prune --prune-depth=2 \
	--title="APK Launcher" --default-branch=stable "$SITE/repo"

echo "== the files to add it"
GPGKEY=$(gpg --export "$KEY" | base64 -w0)
cat > "$SITE/apk-launcher.flatpakrepo" <<REPO
[Flatpak Repo]
Title=APK Launcher
Url=$URL/repo/
Homepage=https://github.com/Momwhyareyouhere/apk-launcher
Comment=Run Android apps and games on Linux
GPGKey=$GPGKEY
REPO
cat > "$SITE/apk-launcher.flatpakref" <<REF
[Flatpak Ref]
Title=APK Launcher
Name=$ID
Branch=stable
Url=$URL/repo/
SuggestRemoteName=apk-launcher
Homepage=https://github.com/Momwhyareyouhere/apk-launcher
GPGKey=$GPGKEY
RuntimeRepo=https://dl.flathub.org/repo/flathub.flatpakrepo
IsRuntime=false
REF
touch "$SITE/.nojekyll"
cat > "$SITE/index.html" <<HTML
<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><title>APK Launcher Flatpak repository</title>
<meta name="viewport" content="width=device-width, initial-scale=1"></head>
<body style="font-family: sans-serif; max-width: 46em; margin: 2em auto; padding: 0 1em; line-height: 1.5">
<h1>APK Launcher</h1>
<p>Run Android apps and games on Linux. This is its Flatpak repository; the source is at
<a href="https://github.com/Momwhyareyouhere/apk-launcher">github.com/Momwhyareyouhere/apk-launcher</a>.</p>
<h2>Install</h2>
<pre>flatpak remote-add --user apk-launcher $URL/apk-launcher.flatpakrepo
flatpak install --user apk-launcher $ID</pre>
<p>Or in one step: <code>flatpak install --user $URL/apk-launcher.flatpakref</code></p>
<p>Updates come with <code>flatpak update</code>.</p>
<h2>Installed before 16 December 2026?</h2>
<p>The repository has a new signing key since version 0.1.4. Run this once, or you get no more
updates (<code>flatpak update</code> only says there is nothing to do). Your apps and saves stay.</p>
<pre>flatpak remote-delete --user --force apk-launcher
flatpak remote-add --user apk-launcher $URL/apk-launcher.flatpakrepo
flatpak update --user</pre>
</body></html>
HTML

echo "== publishing"
cd "$SITE"
git add -A
git commit -q -m "APK Launcher $(cat "$DIST/programs/VERSION" 2>/dev/null || date +%F)"
git push -q -u origin HEAD
echo "published: $URL/apk-launcher.flatpakrepo"
