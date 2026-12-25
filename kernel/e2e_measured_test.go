package kernel

import (
	"strings"
	"testing"
	"time"
)

// e2eMeasuredForTest sets what the unit's last end-to-end run measured: the kernels it launched,
// whether its tokens agreed, and modules by name with {implementation, port, given}.
func e2eMeasuredForTest(t *testing.T, unit string, agree bool, kernels []string, _ [][3]float64, names []string, vals [][3]float64) {
	t.Helper()
	m := e2eMeasure{At: time.Date(2026, 12, 8, 21, 12, 0, 0, time.Local), Kernels: map[string]bool{}, TokensAgree: agree, Modules: map[string]e2eModule{}}
	for _, k := range kernels {
		m.Kernels[k] = true
	}
	for i, n := range names {
		m.Order = append(m.Order, n)
		m.Modules[n] = e2eModule{Ref: vals[i][0], Port: vals[i][1], Given: vals[i][2] != 0}
	}
	e2eMeasureMu.Lock()
	old, had := e2eMeasureBy[unit]
	e2eMeasureBy[unit] = m
	e2eMeasureMu.Unlock()
	t.Cleanup(func() {
		e2eMeasureMu.Lock()
		defer e2eMeasureMu.Unlock()
		if had {
			e2eMeasureBy[unit] = old
		} else {
			delete(e2eMeasureBy, unit)
		}
	})
}

// 12/08 1140: layer0.post_attention_layernorm agreed (0.8907/0.8911) and layer0.mlp did not
// (0.02789/0.003325); attention modules after it take an input already apart. A row is judged by
// the module of its group or of own:<module>, in each layer whose input agrees.
func TestARowOfThePortsOwnKernelIsJudgedByItsModule(t *testing.T) {
	e2eMeasuredForTest(t, "u", false, []string{"q35_kv_append_bf16_kernel", "bf16_moe_gu_kernel", "q35_rope_kernel"}, nil,
		[]string{"embed", "layer0.post_attention_layernorm.in", "layer0.post_attention_layernorm", "layer0.mlp.in", "layer0.mlp", "layer0.mlp.experts", "layer3.self_attn.in", "layer3.self_attn"},
		[][3]float64{{0.0115, 0.0115, 1}, {0.03, 0.03, 1}, {0.8907, 0.8911, 1}, {0.8907, 0.8911, 1}, {0.02789, 0.003325, 1}, {0.02694, 0.003, 1}, {0.5, 0.9, 1}, {0.2, 0.7, 1}})
	if ok, why := e2eRowVerdict("u", "self_attn.k_proj.weight", "q35_kv_append_bf16_kernel"); ok || !strings.Contains(why, "every self_attn.k_proj.weight the judge measured takes an input already apart, first layer3.self_attn.in") {
		t.Fatalf("attention after an MoE apart: %v %s", ok, why)
	}
	if ok, why := e2eRowVerdict("u", "mlp.experts", "bf16_moe_gu_kernel"); ok || !strings.Contains(why, "layer0.mlp.experts is more than") {
		t.Fatalf("the experts apart: %v %s", ok, why)
	}
	if ok, why := e2eRowVerdict("u", "post_attention_layernorm", "q35_rope_kernel"); !ok {
		t.Fatalf("a module that agrees: %s", why)
	}
	if ok, why := e2eRowVerdict("u", "embed", "nope_kernel"); ok || !strings.Contains(why, "nope_kernel not among them") {
		t.Fatalf("a kernel not launched: %v %s", ok, why)
	}
	if ok, why := e2eRowVerdict("u", "linear_attn", "q35_rope_kernel"); ok || !strings.Contains(why, "the judge measured no module linear_attn") || !strings.Contains(why, "mlp.experts") {
		t.Fatalf("a module the judge did not measure: %v %s", ok, why)
	}
	if groupModule("model.language_model.layers.{i}.self_attn.k_proj.weight") != "self_attn.k_proj.weight" || groupModule("model.language_model.embed_tokens.weight") != "embed" || groupModule("model.language_model.norm.weight") != "norm.out" {
		t.Fatal("groupModule")
	}
}

