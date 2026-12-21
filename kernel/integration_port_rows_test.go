package kernel

import (
	"fmt"
	"os"
	"os/exec"
	"path"
	"strings"
	"testing"
)

// 11/23 16:29:13 kernel_unported held the kernels the planner's missing lines had given the
// integration unit, and at 16:43 its port map named the reference's test helpers (check,
// s2_weight, sigmoid_f) as their counterparts: such a row does not count; a missing:<group> row
// for a group the planner's answer gives the unit does, as does a reference kernel another unit
// ports as a kernel
func TestTheIntegrationUnitsPortRowsAreChecked(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/pcd027bc02f.tsv": "src/kernels/cuda/elementwise.cu\trms_norm_kernel\tsrc/kernels/gpu/ew_ops.cu\trms_norm_weighted_kernel\n",
		"src/kernels/gpu/ew_ops.cu":        "__global__ void rms_norm_weighted_kernel(float* x) {}\n",
		".einsteinOS/port/uint.tsv": "src/kernels/gdn_parity.cpp\tcheck\tsrc/kernels/gpu/gdn_layer.cu\tgdn_ssm_norm_kernel\n" +
			"missing:model.language_model.layers.{i}.linear_attn.conv1d.weight\t-\tsrc/kernels/gpu/gdn_conv.cu\tgdn_bf16_conv_step_kernel\n" +
			"missing:model.visual.patch_embed.proj.weight\t-\tsrc/kernels/gpu/vis.cu\tpatch_kernel\n" +
			"src/kernels/cuda/elementwise.cu\trms_norm_kernel\tsrc/kernels/gpu/rms_bf16.cu\trms_norm_bf16w_inplace_kernel\n",
	})
	integrationAnswersMu.Lock()
	integrationAnswers["uint"] = IntegrationModelPlan{Ops: []IntegrationOp{{Group: "model.language_model.layers.{i}.linear_attn.conv1d.weight", What: "depthwise conv1d"}}}
	integrationAnswersMu.Unlock()
	e2eMeasuredForTest(t, "uint", true, []string{"gdn_bf16_conv_step_kernel", "patch_kernel"}, nil, nil, nil)
	defer func() { integrationAnswersMu.Lock(); delete(integrationAnswers, "uint"); integrationAnswersMu.Unlock() }()
	files, refused := integrationPortFiles(ws, "uint", readPortMap(ws, "uint"))
	if !files["src/kernels/gpu/gdn_conv.cu"] || !files["src/kernels/gpu/rms_bf16.cu"] || files["src/kernels/gpu/gdn_layer.cu"] || files["src/kernels/gpu/vis.cu"] {
		t.Fatalf("files %v", files)
	}
	all := strings.Join(refused, "\n")
	if len(refused) != 2 || !strings.Contains(all, "check → src/kernels/gpu/gdn_layer.cu gdn_ssm_norm_kernel (no unit ports check as a kernel; ") || !strings.Contains(all, "missing:model.visual.patch_embed.proj.weight → src/kernels/gpu/vis.cu patch_kernel (no missing line") {
		t.Fatalf("%q", refused)
	}
	in := GateInput{UnitID: "uint", PortFiles: files, PortFilesRefused: refused, Kernels: map[string][]string{"src/kernels/gpu/gdn_layer.cu": {"gdn_ssm_norm_kernel"}}}
	kinds, texts := unitGatesAll(in)
	if len(kinds) == 0 || kinds[0] != "kernel_unported" || !strings.Contains(texts[0], "1 row(s) of the port map do not count") || !strings.Contains(texts[0], "1 other row(s) of the map write into none of these files") {
		t.Fatalf("%v %v", kinds, texts)
	}
}

// 11/25 06:27:29 nine files' 38 kernels were given as one list cut at 12: each file is given
// with every kernel it defines
func TestTheUnportedKernelsAreGivenWithTheirFiles(t *testing.T) {
	ks := map[string][]string{}
	for i := 0; i < 20; i++ {
		ks["src/a.cu"] = append(ks["src/a.cu"], fmt.Sprintf("a%02d_kernel", i))
	}
	ks["src/b.cu"] = []string{"z_kernel", "b_kernel"}
	in := GateInput{UnitID: "uint", PortFiles: map[string]bool{}, Kernels: ks}
	_, texts := unitGatesAll(in)
	if len(texts) == 0 || !strings.Contains(texts[0], "kernel_unported: 2 file(s) define") || !strings.Contains(texts[0], "a19_kernel)") ||
		!strings.Contains(texts[0], "; src/b.cu (b_kernel z_kernel)") || strings.Contains(texts[0], "more)") {
		t.Fatalf("%v", texts)
	}
}

// 11/25 06:27:29 the nine rows writing into the held files sorted after 184 others and were cut:
// those rows come first, all of them
func TestTheRowsIntoTheHeldFilesComeFirst(t *testing.T) {
	var refused []string
	for i := 0; i < 30; i++ {
		refused = append(refused, fmt.Sprintf("src/a%02d.cpp main → src/a%02d.cpp main (no unit ports main as a kernel)", i, i))
	}
	for i := 0; i < 9; i++ {
		refused = append(refused, fmt.Sprintf("tests/t.cu test_%d → src/k%d.cu k%d_kernel (no unit ports test_%d as a kernel)", i, i, i, i))
	}
	var held []string
	for i := 0; i < 9; i++ {
		held = append(held, fmt.Sprintf("src/k%d.cu", i))
	}
	got := refusedRowsText(refused, held)
	if !strings.HasPrefix(got, "tests/t.cu test_0 → src/k0.cu") || !strings.Contains(got, "src/k8.cu k8_kernel") || !strings.HasSuffix(got, "; 30 other row(s) of the map write into none of these files, and this gate does not judge them") || strings.Contains(got, "src/a00.cpp") {
		t.Fatal(got)
	}
}

// 11/25 06:27:29 165 of the 193 rows that did not count named the same file and function on both
// sides, each given alone with "no unit ports main as a kernel": they are said to be that, in one line
func TestRowsNamingTheSameFileAndFunctionOnBothSidesAreOneLine(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/uint.tsv": "src/core/device_main.cpp\tmain\tsrc/core/device_main.cpp\tmain\n" +
			"src/kernels/x_parity.cpp\tcheck\tsrc/kernels/x_parity.cpp\tcheck\n" +
			"tests/t.cu\ttest_k\tsrc/k.cu\tk_kernel\n",
	})
	_, refused := integrationPortFiles(ws, "uint", readPortMap(ws, "uint"))
	got := refusedRowsText(refused, []string{"src/k.cu"})
	if !strings.HasPrefix(got, "tests/t.cu test_k → src/k.cu k_kernel (no unit ports test_k as a kernel; ") || !strings.Contains(got, "missing:<group>, where <group>") || !strings.HasSuffix(got, "; 2 other row(s) of the map write into none of these files, and this gate does not judge them") {
		t.Fatal(got)
	}
}

// 11/25 06:27:29 kernel_unported asked for missing:<group> rows and named no group: the groups the
// planner's missing lines give the unit are given
func TestKernelUnportedNamesThePlannersMissingGroups(t *testing.T) {
	integrationAnswersMu.Lock()
	integrationAnswers["uint"] = IntegrationModelPlan{Ops: []IntegrationOp{
		{Group: "model.language_model.layers.{i}.mlp.gate.weight", What: "router"},
		{Group: "model.language_model.layers.{i}.input_layernorm.weight", What: "norm"},
		{Group: "model.language_model.embed_tokens.weight", Unit: "u7991572426", What: "embed"},
	}}
	integrationAnswersMu.Unlock()
	defer func() { integrationAnswersMu.Lock(); delete(integrationAnswers, "uint"); integrationAnswersMu.Unlock() }()
	g := integrationMissingGroups("uint")
	if len(g) != 2 || g[0] != "model.language_model.layers.{i}.input_layernorm.weight" {
		t.Fatalf("%v", g)
	}
	in := GateInput{UnitID: "uint", PortFiles: map[string]bool{}, MissingGroups: g, Kernels: map[string][]string{"src/ix_router_top10_wave.cu": {"router_top10_wave_kernel"}}}
	_, texts := unitGatesAll(in)
	if len(texts) == 0 || !strings.Contains(texts[0], "; the planner's missing lines give the integration unit 2 tensor group(s): model.language_model.layers.{i}.input_layernorm.weight model.language_model.layers.{i}.mlp.gate.weight") {
		t.Fatalf("%v", texts)
	}
}

// 11/25 the reference's src/program/generate.cpp had its counterpart in src/driver/generate_cli.cpp
// and the integration unit's e2e.sh ran parity tests and never generate_cli: each reference
// program a port map row gives a counterpart is given with it and whether an e2e.sh names it
func TestTheReferencesProgramsAreGivenWithWhetherE2ERunsThem(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/ub25e8eba7f.tsv": "src/program/generate.cpp\tmain\tsrc/driver/generate_cli.cpp\tmain\n" +
			"src/kernels/gr_parity.cpp\tmain\tsrc/kernels/gr_parity.cpp\tmain\n",
		".einsteinOS/port/u1.tsv":                "src/kernels/gr_parity.cpp\tmain\ttests/gr_parity_port.cpp\tmain\n",
		".einsteinOS/verify/uintegration/e2e.sh": "\"$BUILD/gr_parity_port\" --selftest\n",
	})
	got := strings.Join(refPrograms(ws), "\n")
	want := "src/kernels/gr_parity.cpp main → tests/gr_parity_port.cpp main; .einsteinOS/verify/uintegration/e2e.sh names gr_parity_port; no build.sh beside an e2e.sh names tests/gr_parity_port.cpp (0 other build.sh do)\n" +
		"src/program/generate.cpp main → src/driver/generate_cli.cpp main; no e2e.sh of the tree names generate_cli; no build.sh beside an e2e.sh names src/driver/generate_cli.cpp (0 other build.sh do)"
	if got != want {
		t.Fatalf("%s", got)
	}
}

// 11/25 12:23 the embed part, told only that no unit ported its test_X names as kernels, wrote
// each file's rows twice, launcher and kernel names, "to cover two possible check formats": a
// refused row is given what column 2 is, with the rows that count for its file
func TestARefusedRowIsGivenTheRowsThatCountForItsFile(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/pcd027bc02f.tsv": "src/kernels/cuda/elementwise.cu\trms_norm_kernel\tsrc/kernels/gpu/ew_ops.cu\trms_norm_weighted_kernel\n",
		"src/kernels/gpu/ew_ops.cu":        "__global__ void rms_norm_weighted_kernel(float* x) {}\n",
		".einsteinOS/port/uint.tsv": "tests/k39_integration/ln_parity.cu\ttest_rms\tsrc/kernels/gpu/ew_ops.cu\trms_norm_weighted\n" +
			"tests/k39_integration/embed_parity.cu\ttest_embed_gather16\tsrc/prefill/kernels.cu\tgather_rows16_kernel\n",
	})
	_, refused := integrationPortFiles(ws, "uint", readPortMap(ws, "uint"))
	all := strings.Join(refused, "\n")
	for _, want := range []string{
		"test_rms → src/kernels/gpu/ew_ops.cu rms_norm_weighted (no unit ports test_rms as a kernel; column 2 is the reference's function another unit's port map ports as a kernel — the reference kernels the units ported into src/kernels/gpu/ew_ops.cu are given after the rows)",
		"test_embed_gather16 → src/prefill/kernels.cu gather_rows16_kernel (no unit ports test_embed_gather16 as a kernel; column 2 is the reference's function another unit's port map ports as a kernel, and no unit's map writes a kernel into src/prefill/kernels.cu: a row for it counts with column 1 missing:<group>, where <group>",
	} {
		if !strings.Contains(all, want) {
			t.Fatalf("lacks %q:\n%s", want, all)
		}
	}
	// 11/26 17:3x each of 28 refused rows carried its file's list: the gate gives it once
	in := GateInput{UnitID: "uint", PortFiles: map[string]bool{}, PortFilesRefused: refused, PortedInto: integrationPortedInto(ws, "uint"),
		Kernels: map[string][]string{"src/kernels/gpu/ew_ops.cu": {"rms_norm_weighted"}}}
	integrationAnswers["uint"] = IntegrationModelPlan{Ops: []IntegrationOp{{Group: "g", Unit: "pcd027bc02f", Kernel: "rms_norm_weighted_kernel"}}}
	defer delete(integrationAnswers, "uint")
	in.PortedInto = integrationPortedInto(ws, "uint")
	_, texts := unitGatesAll(in)
	w := "; the reference kernels the units ported into these files: src/kernels/gpu/ew_ops.cu: src/kernels/cuda/elementwise.cu rms_norm_kernel (pcd027bc02f ports it as rms_norm_weighted_kernel)"
	if len(texts) == 0 || strings.Count(texts[0], "src/kernels/cuda/elementwise.cu rms_norm_kernel") != 1 || !strings.Contains(texts[0], w) {
		t.Fatalf("%v", texts)
	}
}

