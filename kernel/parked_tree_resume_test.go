package kernel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 12/02 14:36:57 the attempt continuing the tree parked at 14:07:01 for kernel_unported and
// kernel_copied started told "上一次 compile_fail", the errors of an attempt long ended: it starts
// from what the parked tree was rejected for, kernel_copied's text whole beside it
func TestAnAttemptContinuingAParkedTreeStartsFromItsRejection(t *testing.T) {
	text := "kernel_unported: 12 file(s) ...\nsrc/a.cu (k)\nkernel_copied: 8 kernel(s) ...\n  src/ix_gdn.cu gdn_step_kernel — p ports it into f, both taking (float*)\nwhere each copy is launched ...\n  src/ix_gdn.cu gdn_step_kernel: launched at src/ix_gdn.cu:136 (in ix_gdn_step)\nport_extra: 3 line(s) ..."
	res := VerifyResult{Compile: "pass", Smoke: "pass", Gate: "kernel_unported", Gates: []string{"kernel_unported", "kernel_copied", "port_extra"}, GateText: text}
	f := parkedTreeFailure(res, "wip-cont", "abc")
	if f.Kind != "kernel_unported" || f.Text != text || f.BaseRef != "wip-cont" {
		t.Fatalf("%+v", f)
	}
	if !strings.HasPrefix(f.Copies, "kernel_copied: 8") || !strings.Contains(f.Copies, "launched at src/ix_gdn.cu:136") || strings.Contains(f.Copies, "port_extra") {
		t.Fatalf("copies: %q", f.Copies)
	}
	p := &DevPlan{}
	p.LastFailure = map[string]DevFailure{"u": {Kind: "compile_fail", Text: "src/x.cu:147: error", BaseRef: "old"}}
	p.NoteInProgress("u", f)
	got := p.ResumeFrom("u")
	if got.Kind != "kernel_unported" || got.Text != text || got.Copies != f.Copies || got.BaseRef != "wip-cont" {
		t.Fatalf("%+v", got)
	}
	// a parked tree whose compile failed: its build's output
	c := parkedTreeFailure(VerifyResult{Compile: "fail", BuildOut: "src/core/weights.cpp:520:5: error"}, "w", "")
	if c.Kind != "compile_fail" || c.Text != "src/core/weights.cpp:520:5: error" {
		t.Fatalf("%+v", c)
	}
}

// 12/02 14:36:57 the park recorded at 14:07:01 held its gate alone: the newest whole gates' text
// written for the unit is what the continuing attempt starts from
func TestTheNewestGatesTextIsReadForAParkWithoutIt(t *testing.T) {
	d := t.TempDir()
	was := gatesTextDir
	gatesTextDir = func() string { return d }
	defer func() { gatesTextDir = was }()
	writeGatesText("u", "kernel_unported: old", time.Date(2026, 12, 2, 13, 50, 12, 0, time.UTC))
	writeGatesText("u", "kernel_unported: 12 file(s)\nkernel_copied: 8 kernel(s)\n  src/ix_gdn.cu gdn_step_kernel\nport_extra: 3", time.Date(2026, 12, 2, 14, 7, 1, 0, time.UTC))
	os.WriteFile(filepath.Join(d, "u-compile-20261202-150000.txt"), []byte("error"), 0o644)
	got := newestGatesText("u")
	if !strings.HasPrefix(got, "kernel_unported: 12") {
		t.Fatalf("%q", got)
	}
	if c := gateSection(got, gateKindsOf(got), "kernel_copied"); c != "kernel_copied: 8 kernel(s)\n  src/ix_gdn.cu gdn_step_kernel" {
		t.Fatalf("%q", c)
	}
}

// 12/24 the parks of u6b6e9d378b and u8f88bbe0ea after a lean_unproved held it alone: a run
// stopped before the attempt ends continues from the park with the attempt's newest lean_copied
// beside its rejection, as the conversation that goes on after a quota is given it
func TestAParkAfterLeanUnprovedKeepsTheAttemptsNewestLeanCopied(t *testing.T) {
	copied := "lean_copied: 31 declaration(s) of the unit's Lean are the theory's own text, not the unit's (.einsteinOS/theory.md holds each, comments and white space aside):\n  lean/u6b6e9d378b/QsaBlockSelect.lean: def takeQuota"
	res := VerifyResult{Compile: "skipped", Smoke: "skipped", Gate: "lean_unproved", Gates: []string{"lean_unproved"}, GateText: "lean_unproved: lean/u6b6e9d378b/QsaBlockSelect.lean does not check in Lean (Axle, lean-4.35.0): -:45:47-45:58: error"}
	parked := parkedTreeFailure(res, "dev-92282c03d4-wip-u6b6e9d378b", "abc")
	parked.LeanCopied = leanCopiedKept(parked, copied)
	p := &DevPlan{}
	p.LastFailure = map[string]DevFailure{"u6b6e9d378b": {Kind: "review_fail", Text: "cosmetically rewritten", BaseRef: "dev"}}
	p.NoteInProgress("u6b6e9d378b", parked)
	got := p.ResumeFrom("u6b6e9d378b")
	if got.Kind != "lean_unproved" || got.Text != res.GateText || got.LeanCopied != copied || got.BaseRef != "dev-92282c03d4-wip-u6b6e9d378b" {
		t.Fatalf("%+v", got)
	}
}

