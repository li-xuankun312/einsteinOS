//go:build !windows

package kernel

import (
	"os/exec"
	"syscall"
)

// setProcGroup: a session of its own, and with it a process group of its own (killProcGroup) and no
// controlling terminal — a command that reads the terminal fails at once instead of waiting for it.
// 12/15 23:05:27 a conversation ran here "view lean/ua96/WeightPackLoader.lean 99 102" — vim's
// read-only mode, the name of its own file viewer — and at 00:47:27 it was still running after
// 1h42m, the conversation waiting on it, in the terminal einsteinOS was started from.
func setProcGroup(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

func killProcGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
