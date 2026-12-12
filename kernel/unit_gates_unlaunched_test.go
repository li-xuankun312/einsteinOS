package kernel

import (
	"strings"
	"testing"
)

func TestTheUnportedKernelsNoProcessLaunchedAreNamed(t *testing.T) {
	held := map[string][]string{
		"src/kernels/gpu/moe_bf16_layer.cu": {"bf16_moe_gu_kernel", "bf16_moe_down_kernel", "bf16_moe_swiglu_kernel", "bf16_moe_weighted_sum_kernel"},
		"src/prefill/kernels.cu":            {"expert_gu_bf16_kernel", "expert_down_bf16_kernel"},
	}
	files := []string{"src/kernels/gpu/moe_bf16_layer.cu", "src/prefill/kernels.cu"}
	ls := []KernelLaunch{{Name: "router_top10_kernel"}, {Name: "swiglu_kernel"}, {Name: "copy_from_mapped_kernel"}, {Name: "bf16_moe_swiglu_kernel"}}
	got := unlaunchedHeldText(held, files, true, ls)
	if !strings.Contains(got, "5 of these 6 kernel(s) no process of test.sh launched, of the 4 distinct kernels") ||
		!strings.Contains(got, "src/kernels/gpu/moe_bf16_layer.cu (bf16_moe_down_kernel bf16_moe_gu_kernel bf16_moe_weighted_sum_kernel)") ||
		!strings.Contains(got, "src/prefill/kernels.cu (expert_down_bf16_kernel expert_gu_bf16_kernel)") || strings.Contains(got, "bf16_moe_swiglu_kernel") {
		t.Fatalf("%q", got)
	}
	if unlaunchedHeldText(held, files, false, ls) != "" || unlaunchedHeldText(held, files, true, nil) != "" {
		t.Fatal("named with no launches measured")
	}
	all := append(ls, KernelLaunch{Name: "bf16_moe_gu_kernel"}, KernelLaunch{Name: "bf16_moe_down_kernel"}, KernelLaunch{Name: "bf16_moe_weighted_sum_kernel"}, KernelLaunch{Name: "expert_gu_bf16_kernel"}, KernelLaunch{Name: "expert_down_bf16_kernel"})
	if s := unlaunchedHeldText(held, files, true, all); s != "" {
		t.Fatalf("every kernel launched, yet: %q", s)
	}
}
