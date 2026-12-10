//go:build arm64emu

package arm64emu

// LibStamp is the checksum of the libarm64emu.a linked in (printed by rbxrt
// arm64). build-arm64.sh sets it with -ldflags -X: Go's build cache does not
// look at C libraries named in the link flags, but a changed -X makes Go
// link the program again, with the changed emulator.
var LibStamp = "unknown"
