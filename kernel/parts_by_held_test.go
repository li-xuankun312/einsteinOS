package kernel

import (
	"strings"
	"testing"
	"time"
)

// 12/14 10:29:39 the tree's 64 tokens agreed, kernel_unported holding src/kernels/gpu/moe_expert.cu;
// at 10:30:13 five parts were started on it.
func TestOnlyThePartsWritingAHeldFileStartOnATreeWhoseTokensAgree(t *testing.T) {
	unit := "uintegrationheld01"
	at := time.Date(2026, 12, 14, 10, 29, 37, 0, time.UTC)
	keepE2EMeasure(unit, e2eMeasure{At: at, TokensAgree: true, Generated: 64})
	defer noteKernelUnportedHeld(unit, nil, at)
	parts := []string{"driver: makes generate_cli …", "moe: src/model/moe_layer.cu …", "gdn: src/model/gdn_layer.cu …"}
	files := map[string][]string{
		"driver": {"src/driver/generate_cli.cpp"},
		"moe":    {"src/model/moe_layer.cu", "src/kernels/gpu/moe_expert.cu"},
		"gdn":    {"src/model/gdn_layer.cu", "src/kernels/gpu/gdn_model_wrappers.cu"},
	}
	if got, why := partsByHeld(unit, parts, files); len(got) != 3 || why != "" {
		t.Fatalf("nothing held yet: all parts, got %v %q", got, why)
	}
	noteKernelUnportedHeld(unit, []string{"src/kernels/gpu/moe_expert.cu"}, at)
	got, why := partsByHeld(unit, parts, files)
	if len(got) != 1 || !strings.HasPrefix(got[0], "moe:") {
		t.Fatalf("%v", got)
	}
	for _, w := range []string{"64 generated token(s) agreed at the run measured at 10:29:37", "kernel_unported holds src/kernels/gpu/moe_expert.cu", "1 of the planner's 3 part(s)", "not started: driver, gdn"} {
		if !strings.Contains(why, w) {
			t.Errorf("lacks %q: %q", w, why)
		}
	}
}

// a tree whose tokens did not agree: every part starts.
func TestEveryPartStartsOnATreeWhoseTokensDidNotAgree(t *testing.T) {
	unit := "uintegrationheld02"
	at := time.Date(2026, 12, 14, 9, 10, 52, 0, time.UTC)
	keepE2EMeasure(unit, e2eMeasure{At: at, TokensAgree: false, Generated: 64})
	noteKernelUnportedHeld(unit, []string{"src/kernels/gpu/moe_expert.cu"}, at)
	defer noteKernelUnportedHeld(unit, nil, at)
	parts := []string{"driver: x", "moe: y"}
	files := map[string][]string{"driver": {"a.cpp"}, "moe": {"src/kernels/gpu/moe_expert.cu"}}
	if got, why := partsByHeld(unit, parts, files); len(got) != 2 || why != "" {
		t.Fatalf("%v %q", got, why)
	}
}
