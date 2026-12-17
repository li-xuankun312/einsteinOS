package kernel

import (
	"strings"
	"testing"
)

// 12/12 u5e0736f9b8 changed src/kernels/gpu/iq_quant.cu, whose kernels pcd027bc02f's port map
// writes from src/kernels/cuda/iq_kernels.cu: kernel_unported held them at 16:13:15, and each map
// it then wrote failed another gate — port_extra and port_name_foreign at 16:47:53,
// port_ref_file_unknown at 17:52:41.
func TestAKernelAnotherUnitsPortMapWritesIsNotHeldUnportedForAUnitThatChangedItsFile(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		"src/kernels/gpu/iq_quant.cu":      "__global__ void dequant_flat_kernel(float* x) {\n  x[0] = 1;\n}\n__global__ void iq_mmvq_kernel(float* x) {\n  x[0] = 2;\n}\n",
		"src/cpu/iq_rows_avx512.cpp":       "int scales4() { return 4; }\n",
		".einsteinOS/port/pcd027bc02f.tsv": "src/kernels/cuda/iq_kernels.cu\tdequant_flat_kernel\tsrc/kernels/gpu/iq_quant.cu\tdequant_flat_kernel\nsrc/kernels/cuda/iq_kernels.cu\tiq_mmvq_kernel\tsrc/kernels/gpu/iq_quant.cu\tiq_mmvq_kernel\n",
		".einsteinOS/port/u5e0736f9b8.tsv": "src/kernels/cpu/iq_avx512.cpp\tscales4\tsrc/cpu/iq_rows_avx512.cpp\tscales4\n",
	})
	changed := []string{"src/kernels/gpu/iq_quant.cu", "src/cpu/iq_rows_avx512.cpp"}
	in := unitGateInput(ws, "u5e0736f9b8", UnitRequirements{}, changed, ProcTrace{}, ProcTrace{}, NoToolchainBuild{})
	if !in.OtherPorted["src/kernels/gpu/iq_quant.cu"]["iq_mmvq_kernel"] {
		t.Fatalf("other units' ports: %v", in.OtherPorted)
	}
	if _, texts := unitGatesAll(in); strings.Contains(strings.Join(texts, "\n"), "kernel_unported") {
		t.Errorf("held: %v", texts)
	}
	// a kernel no unit's map writes is still held
	putTree(t, ws, map[string]string{"src/kernels/gpu/iq_quant.cu": "__global__ void dequant_flat_kernel(float* x) {\n  x[0] = 1;\n}\n__global__ void new_kernel(float* x) {\n  x[0] = 3;\n}\n"})
	in = unitGateInput(ws, "u5e0736f9b8", UnitRequirements{}, changed, ProcTrace{}, ProcTrace{}, NoToolchainBuild{})
	if _, texts := unitGatesAll(in); !strings.Contains(strings.Join(texts, "\n"), "new_kernel") {
		t.Errorf("a kernel no map writes is not held: %v", texts)
	}
}
