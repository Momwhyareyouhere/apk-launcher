package launcher

import (
	"os"
	"testing"
	"time"
)

// A launcher in another sandbox sees the lock but not the process: as if
// run.pid named a process that is not there.
func TestStopFromAnotherSandbox(t *testing.T) {
	s, app := testStore(t)
	in, err := s.Create("game", app, testInfo)
	if err != nil {
		t.Fatal(err)
	}
	for _, script := range []string{`exec sleep 30`, `trap "" INT; while :; do sleep 0.2; done`} {
		fakeRunner(t, script)
		p, err := Start(in, nil, true)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond) // the script sets its trap
		pid := Pid(in)
		os.WriteFile(pidPath(in), []byte("1 1\n"), 0o644)
		if Pid(in) != 0 || !Running(in) {
			t.Fatalf("pid %d, running %v; want 0, true", Pid(in), Running(in))
		}
		if _, err := Start(in, nil, true); err == nil {
			t.Error("started twice")
		}
		if err := Stop(in, time.Second); err == nil {
			t.Error("Stop worked without a helper")
		}
		helper := make(chan error, 1)
		go func() { helper <- StopHelper(in.Dir(), pid) }()
		for i := 0; i < 100; i++ {
			if _, err := os.Stat(stopPath(in.Dir())); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond) // from the pipe's making to its opening
		if err := Stop(in, time.Second); err != nil {
			t.Error(err)
		}
		select {
		case err := <-helper:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the helper outlives the game")
		}
		<-p.Done()
		if Running(in) {
			t.Error("running after Stop")
		}
		if _, err := os.Stat(stopPath(in.Dir())); err == nil {
			t.Error("the pipe is left over")
		}
	}
}
