package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"apk-launcher/internal/apk"
	"apk-launcher/internal/fetch"
)

// An instance directory holds everything one Roblox installation needs:
//
//	<instance>/base.apk                   the client, verified before every use
//	<instance>/split.<abi>.apk            the engine's APK, if base.apk has no
//	                                      engine (2.750 and newer); verified too
//	<instance>/lib/<abi>/libroblox.so     the engine, extracted from one of them
//	<instance>/data/                      app data: assets, caches, logs
//
// rbxrt fetch fills in the APKs; rbxrt run fetches it on first use.

func instanceAPK(dir string) string { return filepath.Join(dir, "base.apk") }

// The engine inside the APK for each mode
const (
	x86Engine   = "lib/x86_64/libroblox.so"
	arm64Engine = "lib/arm64-v8a/libroblox.so"
)

func instanceLib(dir string) string  { return filepath.Join(dir, "lib", "x86_64", "libroblox.so") }
func instanceData(dir string) string { return filepath.Join(dir, "data") }

const fetchUsage = "usage: rbxrt fetch <instance-dir> [--arm64]"

// cmdFetch downloads the latest Roblox client into an instance directory, with
// the x86_64 engine or (--arm64) the one for the ARM64 mode.
//
//	rbxrt fetch <instance-dir> [--arm64]
func cmdFetch(args []string) error {
	dir, engine := "", x86Engine
	for _, a := range args {
		switch {
		case a == "--arm64":
			engine = arm64Engine
		case dir == "" && a != "" && a[0] != '-':
			dir = a
		default:
			return errors.New(fetchUsage)
		}
	}
	if dir == "" {
		return errors.New(fetchUsage)
	}
	return fetchInto(dir, engine)
}

func fetchInto(dir, engine string) error {
	dest := instanceAPK(dir)
	fmt.Printf("fetch: downloading the latest %s for %s from the mirror (%s)\n", fetch.Package, fetch.EngineABI(engine), fetch.MirrorURL(fetch.Package))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	o := fetch.Options{Progress: progressPrinter(os.Stderr), Engine: engine}
	if engine == x86Engine {
		o.Fallback = fetch.UniversalURL(fetch.Package)
	}
	r, err := fetch.Download(ctx, dest, o)
	fmt.Fprintln(os.Stderr)
	var none *fetch.NoEngineError
	if errors.As(err, &none) && engine == x86Engine {
		return fmt.Errorf("the mirror has no newer PC (x86_64) version: %w. Nothing was changed. "+
			"If you have an x86_64 Roblox APK or bundle (.xapk, .apkm, .apks), use it with: rbxrt run %s --apk <file>. "+
			"The phone version runs in the ARM64 mode: rbxrt-arm64 arm64 %s", err, dir, dir)
	}
	if err != nil {
		return err
	}
	if engine == x86Engine && r.VersionCode == fetch.LastUniversal {
		fmt.Printf("fetch: the mirror has no PC (x86_64) engine for newer versions: this is the last one that has it\n")
	}
	fmt.Printf("fetch: %s %s (code %d), %d MB\n", fetch.Package, r.VersionName, r.VersionCode, r.Size>>20)
	fmt.Printf("fetch: signature v%d OK, certificate %s (%s)\n", r.Verification.Scheme, r.Verification.CertSHA256, r.Verification.Subject)
	fmt.Printf("fetch: sha256 of the download %s\n", r.SHA256)
	fmt.Printf("fetch: saved %s\n", r.Path)
	if r.SplitPath != "" {
		fmt.Printf("fetch: saved %s (the engine; signature OK)\n", r.SplitPath)
	}
	return nil
}

func progressPrinter(w io.Writer) func(done, total int64) {
	return func(done, total int64) {
		if total > 0 {
			fmt.Fprintf(w, "\rfetch: %d / %d MB (%d%%)", done>>20, total>>20, done*100/total)
		} else {
			fmt.Fprintf(w, "\rfetch: %d MB", done>>20)
		}
	}
}

const runUsage = "usage: rbxrt run <instance-dir> [--update | --apk <file.apk>]"

