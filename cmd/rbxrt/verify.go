package main

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"apk-launcher/internal/apk"
)

func cmdVerify(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: rbxrt verify <apk>")
	}
	trusted, err := apk.TrustedCertificates()
	if err != nil {
		return err
	}
	v, err := apk.Verify(args[0], trusted)
	if err != nil {
		return err
	}
	fmt.Printf("OK %s\n", args[0])
	fmt.Printf("  scheme:      APK Signature Scheme v%d\n", v.Scheme)
	fmt.Printf("  content hash: %s (whole-file integrity OK)\n", v.ContentHash)
	fmt.Printf("  cert sha256: %s\n", v.CertSHA256)
	fmt.Printf("  subject:     %s\n", v.Subject)
	if v.Issuer != "" && v.Issuer != v.Subject {
		fmt.Printf("  issuer:      %s\n", v.Issuer)
	}
	fmt.Printf("  serial:      %s\n", v.Serial)
	fmt.Printf("  valid:       %s .. %s\n", v.NotBefore.Format("2006-01-02"), v.NotAfter.Format("2006-01-02"))
	return nil
}

// cmdInspect shows who signed an APK and says plainly whether it is a genuine
// Roblox APK. Unlike verify it also reports APKs that are not Roblox's, with
// their certificate, so a person can see what they have before using it.
//
//	rbxrt inspect <apk>...
func cmdInspect(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: rbxrt inspect <apk>...")
	}
	trustedCerts, err := apk.TrustedCertificates()
	if err != nil {
		return err
	}
	bad := 0
	for i, path := range args {
		if i > 0 {
			fmt.Println()
		}
		if !inspectOne(path, trustedCerts) {
			bad++
		}
	}
	if bad > 0 {
		return fmt.Errorf("%d of %d APKs are not genuine Roblox APKs", bad, len(args))
	}
	return nil
}

// apkArchitectures lists the processor types (Android ABIs) an APK carries
// native code for, from its lib/<abi>/ folders, and whether the x86_64
// engine rbxrt runs is among them.
func apkArchitectures(path string) (abis []string, hasEngine bool, err error) {
	a, err := apk.OpenArchive(path)
	if err != nil {
		return nil, false, err
	}
	defer a.Close()
	seen := map[string]bool{}
	for _, name := range a.Entries() {
		rest, ok := strings.CutPrefix(name, "lib/")
		if !ok {
			continue
		}
		abi, file, ok := strings.Cut(rest, "/")
		if !ok || abi == "" || file == "" || seen[abi] {
			continue
		}
		seen[abi] = true
		abis = append(abis, abi)
	}
	sort.Strings(abis)
	return abis, a.Has("lib/x86_64/libroblox.so"), nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// inspectOne prints the report for one APK and reports whether it is genuine.
func inspectOne(path string, trustedCerts []string) bool {
	fmt.Println(path)
	abis, hasEngine, archErr := apkArchitectures(path)
	printArch := func() {
		switch {
		case archErr != nil:
			fmt.Printf("  processors:  unknown (%v)\n", archErr)
		case len(abis) == 0:
			fmt.Printf("  processors:  none (no native code in lib/)\n")
		default:
			fmt.Printf("  processors:  %s\n", strings.Join(abis, ", "))
		}
		if archErr == nil {
			if hasEngine {
				fmt.Printf("  engine:      lib/x86_64/libroblox.so present: runs on a normal PC\n")
			} else if len(abis) == 0 {
				fmt.Printf("  engine:      no Roblox engine: rbxrt cannot run it\n")
			} else if contains(abis, "x86_64") {
				fmt.Printf("  engine:      x86_64 code present, but no libroblox.so in it\n")
			} else {
				fmt.Printf("  engine:      no x86_64 code: phones only (ARM), rbxrt cannot run it\n")
			}
		}
	}
	v, trusted, err := apk.Examine(path, trustedCerts)
	if err != nil {
		printArch()
		fmt.Printf("  verdict:     NOT A VALID SIGNED APK\n")
		fmt.Printf("  reason:      %v\n", err)
		fmt.Printf("  meaning:     the file is damaged, unsigned, or was changed after it was signed.\n")
		fmt.Printf("               Do not use it.\n")
		return false
	}
	fmt.Printf("  signature:   APK Signature Scheme v%d, whole file intact (%s)\n", v.Scheme, v.ContentHash)
	fmt.Printf("  cert sha256: %s\n", v.CertSHA256)
	fmt.Printf("  signed by:   %s\n", v.Subject)
	if v.Issuer != "" && v.Issuer != v.Subject {
		fmt.Printf("  issuer:      %s\n", v.Issuer)
	}
	fmt.Printf("  serial:      %s\n", v.Serial)
	fmt.Printf("  valid:       %s .. %s\n", v.NotBefore.Format("2006-01-02"), v.NotAfter.Format("2006-01-02"))
	printArch()
	if trusted {
		fmt.Printf("  verdict:     GENUINE ROBLOX APK\n")
		if hasEngine {
			fmt.Printf("  meaning:     signed with Roblox's own certificate and not modified. rbxrt will run it.\n")
		} else {
			fmt.Printf("  meaning:     signed with Roblox's own certificate and not modified, but it has no\n")
			fmt.Printf("               x86_64 engine, so rbxrt cannot run it: get the universal APK.\n")
		}
		return true
	}
	fmt.Printf("  verdict:     NOT A ROBLOX APK\n")
	fmt.Printf("  meaning:     the file is intact, but it was signed by someone else, not Roblox.\n")
	fmt.Printf("               A Roblox APK signed by another key has been unpacked, changed and\n")
	fmt.Printf("               re-signed (a \"modded\" APK): it can contain cheats or malware.\n")
	fmt.Printf("               rbxrt will not run it.\n")
	return false
}

var _ = os.Args
