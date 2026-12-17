package kernel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 12/15 18:15 to 12/16 11:05 thirty-two verifications of u1af344a465, ua9684a588f and
// ue063fb297c ran build.sh (about seven minutes each) before ending on lean_copied or
// lean_unproved: the Lean the unit wrote is judged before build.sh, and a gate on it that
// fails runs neither build.sh nor test.sh.
func TestTheUnitsLeanIsJudgedBeforeItsBuild(t *testing.T) {
	realRunner(t)
	old := leanVerifyFn
	defer func() { leanVerifyFn = old }()
	answer := `{"okay":true,"lean_messages":{"errors":[]},"tool_messages":{"errors":[]}}`
	asked := 0
	leanVerifyFn = func(string) string { asked++; return answer }

	ws := t.TempDir()
	build, test := devVerifyScripts("ua9684a588f")
	// build.sh reads the .lean files, as ua9684a588f's did (grep -qw sorry), and leaves a mark
	write(t, ws, build, "grep -qw sorry lean/ua96/*.lean && exit 1; touch built")
	write(t, ws, test, "touch tested")
	write(t, ws, theoryPath, leanCopyTheory)
	lean := "lean/ua96/RouterTopKSelection.lean"
	changed := []string{"src/core/session.cpp", lean}
	write(t, ws, "src/core/session.cpp", "int x;\n")
	ran := func() (b, tt bool) {
		_, e1 := os.Stat(filepath.Join(ws, "built"))
		_, e2 := os.Stat(filepath.Join(ws, "tested"))
		os.Remove(filepath.Join(ws, "built"))
		os.Remove(filepath.Join(ws, "tested"))
		return e1 == nil, e2 == nil
	}

	// the theory's text: lean_copied, and no script runs
	write(t, ws, lean, "theorem topk_le (n k : Nat) (h : k ≤ n) : min k n = k := by\n  exact Nat.min_eq_left h\n")
	r := runUnitVerifyWith(ws, "ua9684a588f", "", UnitRequirements{}, changed, time.Minute, time.Minute)
	if r.Gate != "lean_copied" || r.Compile != "skipped" || r.Smoke != "skipped" || !strings.Contains(r.GateText, lean+": theorem topk_le") {
		t.Fatalf("copied: %q %q %q", r.Gate, r.Compile, r.GateText)
	}
	if b, tt := ran(); b || tt {
		t.Fatalf("copied: build.sh ran %v, test.sh ran %v", b, tt)
	}

	// the unit's own proof that Axle rejects: lean_unproved with Axle's error, no script runs
	write(t, ws, lean, "theorem topk_le (n k : Nat) (h : k ≤ n) : min k n = k := by\n  simp\n")
	answer = `{"okay":false,"lean_messages":{"errors":["-:40:26-40:30: error: No goals to be solved"]},"tool_messages":{"errors":[]}}`
	r = runUnitVerifyWith(ws, "ua9684a588f", "", UnitRequirements{}, changed, time.Minute, time.Minute)
	if r.Gate != "lean_unproved" || r.Compile != "skipped" || !strings.Contains(r.GateText, "No goals to be solved") {
		t.Fatalf("unproved: %q %q %q", r.Gate, r.Compile, r.GateText)
	}
	if b, tt := ran(); b || tt {
		t.Fatalf("unproved: build.sh ran %v, test.sh ran %v", b, tt)
	}

	// Axle not answering is the machine's: the build and test run, and the gate after them holds
	answer = ""
	r = runUnitVerifyWith(ws, "ua9684a588f", "", UnitRequirements{}, changed, time.Minute, time.Minute)
	if r.Compile != "pass" || r.Gate != GateLeanUnchecked {
		t.Fatalf("unchecked: %q %q %q", r.Gate, r.Compile, r.GateText)
	}
	if b, tt := ran(); !b || !tt {
		t.Fatalf("unchecked: build.sh ran %v, test.sh ran %v", b, tt)
	}

	// Lean that checks: the build and test run as before and the unit passes
	answer = `{"okay":true,"lean_messages":{"errors":[]},"tool_messages":{"errors":[]}}`
	r = runUnitVerifyWith(ws, "ua9684a588f", "", UnitRequirements{}, changed, time.Minute, time.Minute)
	if !r.Passed() {
		t.Fatalf("checks: %q %q %q", r.Gate, r.Compile, r.GateText)
	}
	if b, tt := ran(); !b || !tt {
		t.Fatalf("checks: build.sh ran %v, test.sh ran %v", b, tt)
	}

	// no .lean among the changed files: nothing is asked before the build
	asked = 0
	r = runUnitVerifyWith(ws, "ua9684a588f", "", UnitRequirements{}, []string{"src/core/session.cpp"}, time.Minute, time.Minute)
	if !r.Passed() || asked != 0 {
		t.Fatalf("no lean: %q, Axle asked %d times", r.Gate, asked)
	}
}
