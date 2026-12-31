package main

import (
	_ "embed"
	"errors"
	"fmt"
	"image/color"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"apk-launcher/internal/launcher"
)

// The launcher's window: a card per instance with Play/Stop and a menu, and
// adding apps by file picker or drag and drop. All state lives in the store
// (instances) and in run.pid files, so the window can be closed and opened
// again while games run.

const appID = "io.github.momwhyareyouhere.apklauncher"

var appExtensions = []string{".apk", ".apkm", ".apks", ".xapk"}

type gui struct {
	store *launcher.Store
	app   fyne.App
	win   fyne.Window
	grid  *fyne.Container
	empty fyne.CanvasObject
	body  *fyne.Container
	add   *widget.Button // off while the desktop's file window is open

	mu       sync.Mutex
	cards    map[string]*card
	started  map[string]*launcher.Process // started from this window
	stopping map[string]bool              // Stop pressed: its end is no crash
	updated  map[string]bool              // name and icon read again this session
}

type card struct {
	inst  *launcher.Instance
	state *widget.Label
	play  *widget.Button
}

//go:embed icon.png
var iconPNG []byte

func runGUI(s *launcher.Store) error {
	a := app.NewWithID(appID)
	a.SetIcon(fyne.NewStaticResource("apk-launcher.png", iconPNG))
	g := &gui{
		store:    s,
		app:      a,
		win:      a.NewWindow("APK Launcher"),
		cards:    map[string]*card{},
		started:  map[string]*launcher.Process{},
		stopping: map[string]bool{},
		updated:  map[string]bool{},
	}
	g.build()
	g.refresh()
	go g.watch()
	g.win.Resize(fyne.NewSize(820, 560))
	g.win.ShowAndRun()
	return nil
}

