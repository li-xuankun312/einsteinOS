package kernel

// parts_by_held.go — the parts an attempt starts from a tree whose tokens agree.
//
// 12/14 10:29:39 uintegration6801c77ff6f7's attempt 3 continued from its parked tree whose 64
// generated tokens agreed (compile and smoke passing), kernel_unported holding one file,
// src/kernels/gpu/moe_expert.cu (expert_gate_up_kernel); at 10:30:13 the planner's five parts were
// started on it, the driver's scope making generate_cli "run the real-model backend … instead of the
// synthetic backend". 08:42 to 09:10 parts started on that tree had written four files at reference
// paths and changed src/kernels/gpu/gdn_model_wrappers.cu, and gdn_parity failed.

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	heldMu   sync.Mutex
	heldBy   = map[string][]string{} // unit -> the files kernel_unported held at its last judging
	heldAtBy = map[string]time.Time{}
)

// noteKernelUnportedHeld: the files kernel_unported held for the unit now (none clears it).
func noteKernelUnportedHeld(unitID string, files []string, at time.Time) {
	heldMu.Lock()
	defer heldMu.Unlock()
	if len(files) == 0 {
		delete(heldBy, unitID)
		delete(heldAtBy, unitID)
		return
	}
	heldBy[unitID] = append([]string(nil), files...)
	heldAtBy[unitID] = at
}

func kernelUnportedHeldOf(unitID string) ([]string, time.Time) {
	heldMu.Lock()
	defer heldMu.Unlock()
	return heldBy[unitID], heldAtBy[unitID]
}

const (
	// %[1]s the unit, %[2]d tokens, %[3]s when measured, %[4]s the held files, %[5]d parts started,
	// %[6]d the planner's, %[7]s those not started
	partsByHeldLogFmt = "dev_from_theorems: integration unit %[1]s: the tree's %[2]d generated token(s) agreed at the run measured at %[3]s and kernel_unported holds %[4]s — %[5]d of the planner's %[6]d part(s) write one of those files and are started; not started: %[7]s"
)

// partsByHeld: when the unit's last judged end-to-end run generated the implementation's tokens and
// kernel_unported holds files, the parts whose planner files hold one of them, and the line saying
// so; otherwise parts as they are and "".
func partsByHeld(unitID string, parts []string, files map[string][]string) ([]string, string) {
	m, ok := e2eMeasureOf(unitID)
	held, heldAt := kernelUnportedHeldOf(unitID)
	if !ok || !m.TokensAgree || len(held) == 0 || len(files) == 0 || m.At.Before(heldAt.Add(-time.Hour)) {
		return parts, ""
	}
	isHeld := map[string]bool{}
	for _, f := range held {
		isHeld[f] = true
	}
	var keep, skip []string
	for _, p := range parts {
		name, _, _ := strings.Cut(p, ":")
		writes := false
		for _, f := range files[strings.TrimSpace(name)] {
			writes = writes || isHeld[f]
		}
		if writes {
			keep = append(keep, p)
		} else {
			skip = append(skip, strings.TrimSpace(name))
		}
	}
	if len(skip) == 0 {
		return parts, ""
	}
	sort.Strings(skip)
	return keep, fmt.Sprintf(partsByHeldLogFmt, unitID, m.Generated, m.At.Format("15:04:05"), strings.Join(held, " "), len(keep), len(parts), strings.Join(skip, ", "))
}
