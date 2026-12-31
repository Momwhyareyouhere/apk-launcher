# Advanced guide

For the command line, building from source and settings. To just install and
play, the [README](../README.md) is enough. How the programs work inside is in
[DEVELOPMENT.md](DEVELOPMENT.md).

- [The programs](#the-programs)
- [Launcher commands](#launcher-commands)
- [Where things are stored](#where-things-are-stored)
- [ARM64 mode](#arm64-mode)
- [Roblox without the launcher (rbxrt)](#roblox-without-the-launcher-rbxrt)
- [Unity games without the launcher (unityrt)](#unity-games-without-the-launcher-unityrt)
- [Building the packages](#building-the-packages)

## The programs

| Program | Runs |
|---|---|
| `apk-launcher` | the launcher: its window and its commands |
| `rbxrt` | the Android version of Roblox |
| `unityrt` | Unity games (il2cpp) |
| [`dexvm`](https://github.com/Momwhyareyouhere/dexvm) | apps that are only Java |
| [`arm64emu`](https://github.com/Momwhyareyouhere/arm64emu) | ARM64 code, inside the other programs |

They load an app's native libraries straight onto the PC's processor and play
the Android and Java side themselves, with the parts each kind of app needs.

They need Mesa's graphics drivers, a Wayland or X11 desktop, and PipeWire or
PulseAudio for sound. To build them you need Go 1.27 or newer. In the Flatpak, the launcher's commands
are `flatpak run io.github.momwhyareyouhere.apklauncher <command>`.

## Launcher commands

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
./apk-launcher backup vector                    # save its progress (not for Roblox)
./apk-launcher backups vector                   # list the backups
./apk-launcher restore vector latest            # go back to one, by name or the latest
./apk-launcher clear-data vector                # delete its saves and logins, keep the app
./apk-launcher import roblox.apk ~/rbxrt-instance   # add an app with an old runner folder's data
./apk-launcher update-info vector               # read the app's name and icon again
./apk-launcher arm64 update                     # set up / update the ARM64 emulator
./apk-launcher set-picture roblox balanced       # less sharp, less work for the graphics chip (or: default)
./apk-launcher set-arm64 roblox on              # run Roblox's ARM64 engine in the emulator
./apk-launcher                                  # no command: the launcher's window
```

The window is built with [Fyne](https://fyne.io). Its first build compiles
Fyne's graphics library and takes a few minutes; later builds are quick.
`apk-launcher get-roblox [--arm64] [name]` does what the "Get Roblox" button does. The download site has no PC engine for
versions after 2.748, so the PC version can be older than the phone one.

## Where things are stored

Backups are zip files in `~/.local/share/apk-launcher/backups/<package>`. They leave
out `lib/`, `cache/` and `external/il2cpp/`, which the next start makes again.

Instances live in `~/.local/share/apk-launcher/instances/<name>` (`app/` the
APK, `data/` the app's files, `logs/`). The APK is hard-linked when it is on
the same disk, so it takes no extra space. The launcher finds the runners next
to itself, in a `dexvm` folder beside its own folder, or on `$PATH`
(`APK_LAUNCHER_RBXRT`, `APK_LAUNCHER_UNITYRT` and `APK_LAUNCHER_DEXVM` override
that).

## ARM64 mode

The launcher keeps its own copy of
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

## Roblox without the launcher (rbxrt)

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

To update Roblox later:

```sh
./rbxrt run ~/rbxrt-instance --update
```

The window for Roblox's security check is the program `rbxrt-web`. It needs
WebKitGTK 4.1.

### ARM64 engine (experimental)

rbxrt can also run the engine for phones (`lib/arm64-v8a`) instead of the PC
one, through [arm64emu](https://github.com/Momwhyareyouhere/arm64emu), an ARM64
emulator written for this project. It needs arm64emu checked out next to rbxrt
(`../arm64emu`):

```sh
./build-arm64.sh                       # builds arm64emu and rbxrt-arm64
RBXRT_BOOT_WATCHDOG=240 RBXRT_LAUNCH_HOLD_SECS=400 \
  ./rbxrt-arm64 arm64 ~/rbxrt-instance [--apk ~/Downloads/roblox.apk]
```

It shows Roblox's pages, but it is far too slow to play. `--apk`
works as in `run`, except that it needs the arm64-v8a engine, so ARM-only APKs
are fine here.

### Settings

Settings are environment variables, for example
`RBXRT_WINDOW_WIDTH=1600 ./rbxrt run ~/rbxrt-instance`.

| Variable | What it does |
| --- | --- |
| `RBXRT_WINDOW_WIDTH`, `RBXRT_WINDOW_HEIGHT` | Window size in pixels (default 1280×720) |
| `RBXRT_DISPLAY=wayland` / `x11` | Force a window system (default: Wayland if available) |
| `RBXRT_GFX_BACKEND=mesa` | Try a different graphics driver (if you see glitches) |
| `RBXRT_RENDERER=gl` | Draw with OpenGL ES instead of Vulkan (if the picture is wrong) |
| `RBXRT_NO_SESSION=1` | Don't save or restore your login |

### Fullscreen

F11 and Alt+Enter need a Wayland desktop. Roblox draws at the window's new size;
with OpenGL ES (ARM64, `RBXRT_RENDERER=gl`) the picture is stretched instead.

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

## Unity games without the launcher (unityrt)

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
your finger (drag to swipe), and Escape is the Back button. Games made for an upright screen get an upright
window. In Subway Surfers the arrow keys (or WASD) swipe too, and Space is the
double tap for the hoverboard. In Temple Run 2 A and D (or the left stick) tilt
the phone instead: the game gets an accelerometer (`internal/hostabi/tilt.go`).
In Crossy Road Space is a single tap.
Controllers (`internal/gamepad`) are read from
`/dev/input`; the Flatpak has the permission `--device=input` for them, which
also lets it read the other input devices your user may read. Unity games ask the
Java side for a lot; when one stops early, the log names the Java class or
method it was missing.

What a game saves with Unity's PlayerPrefs is in `shared_prefs/` in its folder.
For finding out why a game waits, unityrt has test switches:

| Variable | What it does |
|---|---|
| `UNITYRT_SHOT=100,600` | saves those frames as pictures, in `UNITYRT_SHOT_DIR` |
| `UNITYRT_TAP="900:640,360;1200:900,400>300,400"` | taps, or swipes, at those frames |
| `UNITYRT_TRACE_CALLS=throw,0x201b74:1` | ARM64 mode, il2cpp games: prints every C# exception, also those the game hides, and every call of the function at that offset from `il2cpp_init` (as `inspect` prints them), here with the text in argument 1 |
| `UNITYRT_CONTROL=/path/file` | steers a running game: write lines such as `270,600` (tap), `270,600>270,350` (swipe), `shot /path/a.png` or `inspect Lobby` into that file |
| `UNITYRT_NO_INPUT=1` | ignores the real mouse, keyboard and controller |
| `GAMEPAD_AWAKE=300` | how many seconds after the controller was last used the screen may turn off again (Roblox too) |
| `GAMEPAD_BACKGROUND=1` | the controller also works while another window is in front (Roblox too) |
| `UNITYRT_PLAY_VIDEO="600:/path/clip.mp4"` | plays that video over the game from frame 600 |
| `RBXRT_DEBUG_MEDIA=1` | prints what the video decoder does |
| `UNITYRT_GC=0` | turns the game's own garbage collector off (`1`: on). It is on for ARM64 games and off for x86_64 ones |
| `UNITYRT_DEBUG_HEAP=/path/file` | on `kill -USR2`, saves what unityrt itself has allocated, for `go tool pprof` |
| `UNITYRT_INSPECT="1500:Lobby"` | prints the C# classes matching `Lobby` and their live objects at frame 1500 (more in `cmd/unityrt/inspect.go`) |

## Building the packages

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

`packaging/flatpak/build.sh` builds `dist/APK_Launcher.flatpak`, a bundle to
install with `flatpak install --user APK_Launcher.flatpak` (Flatpak fetches
the GNOME runtime it runs on from Flathub when it is missing). It packs the
same programs as the AppImage. Its sandbox may use the network, the screen,
sound and the GPU, read `~/Downloads` and use `~/.local/share/apk-launcher`,
so it shows the same apps as the AppImage. "Add app" opens the desktop's own
file window, which reaches every folder and drive: only the files picked there
become readable in the sandbox (dropping a file onto the window works for
`~/Downloads` only). Its ARM64 Update downloads the
newest arm64emu release like the AppImage's (`arm64 build` does not work in
it: a Flatpak cannot build programs). `packaging/flatpak/publish.sh`
adds a new build to the repository (signed, on GitHub Pages).

Both packages come from `packaging/build.sh`, which builds every program so
that it needs no glibc newer than 2.34 (`packaging/compat/glibc-compat.h`):
they run on older Linux systems too, not only on the newest.