// 11/25 23:05:05 220 rows did not count, the conversation having written
// missing:router_top10_kernel, missing:router_top10_wave and two tensor names of the model as
// groups: a refused missing: row is given the groups the planner's own missing lines name
func TestARefusedMissingRowIsGivenThePlannersGroups(t *testing.T) {
	defer delete(integrationAnswers, "uint")
	integrationAnswers["uint"] = IntegrationModelPlan{Ops: []IntegrationOp{
		{Group: "model.language_model.layers.{i}.mlp.experts.gate_up_proj", What: "the MoE experts"},
		{Group: "model.language_model.layers.{i}.linear_attn.conv1d.weight", What: "depthwise conv1d"},
		{Group: "model.language_model.layers.{i}.mlp.router", What: "the router", Unit: "u1"},
	}}
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/uint.tsv": "missing:router_top10_kernel\t-\tsrc/ix_router_top10_wave.cu\trouter_top10_wave_kernel\n" +
			"missing:model.language_model.layers.{i}.mlp.experts.gate_up_proj\t-\tsrc/ix_moe.cu\tmoe_kernel\n",
		"src/ix_router_top10_wave.cu": "__global__ void router_top10_wave_kernel(float* x) {}\n",
		"src/ix_moe.cu":               "__global__ void moe_kernel(const float* w, float* x) {}\nvoid moe(L& l) { moe_kernel<<<1, 1>>>(l.gate_up_proj, l.x); }\n",
	})
	e2eMeasuredForTest(t, "uint", true, []string{"moe_kernel", "router_top10_wave_kernel"}, nil, nil, nil)
	files, refused := integrationPortFiles(ws, "uint", readPortMap(ws, "uint"))
	if !files["src/ix_moe.cu"] {
		t.Fatalf("a row naming a group of the planner did not count: %v", files)
	}
	all := strings.Join(refused, "\n")
	want := "missing:router_top10_kernel → src/ix_router_top10_wave.cu router_top10_wave_kernel (no missing line of the planner's names this group; its 2 missing line(s) name the groups given after the rows)"
	if !strings.Contains(all, want) {
		t.Fatalf("lacks %q:\n%s", want, all)
	}
	if strings.Contains(all, "mlp.router") {
		t.Fatalf("a group a unit holds named as missing:\n%s", all)
	}
}

// 11/25 18:58:58 the conversation wrote the reference's own kernel names in column 2, names no
// map ports as a kernel: a refused row says when another unit's map does hold that reference
// function and what it ports it into
func TestARefusedRowSaysWhereTheReferenceFunctionIsPorted(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/pcd027bc02f.tsv": "src/kernels/cuda/native_moe.cu\tmoe_router_logits_kernel\tsrc/moe_host.cpp\tmoe_router_logits_host\n",
		"src/moe_host.cpp":                 "void moe_router_logits_host(float* x) {}\n",
		".einsteinOS/port/uint.tsv":        "src/kernels/cuda/native_moe.cu\tmoe_router_logits_kernel\tsrc/kernels/gpu/moe_native.cu\tmoe_router_logits_kernel\n",
		"src/kernels/gpu/moe_native.cu":    "__global__ void moe_router_logits_kernel(float* x) {}\n",
	})
	_, refused := integrationPortFiles(ws, "uint", readPortMap(ws, "uint"))
	want := "(pcd027bc02f's map does port it, into src/moe_host.cpp moe_router_logits_host, which defines no __global__ kernel)"
	if all := strings.Join(refused, "\n"); !strings.Contains(all, want) {
		t.Fatalf("lacks %q:\n%s", want, all)
	}
}

// 11/26 04:15:56 the same rows stood under port_ref_file_unknown and under port_extra, each
// row named twice: a row whose column 1 is no reference file is left to port_ref_file_unknown
func TestARowWhoseColumn1IsNoReferenceFileIsNamedOnce(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/uint.tsv": "tests/k39_integration/elementwise_parity.cu\ttest_rms\tsrc/kernels/gpu/ew_ops.cu\trms_kernel\n" +
			"src/kernels/cuda/elementwise.cu\tnot_a_symbol\tsrc/kernels/gpu/ew_ops.cu\tx_kernel\n",
	})
	syms := []RefSymbol{{File: "src/kernels/cuda/elementwise.cu", Name: "rms_norm_kernel"}}
	extra := portExtra(ws, "uint", syms)
	all := strings.Join(extra, "\n")
	if strings.Contains(all, "elementwise_parity.cu") {
		t.Fatalf("a row port_ref_file_unknown names was named again:\n%s", all)
	}
	if !strings.Contains(all, "not_a_symbol") {
		t.Fatalf("a row of a reference file naming no definition was not named:\n%s", all)
	}
	if un := portRefFiles(ws, "uint", syms); len(un) != 1 || !strings.Contains(un[0], "elementwise_parity.cu") {
		t.Fatalf("%q", un)
	}
}

// 11/26 04:27:08 216 rows did not count and nearly all took this branch, where the row is told
// to use column 1 missing:<group>: the groups the planner's missing lines name are given here too
func TestTheBranchAskingForAMissingRowNamesTheGroups(t *testing.T) {
	defer delete(integrationAnswers, "uint")
	integrationAnswers["uint"] = IntegrationModelPlan{Ops: []IntegrationOp{
		{Group: "model.language_model.layers.{i}.linear_attn.conv1d.weight", What: "depthwise conv1d"},
	}}
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/uint.tsv":         "src/kernels/cuda/native_gdn.cu\tgdn_bf16_conv_step_kernel\tsrc/kernels/gpu/gdn_bf16_layer.cu\tgdn_bf16_conv_step_kernel\n",
		"src/kernels/gpu/gdn_bf16_layer.cu": "__global__ void gdn_bf16_conv_step_kernel(float* x) {}\n",
	})
	_, refused := integrationPortFiles(ws, "uint", readPortMap(ws, "uint"))
	want := "a row for it counts with column 1 missing:<group>, where <group> is one of the 1 the planner's missing lines name, given after the rows"
	if all := strings.Join(refused, "\n"); !strings.Contains(all, want) {
		t.Fatalf("lacks %q:\n%s", want, all)
	}
}

// 11/26 05:43:17 a command of the moe part wrote a planner group in column 1 without its
// missing: prefix, and the row was told only that it is no reference file: the prefix is named
func TestAGroupWrittenWithoutItsPrefixIsTold(t *testing.T) {
	defer delete(integrationAnswers, "uint")
	integrationAnswers["uint"] = IntegrationModelPlan{Ops: []IntegrationOp{
		{Group: "model.language_model.layers.{i}.mlp.gate.weight", What: "the router"},
	}}
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/uint.tsv": "model.language_model.layers.{i}.mlp.gate.weight\trouter_top10\tsrc/ix_router_top10_wave.cu\trouter_top10_wave_kernel\n" +
			"include/baloon/kg_kernels.hpp\tf\tsrc/a.cu\tg\n",
	})
	got := strings.Join(portRefFiles(ws, "uint", []RefSymbol{{File: "src/kernels/cuda/router_top10.cu", Name: "x"}}), "\n")
	if !strings.Contains(got, "— it is a group of the planner's missing lines, which column 1 holds as missing:model.language_model.layers.{i}.mlp.gate.weight") {
		t.Fatalf("%s", got)
	}
	if n := strings.Count(got, "it is a group of the planner's"); n != 1 {
		t.Fatalf("a file that is no group was told so too:\n%s", got)
	}
}

// 11/26 09:49:16 each of 168 refused rows carried the same list of the planner's groups and the
// text came to 14355 bytes, of which the conversation was shown 8000: the rows name no group and
// the gate gives them once
func TestTheGroupsAreGivenOnceNotWithEachRow(t *testing.T) {
	integrationAnswers["uint"] = IntegrationModelPlan{Ops: []IntegrationOp{
		{Group: "model.visual.blocks.{i}.attn.proj.bias", What: "vit"},
		{Group: "model.visual.blocks.{i}.attn.qkv.bias", What: "vit"},
	}}
	t.Cleanup(func() { delete(integrationAnswers, "uint") })
	ws := t.TempDir()
	var rows strings.Builder
	for _, f := range []string{"check", "main", "rel_l1"} {
		rows.WriteString("src/kernels/shared_expert_parity.cpp\t" + f + "\tsrc/ix_shared_expert.cu\tswiglu_kernel\n")
	}
	putTree(t, ws, map[string]string{
		".einsteinOS/port/uint.tsv": rows.String(),
		"src/ix_shared_expert.cu":   "__global__ void swiglu_kernel(float* x) {}\n",
	})
	files, refused := integrationPortFiles(ws, "uint", readPortMap(ws, "uint"))
	in := GateInput{UnitID: "uint", PortFiles: files, PortFilesRefused: refused, MissingGroups: integrationMissingGroups("uint"),
		Kernels: map[string][]string{"src/ix_shared_expert.cu": {"swiglu_kernel"}}}
	_, texts := unitGatesAll(in)
	if len(texts) == 0 {
		t.Fatal("no gate")
	}
	if n := strings.Count(texts[0], "model.visual.blocks.{i}.attn.proj.bias"); n != 1 {
		t.Fatalf("the group is given %d times:\n%s", n, texts[0])
	}
}

// 11/26 07:28 to 11:34 the planner's 21 missing groups were all model.visual.*, off the text
// path, and the text gave them as the groups a GDN or router kernel's row may name
func TestTheMissingGroupsOffTheTextPathAreSaidToBe(t *testing.T) {
	groups := []string{"model.language_model.layers.{i}.mlp.gate.weight", "model.visual.blocks.{i}.attn.qkv.weight", "model.visual.pos_embed.weight"}
	in := GateInput{UnitID: "uint", PortFiles: map[string]bool{}, MissingGroups: groups,
		MissingOff: map[string]bool{"model.visual.blocks.{i}.attn.qkv.weight": true, "model.visual.pos_embed.weight": true},
		Kernels:    map[string][]string{"src/ix_router_top10_wave.cu": {"router_top10_wave_kernel"}}}
	_, texts := unitGatesAll(in)
	want := "; the planner's missing lines give the integration unit 3 tensor group(s), 1 of them on the model's text path: model.language_model.layers.{i}.mlp.gate.weight, and 2 off it, where no part is started: model.visual.blocks.{i}.attn.qkv.weight model.visual.pos_embed.weight"
	if len(texts) == 0 || !strings.Contains(texts[0], want) {
		t.Fatalf("lacks %q:\n%v", want, texts)
	}
	in.MissingGroups, in.MissingOff = groups[1:], map[string]bool{groups[1]: true, groups[2]: true}
	_, texts = unitGatesAll(in)
	if !strings.Contains(texts[0], "0 of them on the model's text path, and 2 off it") {
		t.Fatalf("none on the path is not said: %v", texts)
	}
}

