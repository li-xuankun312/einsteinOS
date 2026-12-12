package kernel

import "testing"

// 12/12 05:41:53 u0d41014a5a, p4fde6588a6 and p3ff4aef2d0, resumed from their records of trees
// pushed at 00:10:38, 00:59:50 and 01:17:21, were set up on the trees their attempts had rejected
// and parked before those — einsteinOS/dev-3b59928b8f-wip-u0d41014a5a-cont and the others.
func TestATreePushedAfterPassingClearsTheTreeTheAttemptHadParked(t *testing.T) {
	p := &DevPlan{LastFailure: map[string]DevFailure{}}
	p.NoteInProgress("u0d41014a5a", DevFailure{Kind: "port_extra", BaseRef: "einsteinOS/dev-3b59928b8f-wip-u0d41014a5a-cont", BaseSHA: "c0ffee"})
	if f := p.ResumeFrom("u0d41014a5a"); f.BaseRef == "" {
		t.Fatal("before the push: the parked tree is where the unit continues")
	}
	p.NotePassedPushed("u0d41014a5a", DevPassedPush{Pushed: "einsteinOS/dev-3b59928b8f", SHA: "abc"})
	if _, ok := p.InProgress["u0d41014a5a"]; ok {
		t.Error("the parked tree is kept beside the pushed one")
	}
	if f := p.ResumeFrom("u0d41014a5a"); f.BaseRef != "" {
		t.Errorf("after the push: continues from %q", f.BaseRef)
	}
}
