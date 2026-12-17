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