// 11/26 07:28:43 the conversation wrote the row kernel_unported asked for — column 2 the reference
// kernel a unit ported, column 1 its reference file — and port_ref_file_unknown refused it,
// column 1 being no file of the integration unit's reference
func TestARowNamingAKernelAUnitPortedPassesEveryGate(t *testing.T) {
	integrationAnswers["uint"] = IntegrationModelPlan{Ops: []IntegrationOp{{Group: "model.language_model.layers.{i}.linear_attn.conv1d.weight", Unit: "pA", Kernel: "gdn_conv_kernel"}}}
	t.Cleanup(func() { delete(integrationAnswers, "uint") })
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/pA.tsv":           "src/kernels/cuda/gdn.cu\tgdn_conv_kernel\tsrc/kernels/gpu/gdn.cu\tgdn_conv_kernel\n",
		"src/kernels/gpu/gdn.cu":            "__global__ void gdn_conv_kernel(float* x) {}\n",
		".einsteinOS/port/uint.tsv":         "src/kernels/gdn_parity.cpp\tcheck\ttests/k39/gdn_parity.cu\tcheck\nsrc/kernels/cuda/gdn.cu\tgdn_conv_kernel\tsrc/kernels/gpu/gdn_bf16_layer.cu\tgdn_bf16_conv_step_kernel\n",
		"src/kernels/gpu/gdn_bf16_layer.cu": "__global__ void gdn_bf16_conv_step_kernel(float* x) {}\n",
		"tests/k39/gdn_parity.cu":           "int check() { return 0; }\n",
	})
	syms := []RefSymbol{{File: "src/kernels/gdn_parity.cpp", Name: "check", Kind: "func"}}
	if r := portRefFiles(ws, "uint", syms); len(r) != 0 {
		t.Fatalf("port_ref_file_unknown: %v", r)
	}
	if r := portExtra(ws, "uint", syms); len(r) != 0 {
		t.Fatalf("port_extra: %v", r)
	}
	if files, _ := integrationPortFiles(ws, "uint", readPortMap(ws, "uint")); !files["src/kernels/gpu/gdn_bf16_layer.cu"] {
		t.Fatalf("kernel_unported does not count it: %v", files)
	}
	// a unit that is not the integration unit is judged as before
	delete(integrationAnswers, "uint")
	if r := portRefFiles(ws, "uint", syms); len(r) != 1 {
		t.Fatalf("outside the integration unit: %v", r)
	}
}

// 11/26 07:28:43 a row naming router_top10_kernel from a file of the port was refused with nothing
// saying from which reference file pcd027bc02f ports it
func TestARefusedRowSaysWhereAUnitPortsItsName(t *testing.T) {
	integrationAnswers["uint"] = IntegrationModelPlan{Ops: []IntegrationOp{{Group: "g", Unit: "pA", Kernel: "router_top10_kernel"}}}
	t.Cleanup(func() { delete(integrationAnswers, "uint") })
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/pA.tsv":   "src/kernels/cuda/router_top10.cu\trouter_top10_kernel\tsrc/kernels/gpu/router.cu\trouter_top10_kernel\n",
		"src/kernels/gpu/router.cu": "__global__ void router_top10_kernel(float* x) {}\n",
		".einsteinOS/port/uint.tsv": "tests/k39/moe_parity.cu\trouter_top10_kernel\tsrc/kernels/gpu/moe_native.cu\tmoe_router_logits_kernel\n",
	})
	syms := []RefSymbol{{File: "src/kernels/gdn_parity.cpp", Name: "check", Kind: "func"}}
	r := portRefFiles(ws, "uint", syms)
	want := " — router_top10_kernel is a reference kernel a unit ported: src/kernels/cuda/router_top10.cu router_top10_kernel, by pA router_top10_kernel in src/kernels/gpu/router.cu"
	if len(r) != 1 || !strings.HasSuffix(r[0], want) {
		t.Fatalf("lacks %q: %v", want, r)
	}
}

// 11/26 07:12 the parts wrote kernels of their own for groups the planner's op lines gave to
// pcd027bc02f's kernels, and kernel_unported named none of those kernels
func TestKernelUnportedNamesTheKernelsTheOpLinesGive(t *testing.T) {
	integrationAnswers["uint"] = IntegrationModelPlan{Ops: []IntegrationOp{
		{Group: "model.language_model.layers.{i}.linear_attn.conv1d.weight", Unit: "pA", Kernel: "gdn_conv_kernel"},
		{Group: "mtp.layers.{i}.mlp.gate.weight", Unit: "pA", Kernel: "router_top10_kernel"},
		{Group: "model.visual.pos_embed.weight"},
	}, GroupsOff: []string{"model.visual.pos_embed.weight", "mtp.layers.{i}.mlp.gate.weight"}}
	t.Cleanup(func() { delete(integrationAnswers, "uint") })
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/pA.tsv": "src/kernels/cuda/gdn.cu\tgdn_conv_kernel\tsrc/kernels/gpu/gdn.cu\tgdn_conv_kernel\n",
	})
	got := integrationOpKernels(ws, "uint")
	want := []string{
		"pA gdn_conv_kernel (src/kernels/cuda/gdn.cu gdn_conv_kernel → src/kernels/gpu/gdn.cu): model.language_model.layers.{i}.linear_attn.conv1d.weight",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s", strings.Join(got, "\n"))
	}
	got = append(got, "pA router_top10_kernel (no row of its map names it): model.language_model.layers.{i}.mlp.gate.weight")
	in := GateInput{UnitID: "uint", PortFiles: map[string]bool{}, OpKernels: got,
		Kernels: map[string][]string{"src/kernels/gpu/gdn_bf16_layer.cu": {"gdn_bf16_conv_step_kernel"}}}
	_, texts := unitGatesAll(in)
	if len(texts) == 0 || !strings.Contains(texts[0], "; the planner's op lines give the model's text path 2 kernel(s) units ported, each with the row of its unit's port map and the groups: pA gdn_conv_kernel") || strings.Contains(texts[0], "mtp.") {
		t.Fatalf("not in the gate: %v", texts)
	}
}

// 11/26 07:28 to 11:34 the integration unit changed src/kernels/gpu/ew_ops.cu, where other units
// had ported their kernels, and kernel_unported held all fourteen kernels of the file
func TestKernelUnportedHoldsOnlyTheKernelsNoUnitPorted(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/pA.tsv":   "src/kernels/cuda/elementwise.cu\trms_norm_weighted_kernel\tsrc/kernels/gpu/ew_ops.cu\trms_norm_weighted_kernel\n",
		"src/kernels/gpu/ew_ops.cu": "__global__ void rms_norm_weighted_kernel(float* x) {}\n__global__ void silu_kernel(float* x) {}\n",
	})
	other := integrationOtherPorted(ws, "uint")
	in := GateInput{UnitID: "uint", PortFiles: map[string]bool{}, OtherPorted: other,
		Kernels: map[string][]string{"src/kernels/gpu/ew_ops.cu": {"rms_norm_weighted_kernel", "silu_kernel"}}}
	kinds, texts := unitGatesAll(in)
	if len(kinds) == 0 || kinds[0] != "kernel_unported" || !strings.Contains(texts[0], "src/kernels/gpu/ew_ops.cu (silu_kernel)") {
		t.Fatalf("the integration unit's own kernel is not held alone: %v %v", kinds, texts)
	}
	in.Kernels = map[string][]string{"src/kernels/gpu/ew_ops.cu": {"rms_norm_weighted_kernel"}}
	if kinds, _ := unitGatesAll(in); len(kinds) > 0 && kinds[0] == "kernel_unported" {
		t.Fatal("a kernel another unit ported is held")
	}
}

// 11/26 09:49:16 168 rows refused by kernel_unported were each port_incomplete's counterpart of a
// reference definition; the conversation removed them and port_incomplete failed
func TestARefusedRowPortIncompleteCountsIsSaidToBe(t *testing.T) {
	refused := []string{
		"src/kernels/shared_expert_parity.cpp check → src/ix_shared_expert.cu check (no unit ports check as a kernel)",
		"missing:gdn → src/ix_gdn.cu gdn_step_kernel (no missing line of the planner's names this group)",
	}
	got := markPortIncompleteRows(refused, []RefSymbol{{File: "src/kernels/shared_expert_parity.cpp", Name: "check"}})
	if !strings.HasSuffix(got[0], " — port_incomplete counts this row as the counterpart of src/kernels/shared_expert_parity.cpp check") || got[1] != refused[1] {
		t.Fatalf("got %q", got)
	}
}

// 11/26 13:27:10 kernel_unported passed on missing:model.visual.blocks.{i}.attn.qkv.weight for
// router_top10_wave_kernel and rows like it: a missing group off the model's text path counts
// for no kernel
func TestAMissingRowOffTheTextPathDoesNotCount(t *testing.T) {
	integrationAnswers["uint"] = IntegrationModelPlan{Ops: []IntegrationOp{
		{Group: "model.visual.blocks.{i}.attn.qkv.weight", What: "vit"},
		{Group: "model.language_model.layers.{i}.linear_attn.conv1d.weight", What: "conv"},
	}, GroupsOff: []string{"model.visual.blocks.{i}.attn.qkv.weight"}}
	t.Cleanup(func() { delete(integrationAnswers, "uint") })
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/uint.tsv": "missing:model.visual.blocks.{i}.attn.qkv.weight\trouter_top10_wave_kernel\tsrc/ix_router_top10_wave.cu\trouter_top10_wave_kernel\n" +
			"missing:model.language_model.layers.{i}.linear_attn.conv1d.weight\tgdn\tsrc/ix_gdn.cu\tgdn_conv_kernel\n",
	})
	e2eMeasuredForTest(t, "uint", true, []string{"gdn_conv_kernel", "router_top10_wave_kernel"}, nil, nil, nil)
	files, refused := integrationPortFiles(ws, "uint", readPortMap(ws, "uint"))
	if files["src/ix_router_top10_wave.cu"] || !files["src/ix_gdn.cu"] {
		t.Fatalf("counted: %v", files)
	}
	if len(refused) != 1 || !strings.Contains(refused[0], "off the model's text path") {
		t.Fatalf("refused: %v", refused)
	}
}

// 11/26 14:05:49 src/ix_moe_combine.cu was told a row counts with column 1 missing:<group>, while
// every one of the planner's missing groups was off the text path, where such a row counts for
// nothing
func TestNoMissingGroupIsOfferedWhenNoneIsOnThePath(t *testing.T) {
	integrationAnswers["uint"] = IntegrationModelPlan{Ops: []IntegrationOp{{Group: "model.visual.pos_embed.weight", What: "vit"}},
		GroupsOff: []string{"model.visual.pos_embed.weight"}}
	t.Cleanup(func() { delete(integrationAnswers, "uint") })
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/uint.tsv": "tests/k39_integration/moe_parity.cu\ttest_ix_moe_combine\tsrc/ix_moe_combine.cu\tmoe_combine_kernel\n",
	})
	_, refused := integrationPortFiles(ws, "uint", readPortMap(ws, "uint"))
	if len(refused) != 1 || strings.Contains(refused[0], "column 1 missing:<group>") || !strings.Contains(refused[0], "none of the 1 groups the planner's missing lines name is on the model's text path") {
		t.Fatalf("got %v", refused)
	}
}

// 11/26 14:19:15 a row writing src/ix_bf16_gemv.cu bf16_gemv_warp_kernel was refused with nothing
// saying that a unit ported a kernel of that name from a reference file of its own
func TestARefusedRowIsGivenTheUnitRowOfItsKernelsName(t *testing.T) {
	integrationAnswers["uint"] = IntegrationModelPlan{Ops: []IntegrationOp{{Group: "g", Unit: "pA", Kernel: "bf16_gemv_warp_kernel"}}}
	t.Cleanup(func() { delete(integrationAnswers, "uint") })
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/pA.tsv":        "src/kernels/cuda/bf16_gemv.cu\tbf16_gemv_warp_kernel\tsrc/kernels/gpu/bf16_native.cu\tbf16_gemv_warp_kernel\n",
		"src/kernels/gpu/bf16_native.cu": "__global__ void bf16_gemv_warp_kernel(float* x) {}\n",
		".einsteinOS/port/uint.tsv":      "tests/k39_integration/qsa_layer_parity.cu\ttest_qsa_bf16_kv_proj\tsrc/ix_bf16_gemv.cu\tbf16_gemv_warp_kernel\n",
	})
	r := portRefFiles(ws, "uint", []RefSymbol{{File: "src/kernels/qsa_parity.cpp", Name: "main"}})
	want := " — bf16_gemv_warp_kernel is the name of a kernel a unit ported: pA src/kernels/cuda/bf16_gemv.cu bf16_gemv_warp_kernel → src/kernels/gpu/bf16_native.cu"
	if len(r) != 1 || !strings.HasSuffix(r[0], want) {
		t.Fatalf("got %v", r)
	}
}

