package kernel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The end-to-end run is given the usable GPUs as the unit's test.sh is, whatever the
// kernel's own process was started with.
func TestTheEndToEndRunIsGivenTheUsableGPUs(t *testing.T) {
	bootKernel()
	ws := t.TempDir()
	os.MkdirAll(filepath.Join(ws, ".einsteinOS/verify/u1"), 0o755)
	os.WriteFile(filepath.Join(ws, ".einsteinOS/verify/u1/e2e.sh"),
		[]byte("echo \"gpus=$CUDA_VISIBLE_DEVICES/$EINSTEINOS_GPUS\"; exit 3\n"), 0o755)
	t.Setenv("CUDA_VISIBLE_DEVICES", "0")
	t.Setenv("EINSTEINOS_GPUS", "0")
	if br := evalRunE2EOn(ws, "u1", "0,1,2,3"); !strings.Contains(br.Tail, "gpus=0,1,2,3/0,1,2,3") {
		t.Fatalf("usable GPUs not given: %q", br.Tail)
	}
	if br := evalRunE2E(ws, "u1"); !strings.Contains(br.Tail, "gpus=0/0") {
		t.Fatalf("with none given the process's own are kept: %q", br.Tail)
	}
}
