package kernel

import (
	"strings"
	"testing"
)

// 12/10 12:17:42 the integration unit's review was given compile=pass smoke=pass alone and said
// the commit was "never pushed or verified by the kernel": the tree had passed every gate at
// 12:15:07, its run generating the implementation's 8 tokens at 5.48 tok/s, and had been merged
// into einsteinOS/dev-c880662efd. The review's status holds what the kernel did.
func TestAReviewIsGivenWhatTheKernelDidWithTheTree(t *testing.T) {
	out := UnitVerifyOutcome{
		Result: VerifyResult{Compile: "pass", Smoke: "pass"},
		Pushed: "einsteinOS/dev-c880662efd",
	}
	st := out.Result.Status()
	reviewKernelFacts(st, out, e2eMeasure{Generated: 8, TokensAgree: true, Rate: 5.4793}, true)
	if st["gates"] != reviewGatesPassed {
		t.Fatalf("gates = %q", st["gates"])
	}
	if st["kernel_pushed_to"] != "einsteinOS/dev-c880662efd" {
		t.Fatalf("kernel_pushed_to = %q", st["kernel_pushed_to"])
	}
	if e := st["end_to_end"]; !strings.Contains(e, "8 token(s)") || !strings.Contains(e, "true") || !strings.Contains(e, "5.48 tok/s") {
		t.Fatalf("end_to_end = %q", e)
	}
	// a unit that is not the integration's has no end-to-end run to tell
	st = out.Result.Status()
	reviewKernelFacts(st, out, e2eMeasure{Generated: 8, TokensAgree: true, Rate: 5.4793}, false)
	if _, had := st["end_to_end"]; had {
		t.Fatalf("a leaf unit was given an end-to-end run: %q", st["end_to_end"])
	}
}
