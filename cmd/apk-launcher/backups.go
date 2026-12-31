package main

import (
	"fmt"
	"os"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"apk-launcher/internal/launcher"
)

// The window with an app's save backups.

func sizeText(n int64) string {
	if n < 1<<20 {
		return fmt.Sprintf("%d KB", (n+1023)>>10)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

// keptBackups is what the questions before deleting data add.
func keptBackups(in *launcher.Instance) string {
	if !launcher.CanBackup(in) {
		return ""
	}
	return "\nBackups you made with \"Save backups…\" stay."
}

func (g *gui) backupsItem(in *launcher.Instance) *fyne.MenuItem {
	item := fyne.NewMenuItem("Save backups…", func() { g.showBackups(in) })
	item.Disabled = !launcher.CanBackup(in)
	return item
}

func (g *gui) showBackups(in *launcher.Instance) {
	w := g.app.NewWindow("Save backups: " + in.Name)
	rows := container.NewVBox()
	busy := widget.NewProgressBarInfinite()
	busy.Hide()
	var backup *widget.Button
	var show func()

	// work runs one action at a time, and then says how it went
	work := func(do func() (title, text string, err error)) {
		busy.Show()
		backup.Disable()
		rows.Hide()
		go func() {
			title, text, err := do()
			fyne.Do(func() {
				busy.Hide()
				backup.Enable()
				rows.Show()
				show()
				if err != nil {
					dialog.ShowError(err, w)
				} else {
					dialog.ShowInformation(title, text, w)
				}
			})
		}()
	}
	backup = widget.NewButtonWithIcon("Back up now", theme.DocumentSaveIcon(), func() {
		work(func() (string, string, error) {
			b, err := g.store.Backup(in.Name)
			if err != nil {
				return "", "", err
			}
			return "Backed up", in.Name + "'s progress is saved (" + sizeText(b.Size) + ").", nil
		})
	})
	backup.Importance = widget.HighImportance

	row := func(b *launcher.Backup) fyne.CanvasObject {
		when := b.Time.Local().Format("2006-01-02 15:04:05")
		text := when + "  ·  " + sizeText(b.Size)
		if b.Version != "" {
			text += "  ·  " + b.Version
		}
		if b.Instance != in.Name {
			text += "  ·  from " + b.Instance
		}
		if b.Auto {
			text += "  ·  automatic"
		}
		label := widget.NewLabel(text)
		label.Truncation = fyne.TextTruncateEllipsis
		restore := widget.NewButtonWithIcon("Restore", theme.HistoryIcon(), func() {
			dialog.ShowConfirm("Go back to this backup?",
				in.Name+" goes back to "+when+".\nYour progress now is backed up first, so you can undo this.",
				func(ok bool) {
					if !ok {
						return
					}
					work(func() (string, string, error) {
						_, err := g.store.Restore(in.Name, b.Path)
						return "Restored", in.Name + " is back at " + when + ".", err
					})
				}, w)
		})
		del := widget.NewButtonWithIcon("", theme.DeleteIcon(), func() {
			dialog.ShowConfirm("Delete this backup?", "The backup from "+when+" is deleted for good.\nThe game's progress now stays.",
				func(ok bool) {
					if !ok {
						return
					}
					if err := os.Remove(b.Path); err != nil {
						dialog.ShowError(err, w)
					}
					show()
				}, w)
		})
		return container.NewBorder(nil, nil, nil, container.NewHBox(restore, del), label)
	}
	show = func() {
		rows.RemoveAll()
		list, err := g.store.Backups(in)
		if err != nil {
			dialog.ShowError(err, w)
		}
		for _, b := range list {
			rows.Add(row(b))
		}
		if len(list) == 0 {
			rows.Add(widget.NewLabel("No backups yet."))
		}
	}
	show()

	note := widget.NewLabel("A backup holds the game's progress and settings, not the game itself. It stays when you clear or " +
		"remove the app. Close the game before you back up or restore. Don't share backups: they can hold the game's login.")
	note.Wrapping = fyne.TextWrapWord
	folder := widget.NewButtonWithIcon("Open folder", theme.FolderOpenIcon(), func() {
		dir := g.store.BackupDir(in)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			dialog.ShowError(err, w)
			return
		}
		openFolder(dir, w)
	})
	top := container.NewVBox(note, container.NewHBox(backup, layout.NewSpacer(), folder), busy)
	w.SetContent(container.NewBorder(container.NewPadded(top), nil, nil, nil, container.NewVScroll(container.NewPadded(rows))))
	w.Resize(fyne.NewSize(660, 420))
	w.Show()
}
