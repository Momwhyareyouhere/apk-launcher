package main

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The ids a game knows the "phone" by. They are random for every data folder
// and stay the same in it, as on a phone: game servers recognise a player by
// them, so one id for everybody would give all installs the same player, each
// overwriting the others' progress. They say nothing about this PC.

// oldID is the id every install had up to version 0.1.2. Folders with game
// data from then keep it: Vector encrypts its save with the id, and calls the
// progress corrupted when it changes. Clearing the game's data gives a new id.
const (
	oldID      = 0x756e697479727430
	oldNekkiID = "1311768467294899"
)

// deviceID is the data folder's id: the one in its device_id file, or else
// oldID if a game has saved something there already, or a new one.
func deviceID(dir string) (uint64, error) {
	file := filepath.Join(dir, "device_id")
	if b, err := os.ReadFile(file); err == nil {
		if id, err := strconv.ParseUint(strings.TrimSpace(string(b)), 16, 64); err == nil && id != 0 {
			return id, nil
		}
	}
	id := uint64(oldID)
	if !hasGameData(dir) {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			return 0, err
		}
		// below 2^63, for games that read it as a signed number; never 0
		id = binary.LittleEndian.Uint64(b[:])>>1 | 1
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	return id, os.WriteFile(file, []byte(fmt.Sprintf("%016x\n", id)), 0o600)
}

// hasGameData reports whether a game has run in the folder: they write to
// external/ (and some to files/) as soon as they start.
func hasGameData(dir string) bool {
	for _, d := range []string{"external", "files"} {
		if entries, err := os.ReadDir(filepath.Join(dir, d)); err == nil && len(entries) > 0 {
			return true
		}
	}
	return false
}

// androidID is Settings.Secure.ANDROID_ID: 16 hex digits.
func androidID(id uint64) string { return fmt.Sprintf("%016x", id) }

// nekkiID is what Nekki's plugin calls the full id, different from androidID's.
// The game reads it as a hexadecimal UInt64: 16 digits at most. All of them
// are decimal ones, so it is a number either way.
func nekkiID(id uint64) string {
	if id == oldID {
		return oldNekkiID
	}
	return strconv.FormatUint(1e15+(id*0x9e3779b97f4a7c15)%9e15, 10)
}
