package kernel

// pr_halt.go — a run stopped because its conversations do not start stops the pipeline, not
// only its step.
//
// 12/15 22:39 to 22:49 every conversation of gong-sisi2131/einsteinOS's units answered
// "API 400 Invalid authorization" and dev_from_theorems stopped the run ("a conversation that
// does not start is not cured by retrying or by splitting the unit, so the run stops here");
// at 22:49:09 the pipeline went on to its next step, eProsima/Fast-DDS's ref_bind, whose eleven
// conversations and both units' ten answered the same, until 23:19:14.

import (
	"fmt"
	"sync"
)

var (
	prHaltMu sync.Mutex
	prHalted = map[int64]string{} // pid -> why its pipeline stops
)

// prHalt stops pid's pipeline after the step that is running: no later step starts.
func prHalt(pid int64, why string) {
	prHaltMu.Lock()
	prHalted[pid] = why
	prHaltMu.Unlock()
}

// prHaltedWhy: why pid's pipeline was stopped, "" when it was not.
func prHaltedWhy(pid int64) string {
	prHaltMu.Lock()
	defer prHaltMu.Unlock()
	return prHalted[pid]
}

// %[1]d the pid, %[2]s why — "no more steps" is what the step loop stops on
const prHaltedFmt = "pid %[1]d: no more steps — the pipeline was stopped: %[2]s"

func prHaltedErr(pid int64) error {
	if why := prHaltedWhy(pid); why != "" {
		return fmt.Errorf(prHaltedFmt, pid, truncStr(why, 300))
	}
	return nil
}
