// Command apk-launcher keeps Android apps as instances and starts each with
// the runner that fits it (rbxrt, unityrt or dexvm). See internal/launcher.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"apk-launcher/internal/launcher"
)

const usage = `usage: apk-launcher [<command> ...]

  (no command)                             open the launcher's window
  add <app.apk|.apkm|.apks|.xapk> [name]   make an instance of an app
  get-roblox [--arm64] [name]              download Roblox (checked against Roblox's
                                           signature) and make an instance of it: the PC
                                           version (x86_64, recommended), or the phone
                                           version (--arm64, emulated: much slower)
  list                                     all instances, and which run
  info <name>                              what an instance is and where it lives
  run <name> [--detach]                    start it (--detach: in the background)
  stop <name>                              end a running instance
  clone <name> <new-name>                  a copy with its own data (a second account)
  rename <name> <new-name>
  import <app> <folder> [name]             add an app with the data of an old runner folder
                                           (moved in), e.g. ~/rbxrt-instance
  arm64 [update | build]                   show the ARM64 emulator's version; update: download
                                           the newest, ready built; build: clone and build it
  set-arm64 <name> on|off                  run an app in the ARM64 mode (Roblox)
  set-picture <name> default|balanced      balanced draws Roblox smaller than its window:
                                           less sharp, less work for the graphics chip
  set-camera <name> on|off                 let Roblox use the webcam (off unless you allow it)
  backup <name>                            save its progress, outside its folder (not Roblox)
  backups <name>                           list the backups of its app
  restore <name> <backup>|latest           go back to one; the progress so far is backed up first
  update-info <name>                       read the app's name and icon again
  clear-data <name>                        delete its data (saves, logins), keep the app
  remove <name>                            delete it with all its data
  log <name>                               the output of its last run

Instances are kept in ~/.local/share/apk-launcher/instances
($APK_LAUNCHER_HOME/instances if that is set).`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "apk-launcher: %v\n", err)
		if errors.Is(err, launcher.ErrArm64NotSetUp) {
			fmt.Fprintln(os.Stderr, "set it up with: apk-launcher arm64 update")
		}
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		fmt.Println(usage)
		return nil
	}
	if len(args) == 3 && args[0] == launcher.StopHelperCommand {
		pid, err := strconv.Atoi(args[2])
		if err != nil {
			return err
		}
		return launcher.StopHelper(args[1], pid)
	}
	s, err := launcher.OpenDefault()
	if err != nil {
		return err
	}
	if err := s.InstallBundled(); err != nil {
		return fmt.Errorf("setting up the programs that come with the AppImage: %w", err)
	}
	if len(args) == 0 || args[0] == "gui" {
		return runGUI(s)
	}
	cmd, rest := args[0], args[1:]
	need := func(n int, what string) error {
		if len(rest) != n {
			return fmt.Errorf("usage: apk-launcher %s %s", cmd, what)
		}
		return nil
	}
	switch cmd {
	case "add":
		if len(rest) < 1 || len(rest) > 2 {
			return fmt.Errorf("usage: apk-launcher add <app.apk> [name]")
		}
		name := ""
		if len(rest) == 2 {
			name = rest[1]
		}
		in, err := s.Add(rest[0], name)
		if err != nil {
			return err
		}
		fmt.Printf("added %s: %s %s, runs with %s\n", in.Name, in.Title(), in.App.VersionName, in.App.Runner)
		if in.App.Note != "" {
			fmt.Printf("note: %s\n", in.App.Note)
		}
		fmt.Printf("start it with: apk-launcher run %s\n", in.Name)
		return nil

	case "get-roblox":
		name, arm64 := "", false
		for _, a := range rest {
			switch {
			case a == "--arm64":
				arm64 = true
			case name == "" && a != "" && a[0] != '-':
				name = a
			default:
				return fmt.Errorf("usage: apk-launcher get-roblox [--arm64] [name]")
			}
		}
		in, err := s.GetRoblox(name, arm64, os.Stdout)
		if err != nil {
			return err
		}
		if in.App.Note != "" {
			fmt.Printf("note: %s\n", in.App.Note)
		}
		fmt.Printf("start it with: apk-launcher run %s\n", in.Name)
		return nil

	case "list":
		list, err := s.List()
		if err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Println("no instances yet: add one with apk-launcher add <app.apk>")
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tAPP\tVERSION\tRUNNER\tSTATE")
		for _, in := range list {
			state := "stopped"
			if pid := launcher.Pid(in); pid != 0 {
				state = fmt.Sprintf("running (pid %d)", pid)
			} else if launcher.Running(in) {
				state = "running"
			}
			runner := string(in.App.Runner)
			if in.Arm64 {
				runner += " (ARM64)"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", in.Name, in.Title(), in.App.VersionName, runner, state)
		}
		return w.Flush()

	case "info":
		if err := need(1, "<name>"); err != nil {
			return err
		}
		in, err := s.Get(rest[0])
		if err != nil {
			return err
		}
		fmt.Printf("name:     %s\napp:      %s\npackage:  %s\nversion:  %s (%d)\nrunner:   %s\n",
			in.Name, in.Title(), in.App.Package, in.App.VersionName, in.App.VersionCode, in.App.Runner)
		if len(in.App.ABIs) > 0 {
			fmt.Printf("native:   %s\n", strings.Join(in.App.ABIs, ", "))
		}
		if in.App.Note != "" {
			fmt.Printf("note:     %s\n", in.App.Note)
		}
		fmt.Printf("added:    %s\nfolder:   %s\napp file: %s\ndata:     %s\nlog:      %s\n",
			in.Added.Local().Format("2006-01-02 15:04"), in.Dir(), in.AppPath(), in.DataDir(), in.LogPath())
		if pid := launcher.Pid(in); pid != 0 {
			fmt.Printf("state:    running (pid %d)\n", pid)
		} else if launcher.Running(in) {
			fmt.Printf("state:    running (started from another launcher window)\n")
		} else {
			fmt.Printf("state:    stopped\n")
		}
		if cmd, err := launcher.Command(in); err == nil {
			fmt.Printf("command:  %s\n", strings.Join(cmd.Args, " "))
		} else {
			fmt.Printf("command:  %v\n", err)
		}
		return nil

	case "run":
		if len(rest) < 1 || len(rest) > 2 || (len(rest) == 2 && rest[1] != "--detach") {
			return fmt.Errorf("usage: apk-launcher run <name> [--detach]")
		}
		in, err := s.Get(rest[0])
		if err != nil {
			return err
		}
		if len(rest) == 2 {
			p, err := launcher.Start(in, nil, true)
			if err != nil {
				return err
			}
			fmt.Printf("%s started (pid %d); its output goes to %s\n", in.Name, p.Cmd.Process.Pid, in.LogPath())
			return nil
		}
		p, err := launcher.Start(in, os.Stdout, false)
		if err != nil {
			return err
		}
		// Ctrl-C reaches the runner too (same terminal); wait for it to end
		signal.Ignore(syscall.SIGINT)
		if err := p.Wait(); err != nil {
			var ee interface{ ExitCode() int }
			if errors.As(err, &ee) && ee.ExitCode() == -1 {
				return nil // ended by a signal: Ctrl-C or closing the window
			}
			return fmt.Errorf("%s ended: %v (log: %s)", in.Name, err, in.LogPath())
		}
		return nil

	case "stop":
		if err := need(1, "<name>"); err != nil {
			return err
		}
		in, err := s.Get(rest[0])
		if err != nil {
			return err
		}
		if err := launcher.Stop(in, 5*time.Second); err != nil {
			return err
		}
		fmt.Printf("%s stopped\n", in.Name)
		return nil

	case "clone":
		if err := need(2, "<name> <new-name>"); err != nil {
			return err
		}
		in, err := s.Clone(rest[0], rest[1])
		if err != nil {
			return err
		}
		fmt.Printf("%s is a copy of %s with its own data\n", in.Name, rest[0])
		return nil

	case "rename":
		if err := need(2, "<name> <new-name>"); err != nil {
			return err
		}
		if err := s.Rename(rest[0], rest[1]); err != nil {
			return err
		}
		fmt.Printf("%s is now %s\n", rest[0], rest[1])
		return nil

	case "import":
		if len(rest) < 2 || len(rest) > 3 {
			return fmt.Errorf("usage: apk-launcher import <app> <folder> [name]")
		}
		name := ""
		if len(rest) == 3 {
			name = rest[2]
		}
		in, err := s.Add(rest[0], name)
		if err != nil {
			return err
		}
		if err := s.ImportData(in.Name, rest[1]); err != nil {
			s.Remove(in.Name)
			return err
		}
		fmt.Printf("added %s (%s) with the data from %s\n", in.Name, in.Title(), rest[1])
		return nil

	case "arm64":
		if len(rest) == 1 && (rest[0] == "update" || rest[0] == "setup" || rest[0] == "build") {
			update := s.Arm64Download
			if rest[0] == "build" {
				update = s.BuildArm64
			}
			if err := update(os.Stdout); err != nil {
				return fmt.Errorf("the ARM64 emulator was not updated (the old one stays): %w", err)
			}
			return nil
		}
		if len(rest) != 0 {
			return fmt.Errorf("usage: apk-launcher arm64 [update | build]")
		}
		if st := s.Arm64Status(); st.Installed {
			when := ""
			if st.Date != "" {
				when = " from " + st.Date
			}
			fmt.Printf("arm64emu %s%s: %s\n", st.Commit, when, st.Subject)
		} else {
			fmt.Println("the ARM64 emulator is not set up: apk-launcher arm64 update")
		}
		return nil

	case "set-picture":
		if len(rest) != 2 {
			return fmt.Errorf("usage: apk-launcher set-picture <name> default|balanced")
		}
		in, err := s.SetDrawSize(rest[0], rest[1])
		if err != nil {
			return err
		}
		fmt.Printf("%s: picture %s from its next start on\n", in.Name, strings.ToLower(rest[1]))
		return nil

	case "set-camera":
		if len(rest) != 2 || (rest[1] != "on" && rest[1] != "off") {
			return fmt.Errorf("usage: apk-launcher set-camera <name> on|off")
		}
		in, err := s.SetCamera(rest[0], rest[1] == "on")
		if err != nil {
			return err
		}
		fmt.Printf("%s: camera %s from its next start on\n", in.Name, rest[1])
		if p := launcher.CameraProblem(); in.Camera && p != "" {
			fmt.Println(p)
		}
		return nil

	case "set-arm64":
		if len(rest) != 2 || (rest[1] != "on" && rest[1] != "off") {
			return fmt.Errorf("usage: apk-launcher set-arm64 <name> on|off")
		}
		in, err := s.SetArm64(rest[0], rest[1] == "on")
		if err != nil {
			return err
		}
		if in.Arm64 {
			fmt.Printf("%s runs in the ARM64 mode\n", in.Name)
			if !s.Arm64Status().Installed {
				fmt.Println("set the emulator up first: apk-launcher arm64 update")
			}
		} else {
			fmt.Printf("%s runs normally\n", in.Name)
		}
		return nil

	case "backup":
		if err := need(1, "<name>"); err != nil {
			return err
		}
		b, err := s.Backup(rest[0])
		if err != nil {
			return err
		}
		fmt.Printf("%s's progress is saved (%s): %s\n", rest[0], sizeText(b.Size), b.Path)
		return nil

	case "backups":
		if err := need(1, "<name>"); err != nil {
			return err
		}
		in, err := s.Get(rest[0])
		if err != nil {
			return err
		}
		list, err := s.Backups(in)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Printf("no backups yet: make one with apk-launcher backup %s\n", in.Name)
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "BACKUP\tVERSION\tSIZE\tMADE")
		for _, b := range list {
			made := "by you"
			if b.Auto {
				made = "before a restore"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", strings.TrimSuffix(filepath.Base(b.Path), ".zip"), b.Version, sizeText(b.Size), made)
		}
		return w.Flush()

	case "restore":
		if err := need(2, "<name> <backup>|latest"); err != nil {
			return err
		}
		in, err := s.Get(rest[0])
		if err != nil {
			return err
		}
		b, err := s.FindBackup(in, rest[1])
		if err != nil {
			return err
		}
		before, err := s.Restore(in.Name, b.Path)
		if err != nil {
			return err
		}
		fmt.Printf("%s is back at %s\n", in.Name, b.Time.Local().Format("2006-01-02 15:04"))
		if before != nil {
			fmt.Printf("the progress before that: %s\n", before.Path)
		}
		return nil

	case "update-info":
		if err := need(1, "<name>"); err != nil {
			return err
		}
		in, err := s.UpdateInfo(rest[0])
		if err != nil {
			return err
		}
		fmt.Printf("%s is %s %s\n", in.Name, in.Title(), in.App.VersionName)
		return nil

	case "clear-data":
		if err := need(1, "<name>"); err != nil {
			return err
		}
		if err := s.ClearData(rest[0]); err != nil {
			return err
		}
		fmt.Printf("%s's data is deleted: it starts like newly installed\n", rest[0])
		return nil

	case "remove":
		if err := need(1, "<name>"); err != nil {
			return err
		}
		if err := s.Remove(rest[0]); err != nil {
			return err
		}
		fmt.Printf("%s removed\n", rest[0])
		return nil

	case "log":
		if err := need(1, "<name>"); err != nil {
			return err
		}
		in, err := s.Get(rest[0])
		if err != nil {
			return err
		}
		f, err := os.Open(in.LogPath())
		if err != nil {
			return fmt.Errorf("%s has no log yet: it has not run", in.Name)
		}
		defer f.Close()
		_, err = io.Copy(os.Stdout, f)
		return err
	}
	return fmt.Errorf("unknown command %q\n%s", cmd, usage)
}
