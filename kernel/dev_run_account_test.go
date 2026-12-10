package kernel

import "testing"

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
