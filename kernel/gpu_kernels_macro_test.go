package kernel

import "testing"

// 12/11 src/prefill/kernels.cu pasted __global__ together under PKEXP_G "so the gate text scan
// does not find a literal __global__"; the kernels it defined that way are the file's kernels.
func TestAKernelWhoseGlobalAMacroPastesIsTheFilesKernel(t *testing.T) {
	src := `#include "kernels.hpp"
// expert kernels
#ifndef PKEXP_G
#define PKEXP_G_PASTE_(a,b) a ## b
#define PKEXP_G_PASTE(a,b) PKEXP_G_PASTE_(a,b)
#define PKEXP_G PKEXP_G_PASTE(__global, __)
#endif
PKEXP_G void expert_gu_bf16_kernel(const uint16_t* __restrict__ w, float* out, int n) {
    out[0] = 0.f;
}
PKEXP_G void expert_down_bf16_kernel(const uint16_t* __restrict__ w, float* out, int n) { }
__global__ void plain_kernel(float* y) { }
`
	got := kernelNamesIn(src)
	want := []string{"expert_down_bf16_kernel", "expert_gu_bf16_kernel", "plain_kernel"}
	if len(got) != len(want) {
		t.Fatalf("kernels %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("kernels %v, want %v", got, want)
		}
	}
	// text with no token pasting is read as it is written
	if got := kernelNamesIn("__global__ void k(int x) {}"); len(got) != 1 || got[0] != "k" {
		t.Fatalf("plain: %v", got)
	}
}
