package main

import (
	"fmt"
	"os"
	"strings"

	"apk-launcher/internal/hostabi"
)

// buildProfile describes the engine build being run. Roblox builds are
// identified by the exact version string the engine embeds
// (engine.Binary.EngineVersion); the version is also what the runtime reports
// to Roblox as the app version.
//
// rbxrt applies no patches to the engine image. Earlier builds (2.734.0.917)
// needed a stop-gap that forced the engine's per-thread telemetry check before
// its task scheduler had run; current builds bring the scheduler up on their
// own and run unmodified.
type buildProfile struct {
	version string
}

// versionName is the version as the app's manifest writes it: the engine's
// 2.750.0.2046 is the app's 2.750.2046.
func (p *buildProfile) versionName() string {
	f := strings.Split(p.version, ".")
	if len(f) != 4 || f[2] != "0" {
		return p.version
	}
	return f[0] + "." + f[1] + "." + f[3]
}

// testedBuilds lists the builds rbxrt has been run against end to end.
var testedBuilds = map[string]bool{
	"2.748.0.1527": true,
	"2.750.0.2046": true,
}

// activeProfile is selected once the image is opened. It is never nil.
var activeProfile = &buildProfile{}

func selectProfile(version string) {
	activeProfile = &buildProfile{version: version}
	// A few diagnostics read fixed addresses that are only valid in 2.734.
	hostabi.SetLegacyDiagOffsets(version == "2.734.0.917")
	if testedBuilds[version] {
		fmt.Printf("engine:   %s (tested build)\n", version)
		return
	}
	if version == "" {
		version = "unknown"
	}
	fmt.Fprintf(os.Stderr, "rbxrt: note: engine build %s has not been tested with rbxrt\n", version)
}
