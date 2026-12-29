package hostabi

import (
	"os"
	"runtime"
	"testing"
)

// The host functions wait in the kernel without giving their P back (see
// rawSysNoEnter). rbxrt and unityrt therefore run with far more Ps than CPUs;
// with the default, a few waiting goroutines can take every P, and the one that
// would wake them never runs (TestMutexContention hung that way).
func TestMain(m *testing.M) {
	runtime.GOMAXPROCS(256)
	os.Exit(m.Run())
}