// own:<module> is a row of the integration unit's own kernel, as missing:<group> is: counted by
// kernel_unported, by the module measured, and kept from port_extra and port_ref_file_unknown
func TestAnOwnRowCountsForItsKernelByTheModuleMeasured(t *testing.T) {
	defer delete(integrationAnswers, "uint")
	integrationAnswers["uint"] = IntegrationModelPlan{Ops: []IntegrationOp{{Group: "model.language_model.layers.{i}.self_attn.k_proj.weight", What: "k"}}}
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/uint.tsv": "own:self_attn\t-\tsrc/driver/q35_attn.cu\tq35_kv_append_bf16_kernel\n",
		"src/driver/q35_attn.cu":    "__global__ void q35_kv_append_bf16_kernel(const uint16_t* k, uint16_t* cache) {}\n",
	})
	if !plannerMissingRow("uint", "own:self_attn") || plannerMissingRow("uint", "own:") {
		t.Fatal("an own:<module> row is the unit's own kernel")
	}
	e2eMeasuredForTest(t, "uint", false, []string{"q35_kv_append_bf16_kernel"}, nil,
		[]string{"layer3.self_attn.in", "layer3.self_attn"}, [][3]float64{{0.3, 0.3, 1}, {0.2, 0.2001, 1}})
	if files, refused := integrationPortFiles(ws, "uint", readPortMap(ws, "uint")); !files["src/driver/q35_attn.cu"] {
		t.Fatalf("%v %v", files, refused)
	}
	e2eMeasuredForTest(t, "uint", false, []string{"q35_kv_append_bf16_kernel"}, nil,
		[]string{"layer3.self_attn.in", "layer3.self_attn"}, [][3]float64{{0.3, 0.3, 1}, {0.2, 0.7, 1}})
	if files, refused := integrationPortFiles(ws, "uint", readPortMap(ws, "uint")); files["src/driver/q35_attn.cu"] || !strings.Contains(strings.Join(refused, "\n"), "own:self_attn → src/driver/q35_attn.cu q35_kv_append_bf16_kernel (at the run measured at 21:12:00 layer3.self_attn is more than") {
		t.Fatalf("%v %v", files, refused)
	}
}

// what a judged run measured is kept for the unit: the kernels, the tokens, and each module at
// the position the first token apart is ranked from beside the port's "hidden:" line of that name
func TestWhatAnEndToEndRunMeasuredIsKeptForItsUnit(t *testing.T) {
	oldA, oldH, oldM := evalTokensAgreed, evalJudgeHidden, evalJudgeModules
	t.Cleanup(func() { evalTokensAgreed, evalJudgeHidden, evalJudgeModules = oldA, oldH, oldM })
	oldDir := e2eMeasureDir
	dir := t.TempDir()
	e2eMeasureDir = func() string { return dir }
	t.Cleanup(func() { e2eMeasureMu.Lock(); delete(e2eMeasureBy, "um"); e2eMeasureMu.Unlock(); e2eMeasureDir = oldDir })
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
	if strings.Join(m.Order, " ") != "embed layer0.out norm.out layer0.mlp.in layer0.mlp" {
		t.Fatal(m.Order)
	}
	// kept across a restart: read back from where it was written
	e2eMeasureMu.Lock()
	delete(e2eMeasureBy, "um")
	e2eMeasureMu.Unlock()
	if m, ok := e2eMeasureOf("um"); !ok || m.Modules["layer0.mlp"].Port != 0.003325 || !m.Kernels["q35_attn_kernel"] || !m.At.Equal(at) {
		t.Fatalf("read back: %v %+v", ok, m)
	}
	// a run whose tokens were not judged does not replace one whose were
	noteE2EMeasure("um", EvalBenchRun{Kernels: []string{"other_kernel"}}, false, at.Add(time.Hour))
	if m, _ := e2eMeasureOf("um"); len(m.Modules) == 0 || m.Kernels["other_kernel"] || !m.At.Equal(at) {
		t.Fatalf("an unjudged run put away the judged one: %+v", m)
	}
	// with none judged before, it keeps its kernels alone, not the judge's values of another run
	e2eMeasureMu.Lock()
	delete(e2eMeasureBy, "um")
	e2eMeasureMu.Unlock()
	e2eMeasureDir = func() string { return t.TempDir() }
	noteE2EMeasure("um", br, false, at)
	if m, _ := e2eMeasureOf("um"); len(m.Modules) != 0 || !m.Kernels["q35_attn_kernel"] || m.Pos != -1 {
		t.Fatalf("%+v", m)
	}
}

