package kernel

import (
	"strings"
	"testing"
	"time"
)

// what a judged run measured is kept for the unit: the kernels, the tokens, and each module at
// the position the first token apart is ranked from beside the port's "hidden:" line of that name
func TestWhatAnEndToEndRunMeasuredIsKeptForItsUnit(t *testing.T) {
	oldA, oldH, oldM := evalTokensAgreed, evalJudgeHidden, evalJudgeModules
	t.Cleanup(func() { evalTokensAgreed, evalJudgeHidden, evalJudgeModules = oldA, oldH, oldM })
	t.Cleanup(func() { e2eMeasureMu.Lock(); delete(e2eMeasureBy, "um"); e2eMeasureMu.Unlock() })
	br := EvalBenchRun{Kernels: []string{"q35_attn_kernel", "bf16_moe_gu_kernel"}, GeneratedIDs: []int{198, 16},
		PortHiddenBy: [][]HiddenValue{{{Key: "0", V: 0.0115}, {Key: "layer0.mlp", V: 0.003325}, {Key: "2", V: 2.206}}}}
	evalTokensAgreed = 0
	evalJudgeHidden = [][]float64{{0.0115, 0.0325, 2.341}}
	evalJudgeModules = [][]NamedRMS{{{Name: "layer0.mlp.in", V: 0.8907}, {Name: "layer0.mlp", V: 0.02789}}}
	at := time.Date(2026, 12, 8, 21, 12, 0, 0, time.Local)
	noteE2EMeasure("um", br, true, at)
	m, ok := e2eMeasureOf("um")
	if !ok || !m.Kernels["bf16_moe_gu_kernel"] || m.TokensAgree || m.Pos != 0 || !m.At.Equal(at) {
		t.Fatalf("%+v", m)
	}
	if v := m.Modules["layer0.mlp"]; !v.Given || v.Ref != 0.02789 || v.Port != 0.003325 {
		t.Fatalf("layer0.mlp %+v", v)
	}
	if v := m.Modules["embed"]; !v.Given || v.Port != 0.0115 {
		t.Fatalf("embed %+v", v)
	}
	if v := m.Modules["layer0.mlp.in"]; v.Given {
		t.Fatalf("a module the port printed no line for is not given: %+v", v)
	}
	if strings.Join(m.Order, " ") != "embed norm.out layer0.mlp.in layer0.mlp" {
		t.Fatal(m.Order)
	}
	// a run whose tokens were not judged keeps its kernels alone, not the judge's values of another run
	noteE2EMeasure("um", br, false, at)
	if m, _ := e2eMeasureOf("um"); len(m.Modules) != 0 || !m.Kernels["q35_attn_kernel"] || m.Pos != -1 {
		t.Fatalf("%+v", m)
	}
}
