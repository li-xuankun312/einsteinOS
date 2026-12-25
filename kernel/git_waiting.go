package kernel

// git_waiting.go — who is waiting on a sync of a repository, for what, since when, and what the
// run holds that a wait could cost: told when a round of attempts of the sync ends without one
// (git_probe.go). 12/10 14:10:54 the round of a sync of zeng-bin3123/baloon ended in "no local
// clone" while pcd027bc02f's attempt waited on it, and the run held the integration unit's tree
// whose tokens agreed at 5.48 tok/s; the log told neither.

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

type gitWaiter struct {
	repo, who, next string
	since           time.Time
}

var (
	gitWaitMu  sync.Mutex
	gitWaitSeq int
	gitWaiters = map[int]gitWaiter{}
)

// gitWaitBegin notes that who waits on a sync of repo for next; the returned func ends the wait.
func gitWaitBegin(repo, who, next string) func() {
	gitWaitMu.Lock()
	gitWaitSeq++
	id := gitWaitSeq
	gitWaiters[id] = gitWaiter{repo, who, next, time.Now()}
	gitWaitMu.Unlock()
	return func() {
		gitWaitMu.Lock()
		delete(gitWaiters, id)
		gitWaitMu.Unlock()
	}
}

// gitWaitTold: who waits on a sync of repo, for what, since when; and each unit's tree whose
// tokens agreed that the run holds, its rate and where it was parked.
func gitWaitTold(repo string, now time.Time) string {
	var b strings.Builder
	gitWaitMu.Lock()
	var ws []gitWaiter
	for _, w := range gitWaiters {
		if w.repo == repo {
			ws = append(ws, w)
		}
	}
	gitWaitMu.Unlock()
	sort.Slice(ws, func(i, j int) bool { return ws[i].since.Before(ws[j].since) })
	fmt.Fprintf(&b, "waiting on a sync of %s: %d\n", repo, len(ws))
	for _, w := range ws {
		fmt.Fprintf(&b, "  %s, since %s (%s): %s\n", w.who, w.since.UTC().Format("15:04:05"), now.Sub(w.since).Round(time.Second), w.next)
	}
	e2eAgreedMu.Lock()
	var units []string
	for u := range e2eAgreedBy {
		units = append(units, u)
	}
	sort.Strings(units)
	for _, u := range units {
		t := e2eAgreedBy[u]
		fmt.Fprintf(&b, "held: unit %s's tree whose tokens agreed, %.2f tok/s, verified %s", u, t.Rate, t.At.UTC().Format("01/02 15:04:05"))
		if p, ok := e2eAgreedParkBy[u]; ok {
			fmt.Fprintf(&b, ", parked on %s at %s", p.Branch, shortSHA(p.SHA))
		}
		b.WriteString("\n")
	}
	e2eAgreedMu.Unlock()
	return strings.TrimRight(b.String(), "\n")
}

// %[1]s the repository, %[2]s what failed, %[3]s who waits and what is held
const gitWaitToldFmt = "git_probe: %[1]s: %[2]s —\n%[3]s"

// gitUnitWaitNextFmt: what a unit's attempt waits on a sync for, %[1]s the branch it starts from
const gitUnitWaitNextFmt = "its attempt — %[1]s checked out, the mirror primed from it, verified on this machine and pushed; a round of attempts of the sync without one ends the attempt, and the dev step goes back to the queue whole (requeue)"