// 12/09 01:52:15 the gates' text sent back in the verification whose end-to-end run was just
// measured said no run had been measured: the gates are judged again once it is
func TestAVerificationHeldOnKernelUnportedIsJudgedAgainOnceItsRunIsMeasured(t *testing.T) {
	res := VerifyResult{Gates: []string{"kernel_unported"}, Gate: "kernel_unported", GateText: "kernel_unported: … (no end-to-end run of the unit has been measured since the kernel started …)"}
	calls := 0
	regateAfterE2E(&res, func() ([]string, []string) {
		calls++
		return []string{"kernel_unported"}, []string{"kernel_unported: … (at the run measured at 01:52:15 layer0.mlp.experts is more than 2% apart …)"}
	})
	if calls != 1 || res.Gate != "kernel_unported" || !strings.Contains(res.GateText, "at the run measured at 01:52:15") {
		t.Fatalf("%d %+v", calls, res)
	}
	regateAfterE2E(&res, func() ([]string, []string) { return nil, nil })
	if res.Gate != "" || res.GateText != "" || len(res.Gates) != 0 {
		t.Fatalf("every row counting now: %+v", res)
	}
	res = VerifyResult{Gates: []string{"weak_definition"}, Gate: "weak_definition", GateText: "w"}
	regateAfterE2E(&res, func() ([]string, []string) { calls++; return nil, nil })
	if calls != 1 || res.Gate != "weak_definition" {
		t.Fatalf("a verification not held on kernel_unported is not judged again: %d %+v", calls, res)
	}
}

// 12/09 02:57:43 the port printed layer0's modules alone: a layer it printed no line for is not
// measured, and the module counts by the layers it printed, refused only when it printed none
func TestALayerThePortPrintedNoModuleLineForIsNotMeasured(t *testing.T) {
	e2eMeasuredForTest(t, "u", false, []string{"bf16_moe_gu_kernel"}, nil,
		[]string{"layer0.mlp.in", "layer0.mlp.experts", "layer34.mlp.in", "layer34.mlp.experts"},
		[][3]float64{{0.89, 0.89, 1}, {0.02694, 0.02701, 1}, {1.475, 0, 0}, {0.02123, 0, 0}})
	if ok, why := e2eRowVerdict("u", "mlp.experts.gate_up_proj", "bf16_moe_gu_kernel"); !ok {
		t.Fatalf("layer0 printed and agreeing, layer34 not printed: %s", why)
	}
	e2eMeasuredForTest(t, "u", false, []string{"bf16_moe_gu_kernel"}, nil,
		[]string{"layer0.mlp.in", "layer0.mlp.experts", "layer34.mlp.in", "layer34.mlp.experts"},
		[][3]float64{{0.89, 0.89, 1}, {0.02694, 0, 0}, {1.475, 0, 0}, {0.02123, 0, 0}})
	if ok, why := e2eRowVerdict("u", "mlp.experts.gate_up_proj", "bf16_moe_gu_kernel"); ok || !strings.Contains(why, "printed no \"hidden:\" line named layer0.mlp.experts") {
		t.Fatalf("no layer printed: %v %s", ok, why)
	}
	e2eMeasuredForTest(t, "u", false, []string{"bf16_moe_gu_kernel"}, nil,
		[]string{"layer0.mlp.in", "layer0.mlp.experts", "layer34.mlp.in", "layer34.mlp.experts"},
		[][3]float64{{0.89, 0.89, 1}, {0.02694, 0.02701, 1}, {1.475, 1.47, 1}, {0.02123, 0.03, 1}})
	if ok, why := e2eRowVerdict("u", "mlp.experts.gate_up_proj", "bf16_moe_gu_kernel"); ok || !strings.Contains(why, "layer34.mlp.experts is more than") {
		t.Fatalf("a printed layer apart: %v %s", ok, why)
	}
}

