# apk-launcher

Run Android apps and games natively on Linux: no Wine, no Android emulator, no
virtual machine. Open source and written in Go.

apk-launcher loads an app's native libraries straight onto your PC's processor
and plays the Android and Java side itself, with just the parts each kind of app
needs. It has a runner for each kind of app:

| Runner | Runs | Status |
|---|---|---|
| `rbxrt` | the Android version of Roblox | the app, sign-in and games work |
| `unityrt` | Unity games (il2cpp, x86_64; arm64 in the emulator) | Vector: menu, tutorial and levels work, with sound; LAC (arm64 only): starts, its first screen works |

It does not run every APK. An app needs x86_64 native code (or arm64 code
through [arm64emu](https://github.com/Momwhyareyouhere/arm64emu), still too slow
for games), and every SDK an app bundles (ads, logins, stores) needs answers
from the runner. Apps that are only Java run in the sibling project
[dexvm](https://github.com/Momwhyareyouhere/dexvm).

## The launcher

`apk-launcher` keeps your apps as **instances** and starts each with the runner
that fits it: Roblox goes to `rbxrt`, Unity games to `unityrt`, everything else
to `dexvm`. An instance is one app with its own data, so you can have the same
app twice (a second account, say), and several instances can run at the same time.

```
go build -o apk-launcher ./cmd/apk-launcher
./apk-launcher add ~/Downloads/game.apkm        # an APK or an .apkm/.apks/.xapk bundle
./apk-launcher list
./apk-launcher run vector                       # --detach: in the background
./apk-launcher clone roblox roblox-alt          # a copy with its own data
./apk-launcher stop vector
./apk-launcher log vector                       # the output of its last run
./apk-launcher clear-data vector                # delete its saves and logins, keep the app
./apk-launcher import roblox.apk ~/rbxrt-instance   # add an app with an old runner folder's data
./apk-launcher update-info vector               # read the app's name and icon again
./apk-launcher arm64 update                     # set up / update the ARM64 emulator
./apk-launcher set-picture roblox balanced       # less sharp, less work for the graphics chip (or: default)
./apk-launcher set-arm64 roblox on              # run Roblox's ARM64 engine in the emulator
./apk-launcher                                  # no command: the launcher's window
```

The window (built with [Fyne](https://fyne.io)) shows a card per app, with the
app's own name and icon (read from its resources.arsc), and
Play/Stop, and a menu with Info, Show log, Open folder, Clone, Rename, Clear data
and Remove. Add apps with "Add app" or by dropping the file onto the window.
"Get Roblox" (or `apk-launcher get-roblox [--arm64] [name]`) downloads Roblox
into a new instance, checked against Roblox's own signature. You choose: the PC
version (x86_64, recommended: it runs directly on your processor) or the phone
version (ARM64, emulated: much slower). The download site has no PC engine for
versions after 2.748, so the PC version can be older than the phone one.
Games keep running when the window is closed. Open it again and it
shows them as running and can stop them, in the Flatpak too.

**ARM64 mode.** The launcher keeps its own copy of
[arm64emu](https://github.com/Momwhyareyouhere/arm64emu) in
`~/.local/share/apk-launcher/arm64/`. "Update" (the window's ARM64 button, or
`apk-launcher arm64 update`) downloads the newest
[arm64emu release](https://github.com/Momwhyareyouhere/arm64emu/releases):
`rbxrt-arm64`, `unityrt-arm64` and dexvm with the emulator in them, ready built and checked
against the release's SHA-256. It needs no compiler, so it works in the
Flatpak and the AppImage alike; the old copy is replaced only once the new one
is complete. An instance in the ARM64 mode (Roblox; an ARM64-only Roblox APK is
switched on by itself) runs its ARM64 engine in the emulator: it works, but
much more slowly. A Unity game with no x86_64 libraries runs in the ARM64 mode
by itself (`unityrt-arm64`). dexvm uses the emulator by itself for apps with
ARM64 libraries. `apk-launcher arm64 build` instead
clones arm64emu and builds it here (for working on it: needs this repository's
source, Go, git and a C compiler). `packaging/arm64emu-release.sh` publishes a
new arm64emu release with the programs. Each game window is titled after its
instance.

Instances live in `~/.local/share/apk-launcher/instances/<name>` (`app/` the
APK, `data/` the app's files, `logs/`). The APK is hard-linked when it is on
the same disk, so it takes no extra space. The launcher finds the runners next
to itself, in a `dexvm` folder beside its own folder, or on `$PATH`
(`APK_LAUNCHER_RBXRT`, `APK_LAUNCHER_UNITYRT` and `APK_LAUNCHER_DEXVM` override
that). The first build of the window compiles Fyne's graphics library and takes
a few minutes; later builds are quick.

### AppImage

`packaging/appimage/build.sh` builds `dist/APK_Launcher-x86_64.AppImage`: one
file with the launcher and all its runners (rbxrt, unityrt, rbxrt-arm64,
unityrt-arm64, dexvm). It needs the arm64emu and dexvm sources next to this repository and
[appimagetool](https://github.com/AppImage/appimagetool). On its first start
(and after an update of the AppImage) it copies its programs to
`~/.local/share/apk-launcher/runtime/`, so games keep running after the
launcher's window closes. It uses the PC's own OpenGL, X11/Wayland, SDL2,
cairo and PulseAudio.

### Flatpak

Install it from its repository (`flatpak update` then keeps it new):

```
flatpak remote-add --user apk-launcher https://momwhyareyouhere.github.io/apk-launcher-flatpak/apk-launcher.flatpakrepo
flatpak install --user apk-launcher io.github.momwhyareyouhere.apklauncher
```

`packaging/flatpak/build.sh` builds `dist/APK_Launcher.flatpak`, a bundle to
install with `flatpak install --user APK_Launcher.flatpak` (Flatpak fetches
the GNOME runtime it runs on from Flathub when it is missing). It packs the
same programs as the AppImage. Its sandbox may use the network, the screen,
sound and the GPU, read `~/Downloads` and use `~/.local/share/apk-launcher`,
so it shows the same apps as the AppImage. Its ARM64 Update downloads the
newest arm64emu release like the AppImage's (`arm64 build` does not work in
it: a Flatpak cannot build programs). `packaging/flatpak/publish.sh`
adds a new build to the repository (signed, on GitHub Pages).

Both packages come from `packaging/build.sh`, which builds every program so
that it needs no glibc newer than 2.34 (`packaging/compat/glibc-compat.h`):
they run on older Linux systems too, not only on the newest.

## Unity games (unityrt)

```
go build -o unityrt ./cmd/unityrt
./unityrt run ~/Downloads/game.apk          # an APK, or an .apkm/.apks bundle
```

A game with only ARM libraries needs `unityrt-arm64`: unityrt built with
arm64emu (`CMD=unityrt ./build-arm64.sh`, with `../arm64emu` next to this
repository). It runs the arm64-v8a libraries in the emulator, more slowly, and
otherwise the same way; `kill -USR1 <pid>` prints where every emulated thread
is.

The game's files are unpacked into `~/unityrt-instance/<package>`. The mouse is
your finger (drag to swipe), and Escape is the Back button. Unity games ask the
Java side for a lot; when one stops early, the log names the Java class or
method it was missing.

What a game saves with Unity's PlayerPrefs is in `shared_prefs/` in its folder.
For finding out why a game waits, unityrt has test switches:

| Variable | What it does |
|---|---|
| `UNITYRT_SHOT=100,600` | saves those frames as pictures, in `UNITYRT_SHOT_DIR` |
| `UNITYRT_TAP="900:640,360;1200:900,400>300,400"` | taps, or swipes, at those frames |
| `UNITYRT_NO_INPUT=1` | ignores the real mouse and keyboard |
| `UNITYRT_INSPECT="1500:Lobby"` | prints the C# classes matching `Lobby` and their live objects at frame 1500 (more in `cmd/unityrt/inspect.go`) |

## Roblox (rbxrt)

> **Warning:** Roblox does not allow third-party clients. Using rbxrt may break
> Roblox's Terms of Service and can get your account banned. Only use it with an
> account you are willing to lose.

### What works

- The Roblox app: home page, friends, menus, search
- Signing in with a password (with a 2-step verification code too) or Quick
  Sign-in, and staying signed in
- Typing in text boxes, with the text and a cursor shown as you type
- Mouse and keyboard, in your own keyboard layout
- Joining games, with the mouse locked in first person
- Game audio
- Wayland and X11
- Hardware-accelerated graphics

Not yet:

- The app can stop responding after you leave a game (restart rbxrt)
- Voice chat and camera

### Requirements

- Linux on x86_64 (64-bit Intel/AMD)
- A Wayland or X11 desktop
- Mesa graphics drivers (installed on most Linux systems)
- Go 1.27 or newer, to build
- About 500 MB of free disk space per instance
- For sound: PipeWire or PulseAudio

### Getting started

```sh
go build -o rbxrt ./cmd/rbxrt
cc -O2 -o rbxrt-web webview/rbxrt-web.c $(pkg-config --cflags --libs webkit2gtk-4.1)
./rbxrt doctor                 # checks graphics, display and network
./rbxrt run ~/rbxrt-instance   # downloads Roblox on first run, then starts it
```

The first `run` downloads the Roblox Android app (about 230 MB) and checks
that it really comes from Roblox. Close the window or press Ctrl-C to quit.

### Using your own APK

If you already have the Roblox APK, rbxrt can use it instead of downloading
one:

```sh
./rbxrt run ~/rbxrt-instance --apk ~/Downloads/roblox.apk
```

It has to be the official, unmodified APK with the x86_64 engine inside (the
universal APK, not an ARM-only one); rbxrt checks Roblox's signature and refuses
anything else. The file is copied into the instance, so later runs need no
`--apk`.

To see whether an APK is genuine before using it:

```sh
./rbxrt inspect ~/Downloads/roblox.apk
```

It shows who signed the file and gives a verdict: `GENUINE ROBLOX APK`,
`NOT A ROBLOX APK` (intact, but re-signed by someone else, as "modded" APKs
are) or `NOT A VALID SIGNED APK` (damaged or changed after signing). Several
files can be checked at once.

### ARM64 mode (experimental)

rbxrt can also run the engine for phones (`lib/arm64-v8a`) instead of the PC
one, through [arm64emu](https://github.com/Momwhyareyouhere/arm64emu), an ARM64
emulator written for this project. It needs arm64emu checked out next to rbxrt
(`../arm64emu`):

```sh
./build-arm64.sh                       # builds arm64emu and rbxrt-arm64
RBXRT_BOOT_WATCHDOG=240 RBXRT_LAUNCH_HOLD_SECS=400 \
  ./rbxrt-arm64 arm64 ~/rbxrt-instance [--apk ~/Downloads/roblox.apk]
```

It boots and draws frames, but it is far too slow to play (well under one
frame per second), and the window appears only after a minute or two. `--apk`
works as in `run`, except that it needs the arm64-v8a engine, so ARM-only APKs
are fine here.

To update Roblox later:

```sh
./rbxrt run ~/rbxrt-instance --update
```

### Signing in

With your password:

1. Click **Sign In** and type your username and password.
2. If Roblox wants a security check or a 2-step verification code, a second
   window opens with Roblox's own page. Finish it there; the window closes by
   itself.

With another device: click **Sign In**, then **Quick Sign-in**, and enter the
code shown (or scan the QR code) in the Roblox app on your phone or on
roblox.com.

You stay signed in the next time you start rbxrt.

The second window is the program `rbxrt-web`, which needs WebKitGTK 4.1
(`webkit2gtk-4.1` on Arch, `libwebkit2gtk-4.1-0` on Debian and Ubuntu). The
Flatpak already has it.

Your login is saved in `~/rbxrt-instance/data/session.json`. That file is
private to your user, but anyone who gets it can use your account: don't share
it or upload it. Signing out in Roblox, or deleting the file, removes it.

### Fullscreen

F11 or Alt+Enter switches fullscreen on and off; the window can also be maximized
or resized. Roblox then draws at the new size, which on a slow graphics chip
costs frames: the picture setting *Balanced* helps. With OpenGL ES (ARM64 apps)
the picture is stretched instead. This needs a Wayland desktop.

### Settings

Settings are environment variables, for example
`RBXRT_WINDOW_WIDTH=1600 ./rbxrt run ~/rbxrt-instance`.

| Variable | What it does |
| --- | --- |
| `RBXRT_WINDOW_WIDTH`, `RBXRT_WINDOW_HEIGHT` | Window size in pixels (default 1280×720) |
| `RBXRT_DISPLAY=wayland` / `x11` | Force a window system (default: Wayland if available) |
| `RBXRT_GFX_BACKEND=mesa` | Try a different graphics driver (if you see glitches) |
| `RBXRT_NO_SESSION=1` | Don't save or restore your login |

### Folders

An *instance* is one Roblox installation. You can have several.

```
~/rbxrt-instance/
  base.apk                  the Roblox app (checked before every use)
  lib/x86_64/libroblox.so   the Roblox engine, unpacked from base.apk
  lib/arm64-v8a/libroblox.so  the phone engine, for the ARM64 mode
  data/                     app data, caches and your saved login
  data/appData/logs/        Roblox's own log files
```

### Troubleshooting

- **Nothing shows up / graphics errors:** run `./rbxrt doctor` and check the
  lines marked `FAIL`.
- **Black screen after entering a password:** the window for Roblox's security
  check could not open. Install WebKitGTK 4.1 (see [Signing in](#signing-in)),
  or use Quick Sign-in.
- **Something else:** Roblox's log is in `~/rbxrt-instance/data/appData/logs/`.
  More debug switches are listed in [docs/DEVELOPMENT.md](docs/DEVELOPMENT.md).

### Security

rbxrt only runs a Roblox app whose signature proves it comes from Roblox, and
checks it before every start. No Roblox code is included in this repository.

## Status

- [x] Download and verify Roblox
- [x] Start the Roblox app
- [x] Graphics, mouse and keyboard
- [x] Sign in and stay signed in
- [x] Password sign-in
- [x] Joining games
- [x] Game audio
- [ ] ARM64 engine through arm64emu (boots and draws; far too slow to play)
- [ ] Launcher, multiple instances, Flatpak/AppImage packages
- [x] Unity games: engine, il2cpp game code, graphics, touch, sound
- [x] Vector: sign-in to Nekki's server, the lobby, the tutorial, levels run
- [x] Saved settings of Unity games (PlayerPrefs)
- [ ] Unity video playback (MediaCodec)

Progress notes are in [milestone.md](milestone.md); how it all works is in
[docs/DEVELOPMENT.md](docs/DEVELOPMENT.md).

## License

apk-launcher is free software under the [GNU General Public License v3.0](LICENSE).
Roblox and the Roblox app are property of Roblox Corporation and are not part
of this project.
