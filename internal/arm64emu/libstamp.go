//go:build arm64emu

package arm64emu

// Written by build-arm64.sh: the checksum of libarm64emu.a. Go relinks a
// program only when a package's compiled output changes, so the checksum is
// used (LibStamp is printed by rbxrt arm64): a changed emulator changes this
// package and gets linked in.
var LibStamp = "3d70882ec1b8a089"
