# Milestones

What works, what came when, and what is still open. The technical notes on how
each part was reached follow [below](#how-roblox-was-brought-up). Last updated:
2 January 2027, version 0.1.23.

## Where it stands

**Roblox**

- [x] Starts, draws and plays sound
- [x] Mouse, keyboard and typing, in your own keyboard layout
- [x] Sign-in with a password, a 2-step code or Quick Sign-in; stays signed in
- [x] Joining games, moving to another place inside a game, leaving and joining
  again
- [x] Fullscreen and resizing (Wayland)
- [~] Game controllers: tried in the menus with a PS4-style one, not in a game yet; no rumble
- [x] Download from the launcher, checked against Roblox's signature
- [~] Speed in games on small laptops: heat and the graphics chip are the limit
- [~] The phone (ARM64) version: shows its pages, too slow to play
- [x] Camera: the avatar's face follows the player's (tried in Natural Disaster Survival). Webcams that offer YUYV; not tried in the ARM64 mode
- [ ] Voice chat and microphone

**Launcher**

- [x] Window, several apps and accounts side by side, clone, log
- [x] AppImage, and a Flatpak with updates
- [x] Recognises running games after it was closed and opened again
- [x] "Add app" opens the desktop's file window: every folder, only app files
- [x] Picture setting for Roblox: Default or Balanced

**Unity games**

- [x] Graphics, touch, sound and saved settings; Vector is playable
- [x] Subway Surfers, Temple Run 2, Crossy Road and Angry Birds 2 are playable, in the ARM64 emulator
- [x] Game controllers; in Subway Surfers they swipe. No rumble
- [x] Backups of a game's progress, made and restored in the launcher
- [~] Other games with only ARM libraries: LAC shows its first screen
- [x] Videos, with sound (tested in a Unity 6 engine; not yet with a game's own)

**Java apps** ([dexvm](https://github.com/Momwhyareyouhere/dexvm))

- [x] Simple apps and TV apps, with sound and saved settings
- [x] Scrolling, lists and grids
- [ ] Menus, background threads, network, app bundles

`[x]` works · `[~]` partly · `[ ]` not yet

## Releases

| Version | Date (2026) | What it brought |
|---|---|---|
| 0.1.18 | 30 Dec | Game controllers, and the laptop stays awake while one is used |
| 0.1.19 | 30 Dec | Camera in Roblox: the avatar's face copies yours |
| 0.1.22 | 31 Dec | Crossy Road playable |
| 0.1.23 | 2 Jan | Angry Birds 2 playable; smaller backups |
| 0.1.21 | 31 Dec | Temple Run 2 playable; leaning with keys or a stick |
| 0.1.20 | 31 Dec | Backups of a game's progress |
| 0.1.17 | 30 Dec | Memory no longer grows while playing Subway Surfers |
| 0.1.16 | 30 Dec | Subway Surfers playable; a much faster ARM64 emulator; add apps from any folder |
| 0.1.14 | 30 Dec | Fullscreen; Roblox starts 1.7 s faster on small Intel processors |
| 0.1.15 | 30 Dec | Videos in Unity games, with sound |
| 0.1.13 | 29 Dec | The launcher recognises running games; Android apps scroll |
| 0.1.12 | 29 Dec | Less wasted processor work in Roblox |
| 0.1.11 | 29 Dec | Picture setting: Default or Balanced |
| 0.1.10 | 29 Dec | Memory no longer grows while playing Roblox |
| 0.1.9 | 29 Dec | Joining Roblox games; smoother, with Vulkan |
| 0.1.8 | 29 Dec | Password sign-in; text shows while you type |
| 0.1.7 | 29 Dec | Choice between the PC and the phone version of Roblox |
| 0.1.6 | 29 Dec | "Get Roblox" button; Java apps run much better |
| 0.1.5 | 18 Dec | Unity games with only ARM libraries start |
| 0.1.4 | 16 Dec | Roblox as a split download (2.750 and newer) |
| 0.1.3 | 12 Dec | Vector playable; Unity games keep their settings |
| 0.1.2 | 10 Dec | The ARM64 emulator updates by download |
| 0.1.1 | 10 Dec | Flatpak; runs on older Linux systems |
| 0.1.0 | 10 Dec | First release |

## How Roblox was brought up

Goal: real Roblox engine (`libroblox.so`, x86_64) boots in the native runtime,
initializes Mesa/zink graphics, loads a place, and renders frames to a real window.

Engine build: **Roblox 2.748.0.1527** (x86_64, from the universal APK; signature
verified with `rbxrt verify`). Milestones 1-7 were first reached on 2.734.0.917;
all of them hold on 2.748 too. Image offsets the runtime patches are kept per
build in `cmd/rbxrt/profile.go`.

- [x] 1. Load and relocate the stripped `libroblox.so` (118 MB), run its constructors (2355 on 2.748; 3678 on 2.734)
- [x] 2. JNI fake-object layer online: `JNI_OnLoad`, `RegisterNatives`, FindClass/fields/methods answered
- [x] 3. `GameActivity` lifecycle driven: onStart → onResume → focus → insets → surface created/changed/redraw
- [x] 4. `initializeNativeCode` returns a usable native handle
- [x] 5. Java boot data seeded before `JNI_OnLoad` (activity, resources, display metrics, InitParams, StartAppParams)
- [x] 6. `nativeGameGlobalInit()` succeeds
- [x] 7. `nativeAppBridgeV2InitWithParams(InitParams)` completes
- [x] 8. `nativeAppBridgeV2StartAppWithParams(StartAppParams)` reaches the graphics path
- [x] 9. EGL initialized on host Mesa: `eglInitialize` / `eglCreateContext` / `eglMakeCurrent` counted > 0
- [x] 10. Render backend comes up (Mesa zink → Vulkan) and creates a swapchain/surface
- [x] 11. Engine loads `rbxasset://places/Mobile.rbxl` (place data accepted)
- [x] 12. First `eglSwapBuffers` with real content
- [x] 13. Roblox window launches and shows a rendered frame

## Milestone 8 (and 9)

`nativeAppBridgeV2StartAppWithParams` now returns on every run (10/10 clean
launches). On the way it loads and verifies the UniversalApp core-script patch,
creates the DataModel, initializes FMOD, and its SurfaceController creates the
render view: `eglGetDisplay` → `eglInitialize` → `eglCreateContext` →
`eglCreateWindowSurface` (the X11 window) → `eglMakeCurrent` on the host's Mesa.
The rest of the boot handshake (`initMaquettesSDK`, `StartLuaAppDM`,
`SendAppEventOnAppReady`, `ScheduleOnFirstFrame`, surface update) completes and
the engine reports `gameLoadedCallback`. The hold ends with
`EGL counts: initialize=1 context=1 makeCurrent=2 swap=0`.

```
RBXRT_APK=roblox.apk RBXRT_DATA=/path/to/data RBXRT_BOOT=1 \
  rbxrt load lib/x86_64/libroblox.so --launch
```

What it took (runtime fixes, not engine patches — 2.748 needs no image patches):

- **No image patches.** 2.748 needs neither the telemetry stop-gap nor any of
  the 2.734 patches; the patching code has since been removed.
- **Boot order.** The native flag provider is initialized before
  `nativeGameGlobalInit`, as `Application.onCreate` does on Android.
- **Libc semantics.** Raw-syscall wrappers returned `-errno`; they now return
  `-1` and set a per-thread `errno` (curl read `connect`'s `-115` as success).
  `syscall()` follows the same convention, so timed futex waits see
  `ETIMEDOUT`.
- **Resolver.** `getaddrinfo` resolves hostnames (Go's resolver, off the guest
  stack), honours hints and writes correct `sockaddr`s with bionic's `EAI_*`
  codes; `inet_ntop` no longer panics.
- **Scheduler.** `GOMAXPROCS` is sized for the engine's threads: a guest thread
  blocked in a raw futex keeps its P, and four of them starved the process.
- **Fibers.** The engine runs tasks on its own mmap'd stacks. Host calls from a
  fiber (thunks, variadic and JNI trampolines) now move to a reserved area of
  the thread's guest stack instead of running Go on a stack the Go runtime does
  not know.
- **Threads.** Guest threads are locked to their OS threads: Mesa's current EGL
  context is per OS thread, and a migrating goroutine got `glGetString() == NULL`.
- **pthread mutexes.** Recursive and errorcheck types (bionic encoding), futex
  waits instead of spinning, and condition waits that release a recursively held
  mutex fully. FMOD deadlocked on its recursive mutexes before.
- **`setjmp`/`longjmp`** as raw machine code. Unimplemented-symbol traps now
  exit the process (`exit_group`) rather than silently ending one thread.
- **Data directory.** The engine's working directory is the data directory
  (`cache/`, `http/`, `appData/`, `exe/` live there, not in the repo);
  `ExtraContent` is staged under `assets/` where the engine looks for it (the
  core-script patch `UniversalApp.rbxm` resolves from there); the APK's
  `assets/ssl/cacert.pem` is staged as `exe/cacert.pem`.

## Milestone 10

The engine's GLES renderer comes up on the host's Mesa, which on this machine
is **zink on Vulkan** (`GL Renderer: zink Vulkan 1.4 (Intel UHD Graphics (JSL))`,
`OpenGL ES 3.2 Mesa 26.3.1`). The device reports its caps, all 657 shaders of
the `glsles3` pack compile, the SurfaceController's render job runs, and
frames are presented through zink's Vulkan swapchain: about 515
`eglSwapBuffers` per 15 s hold (~33 fps), 5/5 clean runs. The engine's own
Vulkan mode was not used then; since 0.1.9 it is, on Wayland (see [Speed](#speed)).

What it took:

- **Engine logs.** `vsnprintf` returned empty strings during a boot (an old
  stack-safety shortcut), so every engine-formatted string was empty - log
  file names included. Fixed; the engine now writes
  `appData/logs/<version>_<time>_Player_<id>_last.log`, and FLog channels can
  be enabled with `RBXRT_CLIENT_SETTINGS='{"FLogGraphics":"6"}'`.
- **Shader pack.** `assets/shaders/` (and `assets/fonts/`) are staged; the GLES
  renderer refuses its graphics mode without `shaders_glsles3.pack`.
- **`sscanf`.** Integer conversions consumed the character after the number
  (a `break` that only left a `switch`), read the first character twice, and
  negated negative numbers twice; float conversions read the first character
  twice. The renderer parses every shader's uniform blocks with
  `sscanf("uniform vec4 CB%d [%d];")`, so all 1590 shader creations threw.
- **GLSL ES leniency.** Terrain shaders multiply `uint * int`, which mobile
  drivers accept and GLSL ES 3.00 (Mesa) does not. `glShaderSource` resubmits
  ES 3.00 shaders as ES 3.10 with `GL_EXT_shader_implicit_conversions`;
  validated on Mesa against the whole pack (`TestGLSLRelaxCorpus`).

## Milestone 11

The app shell loads its place from the bundled asset: the engine logs
`DataModel Loading rbxasset://places/Mobile.rbxl`, resolves it to
`assets/ExtraContent/places/Mobile.rbxl` (after probing `assets/android/`),
reads all 147,973 bytes in one `fread`, initializes the place's services and
reports `onGameLoaded` about a second later; the Lua app then reaches its
`Landing` stage. No runtime change was needed beyond milestone 10's fixes (the
ExtraContent location and working `vsnprintf`/`sscanf`). `RBXRT_DEBUG_FS` now
also logs each `fread` per descriptor, which is how the byte count above was
checked.

## Milestones 12 and 13

A default launch shows Roblox's real start screen in the X11 window: the
Roblox logo, "Create Account" and "Sign In" buttons, Terms/Privacy links, and
the game-tile backdrop, whose images are downloaded live over HTTPS. It is
drawn by the engine's GLES renderer on Mesa zink/Vulkan (~38 indexed draws a
frame) and is identical across 3/3 clean runs.

```
RBXRT_APK=base.apk RBXRT_DATA=<dir> RBXRT_BOOT=1 rbxrt load libroblox.so --launch
```

What it took, on top of milestone 11:

- **JNI field getters.** The dispatcher took every even JNI table index in
  95..112 (and 145..162) for a setter: `GetBooleanField`, `GetCharField`,
  `GetIntField` and `GetFloatField` all returned 0, and float results were
  never placed in `%xmm0`. The engine read `PlatformParams.dpiScale` as 0 and
  laid the whole UI out at zero size (no UI draw calls at all). The same zeros
  caused the `DFFlagUseVisBugChecks` divide-by-zero and the intermittent crashes
  with `FFlagSlowDownRendering` - both gone.
- **Live client settings by default.** The boot fetches the GoogleAndroidApp flags
  from `clientsettingscdn.roblox.com` (cached; `RBXRT_OFFLINE=1` skips the fetch).
  With them the Lua app draws its own start screen (`FIntLuaAppLoginMethod=1`);
  with the built-in defaults it waits for a native Java login screen.
  One runtime override remains: `FFlagVideoCaptureUseNewService6=False`, since
  the new video-capture service needs Android's MediaCodec/AImageReader, and
  binding the workspace waits on it forever (found by bisecting the flags with
  `RBXRT_CLIENT_SETTINGS_FILE`).
- **Device facts.** Android 14 (API 34) is reported through
  `__system_property_get` (`ro.build.version.sdk`, ...), `Build.VERSION`, and the
  `DeviceInfo` object passed to `nativeSetDeviceInfo` (whose `osVersion` the
  client parses as the API level). At API 0 the app showed "Roblox no longer
  supports Android 6 and 7".
- **Storage directories** (`nativeSetFilesDirectory`, `nativeSetCacheDirectory`,
  ...) and a **logged-out boot** (no `nativeAppBridgeStartLuaAppDM` unless
  `RBXRT_LUA_APP_LOGGED_IN=1`).

## Joining games

Joining a game works, and so does moving on to another place from inside one
(teleports). Checked on 29 December 2026 with Roblox 2.750. The fixes:

- **pthread_self.** The engine stores its main thread's `pthread_t` and
  compares it with `pthread_self()` to decide whether to run queued work or
  wait for that thread. The two differed, so on joining the main thread waited
  for itself forever (`drainRenderingJobs`): the old "freeze when joining".
- **User agent.** `gamejoin.roblox.com/v1/join-game` answered every join with
  "You do not have permission to join this experience" while the engine's
  user agent (from `InitParams.userAgent`) was `rbxrt/0.0.0.0`. It is now the
  app's own format, from `RobloxApplication` in the dex:
  `Mozilla/5.0 (<ram>MB; <w>x<h>; ...) ... ROBLOX Android App <version> Phone Hybrid()`,
  filled with rbxrt's display geometry and device name.
- **Start-up order.** With a saved login, `nativeAppBridgeStartLuaAppDM` (which
  prepares the app for its user) must come before
  `nativeAppBridgeV2StartAppWithParams`. The other way round the engine's stage
  goes back from `LuaApp` to `InitializedLuaApp`; joining then skips
  `pauseLuaApp` and never gets past "Joining server" (2.748), or freezes the
  main thread (2.750). The engine log shows it: `launchUGCGame: (stage:...)`.
- **Application name.** The app calls itself `GoogleAndroidApp` to Roblox's
  settings service (`nativeOverrideChannelPlatformName2`, the last argument of
  `nativeInitClientSettings`, and the settings URL). Under `AndroidApp` the
  script updates (`v2/ota-version`) are refused with HTTP 400.
- **App version.** Those updates compare `nativeSetRobloxVersion` with their
  newest allowed version; unset, the engine aborts in `stoull`.
- **Files opened from a descriptor.** `fdopen` gave a FILE that `fread` and
  `fseek` did not know, so the engine could not read its shader packs through
  the asset manager.

## Speed

On a 4-core Pentium N6000 with Intel graphics the app's pages run at 60 fps and
RetroStudio at 60 fps, with a join in 2.4 s. The start page for 38 s takes
9.1 s of CPU time, 29.5 s before. What made the difference:

- **Futex wake-ups.** A `FUTEX_WAKE_BITSET` without a bitset woke nobody, so
  waiting threads slept until their time-out.
- **Go's preemption signals** are off (`WithoutAsyncPreemption`): Go kept
  signalling threads that were asleep in engine code.
- **Direct calls.** Memory, maths and clock functions go straight to the PC's
  libc (`direct.go`) instead of through Go.
- **The engine's Vulkan renderer** runs on the PC's Vulkan (`vulkan.go`).
- **Input** wakes the main loop at once (`WaitInput`).
- **Assets** are mapped and released again (`asset.go`). They were read into the
  Go heap, which is never collected (`gcinhibit.go`): 1.7 GB after a few minutes
  in a game, so a PC with 4 GB swapped and stuttered.
- **No garbage from busy calls.** The Go heap grew by 0.3 to 0.5 MB a second in
  a game because the collector is off and text formatting, `recvfrom`, the main
  loop's marker, the thermal sensors and asset names allocated on every call.
  They reuse buffers now (`internal/hostabi/scratch.go`); `scratch_test.go`
  fails if one of them allocates again. On the start page the heap grew by
  0.1 MB in 30 seconds, and in a game by 2.8 MB in 3.7 minutes (about 0.05 GB
  an hour).
- **Drawing size.** On a small laptop the graphics chip was the limit in a game:
  96 to 98 % busy, but held at half its clock by heat (90 C). Roblox can draw at
  a part of its window's size (`renderscale.go`, `RBXRT_RENDER_SCALE`, the
  launcher's "Picture" menu); the compositor stretches it. The engine takes its
  density from `PlatformParams.dpiScale`, so its layout and input stay in window
  pixels.
- **Less overhead of our own.** On an idle start page the runner used more of the
  processor than the engine (129 of 242 million cycles a second). Go's monitor
  thread woke up 6,000 times a second because guest threads wait without telling
  Go (`preempt.go`: a long timer slack, inherited over the restart), the main
  loop slept through Go's timers (`kernelSleep`), and an idle looper polled every
  millisecond (`alooper.go`, now 5). It is 14 million now, and the whole process
  uses 47 % less there. Not measured in a game yet.
- **Faster start.** Before every start the signature of Roblox's 240 MB APK is
  checked. Go's SHA-256 uses the processor's SHA instructions only together with
  AVX, which small Intel processors lack; `internal/sha2` uses them without:
  0.3 s instead of 1.9 s.

What is left are stops of 1 to 4 seconds while a game is joined. In a profile of
two of them, 92 to 94 % of the work was Roblox's own code building the world.

## Fullscreen and resizing

The window ignored the sizes the desktop suggested. Now (`winsize.go`) the
compositor stretches the picture to a new size at once (`wp_viewporter`), and
200 ms after the last change the engine is told, as when a phone is turned:
`onSurfaceChangedNative` with the new size, and `VK_SUBOPTIMAL_KHR` from
`vkQueuePresentKHR` until it has made a swapchain of that size. With OpenGL ES
the picture stays stretched. Tested on the start and sign-in pages.

## Game audio

Games have sound. FMOD's AAudio callback copies from a ring buffer that its
mixer thread fills, and the mixer's output was garbage (a drifting offset
around -2) because rbxrt's `ldexp(double, int)` took its C `int` exponent as a
Go `int`: a negative exponent written to EDI arrives with the upper half of
RDI clear, so `ldexp(1024, -10)` returned +Inf. FMOD's decoders use `ldexp`
with negative exponents. The same pass fixed `frexp` (wrote 8 bytes through
a C `int*`), `scanf`'s `%n` (same), and the `lround` family (rounded halves
to even instead of away from zero).

## Input

Mouse and keyboard reach the engine through Roblox's own Java-side natives,
found by reading the APK's dex (`uk.f` and `h` call them):

- `NativeInputInterface.nativePassMouseMove(x, y, dx, dy)`,
  `nativePassMouseButton(x, y, down, actionButton-1)`,
  `nativePassMouseWheel(x, y, vscroll)`, in dp (density 1 here).
- `NativeGLInterface.nativePassKeyEvent(down, scanCode, keyCode, repeat)`.
- Text boxes: the engine calls `NativeGLJavaInterface.showKeyboard(box, ...)` /
  `hideKeyboard()`. Each edit goes to `syncTextboxTextAndCursorPosition2(text,
  cursor)`. Enter goes to `nativeReturnPressedFromOnScreenKeyboard(box)` +
  `nativePassText(box, text, true, cursor)`; the engine ignores `nativePassText`
  when the flag is false.

Mouse lock: the Java app polls
`NativeInputInterface.nativeGetMainWindowIsMouseLockedCenter()` and captures
the pointer while it returns true (first person, Shift Lock). rbxrt polls it
every frame and locks the pointer (Wayland pointer constraints + relative
pointer, or an X11 grab with warping); the engine then gets the motion as the
`dx, dy` of `nativePassMouseMove`. The engine draws its own cursor on every
page, so the desktop cursor is hidden over the window from the first mouse
movement after `gameActivity_onAppReady`.

GameActivity's `onTouchEventNative` accepts events but the app ignores them;
Roblox does not read input from the native-app-glue queue.

Keyboard layouts come from libxkbcommon (`internal/hostabi/xkb.go`): the
Wayland compositor's keymap or the X server's, with the locale's compose
table for dead keys. Letters and digits get the Android key code of the
key's label in that layout (German Z key = `KEYCODE_Z`), as Android's
KeyCharacterMap does.

Two JNI-layer fixes were needed: static `CallStatic*Method` calls decoded their
first argument as if they were the `A` (jvalue array) form, and `byte[]` was
not implemented, so every `String.getBytes("UTF-8")` (the engine's jstring →
std::string path) produced an empty string.

## Android NDK platform layer

The platform libraries the engine loads at run time are provided by the
runtime: `dlopen("libaaudio.so" | "libandroid.so" | "libmediandk.so")` returns a
runtime handle, and `dlsym` on it resolves only implemented functions (others
are NULL, as on an older Android release, never a trap).

- AAudio → PulseAudio/PipeWire (`internal/hostabi/aaudio.go`): FMOD's
  callback-mode output stream, 48 kHz stereo float or int16, 10 ms bursts,
  called on a dedicated guest thread and paced by `pa_simple_write`. FMOD's Java
  capability queries (`org.fmod.FMOD.supportsAAudio` etc.) are answered so it
  picks AAudio.
- Media (`media.go`): `AMediaFormat` store; codecs and image readers
  unavailable.
- Thermal (`thermal.go`): headroom = hottest zone / its critical trip point.
- libc networking and friends (`libc4.go`).

Only five `long double` math helpers are still bound to traps.

## ARM64 mode

The APK's arm64-v8a engine now runs in arm64emu, an ARM64 emulator written for
rbxrt (`./build-arm64.sh`, then `rbxrt-arm64 arm64 <instance>`). The whole boot
runs (constructors, `JNI_OnLoad`, `initializeNativeCode`, the lifecycle,
`StartApp`, the Lua app), and Roblox shows its pages (since 0.1.5; before, the
window was blank).

What it took on the rbxrt side:

- the driver's `eglGetProcAddress` was looked up only under
  `RBXRT_DEBUG_GFX`; without it extension functions such as
  `glBufferStorageEXT` came back as 0 and the engine called address 0
- errno was one variable shared by every emulated thread (a futex's EAGAIN
  leaked into another thread's failed `stat`, and boost threw); each emulated
  thread now has its own
- `ALooper_pollOnce(0)` was called 70,000 times a second by an idle
  GameActivity loop; it now waits up to 1 ms after 64 empty polls
- pure functions (`strlen`, `memcmp`, `clock_gettime`, ...) run in the
  emulator instead of as Go callbacks, which each cost a thread switch
- `--apk` for the ARM64 mode (ARM-only APKs accepted), `base.apk` verified
  before every ARM64 run, and the engine unpacked again when the APK changes

Speed is the limit: every ARM64 instruction has to be translated, so it is far
slower than the PC version and too slow for games.

## Videos in Unity games

Unity's video player uses the NDK's `AMediaExtractor` and `AMediaCodec` and
gets the pictures through a Java `SurfaceTexture`. unityrt answers all three:

- `mediaplay.go`: extractor and codec on the PC's FFmpeg (`ffmpeg.go`), loaded
  when the first video opens. Versions 4.4 to 9 differ in a few struct offsets,
  measured from their headers.
- `videosurface.go`: a decoded picture is converted to RGBA and loaded into an
  ordinary texture; an EGLImage makes the game's external texture show it.

Unity's own player in LAC's engine (Unity 6, ARM64) plays H.264 with AAC up to
1920x1080 in time, with sound and looping, and shows WebM (VP8; its Vorbis sound
is covered by `TestPlayWebM` only). LAC has no videos of its own:
`UNITYRT_PLAY_VIDEO=600:/path/clip.mp4` plays one in any il2cpp game that still
has the video module. An x86_64 game was not at hand; its entry points are
covered by `TestPlayAsGame`. Decoding is done by the processor.

## Subway Surfers

Its Android app has ARM libraries only, so it runs in arm64emu. What it took:

- **ARM64 threads in parallel.** The emulator's global lock is gone: loading
  went from 130-190 to about 730 million instructions a second.
- **Answers it waited for** (`gamejava.go`): the folder for its saves, the
  network state, Google's consent form and the services of Google Play, which
  answer as on a phone without them.
- **Text given to C#.** Java strings had no class, so Unity dropped every
  callback with a text in it.
- **Instructions**: `fmaxp`, `fminp`, `fmaxnmp`, `fminnmp` on vectors.
- **An upright window**, and the arrow keys as swipes (`keyswipe.go`).
- **Memory that stays level.** It grew by about 75 MB a minute in play, now by
  about 2. Nearly all of it was unityrt's own: every call from the game into the
  host allocated a little, which is never freed (`gcinhibit.go`). The calls are
  now direct (`bridgecall.go`), and frame callbacks reuse their objects.
- **The game's garbage collector works** in the ARM64 mode: arm64emu delivers
  the signals it pauses all threads with.

Parts that need Google Play or Firebase (cloud saves, purchases) get no
service here; they were not tested.

## Temple Run 2

Version 1.138.0, which has ARM64 libraries; the newest one on APKPure has only
32-bit ones, which cannot run here. It runs at 60 pictures a second. What it took:

- **Firebase** (`firebase.go`): it starts with the app's own settings, and its
  tasks answer as on a phone without Google's services. Remote settings keep
  the defaults the game brings.
- **The maker's own Java classes** (`imangi.go`): folders, language, sign-in
  and the reader of its settings tables.
- **Builders of Google's libraries** (`libraryBuilder`): the consent screen
  waited for ever because the shop's builder gave nothing.
- **How much memory the PC has** (`gamejava.go`), which the game checks.
- **Tilting** (`tilt.go`): an accelerometer moved by A and D or the left stick.

Purchases, ads and cloud saves get no service. The game's server refuses one
extra character ("403 Forbidden"); the runs work without it.

## Crossy Road

Version 7.16.0, a Unity 6 game with ARM64 libraries. What it took:

- **Loading plugins.** Unity 6 loads them with `UnityPlayer.loadLibrary`, which
  nobody answered, so Firebase never got its JavaVM and crashed.
- **Firebase's messages.** They need Google Play services, or the whole
  start-up ends in an exception the game hides. An app with that part is told
  they are there. The messages also watch a file with `inotify`.
- **Free disk space** (`crossy.go`): the answer 0 stopped it at an alert.
- **The power service**: no power saving, no television.

The exceptions were found with the new `UNITYRT_TRACE_CALLS` (`tracecalls.go`).
The game picks its own frame rate: 30 pictures a second with high graphics on
the test laptop. Purchases, ads and online play were not tested.

## Angry Birds 2

Unity 6, ARM64 only, with most of its data in an asset pack.

- **Asset packs** (`javadata.go`): Unity finds them through
  `ApplicationInfo.splitSourceDirs`, which was empty.
- **Rovio's Beacon** (`rovio.go`): device details, without an advertising id.
  The consent status is "unknown": an error made the game ask again forever,
  and nobody has agreed to anything.
- **Facebook and Play Games** (`facebook.go`, `playgames.go`): the game waits
  for them. Nobody is signed in.
- **Play Integrity** (`playgames.go`): answered truthfully with "not available".
  Not confirmed yet: whether the event level that waited for it then starts.
- **Key store** (`keystore.go`): AES-GCM with keys in the instance's folder. A
  chest stayed dark without it.
- **Backups**: the unpacked parts of a bundle (`apks`) are left out.

## Known open issues

- At start-up the Lua app briefly assumes a signed-in user, gets 401 from
  `app-launch-info`, and polls `friends/v1/users/0/friends/online` until
  rate-limited (429) when nobody is signed in.
- `kill -USR1 <pid>` prints where every guest thread is, but the goroutine dump
  after it now hangs the process: it stops the world, which needs the preemption
  signals that are off.
- The microphone is not supported (input streams are refused).
- Roblox gets no video codec: `AMediaCodec` reports none there, as a device
  without one does.