// cmdRun launches a Roblox instance: it fetches the client on first use,
// verifies it, extracts the x86_64 engine, and boots it in a window until it
// is stopped (Ctrl-C). With --apk it uses an APK file the user already has
// instead of downloading one.
//
//	rbxrt run <instance-dir> [--update | --apk <file.apk>]
func cmdRun(args []string) error {
	var dir, ownAPK string
	update := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--update":
			update = true
		case a == "--apk":
			if i+1 >= len(args) || args[i+1] == "" {
				return fmt.Errorf("--apk needs a file: %s", runUsage)
			}
			i++
			ownAPK = args[i]
		case strings.HasPrefix(a, "--apk="):
			ownAPK = strings.TrimPrefix(a, "--apk=")
		case dir == "" && a != "" && a[0] != '-':
			dir = a
		default:
			return fmt.Errorf(runUsage)
		}
	}
	if dir == "" {
		return fmt.Errorf(runUsage)
	}
	if update && ownAPK != "" {
		return fmt.Errorf("--update downloads a new APK and --apk uses your own: pick one")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	apkPath := instanceAPK(dir)
	if ownAPK != "" {
		if err := importAPK(ownAPK, apkPath, x86Engine); err != nil {
			return err
		}
	}
	if update {
		if err := fetchInto(dir, x86Engine); err != nil {
			return err
		}
	} else if err := fetchIfMissing(dir, x86Engine); err != nil {
		return err
	}

	// Verify on every launch: the file on disk is what runs.
	trusted, err := apk.TrustedCertificates()
	if err != nil {
		return err
	}
	v, err := apk.Verify(apkPath, trusted)
	if err != nil {
		return fmt.Errorf("%s: %w", apkPath, err)
	}
	fmt.Printf("run: %s verified (signature v%d, Roblox certificate)\n", apkPath, v.Scheme)

	lib, err := extractEngine(apkPath, x86Engine, instanceLib(dir), trusted)
	if err != nil {
		return err
	}

	// The launch reads its inputs from the environment (see the README's
	// boot inputs); an explicit setting by the user wins.
	setDefault := func(k, v string) {
		if os.Getenv(k) == "" {
			os.Setenv(k, v)
		}
	}
	setDefault("RBXRT_APK", apkPath)
	setDefault("RBXRT_DATA", instanceData(dir))
	setDefault("RBXRT_BOOT", "1")
	if os.Getenv("RBXRT_LAUNCH_HOLD_SECS") == "" {
		holdForever = true
	}
	// Quit on Ctrl-C / SIGTERM. Relying on Go's default disposition is not
	// enough once engine threads run: the signal can land on a thread that
	// is executing guest code, and the default exit never happens. A
	// subscribed signal is delivered to this goroutine instead.
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt, syscall.SIGTERM)
	go func() {
		s := <-quit
		fmt.Printf("\nrun: %v received, quitting\n", s)
		code := 130 // 128 + SIGINT
		if s == syscall.SIGTERM {
			code = 143
		}
		os.Exit(code)
	}()
	return cmdLoad([]string{lib, "--launch"})
}