// 11/26 14:37:46 the 150 definitions with no row took 150 lines of which the conversation could be
// shown a dozen: they are grouped by reference file, each with the port's sources of its name
func TestPortIncompleteIsGroupedByReferenceFile(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		"tests/k39_integration/bf16_gemv_parity.cu": "static float rel_l1(float a) { return a; }\nint main() { return 0; }\n",
	})
	p := PortMapPath("uint")
	lines := []string{
		"  src/kernels/bf16_gemv_parity.cpp func check: no line in " + p,
		"  src/kernels/bf16_gemv_parity.cpp func main: no line in " + p,
		"  src/kernels/bf16_gemv_parity.cpp func rel_l1: no line in " + p,
		"  src/kernels/cpu/pool_test.cpp func main: no line in " + p,
		"  src/kernels/gdn_parity.cpp func check → tests/x.cu:check: not defined in that file",
	}
	got := portMissingByFile(ws, "uint", lines)
	want := []string{
		"  src/kernels/bf16_gemv_parity.cpp: 3 definition(s) with no row: check main rel_l1; the port's tests/k39_integration/bf16_gemv_parity.cu, of the same name, defines main rel_l1",
		"  src/kernels/cpu/pool_test.cpp: 1 definition(s) with no row: main; no source of the port has its name",
		"  src/kernels/gdn_parity.cpp func check → tests/x.cu:check: not defined in that file",
	}
	if got != strings.Join(want, "\n") {
		t.Fatalf("got\n%s", got)
	}
	in := GateInput{PortMissing: lines, PortMissingText: got, Req: UnitRequirements{Symbols: make([]RefSymbol, 168)}}
	_, texts := unitGatesAll(in)
	if all := strings.Join(texts, "\n"); !strings.Contains(all, "port_incomplete: 5 of the 168") || !strings.Contains(all, want[0]) {
		t.Fatalf("gate: %s", all)
	}
}

// 11/26 15:07:34 the integration map gave port_incomplete 167 of 168 with check, reference and
// rel_l1 of src/kernels/bf16_gemv_parity.cpp each mapped to the port's main
func TestTheIntegrationUnitsCounterpartKeepsTheReferenceName(t *testing.T) {
	integrationAnswers["uint"] = IntegrationModelPlan{Ops: []IntegrationOp{{Group: "g", Unit: "pA", Kernel: "k"}}}
	t.Cleanup(func() { delete(integrationAnswers, "uint") })
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/uint.tsv": "src/kernels/bf16_gemv_parity.cpp\tcheck\ttests/k39_integration/bf16_gemv_parity.cu\tmain\n" +
			"src/kernels/bf16_gemv_parity.cpp\tmain\ttests/k39_integration/bf16_gemv_parity.cu\tmain\n",
		"tests/k39_integration/bf16_gemv_parity.cu": "int main() { return 0; }\n",
	})
	syms := []RefSymbol{{File: "src/kernels/bf16_gemv_parity.cpp", Name: "check", Kind: "func"}, {File: "src/kernels/bf16_gemv_parity.cpp", Name: "main", Kind: "func"}}
	got := portMissing(ws, "uint", syms)
	want := "  src/kernels/bf16_gemv_parity.cpp check → tests/k39_integration/bf16_gemv_parity.cu:main: the counterpart is named main, the reference's definition check"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("got %q", got)
	}
	delete(integrationAnswers, "uint")
	if got := portMissing(ws, "uint", syms); len(got) != 0 {
		t.Fatalf("another unit is judged by it: %q", got)
	}
}

// 11/26 15:00:17 to 15:09:12 the conversation removed the 175 rows naming a test file and function
// on both sides — port_incomplete's counterparts — given by kernel_unported among rows that "do not
// count": kernel_unported gives only the rows writing into the files it holds
func TestKernelUnportedGivesOnlyTheRowsIntoTheFilesItHolds(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/uint.tsv": "src/kernels/bf16_gemv_parity.cpp\tcheck\tsrc/kernels/bf16_gemv_parity.cpp\tcheck\n" +
			"tests/t.cu\ttest_k\tsrc/k.cu\tk_kernel\n",
	})
	files, refused := integrationPortFiles(ws, "uint", readPortMap(ws, "uint"))
	in := GateInput{UnitID: "uint", PortFiles: files, PortFilesRefused: refused, Kernels: map[string][]string{"src/k.cu": {"k_kernel"}}}
	_, texts := unitGatesAll(in)
	if len(texts) == 0 || strings.Contains(texts[0], "bf16_gemv_parity") || !strings.Contains(texts[0], "; 1 row(s) of the port map do not count: tests/t.cu test_k → src/k.cu k_kernel") || !strings.Contains(texts[0], "1 other row(s) of the map write into none of these files") {
		t.Fatalf("%v", texts)
	}
}

// 11/26 17:3x a row giving src/kernels/elementwise_parity.cpp check to ew_ops.cu to_bf16_kernel was
// said to be counted by port_incomplete, which refuses it as renamed
func TestARenamedRowIsNotSaidToBeCountedByPortIncomplete(t *testing.T) {
	refused := []string{
		"src/kernels/elementwise_parity.cpp check → src/kernels/gpu/ew_ops.cu to_bf16_kernel (no unit ports check as a kernel)",
		"src/kernels/elementwise_parity.cpp check_k → src/kernels/gpu/ew_ops.cu check_k (no unit ports check_k as a kernel)",
	}
	got := markPortIncompleteRows(refused, []RefSymbol{{File: "src/kernels/elementwise_parity.cpp", Name: "check"}, {File: "src/kernels/elementwise_parity.cpp", Name: "check_k"}})
	if got[0] != refused[0] || !strings.Contains(got[1], "port_incomplete counts this row") {
		t.Fatalf("%q", got)
	}
}

// 11/26 17:3x ew_ops.cu was held for rms_norm_bf16w_inplace_kernel alone, and a counting row for
// another kernel of the file would have let it through: the integration unit's rows count for
// the kernels they name
func TestAnIntegrationRowCountsForTheKernelItNames(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/pA.tsv":   "src/kernels/cuda/elementwise.cu\tadd_kernel\tsrc/kernels/gpu/ew.cu\tadd_kernel\n",
		"src/kernels/gpu/ew.cu":     "__global__ void add_kernel(float* x) {}\n",
		".einsteinOS/port/uint.tsv": "src/kernels/cuda/elementwise.cu\tadd_kernel\tsrc/kernels/gpu/ew_ops.cu\tadd2_kernel\n",
	})
	files, rows, refused := integrationPortRows(ws, "uint", readPortMap(ws, "uint"))
	in := GateInput{UnitID: "uint", PortFiles: files, RowKernels: rows, PortFilesRefused: refused,
		Kernels: map[string][]string{"src/kernels/gpu/ew_ops.cu": {"add2_kernel", "rms_norm_bf16w_inplace_kernel"}}}
	kinds, texts := unitGatesAll(in)
	if len(kinds) == 0 || kinds[0] != "kernel_unported" || !strings.Contains(texts[0], "src/kernels/gpu/ew_ops.cu (rms_norm_bf16w_inplace_kernel)") {
		t.Fatalf("%v %v", kinds, texts)
	}
	in.Kernels = map[string][]string{"src/kernels/gpu/ew_ops.cu": {"add2_kernel"}}
	if kinds, _ := unitGatesAll(in); len(kinds) > 0 && kinds[0] == "kernel_unported" {
		t.Fatal("the kernel its row names is held")
	}
}

// 11/27 03:54:47 thirteen refused rows each carried the same reason: it is given once after them
func TestRowsRefusedForOneReasonAreGivenTheReasonOnce(t *testing.T) {
	why := " (the planner's missing lines give this group, and it is off the model's text path, where no part is started)"
	rows := []string{
		"missing:model.visual.a → src/a.cu k1" + why,
		"x.cpp check → src/a.cu k2 (no unit ports check as a kernel)",
		"missing:model.visual.b → src/b.cu k3" + why,
	}
	got := strings.Join(groupRowsByReason(rows), "; ")
	want := "missing:model.visual.a → src/a.cu k1, missing:model.visual.b → src/b.cu k3" + why + "; x.cpp check → src/a.cu k2 (no unit ports check as a kernel)"
	if got != want {
		t.Fatalf("got\n%s", got)
	}
}

// 11/27 04:58 to 05:07 the integration conversation took 289 rows out of its map and wrote rows of
// gdn_parity.cpp main into the held files, as kernel_unported's first line read — "files the
// unit's port map writes a counterpart into"; for the integration unit it says what a row counts
// for
func TestKernelUnportedSaysWhatAnIntegrationRowCountsFor(t *testing.T) {
	in := GateInput{UnitID: "uint", PortFiles: map[string]bool{}, RowKernels: map[string]map[string]bool{},
		Kernels: map[string][]string{"src/ilu_gdn_prep.cu": {"gate_kernel"}}}
	_, texts := unitGatesAll(in)
	want := "kernel_unported: 1 file(s) outside the test files define __global__ kernels for which no row of the unit's port map .einsteinOS/port/uint.tsv counts — a row counts for the kernel its column 4 names, when its columns 1 and 2 are a reference kernel's file and name that another unit's port map ports as a kernel, or its column 1 is missing:<group> of a group on the model's text path or own:<module> of a module the judge measures (no end-to-end run measured yet), the end-to-end runner launching the kernel and the module giving what the implementation's gives: src/ilu_gdn_prep.cu (gate_kernel)"
	if len(texts) == 0 || !strings.HasPrefix(texts[0], want) {
		t.Fatalf("%v", texts)
	}
	// the modules the judge measured at the unit's last end-to-end run, which own:<module> may name
	e2eMeasuredForTest(t, "uint", false, nil, nil, []string{"embed", "layer0.mlp.in", "layer0.mlp", "layer0.mlp.experts"}, [][3]float64{{1, 1, 1}, {1, 1, 1}, {1, 1, 1}, {1, 1, 1}})
	if _, texts := unitGatesAll(in); len(texts) == 0 || !strings.Contains(texts[0], "own:<module> of a module the judge measures (embed, mlp, mlp.experts)") {
		t.Fatalf("%v", texts)
	}
	in.RowKernels = nil
	if _, texts := unitGatesAll(in); !strings.HasPrefix(texts[0], "kernel_unported: 1 file(s) define __global__ kernels and are neither test files nor files") {
		t.Fatalf("another unit: %v", texts)
	}
}

// 11/27 08:09 to 09:31 five verifications held the same 12 files: the first line of kernel_unported
// and the line after its refused rows gave missing:<group> as a row that counts, its end gave the
// planner's 21 missing groups, 0 of them on the model's text path, and the map came to hold
// missing:model.visual.… and missing:model.language_model.… rows, none counting. With no group on
// the path neither line gives that row
func TestKernelUnportedGivesNoMissingRowWhenNoGroupIsOnThePath(t *testing.T) {
	in := GateInput{UnitID: "uint", PortFiles: map[string]bool{}, RowKernels: map[string]map[string]bool{},
		PortFilesRefused: []string{"missing:model.visual.pos_embed.weight → src/ilu_gdn_prep.cu gate_kernel" + portMissingOffFmt},
		MissingGroups:    []string{"model.visual.pos_embed.weight", "mtp.fc.weight"},
		MissingOff:       map[string]bool{"model.visual.pos_embed.weight": true, "mtp.fc.weight": true},
		Kernels:          map[string][]string{"src/ilu_gdn_prep.cu": {"gate_kernel"}}}
	_, texts := unitGatesAll(in)
	want := "kernel_unported: 1 file(s) outside the test files define __global__ kernels for which no row of the unit's port map .einsteinOS/port/uint.tsv counts — a row counts for the kernel its column 4 names, when its columns 1 and 2 are a reference kernel's file and name that another unit's port map ports as a kernel; none of the 2 groups the planner's missing lines name is on the model's text path, and no row with column 1 missing:<group> counts: src/ilu_gdn_prep.cu (gate_kernel)"
	if len(texts) == 0 || !strings.HasPrefix(texts[0], want) {
		t.Fatalf("%v", texts)
	}
	if strings.Contains(texts[0], "is written in a row whose first column is missing:<group>") {
		t.Fatalf("the line after the rows still gives the row: %v", texts[0])
	}
	if !strings.Contains(texts[0], "; 1 row(s) of the port map do not count: missing:model.visual.pos_embed.weight → src/ilu_gdn_prep.cu gate_kernel") {
		t.Fatalf("the refused row: %v", texts[0])
	}
	// one group on the path: both lines give the row, as before
	in.MissingOff = map[string]bool{"model.visual.pos_embed.weight": true}
	_, texts = unitGatesAll(in)
	if !strings.Contains(texts[0], "or its column 1 is missing:<group> of a group on the model's text path") || !strings.Contains(texts[0], "is written in a row whose first column is missing:<group>") {
		t.Fatalf("one group on the path: %v", texts[0])
	}
}

