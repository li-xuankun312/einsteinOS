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
