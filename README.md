<p align="center"><img src="cmd/apk-launcher/icon.png" width="128" alt=""></p>

# APK Launcher

**Play Roblox and other Android games on Linux.** No Wine, no virtual machine,
no Android to set up. Free and open source.

> [!WARNING]
> Roblox does not allow third-party clients. Playing this way may break its Terms
> of Service and can get your account banned. Only use an account you are willing
> to lose.

## Install

You need a 64-bit Intel or AMD PC with Linux.

### Flatpak (recommended)

Copy these three lines into a terminal:

```
flatpak remote-add --user --if-not-exists flathub https://dl.flathub.org/repo/flathub.flatpakrepo
flatpak remote-add --user apk-launcher https://momwhyareyouhere.github.io/apk-launcher-flatpak/apk-launcher.flatpakrepo
flatpak install --user apk-launcher io.github.momwhyareyouhere.apklauncher
```

Then open **APK Launcher** from your app menu. To update it later, run
`flatpak update`.

### AppImage

Download `APK_Launcher-x86_64.AppImage` from the
[latest release](https://github.com/Momwhyareyouhere/apk-launcher/releases/latest),
make it executable and open it:

```
chmod +x APK_Launcher-x86_64.AppImage
./APK_Launcher-x86_64.AppImage
```

To sign in to Roblox, the AppImage also needs WebKitGTK 4.1: `webkit2gtk-4.1` on
Arch, `libwebkit2gtk-4.1-0` on Debian and Ubuntu.

## Play Roblox

1. Click **Get Roblox** and choose the **PC version**. The other one is for
   phones and much slower.
2. When the download is done, press **Play**.
3. Click **Sign In** and use your password, or **Quick Sign-in** with a code from
   your phone.

If Roblox asks for a security check or a 2-step code, a second window opens for
it and closes by itself. You stay signed in the next time.

**Good to know**

- **F11** switches fullscreen on and off (on Wayland desktops). So does Alt+Enter.
- **Controller:** plug it in or pair it, before or while you play. Roblox and
  Unity games find it by themselves. In Subway Surfers, a stick or the D-pad
  swipes, A is the hoverboard, and B or Start goes back. In Temple Run 2, the
  left stick leans, and the right stick or the D-pad swipes.
- **Temple Run 2 on the keyboard:** the arrow keys turn, jump and slide; A and D
  lean to the side, as tilting a phone does.
- **Angry Birds 2:** pull the bird back with the mouse and let go. Starting takes
  about two minutes, with a red "2" on white for a while, and it needs about
  1.5 GB of memory.
- **Crossy Road:** the arrow keys hop in all four directions, and Space hops
  forward. A stick or the D-pad does the same, and so does A.
- **Camera:** your avatar's face can copy yours. Choose **Allow camera** in the
  app's menu, start Roblox again, then turn on your camera in the game. Roblox
  decides which accounts and games may use it; in some games it turns itself off
  at once. Your avatar needs a head that can move its face. In the Flatpak, allow
  webcams first (this opens all your devices to it):
  `flatpak override --user --device=all io.github.momwhyareyouhere.apklauncher`
- **Is a game slow?** Set the picture to **Balanced** in the app's menu, then
  start Roblox again.

## Play other apps

Click **Add app** and pick an `.apk`, `.apkm`, `.apks` or `.xapk` file from any
folder. Then press **Play**.

Not every app works:

| App | Does it work? |
|---|---|
| Roblox | Yes: sign-in, games and sound |
| Unity games | Some do. Vector, Subway Surfers, Temple Run 2, Crossy Road and Angry Birds 2 are playable |
| Simple Java apps | Some do |
| Apps made only for phones (ARM64) | Some do: Subway Surfers, Temple Run 2, Crossy Road and Angry Birds 2 run well. Roblox's phone version is too slow to play |

Videos in Unity games need FFmpeg. Most Linux systems have it, and the Flatpak
brings its own.

Not working yet: voice chat in Roblox.

### Back up your progress

Close the game, then choose **Save backups…** in the app's menu:

- **Back up now** saves your progress. The backup stays even if you remove the app.
- **Restore** goes back to a backup. Your progress up to then is backed up first.

Don't share backups: they can hold the game's login. Roblox has no backups,
because it keeps your progress on its own servers.

## Something went wrong?

- **Roblox stops responding:** press **Stop**, then **Play**.
- **Black screen after your password** (AppImage): install WebKitGTK 4.1, see
  [AppImage](#appimage), or use Quick Sign-in.
- **An app doesn't start:** choose **Show log** in its menu to see why.
- **Still stuck?** [Open an issue](https://github.com/Momwhyareyouhere/apk-launcher/issues)
  and describe what happened. Check the log for private details before you post it.

## Is it safe?

- Roblox is downloaded for you and checked before every start: only the real,
  unchanged app from Roblox runs.
- Your login stays on your PC, in a file called `session.json` in the app's
  folder. **Never share that file:** whoever has it can use your account.

## For developers

- [Advanced guide](docs/ADVANCED.md): commands, settings, building from source
- [How it works](docs/DEVELOPMENT.md)
- [Progress notes](milestone.md)

## License

[GNU General Public License v3.0](LICENSE). Roblox belongs to Roblox Corporation
and is not part of this project.