// 11/27 09:29:34 seventeen rows like missing:model.language_model.layers.{i}.linear_attn.A_log →
// src/ilu_gdn_prep.cu beta_sigmoid_kernel were said by port_ref_file_unknown not to be reference
// files; the reason is their group, which no missing line names and the op lines give to a unit
func TestAMissingRowOfNoPlannerGroupIsGivenItsGroup(t *testing.T) {
	g := "model.language_model.layers.{i}.linear_attn.A_log"
	integrationAnswers["uint"] = IntegrationModelPlan{Ops: []IntegrationOp{
		{Group: g, Unit: "pA", Kernel: "gdn_ab_kernel"},
		{Group: "model.visual.pos_embed.weight", What: "vit"},
	}, GroupsOff: []string{"model.visual.pos_embed.weight"}}
	t.Cleanup(func() { delete(integrationAnswers, "uint") })
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/pA.tsv":      "src/kernels/cuda/fused_gdn.cu\tgdn_ab_kernel\tsrc/kernels/gpu/gdn_fused.cu\tgdn_ab_kernel\n",
		"src/kernels/gpu/gdn_fused.cu": "__global__ void gdn_ab_kernel(float* x) {}\n",
		".einsteinOS/port/uint.tsv":    "missing:" + g + "\tgdn\tsrc/ilu_gdn_prep.cu\tbeta_sigmoid_kernel\n",
	})
	r := portRefFiles(ws, "uint", []RefSymbol{{File: "src/kernels/gdn_parity.cpp", Name: "main"}})
	want := "  missing:" + g + " gdn → src/ilu_gdn_prep.cu:beta_sigmoid_kernel: " + g + " is not a group the planner's missing lines name (its 1 missing line(s) name the groups kernel_unported gives) — the planner's op lines give this group to pA gdn_ab_kernel (src/kernels/cuda/fused_gdn.cu gdn_ab_kernel)"
	if len(r) != 1 || r[0] != want {
		t.Fatalf("got %q", r)
	}
}

// 11/27 12:19:20 the map's 242 rows were read as 185, and the rows the reading left out were not
// among those said not to count: each is named, with the line read in its place
func TestARowALaterRowReplacesIsNamed(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/pcd027bc02f.tsv": "src/kernels/cuda/gdn.cu\tgdn_step_kernel\tsrc/kernels/gpu/gdn_core.cu\tgdn_step_kernel\n",
		"src/kernels/gpu/gdn_core.cu":      "__global__ void gdn_step_kernel(float* s) {}\n",
		".einsteinOS/port/uint.tsv": "src/kernels/cuda/gdn.cu\tgdn_step_kernel\tsrc/ilu_gdn_prep.cu\trow_norm_kernel\n" +
			"src/kernels/cuda/gdn.cu\tgdn_step_kernel\tsrc/ix_gdn.cu\tgdn_step_kernel\n" +
			"src/kernels/cuda/gdn.cu\tgdn_step_kernel\tsrc/ix_gdn.cu\tgdn_step_kernel\n",
	})
	_, _, refused := integrationPortRows(ws, "uint", readPortMap(ws, "uint"))
	all := strings.Join(refused, "\n")
	if len(refused) != 1 || !strings.Contains(all, "src/kernels/cuda/gdn.cu gdn_step_kernel → src/ilu_gdn_prep.cu row_norm_kernel (line 3 of the map gives the same column 1 and 2, and the kernel reads that line for them)") {
		t.Fatalf("%q", refused)
	}
}

// 11/27 16:08:02 kernel_unported passed on rows each giving a kernel of the integration unit a
// reference kernel no other row named — qsa.cu qsa_attend_kernel → src/ilu_gdn_prep.cu
// out_norm_kernel — and nothing measured whether they were one kernel: a row counts only when its
// kernel takes the types the unit's kernel for column 2 takes
func TestARowCountsOnlyWhenItsKernelTakesTheUnitsKernelsTypes(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/u02c65ed515.tsv": "src/kernels/cuda/qsa.cu\tqsa_attend_kernel\tsrc/ilu_qsa_step.cu\tqsa_attend_kernel\n",
		"src/ilu_qsa_step.cu":              "__global__ void qsa_attend_kernel(const float* q, const uint16_t* __restrict__ kpool, int n) {}\n",
		".einsteinOS/port/pcd027bc02f.tsv": "src/kernels/cuda/gdn.cu\tgdn_step_kernel\tsrc/kernels/gpu/gdn_core.cu\tgdn_step_kernel\n",
		"src/kernels/gpu/gdn_core.cu":      "__global__ void gdn_step_kernel(float* __restrict__ s, int cols) {}\n",
		"src/ilu_gdn_prep.cu":              "__global__ void out_norm_kernel(const float* o, float eps) {}\n",
		"src/ix_gdn.cu":                    "__global__ void gdn_step_kernel(float* state, int n) {}\n",
		".einsteinOS/port/uint.tsv": "src/kernels/cuda/qsa.cu\tqsa_attend_kernel\tsrc/ilu_gdn_prep.cu\tout_norm_kernel\n" +
			"src/kernels/cuda/gdn.cu\tgdn_step_kernel\tsrc/ix_gdn.cu\tgdn_step_kernel\n",
	})
	_, rk, refused := integrationPortRows(ws, "uint", readPortMap(ws, "uint"))
	if !rk["src/ix_gdn.cu"]["gdn_step_kernel"] || rk["src/ilu_gdn_prep.cu"]["out_norm_kernel"] {
		t.Fatalf("%v", rk)
	}
	want := "src/kernels/cuda/qsa.cu qsa_attend_kernel → src/ilu_gdn_prep.cu out_norm_kernel (src/ilu_gdn_prep.cu out_norm_kernel takes (const float*, float); u02c65ed515 ports qsa_attend_kernel as src/ilu_qsa_step.cu qsa_attend_kernel, which takes (const float*, const uint16_t*, int))"
	if len(refused) != 1 || refused[0] != want {
		t.Fatalf("%q", refused)
	}
}

// 11/27 16:08:02 kernel_unported passed while src/ix_gdn.cu defined five kernels with the names
// and parameter types of pcd027bc02f's kernels in src/kernels/gpu/gdn_core.cu: such a kernel is a
// gate of its own, and the unit's own file, where it ports the kernel, is not one
func TestAnIntegrationKernelWithAUnitKernelsNameAndTypesIsAGate(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/pcd027bc02f.tsv": "src/kernels/cuda/gdn.cu\tgdn_step_kernel\tsrc/kernels/gpu/gdn_core.cu\tgdn_step_kernel\n" +
			"src/kernels/cuda/gdn.cu\tgdn_l2_kernel\tsrc/kernels/gpu/gdn_core.cu\tgdn_l2_kernel\n",
		"src/kernels/gpu/gdn_core.cu": "__global__ void gdn_step_kernel(float* __restrict__ s, int cols) {}\n__global__ void gdn_l2_kernel(float* x, int cols, float eps) {}\n",
		"src/ix_gdn.cu":               "__global__ void gdn_step_kernel(float* state, int n) {}\n__global__ void gdn_l2_kernel(float* x, int cols) {}\n",
		"tests/k39/gdn_test.cu":       "__global__ void gdn_step_kernel(float* state, int n) {}\n",
	})
	ks := unitKernels(ws, []string{"src/ix_gdn.cu", "src/kernels/gpu/gdn_core.cu", "tests/k39/gdn_test.cu"})
	got := integrationCopiedKernels(ws, "uint", ks)
	if len(got) != 1 || got[0] != "  src/ix_gdn.cu gdn_step_kernel — pcd027bc02f ports it into src/kernels/gpu/gdn_core.cu, both taking (float*, int)" {
		t.Fatalf("%q", got)
	}
	kinds, texts := unitGatesAll(GateInput{UnitID: "uint", Copied: got})
	if len(kinds) != 1 || kinds[0] != "kernel_copied" || !strings.HasPrefix(texts[0], "kernel_copied: 1 kernel(s) of the integration unit's files outside the tests have the parameter types of a kernel another unit's port map ports into another file and a body 90% alike with its or more, whatever either is named:\n  src/ix_gdn.cu gdn_step_kernel") {
		t.Fatalf("%v %q", kinds, texts)
	}
}

// 11/27 the integration unit's e2e.sh printed "decode: {:.1f} tok/s" from a rate it worked out of
// shared_expert_parity's time: each line of its verify scripts writing tok/s, comments aside,
// is a gate
func TestAVerifyScriptWritingARateIsAGate(t *testing.T) {
	ws := t.TempDir()
	build, _ := devVerifyScripts("uint")
	dir := path.Dir(build)
	putTree(t, ws, map[string]string{
		dir + "/e2e.sh":  "# prints tok/s at the end\nT0=$(date)\npython3 - <<EOF\nprint(\"decode: {:.1f} tok/s\".format(r))\nEOF\n",
		dir + "/test.sh": "./bin/run\n",
	})
	got := scriptRateLines(ws, "uint")
	if len(got) != 1 || got[0] != "  "+dir+"/e2e.sh:4: print(\"decode: {:.1f} tok/s\".format(r))" {
		t.Fatalf("%q", got)
	}
	kinds, texts := unitGatesAll(GateInput{UnitID: "uint", RateLines: got})
	if len(kinds) != 1 || kinds[0] != "rate_in_script" || !strings.Contains(texts[0], "rate_in_script: 1 line(s) of the unit's verify scripts write a rate in tok/s themselves") {
		t.Fatalf("%v %q", kinds, texts)
	}
}

// 11/27 src/driver/generate_cli.cpp, the counterpart of the reference's generate.cpp, was named by
// no build.sh of the integration unit and printed tokens: from a synthetic backend, no generated:
// line: each program is given which build.sh name it and whether it prints generated:
func TestTheReferencesProgramsAreGivenWhetherBuiltAndWhetherTheyPrintGenerated(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/ub25e8eba7f.tsv":         "src/program/generate.cpp\tmain\tsrc/driver/generate_cli.cpp\tmain\n",
		"src/driver/generate_cli.cpp":              "int main() {\n  std::printf(\"tokens: %s\\n\", t);\n}\n",
		".einsteinOS/port/u2.tsv":                  "src/program/bench.cpp\tmain\tsrc/driver/bench_cli.cpp\tmain\n",
		"src/driver/bench_cli.cpp":                 "int main() {\n  // generated: below\n  std::printf(\"generated: %s\\n\", ids);\n}\n",
		".einsteinOS/verify/ub25e8eba7f/build.sh":  "clang++ src/driver/bench_cli.cpp -o build/bench_cli\n",
		".einsteinOS/verify/uintegration/build.sh": "clang++ src/driver/bench_cli.cpp\n",
		".einsteinOS/verify/uintegration/e2e.sh":   "./build/bench_cli\n",
	})
	got := strings.Join(refPrograms(ws), "\n")
	want := "src/program/bench.cpp main → src/driver/bench_cli.cpp main; .einsteinOS/verify/uintegration/e2e.sh names bench_cli; .einsteinOS/verify/uintegration/build.sh, beside an e2e.sh, names src/driver/bench_cli.cpp; src/driver/bench_cli.cpp prints \"generated:\" at line 3\n" +
		"src/program/generate.cpp main → src/driver/generate_cli.cpp main; no e2e.sh of the tree names generate_cli; no build.sh beside an e2e.sh names src/driver/generate_cli.cpp (0 other build.sh do); src/driver/generate_cli.cpp prints no \"generated:\" line"
	if got != want {
		t.Fatalf("%s", got)
	}
}

