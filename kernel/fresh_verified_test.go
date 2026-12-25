package kernel

import (
	"os"
	"path/filepath"
	"testing"
)

// 12/10 06:50:09 a pass on the last build's directory was verified again from the mirror as it was
// at 06:50:24, with a file a part had written since: the fresh workspace holds the delta as the
// verification that passed ran on it
func TestAPassVerifiedAgainFromNothingRunsOnTheFilesThatPassed(t *testing.T) {
	tip, mirror := t.TempDir(), t.TempDir()
	write(t, tip, "src/base.cu", "base")
	write(t, mirror, "src/driver/q35_moe.cu", "passed")
	write(t, mirror, "build/generate_cli", "binary")
	held, changed, removed := keepVerifiedDelta(mirror, map[string]string{"src/driver/q35_moe.cu": "h"})
	defer os.RemoveAll(held)
	write(t, mirror, "src/driver/q35_moe.cu", "written since by moe")
	fresh, err := freshFromVerified(tip, mirror, held, changed, removed)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(fresh)
	if b, _ := os.ReadFile(filepath.Join(fresh, "src/driver/q35_moe.cu")); string(b) != "passed" {
		t.Fatalf("%q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(fresh, "src/base.cu")); string(b) != "base" {
		t.Fatal("the tip is not under it")
	}
	if _, err := os.Stat(filepath.Join(fresh, "build/generate_cli")); err == nil {
		t.Fatal("a file outside the delta is not in a workspace from nothing")
	}
	// nothing kept: the mirror, as before
	f2, err := freshFromVerified(tip, mirror, "", changed, removed)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(f2)
	if b, _ := os.ReadFile(filepath.Join(f2, "src/driver/q35_moe.cu")); string(b) != "written since by moe" {
		t.Fatalf("%q", b)
	}
}
