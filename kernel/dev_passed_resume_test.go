package kernel

import (
	"errors"
	"testing"
	"time"
)

// 12/11 1de153fd: a tree that passed every gate is pushed at once, and a run started before its
// review reviews the unit from the record — with no verification — and the attempt's end pushes
// it again only when the push at once was not made. Its own test covered the record alone.
func TestAUnitResumedFromItsRecordIsReviewedAsVerifiedAndPushedWithNoVerification(t *testing.T) {
	d := DevPassedPush{Pushed: "einsteinOS/dev-3b59928b8f", SHA: "abc", At: time.Date(2026, 12, 11, 13, 20, 22, 0, time.UTC),
		Status: map[string]string{"compile": "pass", "smoke": "pass", "dev_conv": "c1"}, Changed: []string{"include/baloon/memory.hpp"}}
	out := wonOutcomeFromRecord(d)
	if !out.Verified || !out.Result.Passed() || out.Pushed != d.Pushed || len(out.Changed) != 1 || out.Status["dev_conv"] != "c1" {
		t.Fatalf("resumed outcome: %+v", out)
	}
	out.Status["x"] = "y"
	if _, ok := d.Status["x"]; ok {
		t.Error("the record's status was written into")
	}
	pushes := 0
	push := func() UnitVerifyOutcome { pushes++; return UnitVerifyOutcome{Err: errors.New("should not run")} }
	got := wonVerdict(true, out, push)
	if pushes != 0 || got.Err != nil || got.Pushed != d.Pushed {
		t.Fatalf("pushed at once: %d push(es), %+v", pushes, got)
	}
	// what the review is given of it (reviewKernelFacts): every gate passed, and where it is
	st := map[string]string{}
	reviewKernelFacts(st, got, e2eMeasure{}, false)
	if st["gates"] != reviewGatesPassed || st["kernel_pushed_to"] != d.Pushed {
		t.Errorf("review facts: %v", st)
	}
}

func TestATreeNotPushedWhenItPassedIsPushedWhenTheAttemptEnds(t *testing.T) {
	pushes := 0
	got := wonVerdict(false, UnitVerifyOutcome{}, func() UnitVerifyOutcome {
		pushes++
		return UnitVerifyOutcome{Verified: true, Pushed: "dev"}
	})
	if pushes != 1 || got.Pushed != "dev" {
		t.Fatalf("%d push(es), %+v", pushes, got)
	}
}