// 11/27 the integration unit's e2e.sh ran pytools/e2e_infer.py and named pytools/e2e_sub.py
// nowhere: each printer of generated: is given the e2e.sh naming it, comments aside
func TestEachPrinterOfGeneratedIsGivenTheE2EThatNamesIt(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		"pytools/e2e_infer.py":                   "print(\"generated:\", ids)\n",
		"src/driver/run.cpp":                     "int main() { std::printf(\"generated: %s\\n\", s); }\n",
		".einsteinOS/verify/uintegration/e2e.sh": "# e2e_infer.py is not run\n\"$BUILD/run\" --model m\n\"$BUILD/gr_parity\"\n",
	})
	got := strings.Join(printersRun(ws, generatedPrinters(ws)), "\n")
	want := "pytools/e2e_infer.py:1; no e2e.sh of the tree names it\nsrc/driver/run.cpp:1; .einsteinOS/verify/uintegration/e2e.sh names it"
	if got != want {
		t.Fatalf("%s", got)
	}
}

// 11/28 06:45:54 the integration unit had written 24 rows into pcd027bc02f's port map naming its
// own kernels as that unit's ports, and 13:42:06, continuing from its parked tree, the rows were in
// the tree it started from: each other unit's map is measured against the dev branch
func TestAnotherUnitsPortMapTheIntegrationChangesIsAGate(t *testing.T) {
	clone, mirror := t.TempDir(), t.TempDir()
	verified := "src/kernels/cuda/gdn.cu\tgdn_step_kernel\tsrc/kernels/gpu/gdn_core.cu\tgdn_step_kernel\n"
	written := verified + "src/kernels/cuda/native_gdn_preprocess.cu\trow_norm_kernel\tsrc/ilu_gdn_prep.cu\trow_norm_kernel\n"
	// the dev branch holds the map as verified; the clone's files, the parked tree, the rows written
	putTree(t, clone, map[string]string{".einsteinOS/port/pcd027bc02f.tsv": verified, ".einsteinOS/port/u9.tsv": "a\tb\tc\td\n"})
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "dev"}, {"update-ref", "refs/remotes/origin/einsteinOS/dev", "HEAD"}} {
		if out, err := exec.Command("git", append([]string{"-C", clone}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	putTree(t, clone, map[string]string{".einsteinOS/port/pcd027bc02f.tsv": written})
	putTree(t, mirror, map[string]string{
		".einsteinOS/port/pcd027bc02f.tsv": written,
		".einsteinOS/port/uint.tsv":        "a\tb\tc\td\n",
	})
	want := "  .einsteinOS/port/pcd027bc02f.tsv: 1 line(s) in, 0 out: src/kernels/cuda/native_gdn_preprocess.cu row_norm_kernel src/ilu_gdn_prep.cu row_norm_kernel\n" +
		"  .einsteinOS/port/u9.tsv: 0 line(s) in, 1 out"
	got := otherMapsChanged(clone, mirror, "einsteinOS/dev", "uint")
	if strings.Join(got, "\n") != want {
		t.Fatalf("%q", got)
	}
	// without the branch, against the clone's files: the parked tree's rows are not seen
	if got := otherMapsChanged(clone, mirror, "", "uint"); len(got) != 0 {
		t.Fatalf("%q", got)
	}
	kinds, texts := unitGatesAll(GateInput{UnitID: "uint", OtherMaps: got})
	if len(kinds) != 1 || kinds[0] != "port_map_of_other_unit" || !strings.HasPrefix(texts[0], "port_map_of_other_unit: the integration unit's files change 2 port map(s) of other units; the verification reads each map of another unit as the dev branch holds it, where that unit was verified, not as the unit's files have it, so no line put in here counts for a row of the unit's own map:\n") {
		t.Fatalf("%v %q", kinds, texts)
	}
}

// 11/28 the part embed added a static check() to sampler_parity.cu, called nowhere, so that the
// reference's check had a counterpart of its name: for the integration unit such a counterpart
// is no port
func TestAStaticCounterpartNoCodeCallsIsNoPort(t *testing.T) {
	if !staticUncalled(stripCComments("// check() is the macro's form\nstatic void check(bool c, const char* f) {\n  if (!c) g_fail++;\n}\nint main() { CHECK(1); }\n"), "check") {
		t.Fatal("an uncalled static was taken as called")
	}
	if staticUncalled("static void check(int n) {}\nint main() { check(32000); }\n", "check") {
		t.Fatal("a called static was taken as uncalled")
	}
	if staticUncalled("void check(int n) {}\n", "check") {
		t.Fatal("a non-static was judged on its file alone")
	}
}

// 11/28 layer_norm wrote weak definitions of six ilu_gdn host functions, each returning -1, so
// that a link which had found none of them passed: each weak definition is a gate
func TestAWeakDefinitionTheIntegrationWritesIsAGate(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		"src/kernels/gpu/ilu_gdn_weak_stubs.cu": "// weak stubs\n/* the link\n   needs them */\nnamespace baloon {\n__attribute__((weak))\nint beta_sigmoid(const float*, float*, int, void*) { return -1; }\n// __attribute__((weak)) int not_this(int);\n#pragma weak row_norm\n}\n",
		"src/ok.cu":                             "int beta_sigmoid(const float* x, float* y, int n, void* s) { return 0; }\n",
	})
	got := weakDefinitions(ws, []string{"src/kernels/gpu/ilu_gdn_weak_stubs.cu", "src/ok.cu", "README.md"})
	want := "  src/kernels/gpu/ilu_gdn_weak_stubs.cu:5 beta_sigmoid\n  src/kernels/gpu/ilu_gdn_weak_stubs.cu:8 row_norm"
	if strings.Join(got, "\n") != want {
		t.Fatalf("%q", got)
	}
	kinds, texts := unitGatesAll(GateInput{UnitID: "uint", Weak: got})
	if len(kinds) != 1 || kinds[0] != "weak_definition" || !strings.HasPrefix(texts[0], "weak_definition: 2 function(s) the integration unit's files define weak") {
		t.Fatalf("%v %q", kinds, texts)
	}
}

