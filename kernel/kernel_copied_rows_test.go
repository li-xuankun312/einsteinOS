package kernel

import (
	"strings"
	"testing"
	"time"
)

// 11/30 kernel_copied held the same kernels at 14:50:17 and 14:58:14 while the conversations
// rewrote the port map's rows into them, column 1 from native_gdn_preprocess.cu to gdn_parity.cpp
func TestKernelCopiedHoldingTheSameKernelsIsGivenTheRowsThatChanged(t *testing.T) {
	copied := "kernel_copied: 2 kernel(s) of the integration unit's files outside the tests have the parameter types of a kernel another unit's port map ports into another file and a body 90% alike with its or more, whatever either is named:\n" +
		"  src/ilu_gdn_prep.cu beta_sigmoid — pcd027bc02f ports it into src/kernels/gpu/gdn_native_pre.cu, both taking (float*, int)\n" +
		"  src/ilu_gdn_prep.cu conv_silu — pcd027bc02f ports it into src/kernels/gpu/gdn_native_pre.cu, both taking (float*, const float*, const float*, float*, int, int)\n" +
		"port_ref_file_unknown: 6 reference file(s) …\n  src/core/weights.cpp load_from → include/baloon/core_weights.hpp:load_from: …"
	old := "src/kernels/cuda/native_gdn_preprocess.cu\tbeta_sigmoid\tsrc/ilu_gdn_prep.cu\tbeta_sigmoid"
	kept := "src/kernels/cuda/native_gdn_preprocess.cu\tconv_silu\tsrc/ilu_gdn_prep.cu\tconv_silu"
	put := "src/kernels/gdn_parity.cpp\tbeta_sigmoid\tsrc/ilu_gdn_prep.cu\tbeta_sigmoid"
	other := "src/core/weights.cpp\tload_from\tinclude/baloon/core_weights.hpp\tload_from"
	prev := &preVerifyResult{
		out:     UnitVerifyOutcome{Verified: true, Result: VerifyResult{Compile: "pass", Gates: []string{"kernel_unported", "kernel_copied"}, GateText: "kernel_unported: 8 file(s) …\n" + copied}},
		portMap: strings.Join([]string{old, kept, other}, "\n") + "\n",
		at:      time.Date(2026, 11, 30, 14, 42, 59, 0, time.UTC),
	}
	if h := kernelCopiedHeld(prev.out); len(h) != 2 || !h["src/ilu_gdn_prep.cu\tbeta_sigmoid"] || h["src/core/weights.cpp\tload_from"] {
		t.Fatalf("held %v", h)
	}
	o := UnitVerifyOutcome{Verified: true, Result: VerifyResult{Compile: "pass", Gates: []string{"kernel_unported", "kernel_copied"}, GateText: "kernel_unported: 8 file(s) …\n" + copied}}
	mapNow := strings.Join([]string{put, kept}, "\n") + "\n"
	got := kernelCopiedRowsChanged(prev, o, mapNow, ".einsteinOS/port/u.tsv")
	for _, w := range []string{"held these 2 kernel(s) at the verification that started at 14:42:59", "taken out (1):\n" + old, "put in (1):\n" + put, "kernel_copied reads the definitions"} {
		if !strings.Contains(got, w) {
			t.Fatalf("lacks %q:\n%s", w, got)
		}
	}
	if strings.Contains(got, "load_from") || strings.Contains(got, "taken out (1):\n"+kept) {
		t.Fatalf("a row into no held kernel, or one unchanged, is given:\n%s", got)
	}
	// the rows unchanged, the kernel no longer held, no last verification: nothing to say
	if s := kernelCopiedRowsChanged(prev, o, prev.portMap, "m"); s != "" {
		t.Fatalf("no row changed:\n%s", s)
	}
	o.Result.GateText = "kernel_unported: 8 file(s) …"
	if s := kernelCopiedRowsChanged(prev, o, mapNow, "m"); s != "" {
		t.Fatalf("kernel_copied passes now:\n%s", s)
	}
	if kernelCopiedRowsChanged(nil, o, mapNow, "m") != "" {
		t.Fatal("no last verification")
	}
}