// 12/09 03:49:25 the port printed layer0.mlp and not layer0.mlp.experts: a row of the experts'
// groups is judged by the most specific module holding them that the port printed
func TestARowIsJudgedByTheMostSpecificModuleThePortPrinted(t *testing.T) {
	e2eMeasuredForTest(t, "u", false, []string{"bf16_moe_gu_kernel"}, nil,
		[]string{"layer0.mlp.in", "layer0.mlp", "layer0.mlp.experts"},
		[][3]float64{{0.8907, 0.8911, 1}, {0.02789, 0.0279, 1}, {0.02694, 0, 0}})
	if ok, why := e2eRowVerdict("u", "mlp.experts.gate_up_proj", "bf16_moe_gu_kernel"); !ok {
		t.Fatalf("layer0.mlp printed and agreeing: %s", why)
	}
	e2eMeasuredForTest(t, "u", false, []string{"bf16_moe_gu_kernel"}, nil,
		[]string{"layer0.mlp.in", "layer0.mlp", "layer0.mlp.experts"},
		[][3]float64{{0.8907, 0.8911, 1}, {0.02789, 0.0279, 1}, {0.02694, 0.003, 1}})
	if ok, why := e2eRowVerdict("u", "mlp.experts.gate_up_proj", "bf16_moe_gu_kernel"); ok || !strings.Contains(why, "layer0.mlp.experts is more than") {
		t.Fatalf("the experts printed and apart, judged by them: %v %s", ok, why)
	}
	e2eMeasuredForTest(t, "u", false, []string{"bf16_moe_gu_kernel"}, nil,
		[]string{"layer0.mlp.in", "layer0.mlp", "layer0.mlp.experts"},
		[][3]float64{{0.8907, 0.8911, 1}, {0.02789, 0, 0}, {0.02694, 0, 0}})
	if ok, why := e2eRowVerdict("u", "mlp.experts.gate_up_proj", "bf16_moe_gu_kernel"); ok || !strings.Contains(why, "line named layer0.mlp.experts") {
		t.Fatalf("nothing printed, the most specific named: %v %s", ok, why)
	}
}

// 12/09 06:31:04 the port printed no module of any attention layer, every layer's output up to
// layer33 within 0.5%: a row is judged by the layer's output where the port printed no module of it,
// the layer's input being the hidden state before it
func TestALayersOutputHoldsEveryModuleOfIt(t *testing.T) {
	e2eMeasuredForTest(t, "u", false, []string{"q35_kv_append_bf16_kernel"}, nil,
		[]string{"embed", "layer0.out", "layer1.out", "layer2.out", "layer3.out", "layer3.self_attn.in", "layer3.self_attn", "layer3.self_attn.k_proj"},
		[][3]float64{{0.0115, 0.0115, 1}, {0.0325, 0.0327, 1}, {0.0517, 0.0518, 1}, {0.1558, 0.1559, 1}, {0.1581, 0.1583, 1}, {1.0, 0, 0}, {0.2, 0, 0}, {0.3, 0, 0}})
	if ok, why := e2eRowVerdict("u", "self_attn.k_proj.weight", "q35_kv_append_bf16_kernel"); !ok {
		t.Fatalf("layer3.out printed and agreeing: %s", why)
	}
	e2eMeasuredForTest(t, "u", false, []string{"q35_kv_append_bf16_kernel"}, nil,
		[]string{"embed", "layer0.out", "layer1.out", "layer2.out", "layer3.out", "layer3.self_attn.k_proj"},
		[][3]float64{{0.0115, 0.0115, 1}, {0.0325, 0.0327, 1}, {0.0517, 0.0518, 1}, {0.1558, 0.1559, 1}, {0.1581, 0.2, 1}, {0.3, 0, 0}})
	if ok, why := e2eRowVerdict("u", "self_attn.k_proj.weight", "q35_kv_append_bf16_kernel"); ok || !strings.Contains(why, "layer3.out is more than") {
		t.Fatalf("layer3.out apart: %v %s", ok, why)
	}
	e2eMeasuredForTest(t, "u", false, []string{"q35_kv_append_bf16_kernel"}, nil,
		[]string{"embed", "layer0.out", "layer1.out", "layer2.out", "layer3.out", "layer3.self_attn"},
		[][3]float64{{0.0115, 0.0115, 1}, {0.0325, 0.0327, 1}, {0.0517, 0.0518, 1}, {0.1558, 0.3, 1}, {0.1581, 0.4, 1}, {0.2, 0, 0}})
	if ok, why := e2eRowVerdict("u", "self_attn.k_proj.weight", "q35_kv_append_bf16_kernel"); ok || !strings.Contains(why, "takes an input already apart, first layer2.out") {
		t.Fatalf("layer3's input apart: %v %s", ok, why)
	}
	if n := e2eModuleNames(e2eMeasure{Order: []string{"embed", "layer0.out", "layer0.mlp", "norm.out"}}); n != "embed, mlp, norm.out" {
		t.Fatal(n)
	}
}

