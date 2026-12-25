package kernel

import (
	"strings"
	"testing"
)

func TestAStatementChangeIsMeasuredAndWrittenIntoTheChunk(t *testing.T) {
	sig := statementSignals("theorem sgn_neg (s : Int) : sgn (-s) = - sgn s",
		"theorem sgn_samples : sgn 5 = 1 ∧ sgn (-5) = -1 ∧ sgn 0 = 0")
	if !strings.Contains(strings.Join(sig, ";"), "fixed values") {
		t.Fatalf("∀ s → three instances must be called out: %v", sig)
	}
	sig = statementSignals("theorem pooled_rows_fit (pos max_cells d : Nat) (hp : pos < max_cells) (hd : d < D) : x < y",
		"theorem pooled_rows_fit (pos max_cells d : Nat) (hp : pos < max_cells) (hd : d < D) (hs : slotOf pos = R - 1) : x < y")
	if !strings.Contains(strings.Join(sig, ";"), "more hypotheses") {
		t.Fatalf("an added hypothesis must be called out: %v", sig)
	}
	if sig := statementSignals("theorem a : 680 + 584 = 1264", "theorem a : 688 + 592 = 1280"); sig[0] != "the claim changed" {
		t.Fatalf("a corrected number is a changed claim: %v", sig)
	}
	RecordStatementChange("conv-x", "NativePlePostops.lean", "theorem sgn_neg (s : Int) : P s", "theorem sgn_samples : P 5")
	out := renderStatementChanges(StatementChangesFor("conv-x"))
	for _, want := range []string{"STATEMENTS CHANGED", "NativePlePostops.lean", "was: theorem sgn_neg", "fixed values"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
}

// 12/24 23:19:15 u3c54588b18's conversation replaced gate_neg_nonpos with sign_neg in its mirror;
// the change is kept for the unit, whichever conversation made it, and its review is given it.
func TestAStatementChangedInAUnitsMirrorGoesToItsReview(t *testing.T) {
	p := "/home/claude/baloon-u3c54588b18/lean/u3c54/PleBlock.lean"
	old := "theorem gate_neg_nonpos (sq : Int → Int) (eps s : Int) (hs : s < 0) (hq : 0 ≤ sq (max s.natAbs eps)) : gateInput sq eps s ≤ 0"
	new := "theorem sign_neg (s : Int) (hs : s < 0) : sign s = -1"
	RecordStatementChangeAt("1a07599c", p, old, new)
	got := reviewStatementChanges("u3c54588b18")
	if !strings.Contains(got, "PleBlock.lean") || !strings.Contains(got, "was: "+old) || !strings.Contains(got, "now: "+new) || !strings.Contains(got, "fewer quantified variables") {
		t.Fatalf("%s", got)
	}
	if reviewStatementChanges("u9a6a9e62a8") != "" {
		t.Fatal("another unit's review: nothing")
	}
	if len(StatementChangesFor("1a07599c")) == 0 {
		t.Fatal("still recorded for the conversation")
	}
}
