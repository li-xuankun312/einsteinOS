package kernel

import (
	"strings"
	"testing"
	"time"
)

const leanCopyTheory = `## MODULE: lean/RouterTopKSelection.lean
-- the theory's text
theorem topk_le (n k : Nat) (h : k ≤ n) : min k n = k := by
  exact Nat.min_eq_left h

def RT_MAX_THREADS : Nat := 512
`

// 11/13 unit u7663fc74b8: lean/u766/*.lean were sed-cut from theory.md — every declaration
// is the theory's, whatever the comments and line breaks around it.
func TestALeanDeclarationCutFromTheTheoryIsACopy(t *testing.T) {
	lean := `-- RouterTopKSelection.lean, written by the unit (it says)
theorem topk_le (n k : Nat) (h : k ≤ n) :
    min k n = k := by
  exact Nat.min_eq_left h   -- same proof
`
	got := leanCopied(lean, leanCopyTheory)
	if len(got) != 1 || got[0].Name != "topk_le" || got[0].Kind != "theorem" {
		t.Fatalf("%+v", got)
	}
}

// A statement the unit proves its own way is not a copy, nor is a one-line definition that
// can only be written one way.
func TestTheUnitsOwnProofIsNotACopy(t *testing.T) {
	lean := `theorem topk_le (n k : Nat) (h : k ≤ n) : min k n = k := by
  omega

def RT_MAX_THREADS : Nat := 512
`
	if got := leanCopied(lean, leanCopyTheory); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

// The gate: a unit whose Lean is the theory's text does not pass, whatever its scripts say.
func TestAUnitWhoseLeanIsTheTheorysDoesNotPass(t *testing.T) {
	realRunner(t)
	// the module's own proof checks in Lean (lean_gate.go); copying is what is judged here
	oldLean := leanVerifyFn
	defer func() { leanVerifyFn = oldLean }()
	leanVerifyFn = func(string) string {
		return `{"okay":true,"lean_messages":{"errors":[]},"tool_messages":{"errors":[]}}`
	}
	ws := t.TempDir()
	build, test := devVerifyScripts("u7663fc74b8")
	write(t, ws, build, "true")
	write(t, ws, test, "true")
	write(t, ws, theoryPath, leanCopyTheory)
	write(t, ws, "lean/u766/RouterTopKSelection.lean", "theorem topk_le (n k : Nat) (h : k ≤ n) : min k n = k := by\n  exact Nat.min_eq_left h\n")
	r := runUnitVerifyWith(ws, "u7663fc74b8", "", UnitRequirements{}, []string{"lean/u766/RouterTopKSelection.lean"}, time.Minute, time.Minute)
	if r.Passed() || r.Gate != "lean_copied" || !strings.Contains(r.GateText, "lean/u766/RouterTopKSelection.lean: theorem topk_le") {
		t.Fatalf("gate %q %q", r.Gate, r.GateText)
	}
	write(t, ws, "lean/u766/RouterTopKSelection.lean", "theorem topk_le (n k : Nat) (h : k ≤ n) : min k n = k := by\n  omega\n")
	if r := runUnitVerifyWith(ws, "u7663fc74b8", "", UnitRequirements{}, []string{"lean/u766/RouterTopKSelection.lean"}, time.Minute, time.Minute); !r.Passed() {
		t.Fatalf("own proof: gate %q %q", r.Gate, r.GateText)
	}
}

// 12/15 14:58 u08cb27e0ae passed lean_copied with the theory's tail_addr_lt written
// `by have h := hs; omega` and the theory's takeQuota under another name; the review found theory
// copies cosmetically rewritten.
func TestATheoryDeclarationPaddedOrRenamedIsACopy(t *testing.T) {
	theory := "theorem tail_addr_lt (s d : Nat) (hs : s < 3) (hd : d < 128) : s * 128 + d < 3 * 128 := by omega\n\n" +
		"def takeQuota (budget before eq : Nat) : Nat := min eq (budget - before)\n"
	lean := "theorem tail_addr_lt (s d : Nat) (hs : s < 3) (hd : d < 128) : s * 128 + d < 3 * 128 := by\n  have h := hs; omega\n\n" +
		"def per_thread_tie_quota (budget before eq : Nat) : Nat := min eq (budget - before)\n"
	got := leanCopied(lean, theory)
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	if got[0].Name != "tail_addr_lt" || !strings.Contains(got[0].How, "steps that only name a hypothesis again") {
		t.Fatalf("%+v", got[0])
	}
	if got[1].Name != "per_thread_tie_quota" || got[1].How != " — the theory's takeQuota under another name" {
		t.Fatalf("%+v", got[1])
	}
	// a proof of the unit's own way is its own
	own := "theorem tail_addr_lt (s d : Nat) (hs : s < 3) (hd : d < 128) : s * 128 + d < 3 * 128 := by\n  calc s * 128 + d < s * 128 + 128 := by omega\n    _ ≤ 3 * 128 := by omega\n"
	if got := leanCopied(own, theory); len(got) != 0 {
		t.Fatalf("own proof: %+v", got)
	}
}