// 12/24 13:24:31 u6b6e9d378b's attempt 3 ended on lean_unproved, its lean_copied last measured at
// 10:46:38: the failure the plan records for the unit keeps that lean_copied beside it, and the
// next attempt's prompt holds both as the gates wrote them
func TestTheFailureAnAttemptEndsOnKeepsItsNewestLeanCopied(t *testing.T) {
	copied := "lean_copied: 20 declaration(s) of the unit's Lean are the theory's own text, not the unit's (.einsteinOS/theory.md holds each, comments and white space aside):\n  lean/u6b6e9d378b/QsaCacheIndexerAttention.lean: def countTo"
	unproved := "lean_unproved: lean/u6b6e9d378b/QsaCacheIndexerAttention.lean does not check in Lean (Axle, lean-4.35.0): -:349:8-349:27: error: (kernel) deterministic timeout"
	failed := DevFailure{Kind: "lean_unproved", Text: unproved, BaseRef: "dev-92282c03d4-wip-u6b6e9d378b"}
	failed.LeanCopied = leanCopiedKept(failed, copied)
	p := &DevPlan{}
	p.Fail("u6b6e9d378b", failed)
	got := p.ResumeFrom("u6b6e9d378b")
	if got.LeanCopied != copied || got.Text != unproved {
		t.Fatalf("%+v", got)
	}
	r := &devRun{plan: p}
	prompt := r.unitPrompt(DevPlanNode{ID: "u6b6e9d378b"}, 0, 41, 4, got, "dev")
	if !strings.Contains(prompt, unproved) || !strings.Contains(prompt, copied) {
		t.Fatalf("%s", truncStr(prompt, 800))
	}
}

// 12/24 13:40:58 u6b6e9d378b was split into u71ef63b603 and u127587a7be, whose first verifications
// measured 127 and 10 declarations the theory's own text: each child's first attempt is given the
// parent's newest lean_copied, its lines on that child's modules, counted and listed as the gate
// writes them
func TestASplitGivesEachChildTheParentsLeanCopiedOnItsModules(t *testing.T) {
	copied := "lean_copied: 3 declaration(s) of the unit's Lean are the theory's own text, not the unit's (.einsteinOS/theory.md holds each, comments and white space aside):\n" +
		"  lean/u6b6e9d378b/QsaCacheIndexerAttention.lean: def countTo\n" +
		"  lean/u6b6e9d378b/QsaBlockSelect.lean: def takeQuota\n" +
		"  lean/u6b6e9d378b/NativeQsaScoreMma.lean: theorem tiles_disjoint\n  (+5 more)"
	p := &DevPlan{Nodes: []DevPlanNode{{ID: "u6b6e9d378b", Modules: []string{"QsaCacheIndexerAttention.lean", "QsaBlockSelect.lean", "NativeQsaScoreMma.lean"}}}}
	p.FixAttempts = map[string]int{"u6b6e9d378b": 3}
	p.LastFailure = map[string]DevFailure{"u6b6e9d378b": {Kind: "lean_unproved", Text: "lean_unproved: x", LeanCopied: copied}}
	kids := p.Split("u6b6e9d378b", [][]string{{"QsaCacheIndexerAttention.lean"}, {"QsaBlockSelect.lean", "NativeQsaScoreMma.lean"}}, nil, "3 fix attempts used")
	if len(kids) != 2 {
		t.Fatalf("%+v", kids)
	}
	a, b := p.ResumeFrom(kids[0].ID), p.ResumeFrom(kids[1].ID)
	if !strings.HasPrefix(a.LeanCopied, "lean_copied: 1 declaration") || !strings.Contains(a.LeanCopied, "def countTo") || strings.Contains(a.LeanCopied, "takeQuota") {
		t.Fatalf("first child: %q", a.LeanCopied)
	}
	if !strings.HasPrefix(b.LeanCopied, "lean_copied: 2 declaration") || !strings.Contains(b.LeanCopied, "takeQuota") || !strings.Contains(b.LeanCopied, "tiles_disjoint") || strings.Contains(b.LeanCopied, "countTo") {
		t.Fatalf("second child: %q", b.LeanCopied)
	}
	if a.Kind != "" || a.BaseRef != "" || p.FixAttempts[kids[0].ID] != 0 {
		t.Fatalf("the child starts as a first attempt on the dev branch: %+v", a)
	}
	r := &devRun{plan: p}
	if prompt := r.unitPrompt(kids[0], 0, 42, 1, a, "dev"); !strings.Contains(prompt, a.LeanCopied) {
		t.Fatalf("the first attempt's prompt holds it: %s", truncStr(prompt, 600))
	}
	// a parent with no lean_copied measured: the children are given nothing
	q := &DevPlan{Nodes: []DevPlanNode{{ID: "p", Modules: []string{"A.lean", "B.lean"}}}}
	q.LastFailure = map[string]DevFailure{"p": {Kind: "compile_fail", Text: "src/a.cu:1: error"}}
	for _, k := range q.Split("p", [][]string{{"A.lean"}, {"B.lean"}}, nil, "r") {
		if f := q.ResumeFrom(k.ID); f.LeanCopied != "" {
			t.Fatalf("%+v", f)
		}
	}
}
