package kernel

import (
	"strings"
	"testing"
	"time"
)

const kuHead = "kernel_unported: %s file(s) outside the test files define __global__ kernels for which no row of the unit's port map .einsteinOS/port/u.tsv counts — a row counts for the kernel its column 4 names, when its column 2 is a reference kernel another unit's port map ports as a kernel, or its column 1 is missing:<group> of a group on the model's text path or own:<module> of a module the judge measures (no end-to-end run measured yet), the end-to-end runner launching the kernel and the module giving what the implementation's gives: "

// 11/30 11:50:08 the map held missing: rows for moe_bf16_layer.cu and shared_expert_k.cu; at
// 12:04:11 they were gone, kernel_unported went from 11 files to 13, and the lines were given only
// beside the gates that went from pass to fail
func TestKernelUnportedHoldingMoreIsGivenTheRowsThatWent(t *testing.T) {
	then := strings.Replace(kuHead, "%s", "2", 1) + "src/ilu_qsa_step.cu (qsa_kv_append_kernel); src/kernels/gpu/ew_ops.cu (rms_norm_bf16w_inplace_kernel); 1 row(s) of the port map do not count: src/kernels/cuda/qsa.cu qsa_kv_append_kernel → src/ilu_qsa_step.cu qsa_kv_append_kernel (no unit ports qsa_kv_append_kernel as a kernel)" +
		"; the planner's op lines give the model's text path 1 kernel(s) units ported, each with the row of its unit's port map and the groups: pcd027bc02f router_top10_kernel (src/kernels/cuda/router_top10.cu router_top10_kernel → src/kernels/gpu/router_top10_k.cu): model.language_model.layers.{i}.mlp.gate.weight"
	now := strings.Replace(kuHead, "%s", "4", 1) + "src/ilu_qsa_step.cu (qsa_kv_append_kernel); src/kernels/gpu/ew_ops.cu (rms_norm_bf16w_inplace_kernel); src/kernels/gpu/moe_bf16_layer.cu (bf16_moe_down_kernel bf16_moe_gu_kernel); src/kernels/gpu/shared_expert_k.cu (rows_dot_kernel)" +
		"; the planner's missing lines give the integration unit 26 tensor group(s)\nkernel_copied: 15 kernel(s) …"
	gu := "missing:model.language_model.layers.{i}.mlp.experts.gate_up_proj\tbf16_moe_gu\tsrc/kernels/gpu/moe_bf16_layer.cu\tbf16_moe_gu_kernel"
	rd := "missing:model.language_model.layers.{i}.mlp.shared_expert.gate_proj.weight\trows_dot\tsrc/kernels/gpu/shared_expert_k.cu\trows_dot_kernel"
	other := "missing:model.visual.merger.norm.bias\tgdn_gate_kernel\tsrc/ilu_gdn_prep.cu\tgdn_gate_kernel"
	kept := "src/kernels/cuda/qsa.cu\tqsa_kv_append_kernel\tsrc/ilu_qsa_step.cu\tqsa_kv_append_kernel"
	prev := &preVerifyResult{
		out:     UnitVerifyOutcome{Verified: true, Result: VerifyResult{Compile: "pass", Gates: []string{"kernel_unported"}, GateText: then}},
		portMap: strings.Join([]string{gu, rd, other, kept}, "\n") + "\n",
		at:      time.Date(2026, 11, 30, 11, 50, 8, 0, time.UTC),
	}
	o := UnitVerifyOutcome{Verified: true, Result: VerifyResult{Compile: "pass", Gates: []string{"kernel_unported"}, GateText: now}}
	held, ok := kernelUnportedHeld(o)
	if !ok || len(held) != 4 || !held["src/kernels/gpu/moe_bf16_layer.cu"]["bf16_moe_gu_kernel"] {
		t.Fatalf("held %v", held)
	}
	if h, _ := kernelUnportedHeld(prev.out); len(h) != 2 || h["src/kernels/gpu/router_top10_k.cu"] != nil {
		t.Fatalf("the list read past its end: %v", h)
	}
	if gatesRegressed(prev, o, kept+"\n", "m") != "" {
		t.Fatal("kernel_unported failed both times; gatesRegressed is not what says this")
	}
	got := kernelUnportedGrew(prev, o, kept+"\n", ".einsteinOS/port/u.tsv")
	for _, w := range []string{"held 2 kernel(s) at the verification that started at 11:50:08, 5 now",
		"src/kernels/gpu/moe_bf16_layer.cu bf16_moe_down_kernel, src/kernels/gpu/moe_bf16_layer.cu bf16_moe_gu_kernel, src/kernels/gpu/shared_expert_k.cu rows_dot_kernel",
		"held then 2 line(s)", gu, rd} {
		if !strings.Contains(got, w) {
			t.Fatalf("lacks %q:\n%s", w, got)
		}
	}
	if strings.Contains(got, "model.visual") || strings.Contains(got, kept) {
		t.Fatalf("a line into a kernel not newly held is given:\n%s", got)
	}
	// the rows still there, or no kernel newly held: nothing to say
	if s := kernelUnportedGrew(prev, o, prev.portMap, "m"); s != "" {
		t.Fatalf("the map lost nothing and something is said:\n%s", s)
	}
	if s := kernelUnportedGrew(prev, prev.out, kept+"\n", "m"); s != "" {
		t.Fatalf("held nothing more and something is said:\n%s", s)
	}
	if s := kernelUnportedGrew(nil, o, "", "m"); s != "" {
		t.Fatal("no last verification")
	}
}
