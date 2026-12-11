//go:build !windows

package main

import (
	"os"
	"os/signal"
	"syscall"
)

// terminationSignals is what we react to by killing any isolated subprocess
// (see kernel.KillAllTrackedProcessGroups) and storing any plan held only in memory
// before exiting: Ctrl-C and a normal "stop this process" request.
func terminationSignals() []os.Signal {
	return []os.Signal{os.Interrupt, syscall.SIGTERM}
}

// keepOnHangup: the hangup of the terminal the run was started from is not a request to stop
// it — the run goes on without the terminal. 11/09 16:34 an SSH session dropped and SIGHUP's
// default action ended the run with nothing stored, and SIGHUP was made a request to stop that
// stored the plans first; 12/11 01:25–02:19 and again before 02:54 the operator's own connection
// to the machine dropped, no tmux open, and each time the run ended, its integration attempt's
// conversations and builds with it, while the machine's own way to GitHub had not failed once.
func keepOnHangup() {
	signal.Ignore(syscall.SIGHUP)
	// a write to the pipe a hung-up `tee` read from fails (runLog then writes to run.log)
	// rather than ending the run: Go ends a program on a broken pipe on fd 1 or 2 unless
	// SIGPIPE is notified
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
}
