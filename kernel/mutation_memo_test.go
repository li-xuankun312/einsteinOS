package kernel

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 12/13 u25c78c49e6's check of its kernels ran at 09:13:18 and again at 10:21:06 on one tree —
// the run again from nothing after a pass on the last build's directory — 58 minutes each.
func TestTheCheckOfAUnitsKernelsIsNotMadeAgainOnTheSameFiles(t *testing.T) {
	ws := t.TempDir()
	write(t, ws, "src/k.cu", "__global__ void a_kernel(float* x) {\n    x[0] = 1;\n}\n")
	write(t, ws, ".einsteinOS/verify/u_mm/build.sh", "exit 0\n")
	write(t, ws, ".einsteinOS/verify/u_mm/test.sh", "exit 0\n")
	files := []string{"src/k.cu", ".einsteinOS/verify/u_mm/build.sh", ".einsteinOS/verify/u_mm/test.sh"}
	kernels := map[string][]string{"a_kernel": {"src/k.cu"}}
	k1 := mutationKey(ws, files, kernels)
	if k1 == "" {
		t.Fatal("no key")
	}
	if _, ok := mutationReused("u_mm", k1); ok {
		t.Fatal("reused before any check")
	}
	noteMutation("u_mm", k1, []string{"a_kernel"}, nil, time.Date(2026, 12, 13, 9, 13, 18, 0, time.UTC))
	// a fresh workspace with the same files: the same key, the check taken
	ws2 := t.TempDir()
	for _, f := range files {
		b, _ := os.ReadFile(filepath.Join(ws, f))
		write(t, ws2, f, string(b))
	}
	r, ok := mutationReused("u_mm", mutationKey(ws2, files, kernels))
	if !ok || len(r.unchecked) != 1 {
		t.Fatalf("the same files: reused=%v %v", ok, r)
	}
	// a changed file, test.sh or kernel set: made again
	write(t, ws2, ".einsteinOS/verify/u_mm/test.sh", "exit 1\n")
	if _, ok := mutationReused("u_mm", mutationKey(ws2, files, kernels)); ok {
		t.Error("reused after test.sh changed")
	}
	if _, ok := mutationReused("u_mm", mutationKey(ws, files, map[string][]string{"b_kernel": {"src/k.cu"}})); ok {
		t.Error("reused for other kernels")
	}
	if _, ok := mutationReused("u_other", k1); ok {
		t.Error("reused for another unit")
	}
}
