package kernel

import (
	"os"
	"strconv"
	"sync"
	"time"
)

// verifyAtOnce: how many verifications at a conversation's done line build and test on this
// machine at once — EINSTEINOS_VERIFY_AT_ONCE, 1 when unset: one at a time, as before, but with
// the run's lock let go while it runs (dev_run.go).
func verifyAtOnce() int {
	if n, err := strconv.Atoi(os.Getenv("EINSTEINOS_VERIFY_AT_ONCE")); err == nil && n > 0 {
		return n
	}
	return 1
}

var (
	verifySlotsOnce sync.Once
	verifySlots     chan struct{}
)

// withVerifySlot runs f once a verification slot is free, holding it while f runs.
func withVerifySlot(f func()) {
	verifySlotsOnce.Do(func() { verifySlots = make(chan struct{}, verifyAtOnce()) })
	verifySlots <- struct{}{}
	defer func() { <-verifySlots }()
	f()
}

// verifyLetGo runs a verification (verify) with the run's lock let go and a verification slot
// held, and has the lock again when it returns.
func (r *devRun) verifyLetGo(verify func() UnitVerifyOutcome) UnitVerifyOutcome {
	var o UnitVerifyOutcome
	r.whileWaiting(func() { withVerifySlot(func() { o = verify() }) })
	return o
}

// waitVerifications waits, the run's lock let go, until none of the attempt's verifications
// (*n, read and written under the lock) runs. Before the lock was let go during a verification,
// the attempt's goroutine could not take it while one ran; a part's write can start one after
// the attempt's conversation has ended.
func waitVerifications(r *devRun, n *int) {
	for *n > 0 {
		r.whileWaiting(func() { time.Sleep(verificationsPoll) })
	}
}

var verificationsPoll = time.Second
