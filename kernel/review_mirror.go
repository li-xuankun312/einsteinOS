package kernel

import "time"

// reviewMirrorFor: the directory a unit's review works in — the unit's own mirror, or, while
// parts of the unit's attempt still run there, a mirror of the review's own beside it, primed
// from the branch, so what the parts write meanwhile is not measured as the review's changes
// (review_edits.go) and the review reads the tree the branch holds. 12/11 the integration unit's
// tree passed every gate at 11:26:51 and was pushed; its parts wrote the unit's mirror until
// 11:59:49, and a review started before they ended would have been given their writes as its own.
func reviewMirrorFor(unitMirror string, running int) (string, bool) {
	if running > 0 {
		return unitMirror + reviewMirrorSuffix, true
	}
	return unitMirror, false
}

const reviewMirrorSuffix = "-review"

// %[1]s the repo, %[2]s the unit, %[3]d parts running, %[4]s the review's mirror
const reviewOwnMirrorLogFmt = "dev_from_theorems: %[1]s unit %[2]s: %[3]d part(s) of its attempt still run in its mirror — the review works in %[4]s, primed from the branch"

// waitPartsEnded waits until no part conversation of unitID runs, at most max, looking every
// poll; whether none runs. A unit's next attempt primes the unit's mirror anew: parts of its
// last attempt still writing there would write into the new attempt's tree, and be measured as
// its conversation's. 12/11 the integration unit's parts ran until 11:59:49, half an hour after
// its tree had passed every gate at 11:26:51.
func waitPartsEnded(unitID string, max, poll time.Duration) bool {
	deadline := time.Now().Add(max)
	for partsRunning(unitID) > 0 {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(poll)
	}
	return true
}

// partsOfLastAttemptMax: how long a unit's next attempt waits for the parts of its last
// attempt, as long as an attempt waits for the conversations below its own (dev_run.go)
var partsOfLastAttemptMax = 90 * time.Minute

const (
	// %[1]s the repo, %[2]s the unit, %[3]d parts running
	partsOfLastAttemptWaitFmt = "dev_from_theorems: %[1]s unit %[2]s: %[3]d part(s) of its last attempt still run in its mirror — its attempt starts once they end"
	// %[1]s the repo, %[2]s the unit, %[3]d parts running, %[4]s how long it waited
	partsOfLastAttemptStillFmt = "dev_from_theorems: %[1]s unit %[2]s: %[3]d part(s) of its last attempt still run after %[4]s — its attempt starts beside them"
)
