package main

import (
	"fmt"
	"os"
	"os/signal"
	"runtime/pprof"
	"syscall"
)

// heapProfile saves what unityrt itself has allocated to the file in
// UNITYRT_DEBUG_HEAP whenever SIGUSR2 arrives, for `go tool pprof`. Two of
// them (copy the first away) show what grows: -base. The Go collector is off
// (hostabi/gcinhibit.go), so whatever is allocated stays.
// GODEBUG=memprofilerate=4096 makes it finer.
func heapProfile() {
	name := os.Getenv("UNITYRT_DEBUG_HEAP")
	if name == "" {
		return
	}
	c := make(chan os.Signal, 1)
	signal.Notify(c, syscall.SIGUSR2)
	go func() {
		for range c {
			f, err := os.Create(name)
			if err == nil {
				err = pprof.Lookup("allocs").WriteTo(f, 0)
				f.Close()
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "unityrt: UNITYRT_DEBUG_HEAP: %v\n", err)
			}
		}
	}()
}
