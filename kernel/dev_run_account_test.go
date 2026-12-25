package kernel

import (
	"strings"
	"testing"
)

// 12/09 09:27:29, 10:06:35 and 14:14:22 the integration conversation ended for its account's
// quota, another account having quota: the attempt goes on while the mirror holds work and tries
// are left, and not for any other ending
func TestAConversationEndedForItsAccountsQuotaDoesNotEndItsAttempt(t *testing.T) {
	spent := "[API Error] account 80008ad8 quota spent for 35m37s, another account has quota: {\"error\":{}}"
	if !accountSpentGoesOn(spent, true, 1) {
		t.Fatal("quota, work in the mirror, try 1: goes on")
	}
	if accountSpentGoesOn(spent, false, 1) {
		t.Fatal("nothing written: the existing rule starts another, not this one")
	}
	if accountSpentGoesOn(spent, true, 5) {
		t.Fatal("no try left")
	}
	if accountSpentGoesOn("[API Error] API 400: invalid_request", true, 1) {
		t.Fatal("another API error ends the attempt as before")
	}
}

// 12/10 10:21:51 the integration unit's verification passed and its conversation was told it may
// end; it ended for its account's quota 8 s later. A verification that let the attempt end is
// followed by the kernel's verdict, not by another conversation; one that rejected the tree is.
func TestAConversationEndedForItsAccountsQuotaAfterAPassIsNotFollowedByAnother(t *testing.T) {
	spent := "[API Error] account 80008ad8 quota spent for 35m37s, another account has quota: {\"error\":{}}"
	passed := &preVerifyResult{ok: true, out: UnitVerifyOutcome{Result: VerifyResult{Compile: "pass", Smoke: "pass"}}}
	if accountSpentGoesOnAfter(passed, "", spent, true, 1) {
		t.Fatal("a passed verification: the kernel's verdict follows, not another conversation")
	}
	rejected := &preVerifyResult{ok: false, out: UnitVerifyOutcome{Result: VerifyResult{Compile: "fail", Smoke: "skipped"}}}
	if !accountSpentGoesOnAfter(rejected, "", spent, true, 1) {
		t.Fatal("a rejected verification: the attempt goes on in another conversation")
	}
	if accountSpentGoesOnAfter(nil, "", spent, true, 1) {
		t.Fatal("no verification yet: the attempt is not gone on with, as before")
	}
}

// 12/10 10:21:56 a verification of the integration unit's mirror found the branch changed files of
// its delta, and its conversation ended for its account's quota 3 s later: nothing another
// conversation writes on that mirror can be verified, so none follows.
func TestAConversationEndedForItsAccountsQuotaAfterTheBranchMovedIsNotFollowedByAnother(t *testing.T) {
	spent := "[API Error] account 80008ad8 quota spent for 35m37s, another account has quota: {\"error\":{}}"
	rejected := &preVerifyResult{ok: false, out: UnitVerifyOutcome{Result: VerifyResult{Compile: "fail", Smoke: "skipped"}}}
	if accountSpentGoesOnAfter(rejected, mirrorEndBranchMovedFmt, spent, true, 1) {
		t.Fatal("the branch moved under the delta: the unit runs again, no conversation follows on the mirror")
	}
}

// 12/24 09:49:30 and 09:49:38 the conversations of u8f88bbe0ea and u6b6e9d378b ended for their
// account's quota after a lean_unproved; the conversations that went on were given it alone and
// wrote the theory's Lean again (lean_copied 202 and 188). The newest lean_copied the attempt
// measured goes with a failure whose own text holds none, and into the next conversation's prompt.
func TestTheAttemptsNewestLeanCopiedGoesOnWithAFailureWithoutOne(t *testing.T) {
	copied := "lean_copied: 1 declaration(s) of the unit's Lean are the theory's own text, not the unit's (.einsteinOS/theory.md holds each, comments and white space aside):\n  lean/u8f88/LayerShapeChecks.lean: structure Geo"
	unproved := VerifyResult{Compile: "skipped", Smoke: "skipped", Gate: "lean_unproved", Gates: []string{"lean_unproved"}, GateText: "lean_unproved: lean/u8f88/ExpertArenaLoadTool.lean does not check in Lean (Axle, lean-4.35.0): -:104:2-104:12: error: unsolved goals"}
	f := parkedTreeFailure(unproved, "wip", "")
	f.LeanCopied = leanCopiedKept(f, copied)
	if f.LeanCopied != copied {
		t.Fatalf("a lean_unproved failure: the attempt's newest lean_copied goes with it, got %q", f.LeanCopied)
	}
	same := parkedTreeFailure(VerifyResult{Compile: "skipped", Smoke: "skipped", Gate: "lean_copied", Gates: []string{"lean_copied"}, GateText: copied}, "wip", "")
	if leanCopiedKept(same, copied) != "" {
		t.Fatal("a failure whose own text is lean_copied: not given twice")
	}
	if leanCopiedKept(f, "") != "" {
		t.Fatal("no lean_copied measured in the attempt: nothing")
	}
	r := &devRun{plan: &DevPlan{}}
	prompt := r.unitPrompt(DevPlanNode{ID: "u8f88bbe0ea"}, 10, 41, 2, f, "dev")
	if !strings.Contains(prompt, unproved.GateText) || !strings.Contains(prompt, copied) {
		t.Fatalf("the prompt holds the last verification's text and the attempt's lean_copied as the gates wrote them:\n%s", truncStr(prompt, 800))
	}
}
