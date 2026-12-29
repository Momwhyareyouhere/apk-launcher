package launcher

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
)

// GetRoblox downloads the newest Roblox and makes an instance of it (name ""
// picks one). rbxrt does the download (rbxrt fetch): it checks Roblox's own
// signature on every part, so nothing else ever gets in. It asks for the PC
// (x86_64) version first; the mirror has had only the phone version lately,
// which then comes instead and runs in the ARM64 mode. Progress goes to w.
func (s *Store) GetRoblox(name string, w io.Writer) (*Instance, error) {
	if name == "" {
		name = s.SuggestName(robloxPackage)
	}
	if err := CheckName(name); err != nil {
		return nil, err
	}
	if _, err := os.Stat(s.path(name)); err == nil {
		return nil, fmt.Errorf("an instance named %s exists already", name)
	}
	prog, err := FindRunner(RunnerRbxrt)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.Root, 0o755); err != nil {
		return nil, err
	}
	// the download goes to a folder beside the instances (same disk: the
	// files are moved, not copied), and becomes an instance only when complete
	tmp, err := os.MkdirTemp(s.Root, ".roblox-download-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	out := crToNewline{w}
	fetch := func(args ...string) error {
		cmd := exec.Command(prog, append([]string{"fetch", tmp}, args...)...)
		cmd.Stdout, cmd.Stderr = out, out
		return cmd.Run()
	}
	fmt.Fprintf(w, "== the PC version\n")
	if err := fetch(); err != nil {
		fmt.Fprintf(w, "\n== the phone version (it runs in the ARM64 mode)\n")
		if err := fetch("--arm64"); err != nil {
			return nil, fmt.Errorf("the download did not work: %w (more in the window's log)", err)
		}
	}
	base := filepath.Join(tmp, "base.apk")
	info, err := Inspect(base)
	if err != nil {
		return nil, err
	}
	if info.Package != robloxPackage {
		return nil, fmt.Errorf("the download is %s, not Roblox", info.Package)
	}
	// Roblox comes in parts: the engine is in split.<abi>.apk, which Inspect
	// of the base part does not see
	splits, _ := filepath.Glob(filepath.Join(tmp, "split.*.apk"))
	for _, sp := range splits {
		abi := filepath.Base(sp)
		abi = abi[len("split.") : len(abi)-len(".apk")]
		if abi == "arm64-v8a" || abi == "x86_64" {
			info.ABIs = append(info.ABIs, abi)
		}
	}
	if needsArm64(info) {
		info.Note = "only ARM64 libraries: it runs in the ARM64 mode (the emulator, much more slowly)"
	}
	in, err := s.Create(name, base, info)
	if err != nil {
		return nil, err
	}
	// rbxrt keeps Roblox in the data folder (base.apk and its parts): moved
	// there, a start needs no --apk and checks them again
	parts := append([]string{base}, splits...)
	for _, p := range parts {
		if err := os.Rename(p, filepath.Join(in.DataDir(), filepath.Base(p))); err != nil {
			return nil, err
		}
	}
	fmt.Fprintf(w, "\n%s is ready: Roblox %s\n", in.Name, info.VersionName)
	return in, nil
}

// crToNewline passes output on with carriage returns as line ends, so
// rbxrt's progress line shows as lines in a log.
type crToNewline struct{ w io.Writer }

func (c crToNewline) Write(p []byte) (int, error) {
	if _, err := c.w.Write(bytes.ReplaceAll(p, []byte("\r"), []byte("\n"))); err != nil {
		return 0, err
	}
	return len(p), nil
}
