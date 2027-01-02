package launcher

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Backups of an app's saves: zip files in backups/<package>/ beside the
// instances folder. They stay when the instance is cleared, renamed or removed,
// and every instance of the same app can use them. backup.json in the zip says
// what it is, data/ holds the files. What the runner unpacks from the app or can
// make again (libraries, caches) is left out, and kept as it is by a restore.

// Backup is one saved state of an app.
type Backup struct {
	Package  string    `json:"package"`
	Instance string    `json:"instance"` // whose data it was
	Version  string    `json:"version,omitempty"`
	Time     time.Time `json:"time"`
	// Auto: made by Restore from the data it replaced
	Auto bool `json:"auto,omitempty"`

	Path string `json:"-"`
	Size int64  `json:"-"` // of the zip file
}

const (
	backupInfoFile = "backup.json"
	backupDataDir  = "data/"
	keepAuto       = 3 // the newest automatic backups of an app; older ones go
)

// notSaves are the folders in an instance's data that a backup leaves out.
var notSaves = []string{"lib", "apks", "cache", "external/il2cpp"}

// CanBackup says whether an instance's progress is in its data. Roblox keeps it
// on its servers: a backup would only hold a copy of the login.
func CanBackup(in *Instance) bool { return in.App.Runner != RunnerRbxrt }

func checkBackup(in *Instance) error {
	if !CanBackup(in) {
		return fmt.Errorf("%s is Roblox: your progress is on Roblox's servers, there is nothing to back up", in.Name)
	}
	return nil
}

// BackupDir is where the backups of an instance's app are.
func (s *Store) BackupDir(in *Instance) string {
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' {
			return r
		}
		return '-'
	}, in.App.Package)
	if name = strings.TrimLeft(name, ".-"); name == "" {
		name = "app"
	}
	if len(name) > 200 {
		name = name[:200]
	}
	return filepath.Join(filepath.Dir(s.Root), "backups", name)
}