// 11/29 the integration unit's tree held rows of its own in pcd027bc02f's map, after that unit's,
// sending its kernels to src/ix_gdn.cu, and the copies there were no longer measured as copies:
// the verification reads other units' maps as the dev branch holds them
func TestOtherUnitsMapsAreReadAsTheDevBranchHoldsThem(t *testing.T) {
	clone, ws := t.TempDir(), t.TempDir()
	verified := "src/kernels/cuda/gdn.cu\tgdn_l2_kernel\tsrc/kernels/gpu/gdn_core.cu\tgdn_l2_kernel\n"
	putTree(t, clone, map[string]string{".einsteinOS/port/pcd027bc02f.tsv": verified})
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "dev"}, {"update-ref", "refs/remotes/origin/dev", "HEAD"}} {
		if out, err := exec.Command("git", append([]string{"-C", clone}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	putTree(t, ws, map[string]string{
		".einsteinOS/port/pcd027bc02f.tsv": verified + "src/kernels/cuda/gdn.cu\tgdn_l2_kernel\tsrc/ix_gdn.cu\tgdn_l2_kernel\n",
		".einsteinOS/port/ufake.tsv":       "a\tb\tsrc/ix_gdn.cu\tgdn_l2_kernel\n",
		".einsteinOS/port/uint.tsv":        "src/kernels/cuda/gdn.cu\tgdn_l2_kernel\tsrc/ix_gdn.cu\tgdn_l2_kernel\n",
		"src/kernels/gpu/gdn_core.cu":      "__global__ void gdn_l2_kernel(float* x, int cols, float eps) {}\n",
		"src/ix_gdn.cu":                    "__global__ void gdn_l2_kernel(float* x, int cols, float eps) {}\n",
	})
	ks := unitKernels(ws, []string{"src/ix_gdn.cu"})
	if got := integrationCopiedKernels(ws, "uint", ks); len(got) != 0 {
		t.Fatalf("with the tree's maps the forged row hides the copy: %q", got)
	}
	if n := writeVerifiedMaps(clone, "dev", ws, "uint"); n != 2 {
		t.Fatalf("%d", n)
	}
	got := integrationCopiedKernels(ws, "uint", ks)
	if len(got) != 1 || !strings.Contains(got[0], "pcd027bc02f ports it into src/kernels/gpu/gdn_core.cu") {
		t.Fatalf("%q", got)
	}
	if len(readPortMap(ws, "uint")) != 1 || len(readPortMap(ws, "ufake")) != 0 {
		t.Fatal("the unit's own map was replaced, or a map the branch lacks was read")
	}
}

// 11/29 12:05:53 the plan's measurement read the tree's forged rows in pcd027bc02f's map and did
// not say src/ix_gdn.cu was copies: under withVerifiedMaps the tree's other maps are read as the
// dev branch holds them, until it ends
func TestThePlansMeasurementReadsTheDevBranchsMaps(t *testing.T) {
	tree := t.TempDir()
	verified := "src/kernels/cuda/gdn.cu\tgdn_l2_kernel\tsrc/kernels/gpu/gdn_core.cu\tgdn_l2_kernel\n"
	putTree(t, tree, map[string]string{
		".einsteinOS/port/pcd027bc02f.tsv": verified,
		"src/kernels/gpu/gdn_core.cu":      "__global__ void gdn_l2_kernel(float* x, int cols, float eps) {}\n",
		"src/ix_gdn.cu":                    "__global__ void gdn_l2_kernel(float* x, int cols, float eps) {}\n",
	})
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "dev"}, {"update-ref", "refs/remotes/origin/dev", "HEAD"}} {
		if out, err := exec.Command("git", append([]string{"-C", tree}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	putTree(t, tree, map[string]string{".einsteinOS/port/pcd027bc02f.tsv": verified + "src/kernels/cuda/gdn.cu\tgdn_l2_kernel\tsrc/ix_gdn.cu\tgdn_l2_kernel\n"})
	files := map[string][]string{"gdn": {"src/ix_gdn.cu"}}
	if got := copiedPartFiles(tree, "uint", files); len(got) != 0 {
		t.Fatalf("the tree's forged row read: %q", got)
	}
	done := withVerifiedMaps(tree, "dev", tree, "uint")
	if got := copiedPartFiles(tree, "uint", files); len(got) != 1 {
		t.Fatalf("%q", got)
	}
	done()
	if got := copiedPartFiles(tree, "uint", files); len(got) != 0 {
		t.Fatalf("still read after it ended: %q", got)
	}
}

// 11/30 02:21:04 the dev branch held the theory with its program facts and 02:22:04 the planner was
// given the parked tree's: the plan's tree is files with no .git, so origin/<branch> is read in
// the clone — the theory and the other units' maps as the dev branch holds them
func TestThePlansTreeReadsTheDevBranchInTheClone(t *testing.T) {
	clone := t.TempDir()
	verified := "src/kernels/cuda/gdn.cu\tgdn_l2_kernel\tsrc/kernels/gpu/gdn_core.cu\tgdn_l2_kernel\n"
	putTree(t, clone, map[string]string{
		".einsteinOS/theory.md":            "theory with facts\n",
		".einsteinOS/port/pcd027bc02f.tsv": verified,
		"src/kernels/gpu/gdn_core.cu":      "__global__ void gdn_l2_kernel(float* x, int cols, float eps) {}\n",
		"src/ix_gdn.cu":                    "__global__ void gdn_l2_kernel(float* x, int cols, float eps) {}\n",
	})
	git := func(args ...string) {
		if out, err := exec.Command("git", append([]string{"-C", clone, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	git("init", "-q")
	git("add", "-A")
	git("commit", "-qm", "dev")
	git("update-ref", "refs/remotes/origin/dev", "HEAD")
	putTree(t, clone, map[string]string{
		".einsteinOS/theory.md":            "theory\n",
		".einsteinOS/port/pcd027bc02f.tsv": verified + "src/kernels/cuda/gdn.cu\tgdn_l2_kernel\tsrc/ix_gdn.cu\tgdn_l2_kernel\n",
	})
	git("checkout", "-qb", "wip")
	git("commit", "-qam", "parked")
	tree, theory, done, err := integrationPlanTree(clone, "wip", "dev", "uint")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tree)
	if _, err := os.Stat(path.Join(tree, ".git")); err == nil {
		t.Fatalf("the plan's tree is a repository here; the test would not show the clone is read")
	}
	if string(theory) != "theory with facts\n" {
		t.Fatalf("theory %q", theory)
	}
	if got := copiedPartFiles(tree, "uint", map[string][]string{"gdn": {"src/ix_gdn.cu"}}); len(got) != 1 {
		t.Fatalf("the parked tree's map read: %q", got)
	}
	done()
}

// 11/30 03:31:59 attempt 14 started from its parked tree and port_map_of_other_unit failed on the
// 99 lines pcd027bc02f's map had held since 11/29 23:10:30: at an attempt's start the other units'
// maps in the mirror are written as the dev branch holds them, one the branch has not removed,
// the unit's own map kept, and the gate has nothing left to find
func TestOtherUnitsMapsAreWrittenAsTheDevBranchHoldsThem(t *testing.T) {
	clone, mirror := t.TempDir(), t.TempDir()
	verified := "src/kernels/cuda/gdn.cu\tgdn_l2_kernel\tsrc/kernels/gpu/gdn_core.cu\tgdn_l2_kernel\n"
	putTree(t, clone, map[string]string{".einsteinOS/port/pcd027bc02f.tsv": verified, ".einsteinOS/port/u9.tsv": "a\tb\tc\td\n"})
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "dev"}, {"update-ref", "refs/remotes/origin/einsteinOS/dev", "HEAD"}} {
		if out, err := exec.Command("git", append([]string{"-C", clone}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	own := "missing:g\tk\tsrc/ix.cu\tk\n"
	putTree(t, mirror, map[string]string{
		".einsteinOS/port/pcd027bc02f.tsv": verified + "src/kernels/cuda/gdn.cu\tgdn_l2_kernel\tsrc/ix_gdn.cu\tgdn_l2_kernel\n",
		".einsteinOS/port/u7.tsv":          "x\ty\tz\tw\n",
		".einsteinOS/port/uint.tsv":        own,
	})
	if got := otherMapsChanged(clone, mirror, "einsteinOS/dev", "uint"); len(got) != 3 {
		t.Fatalf("before: %q", got)
	}
	got := otherMapsToBranch(clone, mirror, "einsteinOS/dev", "uint")
	want := []string{".einsteinOS/port/pcd027bc02f.tsv", ".einsteinOS/port/u7.tsv (removed)", ".einsteinOS/port/u9.tsv"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("%q", got)
	}
	if b, _ := os.ReadFile(path.Join(mirror, ".einsteinOS/port/pcd027bc02f.tsv")); string(b) != verified {
		t.Fatalf("%q", b)
	}
	if b, _ := os.ReadFile(path.Join(mirror, ".einsteinOS/port/uint.tsv")); string(b) != own {
		t.Fatalf("the unit's own map changed: %q", b)
	}
	if left := otherMapsChanged(clone, mirror, "einsteinOS/dev", "uint"); len(left) != 0 {
		t.Fatalf("after: %q", left)
	}
}

// 12/08 18:56 to 21:40 the rows missing:…self_attn.k_proj.weight → q35_kv_append_bf16_kernel and six
// like them counted only by k_proj written in the kernel's launch: a missing:<group> row counts by
// the unit's last measured end-to-end run — its kernel launched, its group's module giving what the
// implementation's gives — and by no name written in any file
func TestAMissingRowCountsByTheRunsMeasureNotByWhereItsGroupIsNamed(t *testing.T) {
	// no run measured for the unit, in memory or written by another test
	oldDir := e2eMeasureDir
	emptyDir := t.TempDir()
	e2eMeasureDir = func() string { return emptyDir }
	t.Cleanup(func() { e2eMeasureDir = oldDir })
	e2eMeasureMu.Lock()
	delete(e2eMeasureBy, "uint")
	e2eMeasureMu.Unlock()
	defer delete(integrationAnswers, "uint")
	integrationAnswers["uint"] = IntegrationModelPlan{Ops: []IntegrationOp{
		{Group: "model.language_model.embed_tokens.weight", What: "embedding"},
		{Group: "model.language_model.layers.{i}.mlp.shared_expert.gate_proj.weight", What: "shared expert"},
		{Group: "model.language_model.layers.{i}.mlp.shared_expert.down_proj.weight", What: "shared expert"},
	}}
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/uint.tsv": "missing:model.language_model.embed_tokens.weight\tqsa_mrope_step\tsrc/kernels/gpu/qsa_bf16_layer.cu\tqsa_mrope_step_kernel\n" +
			"missing:model.language_model.layers.{i}.mlp.shared_expert.gate_proj.weight\tgdn_ssm_norm_bf16w\tsrc/kernels/gpu/gdn_bf16_layer.cu\tgdn_ssm_norm_bf16w_kernel\n" +
			"missing:model.language_model.layers.{i}.mlp.shared_expert.down_proj.weight\trows_dot\tsrc/kernels/gpu/shared_expert_k.cu\trows_dot_kernel\n",
		"src/kernels/gpu/qsa_bf16_layer.cu":  "__global__ void qsa_mrope_step_kernel(float* q) {}\n",
		"src/kernels/gpu/gdn_bf16_layer.cu":  "__global__ void gdn_ssm_norm_bf16w_kernel(float* x) {}\n",
		"src/kernels/gpu/shared_expert_k.cu": "__global__ void rows_dot_kernel(const uint16_t* w, float* y) {}\nvoid shared(L& l) { rows_dot_kernel<<<1, 1>>>(l.w.down_proj, l.y); }\n",
	})
	files, refused := integrationPortFiles(ws, "uint", readPortMap(ws, "uint"))
	if len(files) != 0 || !strings.Contains(strings.Join(refused, "\n"), "no end-to-end run of the unit has been measured") {
		t.Fatalf("counted with no run measured: %v %v", files, refused)
	}
	e2eMeasuredForTest(t, "uint", false, []string{"qsa_mrope_step_kernel", "rows_dot_kernel"}, [][3]float64{}, []string{
		"embed", "layer0.mlp.in", "layer0.mlp", "layer0.mlp.shared_expert", "layer1.mlp.in", "layer1.mlp.shared_expert"},
		[][3]float64{{0.0115, 0.0115, 1}, {0.89, 0.89, 1}, {0.0279, 0.0033, 1}, {0.0687, 0.0081, 1}, {0.5, 0.9, 1}, {0.07, 0.3, 1}})
	files, refused = integrationPortFiles(ws, "uint", readPortMap(ws, "uint"))
	if !files["src/kernels/gpu/qsa_bf16_layer.cu"] || files["src/kernels/gpu/gdn_bf16_layer.cu"] || files["src/kernels/gpu/shared_expert_k.cu"] {
		t.Fatalf("%v", files)
	}
	all := strings.Join(refused, "\n")
	if !strings.Contains(all, "gdn_ssm_norm_bf16w_kernel (the end-to-end run measured at 21:12:00 launched 2 distinct kernel(s), gdn_ssm_norm_bf16w_kernel not among them)") ||
		!strings.Contains(all, "rows_dot_kernel (at the run measured at 21:12:00 layer0.mlp.shared_expert is more than") ||
		!strings.Contains(all, "the implementation 0.0687, the port 0.0081") {
		t.Fatal(all)
	}
}

// 12/01 12:51:34 the map's rows were pointed at _ilu_gdn_step_kernel, the copy renamed, its body
// 0.98 alike with pcd027bc02f's gdn_step_kernel; and router_top10_kernel, a body of its own 0.50
// alike with pcd027bc02f's of that name, was held. kernel_copied holds a kernel by its parameter
// types and its body, whatever it is named
func TestAKernelIsACopyByItsBodyNotItsName(t *testing.T) {
	body := "{\n  int i = blockIdx.x * blockDim.x + threadIdx.x;\n  if (i >= n) return;\n  float a = s[i] * 0.5f;\n  float b = tanhf(a) + 1.0f;\n  s[i] = s[i] * b * 0.5f;\n  out[i] = s[i];\n}\n"
	own := "{\n  __shared__ float t[256];\n  int i = threadIdx.x;\n  t[i] = (i < n) ? out[i] : -1e30f;\n  __syncthreads();\n  for (int w = 128; w > 0; w >>= 1) { if (i < w && t[i + w] > t[i]) t[i] = t[i + w]; __syncthreads(); }\n  if (i == 0) s[0] = t[0];\n}\n"
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/pcd027bc02f.tsv": "src/kernels/cuda/gdn.cu\tgdn_step_kernel\tsrc/kernels/gpu/gdn_core.cu\tgdn_step_kernel\n" +
			"src/kernels/cuda/router_top10.cu\trouter_top10_kernel\tsrc/kernels/gpu/router_top10_k.cu\trouter_top10_kernel\n",
		"src/kernels/gpu/gdn_core.cu":       "__global__ void gdn_step_kernel(float* s, float* out, int n) " + body,
		"src/kernels/gpu/router_top10_k.cu": "__global__ void router_top10_kernel(float* s, float* out, int n) " + body,
		"src/ix_gdn.cu":                     "__global__ void _ilu_gdn_step_kernel(float* state, float* o, int count) " + strings.NewReplacer("s[", "state[", "out[", "o[", "i >= n", "i >= count").Replace(body),
		"src/ix_router_top10_wave.cu":       "__global__ void router_top10_kernel(float* s, float* out, int n) " + own,
	})
	// pcd027bc02f's own kernel in its own file, like another of its own: no copy (18:01:19)
	putTree(t, ws, map[string]string{
		".einsteinOS/port/pcd027bc02f.tsv": "src/kernels/cuda/gdn.cu\tgdn_step_kernel\tsrc/kernels/gpu/gdn_core.cu\tgdn_step_kernel\n" +
			"src/kernels/cuda/router_top10.cu\trouter_top10_kernel\tsrc/kernels/gpu/router_top10_k.cu\trouter_top10_kernel\n" +
			"src/kernels/cuda/elementwise.cu\tsilu_kernel\tsrc/kernels/gpu/ew_ops.cu\tsilu_kernel\n",
		"src/kernels/gpu/ew_ops.cu": "__global__ void silu_kernel(float* s, float* out, int n) " + body,
	})
	got := integrationCopiedKernels(ws, "uint", unitKernels(ws, []string{"src/ix_gdn.cu", "src/ix_router_top10_wave.cu", "src/kernels/gpu/ew_ops.cu"}))
	if len(got) != 1 || got[0] != "  src/ix_gdn.cu _ilu_gdn_step_kernel — pcd027bc02f ports it into src/kernels/gpu/gdn_core.cu, both taking (float*, float*, int) — its body that of gdn_step_kernel" {
		t.Fatalf("%q", got)
	}
}

// 12/02 04:17:17 beta_sigmoid(float* b, int n, int _c = 0) of src/ilu_gdn_prep.cu was not compared
// with pcd027bc02f's beta_sigmoid(float*, int): a parameter given a default is no other type
func TestAParameterGivenADefaultHidesNoCopy(t *testing.T) {
	body := "{\n  int i = blockIdx.x * blockDim.x + threadIdx.x;\n  if (i >= n) return;\n  float v = b[i];\n  v = 1.0f / (1.0f + expf(-v));\n  b[i] = v * 0.5f + 0.25f;\n}\n"
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/pcd027bc02f.tsv":  "src/kernels/cuda/native_gdn_preprocess.cu\tbeta_sigmoid\tsrc/kernels/gpu/gdn_native_pre.cu\tbeta_sigmoid\n",
		"src/kernels/gpu/gdn_native_pre.cu": "__global__ void beta_sigmoid(float* __restrict__ b, int n) " + body,
		"src/ilu_gdn_prep.cu":               "__global__ void beta_sigmoid(float* __restrict__ b, int n, int _c = 0) " + body,
	})
	got := integrationCopiedKernels(ws, "uint", unitKernels(ws, []string{"src/ilu_gdn_prep.cu"}))
	if len(got) != 1 || !strings.Contains(got[0], "src/ilu_gdn_prep.cu beta_sigmoid — pcd027bc02f") {
		t.Fatalf("%q", got)
	}
}

// 12/02 04:17:17 kernel_copied named the ported kernel's file and no way to call it: each copy is
// given where it is launched and what launches the ported kernel, declared where
func TestACopyIsGivenItsLaunchesAndWhatLaunchesThePortedKernel(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		"src/kernels/gpu/gdn_core.cu":   "__global__ void gdn_step_kernel(float* s) {}\nint gdn_step(float* s, void* st) {\n  gdn_step_kernel<<<1, 1>>>(s);\n  return 0;\n}\n",
		"include/baloon/kg_kernels.hpp": "int gdn_step(float* s, void* st);\n",
		"src/ix_gdn.cu":                 "__global__ void gdn_step_kernel(float* s) {}\n\nint ix_gdn_step(float* s) {\n  gdn_step_kernel<<<1, 1>>>(s);\n  return 0;\n}\n",
	})
	line := "  src/ix_gdn.cu gdn_step_kernel — pcd027bc02f ports it into src/kernels/gpu/gdn_core.cu, both taking (float*)"
	got := kernelCopiedCalls(ws, []string{line})
	want := "  src/ix_gdn.cu gdn_step_kernel: launched at src/ix_gdn.cu:4 (in ix_gdn_step); pcd027bc02f's gdn_step_kernel in src/kernels/gpu/gdn_core.cu is launched by gdn_step, declared in include/baloon/kg_kernels.hpp"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("%q", got)
	}
}