// 12/09 07:42:53 layer38.out was 15% apart and the rows of k_proj were refused for
// layer39.self_attn.k_proj, printed without its input: a module of a layer whose input is apart is
// not judged, and the layers whose input agrees are
func TestAModuleOfALayerWhoseInputIsApartIsNotJudged(t *testing.T) {
	e2eMeasuredForTest(t, "u", false, []string{"q35_kv_append_bf16_kernel"}, nil,
		[]string{"embed", "layer0.out", "layer1.out", "layer2.out", "layer3.out", "layer38.out", "norm.out", "layer3.self_attn", "layer39.self_attn", "layer39.self_attn.k_proj"},
		[][3]float64{{0.0115, 0.0115, 1}, {0.0325, 0.0327, 1}, {0.0517, 0.0518, 1}, {0.1558, 0.1559, 1}, {0.1581, 0.1583, 1}, {0.2355, 0.2001, 1}, {2.341, 1.5, 1}, {0.2, 0, 0}, {0.2, 0, 0}, {0.6819, 0.7213, 1}})
	if ok, why := e2eRowVerdict("u", "self_attn.k_proj.weight", "q35_kv_append_bf16_kernel"); !ok {
		t.Fatalf("layer3 agreeing, layer39's input apart: %s", why)
	}
}

// 12/09 10:54 to 12:47 the experts' rows were refused at the run of 07:42:53 while every later run
// failed integration_e2e_loader_not_port: a refusal says how old its measure is and why
func TestARefusalSaysTheRunsSinceItsMeasureWereNotJudged(t *testing.T) {
	oldDir := e2eMeasureDir
	dir := t.TempDir()
	e2eMeasureDir = func() string { return dir }
	t.Cleanup(func() { e2eMeasureDir = oldDir })
	e2eMeasuredForTest(t, "u", false, []string{"bf16_moe_gu_kernel"}, nil,
		[]string{"embed", "layer33.out", "layer34.out", "layer34.mlp"},
		[][3]float64{{0.0115, 0.0115, 1}, {0.2044, 0.2034, 1}, {0.2032, 0.1982, 1}, {0.04, 0, 0}})
	_, why := e2eRowVerdict("u", "mlp.experts.gate_up_proj", "bf16_moe_gu_kernel")
	if strings.Contains(why, "not judged") {
		t.Fatalf("no later run: %s", why)
	}
	text := "no rate measured; the evaluation would fail integration_e2e_loader_not_port: integration_e2e_loader_not_port: in e2e.sh pid 1 ..."
	if w := e2eUnjudgedWhy(text); w != "integration_e2e_loader_not_port" {
		t.Fatal(w)
	}
	noteE2EUnjudged("u", e2eUnjudgedWhy(text), time.Date(2026, 12, 9, 12, 29, 33, 0, time.Local))
	_, why = e2eRowVerdict("u", "mlp.experts.gate_up_proj", "bf16_moe_gu_kernel")
	if !strings.Contains(why, "layer34.out is more than") || !strings.Contains(why, "every end-to-end run since it, the last at 12:29:33, failed integration_e2e_loader_not_port and was not judged") || !strings.HasSuffix(why, ")") {
		t.Fatal(why)
	}
}

// 12/09 15:25:16 the run's 8 tokens were the implementation's and kernel_unported held kernels it had
// launched, for rows naming reference kernels of other signatures: such a kernel is not held
func TestAKernelTheRunWhoseTokensAgreeLaunchedIsNotHeld(t *testing.T) {
	e2eMeasuredForTest(t, "uint_ok", true, []string{"q35_kv_append_bf16_kernel"}, nil, nil, nil)
	if !e2eOwnByTokens("uint_ok", "q35_kv_append_bf16_kernel") || e2eOwnByTokens("uint_ok", "never_launched_kernel") {
		t.Fatal("launched by a run whose tokens agree, and only that")
	}
	e2eMeasuredForTest(t, "uint_ok", false, []string{"q35_kv_append_bf16_kernel"}, nil, nil, nil)
	if e2eOwnByTokens("uint_ok", "q35_kv_append_bf16_kernel") {
		t.Fatal("a run whose tokens do not agree")
	}
}

