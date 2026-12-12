package kernel

import "testing"

// 12/11 1de153fd resumed a unit's review from its record with no conversation to give it; the
// review of 08:37:23 that day, given none, answered FAIL for what it could not read.
func TestARecordOfAPushedTreeKeepsTheAttemptsConversationForItsReview(t *testing.T) {
	st := map[string]string{"compile": "pass", "smoke": "pass"}
	got := passedPushStatus(st, "8d42aad3-0000")
	if got["dev_conv"] != "8d42aad3-0000" || got["compile"] != "pass" || got["smoke"] != "pass" {
		t.Fatalf("kept: %v", got)
	}
	if _, ok := st["dev_conv"]; ok {
		t.Error("the verification's own status was written into")
	}
	if _, ok := passedPushStatus(st, "")["dev_conv"]; ok {
		t.Error("no conversation (the parked tree passed before one started): none is named")
	}
	// what the review is given: the status of the resumed outcome, as reviewStatus passes it on
	if reviewStatus(got, "u1", UnitRequirements{})["dev_conv"] != "8d42aad3-0000" {
		t.Error("the review is not given the conversation")
	}
}
