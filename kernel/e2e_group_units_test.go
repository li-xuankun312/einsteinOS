package kernel

import (
	"strings"
	"testing"
)

func TestAGroupNoKernelOfWasLaunchedForNamesWhatItsUnitsKernelsTheRunnerLaunched(t *testing.T) {
	perUnit := map[string][]string{"pcd027bc02f": {"weighted_rms_norm", "rms_norm_weighted_kernel", "swiglu_kernel"}, "u7991572426": {"rms_rows_kernel", "gdn_conv_kernel"}}
	a := IntegrationModelPlan{Ops: []IntegrationOp{
		{Group: "self_attn.q_norm.weight", Unit: "pcd027bc02f", Kernel: "weighted_rms_norm"}, {Group: "self_attn.q_norm.weight", Unit: "u7991572426", Kernel: "rms_rows_kernel"},
		{Group: "input_layernorm.weight", Unit: "pcd027bc02f", Kernel: "rms_norm_weighted_kernel"},
		{Group: "linear_attn.conv1d.weight", Unit: "u7991572426", Kernel: "gdn_conv_kernel"}}}
	br := EvalBenchRun{Bench: EvalBench{File: "e2e.sh"}, ModelBytes: 100, RunnerAllUnits: true, RunnerGroups: a.opGroups(perUnit), Loaders: []E2ELoader{
		{PID: 9, Port: true, Built: true, Weights: 26, TookBytes: 100, PortKernels: []string{"rms_norm_weighted_kernel", "gdn_conv_kernel", "swiglu_kernel"}, Seconds: 8},
	}}
	k, txt := e2eLoaderGate(br, perUnit)
	want := "self_attn.q_norm.weight (one of: rms_rows_kernel | weighted_rms_norm), the kernels of pcd027bc02f u7991572426 and what it launched of them: pcd027bc02f's weighted_rms_norm, it launched rms_norm_weighted_kernel (the op lines name it for input_layernorm.weight), swiglu_kernel (the op lines name it for no group); u7991572426's rms_rows_kernel, it launched gdn_conv_kernel (the op lines name it for linear_attn.conv1d.weight)"
	if k != "integration_e2e_loader_not_port" || !strings.Contains(txt, want) {
		t.Fatalf("%q %s", k, txt)
	}
}