// the gate itself: the integration unit's kernel launched by a run whose tokens agree is not held
func TestKernelUnportedHoldsNoKernelTheRunWhoseTokensAgreeLaunched(t *testing.T) {
	in := GateInput{UnitID: "uint_tok", PortFiles: map[string]bool{}, RowKernels: map[string]map[string]bool{},
		Kernels: map[string][]string{"src/driver/q35_attn.cu": {"q35_kv_append_bf16_kernel"}}}
	if kinds, _ := unitGatesAll(in); !hasString(kinds, "kernel_unported") {
		t.Fatalf("no run measured: %v", kinds)
	}
	e2eMeasuredForTest(t, "uint_tok", true, []string{"q35_kv_append_bf16_kernel"}, nil, nil, nil)
	if kinds, texts := unitGatesAll(in); hasString(kinds, "kernel_unported") {
		t.Fatalf("held: %v", texts)
	}
}

// a judged run whose tokens agreed keeps no module: an unjudged run after it does not put it away
func TestAnUnjudgedRunDoesNotPutAwayOneWhoseTokensAgreed(t *testing.T) {
	oldDir := e2eMeasureDir
	dir := t.TempDir()
	e2eMeasureDir = func() string { return dir }
	t.Cleanup(func() {
		e2eMeasureDir = oldDir
		e2eMeasureMu.Lock()
		delete(e2eMeasureBy, "uok")
		e2eMeasureMu.Unlock()
	})
	keepE2EMeasure("uok", e2eMeasure{At: time.Now(), Kernels: map[string]bool{"k": true}, TokensAgree: true, Modules: map[string]e2eModule{}})
	noteE2EMeasure("uok", EvalBenchRun{Kernels: []string{"other"}}, false, time.Now())
	if m, _ := e2eMeasureOf("uok"); !m.TokensAgree || !m.Kernels["k"] {
		t.Fatalf("%+v", m)
	}
}

// 12/09 15:57:48 and 12/10 01:56:26 the runs' tokens agreed at 5.28 and 1.88 tok/s: what is kept of
// a run holds the rate the kernel measured for it
func TestTheRateTheKernelMeasuredIsKeptWithTheRun(t *testing.T) {
	t.Setenv("EINSTEINOS_CRASH_DIR", t.TempDir())
	e2eMeasureMu.Lock()
	delete(e2eMeasureBy, "urate")
	e2eMeasureMu.Unlock()
	at := time.Date(2026, 12, 9, 15, 57, 48, 0, time.Local)
	br := EvalBenchRun{Kernels: []string{"k"}, Metrics: []Metric{{Label: "other", Value: 99}, {Label: e2eMeasuredLabel, Value: 5.28, Unit: "tok/s"}}}
	noteE2EMeasure("urate", br, false, at)
	m, ok := e2eMeasureOf("urate")
	if !ok || m.Rate != 5.28 {
		t.Fatalf("%+v %v", m, ok)
	}
	e2eMeasureMu.Lock()
	delete(e2eMeasureBy, "urate")
	e2eMeasureMu.Unlock()
	if m, ok := e2eMeasureOf("urate"); !ok || m.Rate != 5.28 {
		t.Fatalf("read back after a restart: %+v %v", m, ok)
	}
	if r := e2eRateOf(EvalBenchRun{}); r != 0 {
		t.Fatal(r)
	}
}