func (g *gui) build() {
	g.add = widget.NewButtonWithIcon("Add app", theme.ContentAddIcon(), g.pickFile)
	g.add.Importance = widget.HighImportance
	reload := widget.NewButtonWithIcon("", theme.ViewRefreshIcon(), g.refresh)
	arm := widget.NewButtonWithIcon("ARM64", theme.ComputerIcon(), func() { g.showArm64(false, nil) })
	roblox := widget.NewButtonWithIcon("Get Roblox", theme.DownloadIcon(), g.showGetRoblox)
	title := widget.NewLabelWithStyle("Your apps", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	bar := container.NewBorder(nil, nil, title, container.NewHBox(reload, arm, roblox, g.add))

	g.grid = container.NewGridWrap(fyne.NewSize(230, 206))
	hint := widget.NewLabel("No apps yet.\nAdd an APK or an .apkm/.apks/.xapk bundle with \"Add app\",\nor drop the file onto this window. \"Get Roblox\" downloads Roblox.")
	hint.Alignment = fyne.TextAlignCenter
	g.empty = container.NewCenter(hint)
	g.body = container.NewStack(container.NewVScroll(g.grid), g.empty)

	g.win.SetContent(container.NewBorder(container.NewPadded(bar), nil, nil, nil, container.NewPadded(g.body)))
	g.win.SetOnDropped(func(_ fyne.Position, uris []fyne.URI) {
		var paths []string
		for _, u := range uris {
			if u.Scheme() == "file" && isAppFile(u.Path()) {
				paths = append(paths, u.Path())
			}
		}
		if len(paths) == 0 {
			dialog.ShowInformation("Not an app", "Drop an .apk, .apkm, .apks or .xapk file to add it.", g.win)
			return
		}
		g.addFiles(paths)
	})
}

func isAppFile(p string) bool {
	ext := strings.ToLower(filepath.Ext(p))
	for _, e := range appExtensions {
		if ext == e {
			return true
		}
	}
	return false
}

// refresh rebuilds the cards from the store.
func (g *gui) refresh() {
	list, err := g.store.List()
	if err != nil {
		dialog.ShowError(err, g.win)
		return
	}
	g.mu.Lock()
	g.cards = map[string]*card{}
	g.mu.Unlock()
	g.grid.Objects = nil
	var old []string
	for _, in := range list {
		g.grid.Add(g.newCard(in))
		if in.App.Label == "" && !g.updated[in.Name] {
			g.updated[in.Name] = true
			old = append(old, in.Name)
		}
	}
	if len(old) > 0 { // added before apps had names and icons
		go func() {
			for _, n := range old {
				g.store.UpdateInfo(n)
			}
			fyne.Do(g.refresh)
		}()
	}
	g.grid.Refresh()
	if len(list) == 0 {
		g.empty.Show()
	} else {
		g.empty.Hide()
	}
	g.updateStates()
}

// runner colors for the letter badges (until apps show their own icons)
var runnerColors = map[launcher.Runner]color.NRGBA{
	launcher.RunnerRbxrt:   {0xe5, 0x39, 0x35, 0xff},
	launcher.RunnerUnityrt: {0x3f, 0x51, 0xb5, 0xff},
	launcher.RunnerDexvm:   {0x43, 0xa0, 0x47, 0xff},
}

func badge(in *launcher.Instance) fyne.CanvasObject {
	size := fyne.NewSize(64, 64)
	if _, err := os.Stat(in.IconPath()); err == nil {
		img := canvas.NewImageFromFile(in.IconPath())
		img.FillMode = canvas.ImageFillContain
		return container.NewCenter(container.NewGridWrap(size, img))
	}
	c, ok := runnerColors[in.App.Runner]
	if !ok {
		c = color.NRGBA{0x75, 0x75, 0x75, 0xff}
	}
	circle := canvas.NewCircle(c)
	letter := strings.ToUpper(firstLetter(in.Name))
	text := canvas.NewText(letter, color.White)
	text.TextSize = 28
	text.TextStyle.Bold = true
	text.Alignment = fyne.TextAlignCenter
	box := container.NewStack(circle, container.NewCenter(text))
	return container.NewCenter(container.NewGridWrap(size, box))
}

func firstLetter(s string) string {
	for _, r := range s {
		return string(r)
	}
	return "?"
}

func (g *gui) newCard(in *launcher.Instance) fyne.CanvasObject {
	c := &card{inst: in}
	// the app's own name, and below it the instance's when that is another
	name := widget.NewLabelWithStyle(in.Title(), fyne.TextAlignCenter, fyne.TextStyle{Bold: true})
	name.Truncation = fyne.TextTruncateEllipsis
	var parts []string
	if !strings.EqualFold(in.Name, in.Title()) {
		parts = append(parts, in.Name)
	}
	if in.App.VersionName != "" {
		parts = append(parts, in.App.VersionName)
	}
	parts = append(parts, string(in.App.Runner))
	if in.Arm64 {
		parts = append(parts, "ARM64")
	}
	sub := strings.Join(parts, " · ")
	detail := widget.NewLabel(sub)
	detail.Alignment = fyne.TextAlignCenter
	detail.Truncation = fyne.TextTruncateEllipsis
	detail.Importance = widget.LowImportance
	c.state = widget.NewLabel("")
	c.state.Alignment = fyne.TextAlignCenter
	c.play = widget.NewButtonWithIcon("Play", theme.MediaPlayIcon(), func() { g.playOrStop(c) })
	more := widget.NewButtonWithIcon("", theme.MoreVerticalIcon(), nil)
	more.OnTapped = func() {
		pos := fyne.CurrentApp().Driver().AbsolutePositionForObject(more)
		widget.ShowPopUpMenuAtPosition(g.menu(in), g.win.Canvas(), pos.Add(fyne.NewPos(0, more.Size().Height)))
	}
	buttons := container.NewBorder(nil, nil, nil, more, c.play)
	content := container.NewVBox(badge(in), name, detail, c.state, layout.NewSpacer(), buttons)
	if in.App.Note != "" {
		detail.SetText(sub + " ⚠")
	}
	g.mu.Lock()
	g.cards[in.Name] = c
	g.mu.Unlock()
	return widget.NewCard("", "", content)
}

func (g *gui) menu(in *launcher.Instance) *fyne.Menu {
	return fyne.NewMenu("",
		fyne.NewMenuItem("Info", func() { g.showInfo(in) }),
		fyne.NewMenuItem("Show log", func() { g.showLog(in) }),
		fyne.NewMenuItem("Open folder", func() { openFolder(in.Dir(), g.win) }),
		fyne.NewMenuItemSeparator(),
		fyne.NewMenuItem("Clone…", func() { g.clone(in) }),
		fyne.NewMenuItem("Rename…", func() { g.rename(in) }),
		g.backupsItem(in),
		fyne.NewMenuItem("Clear data…", func() { g.clearData(in) }),
		g.arm64Item(in),
		g.drawSizeItem(in),
		g.cameraItem(in),
		fyne.NewMenuItem("Remove…", func() { g.remove(in) }),
	)
}

// ---- running

func (g *gui) playOrStop(c *card) {
	in := c.inst
	if launcher.Running(in) {
		g.mu.Lock()
		g.stopping[in.Name] = true
		g.mu.Unlock()
		c.play.Disable()
		c.state.SetText("Stopping…")
		go func() {
			err := launcher.Stop(in, 5*time.Second)
			g.mu.Lock()
			if err != nil || g.started[in.Name] == nil { // else the wait below clears it
				delete(g.stopping, in.Name)
			}
			g.mu.Unlock()
			fyne.Do(func() {
				g.updateStates()
				if err != nil && launcher.Running(in) {
					dialog.ShowError(err, g.win)
				}
			})
		}()
		return
	}
	// detached: the game keeps running when this window is closed
	p, err := launcher.Start(in, nil, true)
	if errors.Is(err, launcher.ErrArm64NotSetUp) {
		dialog.ShowConfirm("Set up the ARM64 emulator?",
			in.Name+" runs in the ARM64 mode, which needs the ARM64 emulator.\n"+
				"The launcher downloads arm64emu from GitHub and builds it (a few minutes).",
			func(ok bool) {
				if ok {
					g.showArm64(true, func() { g.playOrStop(c) })
				}
			}, g.win)
		return
	}
	if err != nil {
		dialog.ShowError(err, g.win)
		return
	}
	g.mu.Lock()
	g.started[in.Name] = p
	delete(g.stopping, in.Name)
	g.mu.Unlock()
	g.updateStates()
	go func() {
		err := p.Wait()
		g.mu.Lock()
		stopped := g.stopping[in.Name]
		delete(g.stopping, in.Name)
		delete(g.started, in.Name)
		g.mu.Unlock()
		fyne.Do(func() {
			g.updateStates()
			if err != nil && !stopped && !endedBySignal(err) {
				g.showCrash(in, err)
			}
		})
	}()
}

// endedBySignal: closing a game's window ends it with SIGINT, which is no crash.
func endedBySignal(err error) bool {
	var ee *exec.ExitError
	return errors.As(err, &ee) && ee.ExitCode() == -1
}

func (g *gui) showCrash(in *launcher.Instance, err error) {
	msg := widget.NewLabel(fmt.Sprintf("%s stopped with an error (%v).\nThe log shows what happened.", in.Name, err))
	d := dialog.NewCustomConfirm("App stopped", "Show log", "Close", msg, func(show bool) {
		if show {
			g.showLog(in)
		}
	}, g.win)
	d.Show()
}

// updateStates shows each card as running or stopped.
func (g *gui) updateStates() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for name, c := range g.cards {
		running := launcher.Running(c.inst)
		switch {
		case running && g.stopping[name]:
			c.state.SetText("Stopping…")
			c.play.Disable()
		case running:
			c.state.SetText("● Running")
			c.state.Importance = widget.SuccessImportance
			c.play.SetText("Stop")
			c.play.SetIcon(theme.MediaStopIcon())
			c.play.Importance = widget.DangerImportance
			c.play.Enable()
		default:
			c.state.SetText("Stopped")
			c.state.Importance = widget.LowImportance
			c.play.SetText("Play")
			c.play.SetIcon(theme.MediaPlayIcon())
			c.play.Importance = widget.HighImportance
			c.play.Enable()
		}
		c.state.Refresh()
		c.play.Refresh()
	}
}