// Backups lists the backups of an instance's app, the newest first. Files that
// are none are skipped.
func (s *Store) Backups(in *Instance) ([]*Backup, error) {
	dir := s.BackupDir(in)
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []*Backup
	for _, e := range ents {
		if filepath.Ext(e.Name()) != ".zip" {
			continue
		}
		b, err := ReadBackup(filepath.Join(dir, e.Name()))
		if err == nil && b.Package == in.App.Package {
			out = append(out, b)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	return out, nil
}

// ReadBackup reads what a backup file is.
func ReadBackup(file string) (*Backup, error) {
	z, err := zip.OpenReader(file)
	if err != nil {
		return nil, fmt.Errorf("%s is not a backup: %w", filepath.Base(file), err)
	}
	defer z.Close()
	b, err := backupInfo(&z.Reader)
	if err != nil {
		return nil, fmt.Errorf("%s is not a backup: %w", filepath.Base(file), err)
	}
	b.Path = file
	if st, err := os.Stat(file); err == nil {
		b.Size = st.Size()
	}
	return b, nil
}

func backupInfo(z *zip.Reader) (*Backup, error) {
	f, err := z.Open(backupInfoFile)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b := &Backup{}
	if err := json.NewDecoder(io.LimitReader(f, 64<<10)).Decode(b); err != nil {
		return nil, err
	}
	if b.Package == "" {
		return nil, errors.New("it does not say which app it is of")
	}
	return b, nil
}

// lockStopped holds the instance's lock, so it cannot start while its files are
// read or replaced; it fails when the instance runs.
func lockStopped(in *Instance) (*os.File, error) {
	lock, err := lockRun(in)
	if err == nil && Pid(in) != 0 { // started by a launcher from before run.lock
		lock.Close()
		err = errors.New("running")
	}
	if err != nil {
		if Running(in) {
			return nil, fmt.Errorf("%s is running: stop it first, so its files are not caught halfway through a change", in.Name)
		}
		return nil, err
	}
	return lock, nil
}

// Backup saves an instance's progress to a new backup.
func (s *Store) Backup(name string) (*Backup, error) {
	in, err := s.Get(name)
	if err != nil {
		return nil, err
	}
	if err := checkBackup(in); err != nil {
		return nil, err
	}
	lock, err := lockStopped(in)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	b, err := s.writeBackup(in, false)
	if err == nil && b == nil {
		err = fmt.Errorf("%s has saved nothing yet: play it first", name)
	}
	return b, err
}

// writeBackup makes the zip file; nil when there are no files to save. The
// caller holds the instance's lock.
func (s *Store) writeBackup(in *Instance, auto bool) (_ *Backup, err error) {
	files, err := saveFiles(in.DataDir())
	if err != nil || len(files) == 0 {
		return nil, err
	}
	dir := s.BackupDir(in)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// saves can hold a game's login: for this user only (CreateTemp makes it so)
	tmp, err := os.CreateTemp(dir, ".new-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		tmp.Close()
		os.Remove(tmp.Name())
	}()
	b := &Backup{Package: in.App.Package, Instance: in.Name, Version: in.App.VersionName, Time: time.Now().UTC(), Auto: auto}
	z := zip.NewWriter(tmp)
	info, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return nil, err
	}
	w, err := z.Create(backupInfoFile)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(append(info, '\n')); err != nil {
		return nil, err
	}
	for _, rel := range files {
		if err := addToZip(z, filepath.Join(in.DataDir(), rel), backupDataDir+filepath.ToSlash(rel)); err != nil {
			return nil, fmt.Errorf("saving %s: %w", rel, err)
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	if err := tmp.Sync(); err != nil {
		return nil, err
	}
	if st, err := tmp.Stat(); err == nil {
		b.Size = st.Size()
	}
	base := b.Time.Local().Format("2006-01-02_15-04-05") + "_" + in.Name
	if auto {
		base += "_before-restore"
	}
	for i := 1; ; i++ {
		b.Path = filepath.Join(dir, base+".zip")
		if i > 1 {
			b.Path = filepath.Join(dir, base+"_"+strconv.Itoa(i)+".zip")
		}
		err := os.Link(tmp.Name(), b.Path) // unlike a rename, never replaces a file
		if err == nil {
			return b, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
}

// saveFiles lists the regular files below dir that belong in a backup.
func saveFiles(dir string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if d.IsDir() && isNotSave(filepath.ToSlash(rel)) {
			return filepath.SkipDir
		}
		if d.Type().IsRegular() {
			out = append(out, rel)
		}
		return nil
	})
	return out, err
}

// isNotSave: rel (with slashes) is one of notSaves or in one.
func isNotSave(rel string) bool {
	for _, n := range notSaves {
		if rel == n || strings.HasPrefix(rel, n+"/") {
			return true
		}
	}
	return false
}

func addToZip(z *zip.Writer, file, name string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	h, err := zip.FileInfoHeader(st)
	if err != nil {
		return err
	}
	h.Name, h.Method = name, zip.Deflate
	w, err := z.CreateHeader(h)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, f)
	return err
}

// Restore puts a backup in place of an instance's progress. What was there is
// backed up first and returned (nil when there was nothing). The backup is
// unpacked and checked completely before anything is replaced.
func (s *Store) Restore(name, file string) (*Backup, error) {
	in, err := s.Get(name)
	if err != nil {
		return nil, err
	}
	if err := checkBackup(in); err != nil {
		return nil, err
	}
	b, err := ReadBackup(file)
	if err != nil {
		return nil, err
	}
	if b.Package != in.App.Package {
		return nil, fmt.Errorf("this backup is of another app (%s), not of %s (%s)", b.Package, name, in.App.Package)
	}
	lock, err := lockStopped(in)
	if err != nil {
		return nil, err
	}
	defer lock.Close()

	fresh, err := os.MkdirTemp(in.dir, ".restoring-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(fresh)
	if err := os.Chmod(fresh, 0o755); err != nil {
		return nil, err
	}
	if err := unpackBackup(file, fresh); err != nil {
		return nil, fmt.Errorf("the backup is damaged, nothing was changed: %w", err)
	}
	before, err := s.writeBackup(in, true)
	if err != nil {
		return nil, fmt.Errorf("the progress so far could not be backed up, nothing was changed: %w", err)
	}

	old := filepath.Join(in.dir, ".data-replaced-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	if err := os.Rename(in.DataDir(), old); err != nil {
		return nil, err
	}
	if err := os.Rename(fresh, in.DataDir()); err != nil {
		os.Rename(old, in.DataDir())
		return nil, err
	}
	// the unpacked libraries and caches stay; one that cannot be moved is made
	// again by the next start
	for _, n := range notSaves {
		to := filepath.Join(in.DataDir(), filepath.FromSlash(n))
		if _, err := os.Lstat(filepath.Join(old, filepath.FromSlash(n))); err == nil {
			os.MkdirAll(filepath.Dir(to), 0o755)
			os.Rename(filepath.Join(old, filepath.FromSlash(n)), to)
		}
	}
	os.RemoveAll(old)
	if before != nil {
		s.dropOldAuto(in)
	}
	return before, nil
}

// unpackBackup writes a backup's files into dir.
func unpackBackup(file, dir string) error {
	z, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer z.Close()
	n := 0
	for _, f := range z.File {
		rel, ok := strings.CutPrefix(f.Name, backupDataDir)
		if !ok || rel == "" || strings.HasSuffix(rel, "/") {
			continue
		}
		// a file from elsewhere must not write outside the folder
		if !filepath.IsLocal(rel) || path.Clean(rel) != rel || strings.Contains(rel, `\`) || !f.Mode().IsRegular() {
			return fmt.Errorf("odd file name %q", f.Name)
		}
		if isNotSave(rel) {
			continue // no libraries out of a backup: they are code
		}
		if err := unpackFile(f, filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		n++
	}
	if n == 0 {
		return errors.New("it holds no files")
	}
	return nil
}

func unpackFile(f *zip.File, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	w, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, f.Mode().Perm()|0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(w, r); err != nil { // checks the file's checksum too
		w.Close()
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return os.Chtimes(to, f.Modified, f.Modified)
}

// dropOldAuto deletes all but the newest automatic backups of an app.
func (s *Store) dropOldAuto(in *Instance) {
	list, err := s.Backups(in)
	if err != nil {
		return
	}
	n := 0
	for _, b := range list {
		if !b.Auto {
			continue
		}
		if n++; n > keepAuto {
			os.Remove(b.Path)
		}
	}
}

// FindBackup finds a backup of an instance's app by its file name (with or
// without .zip), "latest", or the path of a backup file.
func (s *Store) FindBackup(in *Instance, which string) (*Backup, error) {
	list, err := s.Backups(in)
	if err != nil {
		return nil, err
	}
	for _, b := range list {
		if base := filepath.Base(b.Path); which == base || which+".zip" == base || (which == "latest" && !b.Auto) {
			return b, nil
		}
	}
	if strings.ContainsRune(which, '/') || filepath.Ext(which) == ".zip" {
		return ReadBackup(which)
	}
	return nil, fmt.Errorf("%s has no backup %q", in.Name, which)
}