// 12/10 02:52:06, 03:40:51 and 03:59:20 every gate passed and only the evaluation ran the end-to-end
// run, whose 8 tokens were the implementation's at 1.88 tok/s: what it measured is kept, its tokens
// judged when the judge's gate ran on them
func TestTheEvaluationsRunIsKeptForTheUnit(t *testing.T) {
	e2eMeasureMu.Lock()
	delete(e2eMeasureBy, "uev")
	e2eMeasureMu.Unlock()
	oldAgreed := evalTokensAgreed
	t.Cleanup(func() { evalTokensAgreed = oldAgreed })
	br := EvalBenchRun{Kernels: []string{"bf16_moe_gu_kernel"}, GeneratedIDs: make([]int, 8), Metrics: []Metric{{Label: e2eMeasuredLabel, Value: 1.8812}}}
	evalTokensAgreed = 8
	at := time.Date(2026, 12, 10, 2, 52, 6, 0, time.UTC)
	noteEvalE2E("uev", br, "", at)
	m, ok := e2eMeasureOf("uev")
	if !ok || !m.TokensAgree || m.Rate != 1.8812 || !m.At.Equal(at) || !m.Kernels["bf16_moe_gu_kernel"] {
		t.Fatalf("%+v %v", m, ok)
	}
	// a run the judge did not reach does not replace it
	evalTokensAgreed = 0
	noteEvalE2E("uev", EvalBenchRun{Kernels: []string{"x"}}, "integration_e2e_loader_not_port", at.Add(time.Hour))
	if m, _ := e2eMeasureOf("uev"); !m.TokensAgree || !m.At.Equal(at) {
		t.Fatalf("%+v", m)
	}
}

// 12/16 22:08:50 build/generate_model launched k_attn and thirteen more, and kernels of 6 of the
// 23 units the model's forward uses, so it was not the run's runner: the rows naming k_attn were
// refused as the run having "launched 0 distinct kernel(s)", while integration_e2e_not_port
// listed the 14 it launched. A run with no runner says so, and who launched the kernel.
func TestARunWithNoRunnerSaysSoAndWhoLaunchedTheKernel(t *testing.T) {
	oldDir := e2eMeasureDir
	dir := t.TempDir()
	e2eMeasureDir = func() string { return dir }
	t.Cleanup(func() {
		e2eMeasureMu.Lock()
		delete(e2eMeasureBy, "unr")
		e2eMeasureMu.Unlock()
		e2eMeasureDir = oldDir
	})
	br := EvalBenchRun{
		Kernels:  []string{"k_attn", "k_gemv", "router_top10_kernel"},
		TokensBy: map[int][]string{}, // the probe ran; no process printed the tokens the runner prints
		Loaders: []E2ELoader{{PID: 57020, Exe: "/tmp/einsteinos_verify_uintegratione5509707730d/build/generate_model", Port: true, Built: true, Weights: 1045,
			PortKernels: []string{"k_attn", "k_gemv"}}},
	}
	at := time.Date(2026, 12, 16, 22, 8, 50, 0, time.Local)
	noteE2EMeasure("unr", br, false, at)
	m, ok := e2eMeasureOf("unr")
	if !ok || !m.NoRunner || m.LaunchedBy["k_attn"] != "build/generate_model" || m.LaunchedBy["router_top10_kernel"] != "a process of the run" {
		t.Fatalf("%+v", m)
	}
	ok, why := e2eRowVerdict("unr", "self_attn.v_proj.weight", "k_attn")
	if ok || !strings.Contains(why, "build/generate_model launched k_attn, but the run had no runner") || strings.Contains(why, "launched 0 distinct") {
		t.Fatalf("k_attn: %v %q", ok, why)
	}
	if ok, why := e2eRowVerdict("unr", "linear_attn.norm.weight", "k_gdn_norm_gate"); ok || !strings.Contains(why, "had no runner") || !strings.Contains(why, "no process of it launched k_gdn_norm_gate") {
		t.Fatalf("k_gdn_norm_gate: %v %q", ok, why)
	}
	// kept across a restart
	e2eMeasureMu.Lock()
	delete(e2eMeasureBy, "unr")
	e2eMeasureMu.Unlock()
	if m, ok := e2eMeasureOf("unr"); !ok || !m.NoRunner || m.LaunchedBy["k_gemv"] != "build/generate_model" {
		t.Fatalf("read back: %v %+v", ok, m)
	}
	// a run whose runner launched the kernels is judged as before
	br.RunnerKernels = []string{"k_attn", "k_gemv"}
	noteE2EMeasure("unr", br, false, at.Add(time.Minute))
	if m, _ := e2eMeasureOf("unr"); m.NoRunner || !m.Kernels["k_attn"] {
		t.Fatalf("with a runner: %+v", m)
	}
}