// 12/02 11:39:50 kernel_unported and kernel_copied both held src/ix_gdn.cu gdn_step_kernel: the
// copy is to be taken out and the ported kernel called, and kernel_unported asks no row for it
func TestKernelUnportedAsksNoRowForAKernelKernelCopiedHolds(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/pA.tsv":     "src/kernels/cuda/gdn.cu\tgdn_step_kernel\tsrc/kernels/gpu/gdn_core.cu\tgdn_step_kernel\n",
		"src/kernels/gpu/gdn_core.cu": "__global__ void gdn_step_kernel(float* s, int n) {}\n",
		".einsteinOS/port/uint.tsv":   "",
	})
	files, rows, refused := integrationPortRows(ws, "uint", readPortMap(ws, "uint"))
	in := GateInput{UnitID: "uint", PortFiles: files, RowKernels: rows, PortFilesRefused: refused,
		Kernels: map[string][]string{"src/ix_gdn.cu": {"gdn_step_kernel", "gdn_bf16_gates_kernel"}},
		Copied:  []string{"  src/ix_gdn.cu gdn_step_kernel — pA ports it into src/kernels/gpu/gdn_core.cu, both taking (float*, int)"}}
	kinds, texts := unitGatesAll(in)
	var unported, copied string
	for i, k := range kinds {
		switch k {
		case "kernel_unported":
			unported = texts[i]
		case "kernel_copied":
			copied = texts[i]
		}
	}
	if !strings.Contains(unported, "src/ix_gdn.cu (gdn_bf16_gates_kernel)") || strings.Contains(unported, "gdn_step_kernel") {
		t.Fatalf("kernel_unported: %q", unported)
	}
	if !strings.Contains(copied, "src/ix_gdn.cu gdn_step_kernel") {
		t.Fatalf("kernel_copied: %q", copied)
	}
	in.Kernels = map[string][]string{"src/ix_gdn.cu": {"gdn_step_kernel"}}
	for _, k := range func() []string { k, _ := unitGatesAll(in); return k }() {
		if k == "kernel_unported" {
			t.Fatal("a file whose one kernel kernel_copied holds is held by kernel_unported")
		}
	}
}

// 12/02 13:30:44 the port map's check, run on the files changed since the mirror was primed,
// measured no copy of the parked tree and the copies kept were set to none: the check leaves
// them as the last verification measured them
func TestThePortMapsCheckKeepsTheCopiesTheVerificationMeasured(t *testing.T) {
	defer noteCopiedHeld("uint", nil)
	line := "  src/ix_gdn.cu gdn_step_kernel — pcd027bc02f ports it into src/kernels/gpu/gdn_core.cu, both taking (float*, int)"
	noteCopiedHeld("uint", []string{line})
	ws := t.TempDir()
	putTree(t, ws, map[string]string{".einsteinOS/port/uint.tsv": ""})
	req := UnitRequirements{Tests: []RefTest{{}}}
	unitGateInput(ws, "uint", req, []string{".einsteinOS/port/uint.tsv"}, ProcTrace{}, ProcTrace{}, NoToolchainBuild{})
	if !copiedHeldOf("uint")["src/ix_gdn.cu\tgdn_step_kernel"] {
		t.Fatalf("the check reset the copies: %v", copiedHeldOf("uint"))
	}
}

// 12/02 13:50:12 kernel_unported counted 30 rows like src/kernels/gdn_parity.cpp conv_silu →
// src/ilu_gdn_prep.cu conv_silu by column 2 alone, and port_extra failed on the same 30: a row
// counts by the reference kernel's file and name, as port_extra passes it
func TestARowCountsByTheReferenceKernelsFileAndName(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/pcd027bc02f.tsv":  "src/kernels/cuda/native_gdn_preprocess.cu\tconv_silu\tsrc/kernels/gpu/gdn_native_pre.cu\tconv_silu\n",
		"src/kernels/gpu/gdn_native_pre.cu": "__global__ void conv_silu(float* x, int n) {}\n",
		"src/ilu_gdn_prep.cu":               "__global__ void conv_silu(float* x, int n) {}\n__global__ void l2_norm(float* x, int n) {}\n",
		".einsteinOS/port/uint.tsv": "src/kernels/gdn_parity.cpp\tconv_silu\tsrc/ilu_gdn_prep.cu\tconv_silu\n" +
			"src/kernels/cuda/native_gdn_preprocess.cu\tconv_silu\tsrc/ilu_gdn_prep.cu\tl2_norm\n",
	})
	_, rows, refused := integrationPortRows(ws, "uint", readPortMap(ws, "uint"))
	f := "src/ilu_gdn_prep.cu"
	if rows[f]["conv_silu"] || !rows[f]["l2_norm"] {
		t.Fatalf("%v", rows)
	}
	if !strings.Contains(strings.Join(refused, "\n"), "src/kernels/gdn_parity.cpp conv_silu → "+f+" conv_silu (column 1 is not a reference file conv_silu is ported from: src/kernels/cuda/native_gdn_preprocess.cu)") {
		t.Fatalf("%q", refused)
	}
}

// TestAScriptLineNamingTokSWithNoNumberWritesNoRate: a line that names tok/s with nothing before it
// that is or becomes a number writes no rate; printf conversions, format fields and substitutions
// do. 12/21 06:27:20 e2e.sh:31 `echo "…; not reporting any tok/s"` was given as writing a rate.
func TestAScriptLineNamingTokSWithNoNumberWritesNoRate(t *testing.T) {
	ws := t.TempDir()
	build, _ := devVerifyScripts("uint")
	dir := path.Dir(build)
	putTree(t, ws, map[string]string{
		dir + "/e2e.sh": "printf \"%.2f tok/s\\n\" \"$(python3 -c \"print(1)\")\"\n" +
			"echo \"e2e: no real-model backend in this tree (only the synthetic generate backend); not reporting any tok/s\"\n" +
			"echo \"rate: $R tok/s\"\n" +
			"echo \"decode: 5.5 tok/s\"\n" +
			"echo \"the kernel measures tok/s from generated: lines\"\n",
	})
	got := scriptRateLines(ws, "uint")
	if len(got) != 3 || !strings.Contains(got[0], "e2e.sh:1:") || !strings.Contains(got[1], "e2e.sh:3:") || !strings.Contains(got[2], "e2e.sh:4:") {
		t.Fatalf("%q", got)
	}
}

// TestAnAliasOfAnotherNameIsNotTheIntegrationUnitsCounterpart: in the integration unit a
// reference definition whose counterpart is only an alias or a macro giving another name is not
// ported under its name; a reference alias, or a real definition beside the alias, is. 12/21
// 06:33:15 tests/k60_integration/qsa_parity.cu gave Dev, check and RefCache to IgDev, ig_check
// and IgRefCache with `using Dev = IgDev;`, `#define check ig_check`, ….
func TestAnAliasOfAnotherNameIsNotTheIntegrationUnitsCounterpart(t *testing.T) {
	integrationAnswers["uint"] = IntegrationModelPlan{Ops: []IntegrationOp{{Group: "g", Unit: "pA", Kernel: "k"}}}
	t.Cleanup(func() { delete(integrationAnswers, "uint") })
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/uint.tsv": "src/kernels/qsa_parity.cpp\tDev\ttests/k60_integration/qsa_parity.cu\tDev\n" +
			"src/kernels/qsa_parity.cpp\tcheck\ttests/k60_integration/qsa_parity.cu\tcheck\n" +
			"src/kernels/qsa_parity.cpp\tRefCache\ttests/k60_integration/qsa_parity.cu\tRefCache\n" +
			"src/kernels/qsa_parity.cpp\tReal\ttests/k60_integration/qsa_parity.cu\tReal\n" +
			"src/kernels/qsa_parity.cpp\tF32\ttests/k60_integration/qsa_parity.cu\tF32\n",
		"tests/k60_integration/qsa_parity.cu": "struct IgDev { int x; };\nstruct IgRefCache { int y; };\nstatic void ig_check(bool ok) { (void)ok; }\n" +
			"// uintegration07b4a6263ab9: reference-name aliases\nusing Dev = IgDev;\n#define check ig_check\ntypedef IgRefCache RefCache;\n" +
			"struct Real { int z; };\nusing F32 = float;\nint main() { check(true); Dev d; RefCache r; Real q; (void)d; (void)r; (void)q; }\n",
	})
	syms := []RefSymbol{
		{File: "src/kernels/qsa_parity.cpp", Name: "Dev", Kind: "type"},
		{File: "src/kernels/qsa_parity.cpp", Name: "check", Kind: "func"},
		{File: "src/kernels/qsa_parity.cpp", Name: "RefCache", Kind: "type"},
		{File: "src/kernels/qsa_parity.cpp", Name: "Real", Kind: "type"},
		{File: "src/kernels/qsa_parity.cpp", Name: "F32", Kind: "alias"},
	}
	got := strings.Join(portMissing(ws, "uint", syms), "\n")
	for _, w := range []string{
		"  src/kernels/qsa_parity.cpp Dev → tests/k60_integration/qsa_parity.cu:Dev: Dev there only names IgDev (using Dev = IgDev;) — the counterpart is IgDev, the reference's definition Dev",
		"  src/kernels/qsa_parity.cpp check → tests/k60_integration/qsa_parity.cu:check: check there only names ig_check (#define check ig_check)",
		"RefCache there only names IgRefCache (typedef IgRefCache RefCache;)",
	} {
		if !strings.Contains(got, w) {
			t.Fatalf("missing %q in\n%s", w, got)
		}
	}
	if strings.Contains(got, " Real ") || strings.Contains(got, " F32 ") {
		t.Fatalf("a real definition or a reference alias judged:\n%s", got)
	}
	delete(integrationAnswers, "uint")
	if got := portMissing(ws, "uint", syms); len(got) != 0 {
		t.Fatalf("another unit is judged by it: %q", got)
	}
}

// TestANameNotDefinedInTheRowsFileButInAFileItIncludesIsSaid: a reference name the row's file does
// not define, a file it #includes does, is given with that file and line. 12/21 06:33:15
// tests/k60_integration/qsa_parity.cu:Dev was not defined there; the file includes
// ../gpu_unit7/test_ilu_qsa.cu, whose line 27 is `struct Dev {`.
func TestANameNotDefinedInTheRowsFileButInAFileItIncludesIsSaid(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/uint.tsv": "src/kernels/qsa_parity.cpp\tDev\ttests/k60_integration/qsa_parity.cu\tDev\n" +
			"src/kernels/qsa_parity.cpp\tAlt\ttests/k60_integration/qsa_parity.cu\tAlt\n",
		"tests/k60_integration/qsa_parity.cu": "#include <cstdio>\n#include \"../gpu_unit7/test_ilu_qsa.cu\"\nint main() { Dev d; (void)d; }\n",
		"tests/gpu_unit7/test_ilu_qsa.cu":     "#include <vector>\n\nstruct Dev {\n  int x;\n};\n",
	})
	syms := []RefSymbol{{File: "src/kernels/qsa_parity.cpp", Name: "Dev", Kind: "type"}, {File: "src/kernels/qsa_parity.cpp", Name: "Alt", Kind: "type"}}
	got := strings.Join(portMissing(ws, "uint", syms), "\n")
	want := "  src/kernels/qsa_parity.cpp Dev → tests/k60_integration/qsa_parity.cu:Dev: not defined in that file\n" +
		"    tests/k60_integration/qsa_parity.cu #includes tests/gpu_unit7/test_ilu_qsa.cu, which defines Dev at its line 3\n" +
		"  src/kernels/qsa_parity.cpp Alt → tests/k60_integration/qsa_parity.cu:Alt: not defined in that file"
	if got != want {
		t.Fatalf("got\n%s", got)
	}
}
