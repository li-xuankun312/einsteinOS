package kernel

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// 12/11 the integration unit's tree passed every gate at 11:26:51; at 11:56:41 the build, gdn and
// moe parts and at 11:59:56 the driver part, ended for their accounts' quota, were started again
// in other accounts, and the merge waited on them until 12:00:16.
func TestNoPartIsStartedAgainOnceATreeOfTheAttemptPassedEveryGate(t *testing.T) {
	oldFork, oldID, oldWait, oldFinal, oldAt, oldPoll := spawnForkFn, spawnConvID, spawnWaitFn, spawnFinal, integrationPartsAtOnce, integrationPartsPoll
	defer func() {
		spawnForkFn, spawnConvID, spawnWaitFn, spawnFinal, integrationPartsAtOnce, integrationPartsPoll = oldFork, oldID, oldWait, oldFinal, oldAt, oldPoll
	}()
	integrationPartsAtOnce = func() int { return 1 }
	integrationPartsPoll = 5 * time.Millisecond
	var mu sync.Mutex
	starts := map[string]int{}
	next := int64(9700)
	spawnForkFn = func(role, prompt string) (int64, error) {
		mu.Lock()
		defer mu.Unlock()
		next++
		for _, p := range []string{"build", "driver"} {
			if strings.Contains(prompt, "[SCOPE] "+p+":") {
				starts[p]++
			}
		}
		return next, nil
	}
	spawnConvID = func(pid int64) string { return fmt.Sprintf("%08d-0000-0000-0000-00000000000e", pid) }
	spawnWaitFn = func(int64) {}
	spawnFinal = func(pid int64) string {
		return "[API Error] account 7fa6a584 quota spent for 1h19m54s, another account has quota: {\"error\":{}}"
	}
	const unit = "uintegration_won"
	noteUnitWon(unit, time.Date(2026, 12, 11, 11, 26, 51, 0, time.UTC))
	defer forgetUnitWon(unit)
	parent := "aaaabbbb-0000-0000-0000-0000000000e1"
	RegisterConv(0, parent, "r", "dev_fix_51_"+unit, 44)
	startIntegrationParts(unit, parent, []string{"build: b", "driver: d"}, "body\n", nil)
	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if starts["build"] != 1 || starts["driver"] != 0 {
		t.Fatalf("started: %v — want build once (before the pass was known here) and driver, queued, never", starts)
	}
}

func TestAPartIsStartedAgainWhenNoTreeOfTheAttemptPassed(t *testing.T) {
	forgetUnitWon("u_none")
	if partNotStartedAfterWon("u_none", "", "build: b") {
		t.Fatal("held with no tree passed")
	}
}