// watch keeps the states current: games started from a terminal, or ended
// while this window was closed, show up too.
func (g *gui) watch() {
	for range time.Tick(time.Second) {
		fyne.Do(g.updateStates)
	}
}

// ---- adding apps

const lastFolderKey = "addFolder"

// pickFile opens the desktop's file window, which reaches every folder also
// from inside the Flatpak; without one, the launcher's own.
func (g *gui) pickFile() {
	folder := g.app.Preferences().String(lastFolderKey)
	if home, err := os.UserHomeDir(); folder == "" && err == nil {
		folder = filepath.Join(home, "Downloads")
	}
	g.add.Disable() // one window at a time
	go func() {
		paths, err := systemPickApps(folder)
		fyne.Do(func() {
			g.add.Enable()
			if err != nil {
				fmt.Fprintln(os.Stderr, "apk-launcher: no file window from the desktop:", err)
				g.pickFileOwn()
				return
			}
			if len(paths) > 0 {
				if dir := filepath.Dir(realPath(paths[0])); !strings.HasPrefix(dir, "/run/user/") {
					g.app.Preferences().SetString(lastFolderKey, dir) // the next time starts here
				}
			}
			g.addPicked(paths)
		})
	}()
}

// addPicked adds the app files among paths: a file window can have a way
// around its filter.
func (g *gui) addPicked(paths []string) {
	var apps []string
	for _, p := range paths {
		if isAppFile(p) {
			apps = append(apps, p)
		}
	}
	if len(apps) == 0 && len(paths) > 0 {
		dialog.ShowInformation("Not an app", "Pick an .apk, .apkm, .apks or .xapk file.", g.win)
		return
	}
	g.addFiles(apps)
}

