package launcher

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Instance is one installed app with its own data.
type Instance struct {
	Name    string    `json:"name"`
	App     AppInfo   `json:"app"`
	AppFile string    `json:"appFile"` // the APK or bundle's file name in app/
	Added   time.Time `json:"added"`
	// Args are extra arguments for the runner, Env extra environment
	// variables ("KEY=value"); both may be empty.
	Args []string `json:"args,omitempty"`
	Env  []string `json:"env,omitempty"`
	// Arm64 runs the app's ARM64 libraries in the emulator (see arm64.go).
	Arm64 bool `json:"arm64,omitempty"`
	// DrawSize is the size Roblox draws at, in percent of its window (see
	// drawsize.go); 0 is full size.
	DrawSize int `json:"drawSize,omitempty"`
	// Camera lets Roblox use the webcam (see camera.go).
	Camera bool `json:"camera,omitempty"`

	dir string
}

// Dir is the instance's folder.
func (in *Instance) Dir() string { return in.dir }

// AppPath is the APK or bundle the instance runs.
func (in *Instance) AppPath() string { return filepath.Join(in.dir, "app", in.AppFile) }

// DataDir is the runner's folder: where the app keeps its files.
func (in *Instance) DataDir() string { return filepath.Join(in.dir, "data") }

// LogPath is the output of the last run (the one before is last.log.1).
func (in *Instance) LogPath() string { return filepath.Join(in.dir, "logs", "last.log") }

// IconPath is the app's icon (a PNG); it is missing when the app has none
// that can be drawn.
func (in *Instance) IconPath() string { return filepath.Join(in.dir, "icon.png") }

// Title is what to call the instance's app: its label, else its package.
func (in *Instance) Title() string {
	if in.App.Label != "" {
		return in.App.Label
	}
	return in.App.Package
}

// WindowTitle is what the app's window is called: the app's own name when
// known, with the instance's name when they differ ("Vector (vector-2)").
func (in *Instance) WindowTitle() string {
	if in.App.Label == "" || in.App.Label == in.Name {
		return in.Name
	}
	return in.App.Label + " (" + in.Name + ")"
}

// Store keeps instances as folders under Root.
type Store struct{ Root string }

