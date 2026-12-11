package kernel

import "testing"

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