// importAPK checks an APK the user supplies and copies it into the instance
// as base.apk, so later runs use it too. It must pass the same checks as a
// downloaded one: an intact signature by Roblox's certificate (a modified or
// re-signed APK is refused) and the engine the mode needs inside (engine:
// lib/x86_64/libroblox.so for the normal mode, the arm64-v8a one for ARM64).
func importAPK(src, dst, engine string) error {
	src, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	if same, _ := sameFile(src, dst); same {
		return nil // already the instance's own APK
	}
	trusted, err := apk.TrustedCertificates()
	if err != nil {
		return err
	}
	if isBundle(src) {
		r, err := fetch.InstallBundle(src, dst, engine, fetch.Package, trusted)
		if err != nil {
			return fmt.Errorf("%s: %w", src, err)
		}
		fmt.Printf("run: using Roblox %s from your bundle (signatures OK); later runs use it without --apk\n", r.VersionName)
		return nil
	}
	v, err := apk.Verify(src, trusted)
	if err != nil {
		return fmt.Errorf("%s is not an unmodified Roblox APK: %w", src, err)
	}
	a, err := apk.OpenArchive(src)
	if err != nil {
		return err
	}
	hasEngine := a.Has(engine)
	a.Close()
	if !hasEngine {
		if engine == x86Engine {
			return fmt.Errorf("%s has no %s: rbxrt needs the x86_64 (universal) APK, not an ARM-only one (that one runs with rbxrt-arm64 arm64)", src, engine)
		}
		return fmt.Errorf("%s has no %s", src, engine)
	}
	fmt.Printf("run: %s verified (signature v%d, Roblox certificate)\n", src, v.Scheme)

	// Copy beside the destination and rename, so an interrupted copy never
	// leaves a broken base.apk behind.
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".partial"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return err
	}
	fmt.Printf("run: using your APK; copied to %s (later runs use it without --apk)\n", dst)
	return nil
}

// sameFile reports whether a and b are the same file on disk.
func sameFile(a, b string) (bool, error) {
	ai, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	bi, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(ai, bi), nil
}

// isBundle reports whether path is an app bundle (a zip of APKs: .xapk, .apkm,
// .apks), not an APK.
func isBundle(path string) bool {
	a, err := apk.OpenArchive(path)
	if err != nil {
		return false
	}
	defer a.Close()
	if a.Has("AndroidManifest.xml") {
		return false
	}
	for _, e := range a.Entries() {
		if strings.HasSuffix(e, ".apk") && !strings.Contains(e, "/") {
			return true
		}
	}
	return false
}

// fetchIfMissing downloads the client if the instance has none, or has one
// without the engine (what `fetch` saved from 2.750 on before it knew split apps).
func fetchIfMissing(dir, engine string) error {
	base := instanceAPK(dir)
	if _, err := os.Stat(base); errors.Is(err, os.ErrNotExist) {
		fmt.Printf("run: no client in %s yet\n", dir)
		return fetchInto(dir, engine)
	}
	if src, err := engineSource(base, engine); err != nil || src != "" {
		return err
	}
	fmt.Printf("run: the client in %s has no %s engine\n", dir, fetch.EngineABI(engine))
	return fetchInto(dir, engine)
}

// engineSource is the instance's APK that holds the engine: base.apk or the
// split APK next to it, "" if there is none.
func engineSource(base, engine string) (string, error) {
	a, err := apk.OpenArchive(base)
	if err != nil {
		return "", err
	}
	has := a.Has(engine)
	a.Close()
	if has {
		return base, nil
	}
	split := fetch.SplitPath(base, engine)
	if _, err := os.Stat(split); errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	return split, nil
}

// extractEngine writes the engine from the instance's APKs to dst, unless dst
// is already newer than the APK it comes from. base has been verified; a split
// APK is verified here. The file is written beside dst and renamed, so an
// interrupted extraction never leaves a partial library behind.
func extractEngine(base, engine, dst string, trusted []string) (string, error) {
	src, err := engineSource(base, engine)
	if err != nil {
		return "", err
	}
	if src == "" {
		return "", fmt.Errorf("%s has no %s, and there is no %s", base, engine, filepath.Base(fetch.SplitPath(base, engine)))
	}
	if src != base {
		if err := fetch.CheckSplit(base, src, trusted); err != nil {
			return "", fmt.Errorf("%s: %w", src, err)
		}
		fmt.Printf("run: %s verified (Roblox certificate)\n", src)
	}
	ai, err := os.Stat(src)
	if err != nil {
		return "", err
	}
	if li, err := os.Stat(dst); err == nil && li.ModTime().After(ai.ModTime()) && li.Size() > 0 {
		return dst, nil
	}
	a, err := apk.OpenArchive(src)
	if err != nil {
		return "", err
	}
	defer a.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	tmp := dst + ".partial"
	if err := a.Extract(engine, tmp); err != nil {
		os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return "", err
	}
	fmt.Printf("run: extracted %s\n", dst)
	return dst, nil
}