// DefaultRoot is $XDG_DATA_HOME/apk-launcher/instances, or
// ~/.local/share/apk-launcher/instances; $APK_LAUNCHER_HOME/instances if set.
func DefaultRoot() (string, error) {
	if h := os.Getenv("APK_LAUNCHER_HOME"); h != "" {
		return filepath.Join(h, "instances"), nil
	}
	// in a Flatpak, XDG_DATA_HOME is the app's own ~/.var/app folder: the
	// Flatpak uses ~/.local/share/apk-launcher instead (it may), so it has the
	// same apps as the AppImage or a build of the source
	if d := os.Getenv("XDG_DATA_HOME"); d != "" && os.Getenv("FLATPAK_ID") == "" {
		return filepath.Join(d, "apk-launcher", "instances"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "apk-launcher", "instances"), nil
}

// OpenDefault is the store at DefaultRoot, created if missing.
func OpenDefault() (*Store, error) {
	root, err := DefaultRoot()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	return &Store{Root: root}, nil
}

var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// CheckName says why a name cannot be an instance's, or nil.
func CheckName(name string) error {
	if !validName.MatchString(name) {
		return fmt.Errorf("%q cannot be an instance name: use letters, digits, '.', '_' and '-' (up to 64, starting with a letter or digit)", name)
	}
	return nil
}

// ErrNotFound is returned for an instance that does not exist.
var ErrNotFound = errors.New("no such instance")

func (s *Store) path(name string) string { return filepath.Join(s.Root, name) }

// Get loads one instance.
func (s *Store) Get(name string) (*Instance, error) {
	if err := CheckName(name); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(s.path(name), "instance.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", name, ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	in := &Instance{}
	if err := json.Unmarshal(b, in); err != nil {
		return nil, fmt.Errorf("%s/instance.json: %w", name, err)
	}
	in.Name = name // the folder's name is the one that counts
	in.dir = s.path(name)
	// Instances added before unityrt had the ARM64 mode: an ARM-only Unity
	// game runs in it now
	if in.App.Runner == RunnerUnityrt && needsArm64(&in.App) {
		in.Arm64 = true
		if in.App.Note == oldUnityArm64Note {
			in.App.Note = unityArm64Note
		}
	}
	return in, nil
}

// List loads every instance, by name. Folders that are not instances are skipped.
func (s *Store) List() ([]*Instance, error) {
	ents, err := os.ReadDir(s.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []*Instance
	for _, e := range ents {
		if !e.IsDir() || CheckName(e.Name()) != nil {
			continue
		}
		in, err := s.Get(e.Name())
		if err != nil {
			continue
		}
		out = append(out, in)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

// Save writes an instance's instance.json.
func (s *Store) Save(in *Instance) error {
	b, err := json.MarshalIndent(in, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(in.dir, "instance.json.tmp")
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(in.dir, "instance.json"))
}

// SuggestName makes a free instance name from a package
// ("com.nekki.vector" -> "vector", then "vector-2" ...).
func (s *Store) SuggestName(pkg string) string {
	base := pkg
	if pkg == robloxPackage {
		base = "roblox"
	} else if i := strings.LastIndexByte(pkg, '.'); i >= 0 {
		base = pkg[i+1:]
	}
	base = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			return r
		}
		return '-'
	}, base)
	if CheckName(base) != nil {
		base = "app"
	}
	name := base
	for i := 2; s.exists(name); i++ {
		name = base + "-" + strconv.Itoa(i)
	}
	return name
}

func (s *Store) exists(name string) bool {
	_, err := os.Stat(s.path(name))
	return err == nil
}

// Add inspects an APK or bundle and makes a new instance of it. An empty
// name picks one from the package.
func (s *Store) Add(appPath, name string) (*Instance, error) {
	info, err := Inspect(appPath)
	if err != nil {
		return nil, err
	}
	if name == "" {
		name = s.SuggestName(info.Package)
	}
	return s.Create(name, appPath, info)
}

// Create makes an instance named name that runs appPath as info says. The
// app file is hard-linked into the instance when it is on the same disk (no
// space used), else copied.
func (s *Store) Create(name, appPath string, info *AppInfo) (*Instance, error) {
	if err := CheckName(name); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.Root, 0o755); err != nil {
		return nil, err
	}
	dir := s.path(name)
	if err := os.Mkdir(dir, 0o755); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("an instance named %s exists already", name)
		}
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(dir)
		}
	}()
	for _, sub := range []string{"app", "data", "logs"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0o755); err != nil {
			return nil, err
		}
	}
	file := filepath.Base(appPath)
	if err := linkOrCopy(appPath, filepath.Join(dir, "app", file)); err != nil {
		return nil, fmt.Errorf("copying %s: %w", file, err)
	}
	in := &Instance{Name: name, App: *info, AppFile: file, Added: time.Now().UTC().Truncate(time.Second), dir: dir}
	in.Arm64 = needsArm64(info) // an ARM-only Roblox runs only that way
	if info.icon != nil {
		writeIcon(info.icon, in.IconPath()) // without one the window shows a badge
	}
	if err := s.Save(in); err != nil {
		return nil, err
	}
	ok = true
	return in, nil
}

// Clone copies an instance with its data under a new name: the same app
// with a separate copy of its files (a second account, say).
func (s *Store) Clone(name, newName string) (*Instance, error) {
	src, err := s.Get(name)
	if err != nil {
		return nil, err
	}
	if err := CheckName(newName); err != nil {
		return nil, err
	}
	if Running(src) {
		return nil, fmt.Errorf("%s is running: stop it first, so its files are not copied halfway through a change", name)
	}
	dst := s.path(newName)
	if err := os.Mkdir(dst, 0o755); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("an instance named %s exists already", newName)
		}
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(dst)
		}
	}()
	// the app file is never changed: linked; the data is the clone's own: copied
	if err := os.Mkdir(filepath.Join(dst, "app"), 0o755); err != nil {
		return nil, err
	}
	if err := linkOrCopy(src.AppPath(), filepath.Join(dst, "app", src.AppFile)); err != nil {
		return nil, err
	}
	copyFile(src.IconPath(), filepath.Join(dst, "icon.png")) // there may be none
	if err := copyTree(src.DataDir(), filepath.Join(dst, "data")); err != nil {
		return nil, fmt.Errorf("copying the data: %w", err)
	}
	if err := os.Mkdir(filepath.Join(dst, "logs"), 0o755); err != nil {
		return nil, err
	}
	in := *src
	in.Name, in.dir, in.Added = newName, dst, time.Now().UTC().Truncate(time.Second)
	if err := s.Save(&in); err != nil {
		return nil, err
	}
	ok = true
	return &in, nil
}