func (g *gui) pickFileOwn() {
	d := dialog.NewFileOpen(func(r fyne.URIReadCloser, err error) {
		if err != nil {
			dialog.ShowError(err, g.win)
			return
		}
		if r == nil {
			return // cancelled
		}
		p := r.URI().Path()
		r.Close()
		g.addFiles([]string{p})
	}, g.win)
	d.SetFilter(storage.NewExtensionFileFilter(appExtensions))
	if home, err := os.UserHomeDir(); err == nil {
		if l, err := storage.ListerForURI(storage.NewFileURI(filepath.Join(home, "Downloads"))); err == nil {
			d.SetLocation(l)
		}
	}
	d.Resize(fyne.NewSize(760, 520))
	d.Show()
}

// addFiles asks for a name for each file in turn and adds it.
func (g *gui) addFiles(paths []string) {
	if len(paths) == 0 {
		return
	}
	p, rest := paths[0], paths[1:]
	busy := dialog.NewCustomWithoutButtons("Reading "+filepath.Base(p), widget.NewProgressBarInfinite(), g.win)
	busy.Show()
	go func() {
		info, err := launcher.Inspect(p)
		fyne.Do(func() {
			busy.Hide()
			if err != nil {
				dialog.ShowError(err, g.win)
				g.addFiles(rest)
				return
			}
			g.confirmAdd(p, info, rest)
		})
	}()
}

func (g *gui) confirmAdd(p string, info *launcher.AppInfo, rest []string) {
	name := widget.NewEntry()
	name.SetText(g.store.SuggestName(info.Package))
	name.Validator = launcher.CheckName
	version := info.VersionName
	if version == "" {
		version = "?"
	}
	items := []*widget.FormItem{
		widget.NewFormItem("Name", name),
		widget.NewFormItem("Package", widget.NewLabel(info.Package)),
		widget.NewFormItem("Version", widget.NewLabel(version)),
		widget.NewFormItem("Runs with", widget.NewLabel(string(info.Runner))),
	}
	if info.Note != "" {
		note := widget.NewLabel(info.Note)
		note.Wrapping = fyne.TextWrapWord
		items = append(items, widget.NewFormItem("Note", note))
	}
	d := dialog.NewForm("Add "+filepath.Base(p), "Add", "Cancel", items, func(ok bool) {
		if !ok {
			g.addFiles(rest)
			return
		}
		busy := dialog.NewCustomWithoutButtons("Adding "+name.Text, widget.NewProgressBarInfinite(), g.win)
		busy.Show()
		go func() {
			_, err := g.store.Create(name.Text, p, info)
			fyne.Do(func() {
				busy.Hide()
				if err != nil {
					dialog.ShowError(err, g.win)
				}
				g.refresh()
				g.addFiles(rest)
			})
		}()
	}, g.win)
	d.Resize(fyne.NewSize(480, 0))
	d.Show()
}

// ---- the menu's actions

