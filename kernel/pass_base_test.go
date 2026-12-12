package kernel

import "testing"

// 12/10 the integration unit, merged at 12:16:34, had its pass withdrawn at 17:38:15, and its
// next attempt started from its wip branch — the base of its failure before it passed. An
// attempt after a pass starts from the dev branch, where the unit's code is.
func TestAnAttemptAfterAPassStartsFromTheDevBranch(t *testing.T) {
	integ := DevPlanNode{ID: "uintegration01529aaa82b9", Integration: true}
	p := &DevPlan{LastFailure: map[string]DevFailure{integ.ID: {Kind: "kernel_unported", BaseRef: "einsteinOS/dev-c880662efd-wip-uintegration01529aaa82b9", BaseSHA: "759164bf3c6c"}}}
	p.MarkUnitPass(integ)
	if f := p.ResumeFrom(integ.ID); f.BaseRef != "" || f.BaseSHA != "" {
		t.Fatalf("after its pass the unit resumes from %q at %q, not from the dev branch", f.BaseRef, f.BaseSHA)
	}
	if p.LastFailure[integ.ID].Kind != "kernel_unported" {
		t.Fatal("what the last failure was is kept; only where it started from is dropped")
	}
}