// Rename gives an instance a new name.
func (s *Store) Rename(name, newName string) error {
	in, err := s.Get(name)
	if err != nil {
		return err
	}
	if err := CheckName(newName); err != nil {
		return err
	}
	if Running(in) {
		return fmt.Errorf("%s is running: stop it first", name)
	}
	if s.exists(newName) {
		return fmt.Errorf("an instance named %s exists already", newName)
	}
	if err := os.Rename(in.dir, s.path(newName)); err != nil {
		return err
	}
	in.Name, in.dir = newName, s.path(newName)
	return s.Save(in)
}

// UpdateInfo reads the instance's app again: its name, icon and runner, for
// instances added by an older apk-launcher. Its data is left alone.
func (s *Store) UpdateInfo(name string) (*Instance, error) {
	in, err := s.Get(name)
	if err != nil {
		return nil, err
	}
	info, err := Inspect(in.AppPath())
	if err != nil {
		return nil, err
	}
	in.App = *info
	if info.icon != nil {
		if err := writeIcon(info.icon, in.IconPath()); err != nil {
			return nil, err
		}
	}
	return in, s.Save(in)
}

// ImportData moves an existing data folder (from running a runner by hand,
// such as ~/rbxrt-instance) into an instance whose data is still empty. It
// is moved, not copied, so it has to be on the same disk.
func (s *Store) ImportData(name, src string) error {
	in, err := s.Get(name)
	if err != nil {
		return err
	}
	if Running(in) {
		return fmt.Errorf("%s is running: stop it first", name)
	}
	st, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("%s is not a folder", src)
	}
	if ents, err := os.ReadDir(in.DataDir()); err == nil && len(ents) > 0 {
		return fmt.Errorf("%s has data already", name)
	}
	if err := os.Remove(in.DataDir()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(src, in.DataDir()); err != nil {
		os.Mkdir(in.DataDir(), 0o755)
		var le *os.LinkError
		if errors.As(err, &le) && errors.Is(le.Err, syscall.EXDEV) {
			return fmt.Errorf("%s is on another disk than the instances: move it next to them first", src)
		}
		return err
	}
	return nil
}

// ClearData deletes an instance's data (saves, logins, settings, the
// runner's unpacked files) and keeps the app: the next start is like the
// first one after installing it.
func (s *Store) ClearData(name string) error {
	in, err := s.Get(name)
	if err != nil {
		return err
	}
	if Running(in) {
		return fmt.Errorf("%s is running: stop it first", name)
	}
	old := filepath.Join(in.dir, ".data-removing-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	if err := os.Rename(in.DataDir(), old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Mkdir(in.DataDir(), 0o755); err != nil {
		return err
	}
	return os.RemoveAll(old)
}

// Remove deletes an instance with all its data.
func (s *Store) Remove(name string) error {
	in, err := s.Get(name)
	if err != nil {
		return err
	}
	if Running(in) {
		return fmt.Errorf("%s is running: stop it first", name)
	}
	// move it aside first, so a half-deleted folder never looks like an instance
	trash := filepath.Join(s.Root, ".removing-"+name+"-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	if err := os.Rename(in.dir, trash); err != nil {
		return err
	}
	return os.RemoveAll(trash)
}

func linkOrCopy(src, dst string) error {
	if err := os.Link(src, dst); err == nil {
		return nil
	}
	return copyFile(src, dst)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, st.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	return out.Close()
}

// copyTree copies a folder: files, folders and symbolic links.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			info, err := d.Info()
			if err != nil {
				return err
			}
			return os.MkdirAll(target, info.Mode().Perm()|0o700)
		case d.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		case d.Type().IsRegular():
			return copyFile(p, target)
		}
		return nil // sockets, pipes: nothing to keep
	})
}