func (g *gui) showInfo(in *launcher.Instance) {
	lines := []string{
		"App: " + in.Title(),
		"Package: " + in.App.Package,
		fmt.Sprintf("Version: %s (%d)", in.App.VersionName, in.App.VersionCode),
		"Runs with: " + string(in.App.Runner),
	}
	if len(in.App.ABIs) > 0 {
		lines = append(lines, "Native code: "+strings.Join(in.App.ABIs, ", "))
	}
	if in.App.Note != "" {
		lines = append(lines, "Note: "+in.App.Note)
	}
	lines = append(lines, "Added: "+in.Added.Local().Format("2006-01-02 15:04"), "Folder: "+in.Dir())
	text := widget.NewLabel(strings.Join(lines, "\n"))
	text.Wrapping = fyne.TextWrapWord
	d := dialog.NewCustom(in.Name, "Close", text, g.win)
	d.Resize(fyne.NewSize(520, 0))
	d.Show()
}

const logTail = 256 << 10 // the end of the log is what matters

func readLogTail(p string) string {
	f, err := os.Open(p)
	if err != nil {
		return "(no log yet: this app has not run)"
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > logTail {
		f.Seek(-logTail, io.SeekEnd)
	}
	b, _ := io.ReadAll(f)
	return strings.ToValidUTF8(string(b), "?")
}

func (g *gui) showLog(in *launcher.Instance) {
	w := g.app.NewWindow("Log: " + in.Name)
	grid := widget.NewTextGridFromString(readLogTail(in.LogPath()))
	scroll := container.NewScroll(grid)
	reload := widget.NewButtonWithIcon("Reload", theme.ViewRefreshIcon(), func() {
		grid.SetText(readLogTail(in.LogPath()))
		scroll.ScrollToBottom()
	})
	folder := widget.NewButtonWithIcon("Open folder", theme.FolderOpenIcon(), func() { openFolder(filepath.Dir(in.LogPath()), w) })
	w.SetContent(container.NewBorder(container.NewHBox(reload, folder), nil, nil, nil, scroll))
	w.Resize(fyne.NewSize(900, 600))
	w.Show()
	scroll.ScrollToBottom()
}

func openFolder(dir string, parent fyne.Window) {
	if err := exec.Command("xdg-open", dir).Start(); err != nil {
		dialog.ShowError(fmt.Errorf("cannot open %s: %w", dir, err), parent)
	}
}

func (g *gui) askName(title, label, initial string, onOK func(string) error) {
	entry := widget.NewEntry()
	entry.SetText(initial)
	entry.Validator = launcher.CheckName
	d := dialog.NewForm(title, "OK", "Cancel", []*widget.FormItem{widget.NewFormItem(label, entry)}, func(ok bool) {
		if !ok {
			return
		}
		busy := dialog.NewCustomWithoutButtons(title, widget.NewProgressBarInfinite(), g.win)
		busy.Show()
		go func() {
			err := onOK(entry.Text)
			fyne.Do(func() {
				busy.Hide()
				if err != nil {
					dialog.ShowError(err, g.win)
				}
				g.refresh()
			})
		}()
	}, g.win)
	d.Resize(fyne.NewSize(420, 0))
	d.Show()
}

func (g *gui) clone(in *launcher.Instance) {
	g.askName("Clone "+in.Name, "New name", freeName(g.store, in.Name), func(n string) error {
		_, err := g.store.Clone(in.Name, n)
		return err
	})
}

// freeName is name-2, name-3 ... whichever is free.
func freeName(s *launcher.Store, name string) string {
	for i := 2; ; i++ {
		n := fmt.Sprintf("%s-%d", name, i)
		if launcher.CheckName(n) != nil {
			return "" // too long: the name field asks for another
		}
		if _, err := s.Get(n); errors.Is(err, launcher.ErrNotFound) {
			return n
		}
	}
}

func (g *gui) rename(in *launcher.Instance) {
	g.askName("Rename "+in.Name, "New name", in.Name, func(n string) error {
		if n == in.Name {
			return nil
		}
		return g.store.Rename(in.Name, n)
	})
}

func (g *gui) clearData(in *launcher.Instance) {
	dialog.ShowConfirm("Clear the data of "+in.Name+"?",
		"This deletes "+in.Name+"'s saves, logins and settings.\nThe app stays: its next start is like the first one after installing it."+keptBackups(in),
		func(ok bool) {
			if !ok {
				return
			}
			if err := g.store.ClearData(in.Name); err != nil {
				dialog.ShowError(err, g.win)
				return
			}
			dialog.ShowInformation("Data cleared", in.Name+" starts fresh next time.", g.win)
		}, g.win)
}

func (g *gui) remove(in *launcher.Instance) {
	dialog.ShowConfirm("Remove "+in.Name+"?",
		"This deletes "+in.Name+" with all its data (saves, logins).\nThe APK file you added stays where it is."+keptBackups(in),
		func(ok bool) {
			if !ok {
				return
			}
			if err := g.store.Remove(in.Name); err != nil {
				dialog.ShowError(err, g.win)
			}
			g.refresh()
		}, g.win)
}

// ---- the ARM64 emulator

func (g *gui) arm64Item(in *launcher.Instance) *fyne.MenuItem {
	item := fyne.NewMenuItem("ARM64 mode", func() {
		if _, err := g.store.SetArm64(in.Name, !in.Arm64); err != nil {
			dialog.ShowError(err, g.win)
			return
		}
		g.refresh()
	})
	item.Checked = in.Arm64
	item.Disabled = (!in.Arm64 && !launcher.CanArm64(in)) || launcher.OnlyArm64(in)
	return item
}

// cameraItem lets Roblox use the webcam, or not.
func (g *gui) cameraItem(in *launcher.Instance) *fyne.MenuItem {
	item := fyne.NewMenuItem("Allow camera", func() {
		on := !in.Camera
		if _, err := g.store.SetCamera(in.Name, on); err != nil {
			dialog.ShowError(err, g.win)
			return
		}
		g.refresh()
		if on {
			text := in.Name + " can use your webcam from its next start on.\nRoblox turns it on only when you turn on your camera in a game."
			if p := launcher.CameraProblem(); p != "" {
				text += "\n\n" + p
			}
			dialog.ShowInformation("Camera allowed", text, g.win)
		}
	})
	item.Checked = in.Camera
	item.Disabled = !launcher.CanCamera(in)
	return item
}

// drawSizeItem chooses between the full and a smaller picture, for Roblox.
func (g *gui) drawSizeItem(in *launcher.Instance) *fyne.MenuItem {
	item := fyne.NewMenuItem("Picture", nil)
	item.Disabled = !launcher.CanDrawSize(in)
	var sizes []*fyne.MenuItem
	for _, d := range launcher.DrawSizes {
		size := fyne.NewMenuItem(d.Name, func() {
			if _, err := g.store.SetDrawSize(in.Name, d.Name); err != nil {
				dialog.ShowError(err, g.win)
				return
			}
			g.refresh()
			dialog.ShowInformation("Picture: "+d.Name, in.Name+" uses it from its next start on.\nBalanced is less sharp and less work for the graphics chip.", g.win)
		})
		size.Checked = in.DrawPercent() == d.Percent
		sizes = append(sizes, size)
	}
	item.ChildMenu = fyne.NewMenu("", sizes...)
	return item
}

// showArm64 opens the emulator's window: its version and an Update button.
// With setupNow the update starts right away; then runs after it worked.
func (g *gui) showArm64(setupNow bool, then func()) {
	w := g.app.NewWindow("ARM64 emulator")
	status := widget.NewLabel("")
	status.Wrapping = fyne.TextWrapWord
	showStatus := func() {
		st := g.store.Arm64Status()
		if st.Installed {
			when := ""
			if st.Date != "" {
				when = " from " + st.Date
			}
			status.SetText(fmt.Sprintf("arm64emu %s%s\n%s", st.Commit, when, st.Subject))
		} else {
			status.SetText("Not set up yet. Apps in the ARM64 mode need it.")
		}
	}
	showStatus()
	out := widget.NewTextGrid()
	scroll := container.NewScroll(out)
	scroll.Hide()
	busy := widget.NewProgressBarInfinite()
	busy.Hide()
	var update *widget.Button
	update = widget.NewButtonWithIcon("Update", theme.DownloadIcon(), func() {
		update.Disable()
		busy.Show()
		scroll.Show()
		log := &guiWriter{show: func(s string) {
			out.SetText(s)
			scroll.ScrollToBottom()
		}}
		go func() {
			err := g.store.Arm64Download(log)
			fyne.Do(func() {
				busy.Hide()
				update.Enable()
				showStatus()
				if err != nil {
					dialog.ShowError(fmt.Errorf("the update did not work, the old version stays: %w", err), w)
					return
				}
				g.refresh()
				if then != nil {
					w.Close()
					then()
				}
			})
		}()
	})
	update.Importance = widget.HighImportance
	if !g.store.Arm64Status().Installed {
		update.SetText("Set up")
	}
	note := widget.NewLabel("Update downloads the newest arm64emu from GitHub, ready built, with rbxrt-arm64 " +
		"and dexvm. The old version is replaced only once the new one is complete.")
	note.Wrapping = fyne.TextWrapWord
	note.Importance = widget.LowImportance
	top := container.NewVBox(status, note, container.NewHBox(update), busy)
	w.SetContent(container.NewBorder(container.NewPadded(top), nil, nil, nil, scroll))
	w.Resize(fyne.NewSize(720, 480))
	w.Show()
	if setupNow {
		update.OnTapped()
	}
}

// showGetRoblox opens the window that downloads Roblox into a new instance.
func (g *gui) showGetRoblox() {
	w := g.app.NewWindow("Get Roblox")
	name := widget.NewEntry()
	name.SetText(g.store.SuggestName("com.roblox.client"))
	const pc, phone = "PC version (x86_64) - recommended: runs at full speed",
		"Phone version (ARM64) - newest, but emulated: much slower"
	version := widget.NewRadioGroup([]string{pc, phone}, nil)
	version.Required = true
	version.SetSelected(pc)
	note := widget.NewLabel("Every download (150 to 230 MB) is checked against Roblox's own signature, so only " +
		"the real Roblox gets in. Have a Roblox file already (.apk, .xapk)? Use \"Add app\" instead.")
	note.Wrapping = fyne.TextWrapWord
	note.Importance = widget.LowImportance
	out := widget.NewTextGrid()
	scroll := container.NewScroll(out)
	scroll.Hide()
	busy := widget.NewProgressBarInfinite()
	busy.Hide()
	var get *widget.Button
	get = widget.NewButtonWithIcon("Download", theme.DownloadIcon(), func() {
		get.Disable()
		name.Disable()
		version.Disable()
		busy.Show()
		scroll.Show()
		log := &guiWriter{show: func(s string) {
			out.SetText(s)
			scroll.ScrollToBottom()
		}}
		go func() {
			in, err := g.store.GetRoblox(strings.TrimSpace(name.Text), version.Selected == phone, log)
			fyne.Do(func() {
				busy.Hide()
				get.Enable()
				name.Enable()
				version.Enable()
				if err != nil {
					dialog.ShowError(err, w)
					return
				}
				g.refresh()
				msg := in.Name + " is ready: Roblox " + in.App.VersionName + "."
				if in.Arm64 && !g.store.Arm64Status().Installed {
					msg += "\nIt runs in the ARM64 mode: set up the ARM64 emulator before playing."
				}
				dialog.ShowInformation("Roblox is ready", msg, w)
			})
		}()
	})
	get.Importance = widget.HighImportance
	form := container.NewBorder(nil, nil, widget.NewLabel("Name"), get, name)
	top := container.NewVBox(version, note, form, busy)
	w.SetContent(container.NewBorder(container.NewPadded(top), nil, nil, nil, scroll))
	w.Resize(fyne.NewSize(720, 480))
	w.Show()
}

// guiWriter collects a command's output and shows its end in the window,
// at most a few times a second.
type guiWriter struct {
	show    func(string)
	mu      sync.Mutex
	buf     []byte
	pending bool
}

func (w *guiWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.buf = append(w.buf, p...)
	if len(w.buf) > 64<<10 {
		w.buf = append([]byte(nil), w.buf[len(w.buf)-32<<10:]...)
	}
	schedule := !w.pending
	w.pending = true
	w.mu.Unlock()
	if schedule {
		time.AfterFunc(200*time.Millisecond, func() {
			w.mu.Lock()
			text := string(w.buf)
			w.pending = false
			w.mu.Unlock()
			fyne.Do(func() { w.show(strings.ToValidUTF8(text, "?")) })
		})
	}
	return len(p), nil
}
