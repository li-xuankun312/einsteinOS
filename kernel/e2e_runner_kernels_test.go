package kernel

import (
	"testing"
	"time"
)

// 12/11 the integration unit's e2e.sh ran build/pfexp_smoke and build/e2e_all_check after
// generate_cli, "so the kernel tracker counts", launching ported kernels on zero-filled inputs;
// the run kept the kernels every process launched, and a row of the port map counted a kernel
// the runner never launched. The run keeps the kernels the runner launched.
func TestTheRunKeepsTheKernelsItsRunnerLaunched(t *testing.T) {
	t.Setenv("EINSTEINOS_CRASH_DIR", t.TempDir())
	const u = "urunnerkernels"
	br := EvalBenchRun{
		Kernels:       []string{"q35_attn_bf16_partial_kernel", "bf16_moe_gu_kernel"},
		RunnerKernels: []string{"q35_attn_bf16_partial_kernel"},
		TokensBy:      map[int][]string{10: {"generated: 16 17"}},
		GeneratedIDs:  []int{16, 17},
	}
	noteE2EMeasure(u, br, true, time.Now())
	m, ok := e2eMeasureOf(u)
	if !ok {
		t.Fatal("no measure kept")
	}
	if !m.Kernels["q35_attn_bf16_partial_kernel"] || m.Kernels["bf16_moe_gu_kernel"] {
		t.Fatalf("kept kernels %v: the runner's only", m.Kernels)
	}
	// a run the probe kept no process's lines of (tests, older records) keeps what it has
	noteE2EMeasure(u+"x", EvalBenchRun{Kernels: []string{"k"}, GeneratedIDs: []int{1}}, true, time.Now())
	if m, _ := e2eMeasureOf(u + "x"); !m.Kernels["k"] {
		t.Fatalf("kept kernels %v", m.Kernels)
	}
}
