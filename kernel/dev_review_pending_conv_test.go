package kernel

import "testing"

// a run stopped between a unit's push and its review resumes the review from ReviewPending
// with no conversation (dev_run.go: reviewUnit(…, "", st, "")); the review of 12/11 08:37:23,
// given none, answered FAIL for what it could not read.
func TestAPendingReviewKeepsTheAttemptsConversation(t *testing.T) {
	p := &DevPlan{}
	p.MarkReviewPending("u1", map[string]string{"compile": "pass", "smoke": "pass", "dev_conv": "c1", "files_written": "9"})
	st, ok := p.TakeReviewPending("u1")
	if !ok || st["dev_conv"] != "c1" || st["compile"] != "pass" {
		t.Fatalf("resumed with: %v %v", st, ok)
	}
	if _, kept := st["files_written"]; kept {
		t.Error("kept beyond what a resumed review is given")
	}
}
