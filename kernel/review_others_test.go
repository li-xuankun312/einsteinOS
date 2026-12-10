package kernel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 12/10 12:16:34 the integration unit was merged having renamed pcd027bc02f's THREADS in
// src/kernels/gpu/gemv_bf16.cu to GEMV_THREADS and changed src/ilu_gdn_prep.cu, which
// u0e60a9f272's last build read; its review was given neither. The review is given both — and
// nothing of a file the unit under review never wrote.
func TestAReviewIsGivenWhatTheUnitsFilesDidToOtherUnits(t *testing.T) {
	tree := t.TempDir()
	put := func(f, body string) {
		os.MkdirAll(filepath.Dir(filepath.Join(tree, f)), 0o755)
		os.WriteFile(filepath.Join(tree, f), []byte(body), 0o644)
	}
	put(PortMapPath("pcd027bc02f"), "src/kernels/cuda/bf16_gemv.cu\tTHREADS\tsrc/kernels/gpu/gemv_bf16.cu\tTHREADS\n")
	put("src/kernels/gpu/gemv_bf16.cu", "constexpr int GEMV_THREADS = 256;\n")
	put(PortMapPath("u7991572426"), "src/prefill/kernels.cu\tkv_append_kernel\tsrc/prefill/kv.cu\tkv_append_kernel\n")
	put("src/ilu_gdn_prep.cu", "#ifdef BALOON_KG_UNITY\nint native_gdn_l2_norm();\n#endif\n")
	put("src/spec/controller.cpp", "int choose() { return 0; }\n")
	plan := &DevPlan{
		PortPass: map[string]bool{"pcd027bc02f": true, "u7991572426": true, "u0e60a9f272": true, "uintegration01529aaa82b9": true},
		PortUnits: []DevPlanNode{
			{ID: "pcd027bc02f", Sources: []string{"src/kernels/cuda/bf16_gemv.cu"}},
			{ID: "u7991572426", Sources: []string{"src/prefill/kernels.cu"}},
			{ID: "u0e60a9f272", Sources: []string{"src/spec/controller.cpp"}},
		},
	}
	req := map[string][]RefSymbol{
		"pcd027bc02f": {{File: "src/kernels/cuda/bf16_gemv.cu", Kind: "const", Name: "THREADS"}},
		"u7991572426": {{File: "src/prefill/kernels.cu", Kind: "kernel", Name: "kv_append_kernel"}},
	}
	reqFn := func(n DevPlanNode) UnitRequirements { return UnitRequirements{Symbols: req[n.ID]} }
	memo := map[string]buildMemo{"u0e60a9f272": {Inputs: map[string]string{
		"src/ilu_gdn_prep.cu":     "sha of the file before the merge",
		"src/spec/controller.cpp": fileSHA(filepath.Join(tree, "src/spec/controller.cpp")),
	}}}
	memoFn := func(id string) (buildMemo, bool) { m, ok := memo[id]; return m, ok }
	own := []string{"src/kernels/gpu/gemv_bf16.cu", "src/ilu_gdn_prep.cu", "src/spec/controller.cpp"}

	port, build := reviewOthersFacts(plan, "uintegration01529aaa82b9", tree, own, reqFn, memoFn)
	if len(port) != 1 || !strings.Contains(port[0], "unit pcd027bc02f") || !strings.Contains(port[0], "gemv_bf16.cu:THREADS") {
		t.Fatalf("the renamed counterpart in a file the unit wrote: %v", port)
	}
	if len(build) != 1 || !strings.Contains(build[0], "unit u0e60a9f272") || !strings.Contains(build[0], "src/ilu_gdn_prep.cu") || strings.Contains(build[0], "controller.cpp") {
		t.Fatalf("the file u0e60a9f272's build read that the unit changed: %v", build)
	}
	// u7991572426's missing counterpart is in src/prefill/kv.cu, a file the unit never wrote
	if strings.Contains(strings.Join(port, "\n"), "u7991572426") {
		t.Fatalf("a file the unit under review never wrote: %v", port)
	}
	if p, b := reviewOthersFacts(plan, "uintegration01529aaa82b9", tree, nil, reqFn, memoFn); len(p)+len(b) != 0 {
		t.Fatalf("a unit that wrote no file: %v %v", p, b)
	}
}
