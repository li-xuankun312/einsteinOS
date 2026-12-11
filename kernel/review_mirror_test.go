package kernel

import (
	"testing"
	"time"
)

// 12/11 the integration unit's parts wrote its mirror from 11:26:51, when its tree passed every
// gate and was pushed, until 11:59:49: a review in that mirror meanwhile would be given their
// writes as its own changes.
func TestAReviewWorksInAMirrorOfItsOwnWhileTheUnitsPartsStillRun(t *testing.T) {
	const m = "/home/claude/baloon-uintegration01529aaa82b9"
	if got, own := reviewMirrorFor(m, 0); got != m || own {
		t.Errorf("no part running: %q %v", got, own)
	}
	got, own := reviewMirrorFor(m, 4)
	if !own || got == m || got != m+reviewMirrorSuffix {
		t.Errorf("parts running: %q %v", got, own)
	}
	partLive("u_review_parts", 2)
	defer partLive("u_review_parts", -2)
	if partsRunning("u_review_parts") != 2 || partsRunning("u_other") != 0 {
		t.Errorf("parts counted: %d %d", partsRunning("u_review_parts"), partsRunning("u_other"))
	}
}

// a unit's next attempt primes its mirror anew: 12/11 the integration unit's parts ran until
// 11:59:49, and an attempt started before then would have had their writes in its tree.
func TestAUnitsNextAttemptWaitsForThePartsOfItsLastAttempt(t *testing.T) {
	const u = "u_next_attempt"
	partLive(u, 1)
	go func() {
		time.Sleep(30 * time.Millisecond)
		partLive(u, -1)
	}()
	start := time.Now()
	if !waitPartsEnded(u, time.Second, 5*time.Millisecond) {
		t.Fatal("the part ended and the wait did not see it")
	}
	if time.Since(start) < 25*time.Millisecond {
		t.Errorf("returned before the part ended (%s)", time.Since(start))
	}
	partLive(u, 1)
	defer partLive(u, -1)
	if waitPartsEnded(u, 20*time.Millisecond, 5*time.Millisecond) {
		t.Error("a part still running was taken as ended")
	}
}

// 12/11 the integration unit's tree passed every gate at 11:26:51 and was pushed; its verdict and
// review waited on its five parts from 11:34:11 until 12:00:16.
func TestAnAttemptWhoseTreeWasPushedDoesNotWaitForTheConversationsBelowIt(t *testing.T) {
	calls := 0
	wait := func() bool { calls++; return true }
	if waited, _ := attemptWaitsBelow(true, wait); waited || calls != 0 {
		t.Fatalf("pushed: waited=%v, %d wait(s)", waited, calls)
	}
	if waited, ended := attemptWaitsBelow(false, wait); !waited || !ended || calls != 1 {
		t.Fatalf("not pushed: waited=%v ended=%v, %d wait(s)", waited, ended, calls)
	}
}
