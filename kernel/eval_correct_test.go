package kernel

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// What the end-to-end run generated is checked, token by token, against the class the
// model's config.json names, given the same prompt and the tokens before each: one different
// token fails; an implementation that cannot be run here stops the run as a machine gate.
func TestTheGeneratedTokensAreCheckedAgainstTheModelsImplementation(t *testing.T) {
	model := filepath.Join(t.TempDir(), "Qwen3.6-35B-A3B")
	os.MkdirAll(model, 0o755)
	os.WriteFile(filepath.Join(model, "config.json"), []byte(`{"architectures":["Qwen3_5MoeForCausalLM"],"model_type":"qwen3_5_moe"}`), 0o644)
	// 11/09's run: the first tokens it generated
	br := EvalBenchRun{PromptIDs: []int{9707, 11, 1879}, GeneratedIDs: []int{220, 248046, 198, 248045}}
	old := evalTeacherForcedFn
	defer func() { evalTeacherForcedFn = old }()
	var gotArch string
	ranked := []int{220, 248046, 198, 248045}
	evalTeacherForcedFn = func(dir, arch string, p, g []int) ([]int, string, string) {
		gotArch = arch
		return ranked, arch, ""
	}
	if k, txt := evalCorrectGate(br, model); k != "" || gotArch != "Qwen3_5MoeForCausalLM" {
		t.Fatalf("the same tokens: %q %s (ran %s)", k, txt, gotArch)
	}
	ranked = []int{220, 248046, 271, 248045}
	if k, txt := evalCorrectGate(br, model); k != "integration_wrong_tokens" || !strings.Contains(txt, "at 1 of 4") || !strings.Contains(txt, "the port 198") || !strings.Contains(txt, "Qwen3_5MoeForCausalLM 271") {
		t.Fatalf("one token differs: %q %s", k, txt)
	}
	evalTeacherForcedFn = func(string, string, []int, []int) ([]int, string, string) {
		return nil, "", "unavailable: ModuleNotFoundError: No module named 'transformers'"
	}
	k, txt := evalCorrectGate(br, model)
	if k != GateReferenceImplMissing || !gateIsMachine(k) || !strings.Contains(txt, "transformers") {
		t.Fatalf("no implementation here: %q %s", k, txt)
	}
}

// The kernel's script itself, run with a python where transformers is not
// installed it says so (exit 3, "unavailable: …"), and that is what the gate reports.
func TestTheImplementationScriptSaysWhenItCannotRun(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3")
	}
	if exec.Command("python3", "-c", "import torch, transformers").Run() == nil {
		t.Skip("transformers is installed here")
	}
	// the script the judge runs in its own environment, run here with a python that lacks them
	_, _, why := teacherForcedWith("python3", t.TempDir(), "Qwen3_5MoeForCausalLM", []int{1}, []int{2})
	if !strings.Contains(why, evalCorrectUnavailableMarker) || !strings.Contains(why, "ModuleNotFoundError") {
		t.Fatalf("why: %s", why)
	}
}

// The teacher forcing runs only in the judge environment measured and built for the model
// (eval_judge.go), never in this machine's python3, which the conversations can write to:
// 11/22 23:47 the integration's conversation patched this machine's transformers so that it
// would load the model, and the judge tried python3 first.
func TestTheJudgeRunsOnlyInItsOwnEnvironment(t *testing.T) {
	model := filepath.Join(t.TempDir(), "Qwen3.6-35B-A3B")
	os.MkdirAll(model, 0o755)
	os.WriteFile(filepath.Join(model, "config.json"), []byte(`{"architectures":["Qwen3_5MoeForCausalLM"],"model_type":"qwen3_5_moe"}`), 0o644)
	oldRun, oldEnv := teacherForcedRun, judgeEnvForFn
	defer func() { teacherForcedRun, judgeEnvForFn = oldRun, oldEnv }()
	var ran []string
	teacherForcedRun = func(python, script, spec string) (string, error) {
		ran = append(ran, python)
		// this machine's python3 would load it — as a conversation made it
		return `{"class": "Qwen3_5MoeForCausalLM", "argmax": [220, 248046, 198, 248045]}`, nil
	}
	judgeEnvForFn = func(modelDir, arch string) (string, string, error) {
		return "/root/.einsteinOS/judge/transformers-5.20.2-torch-2.6-py3.10.12/bin/python", "transformers 5.20.2 torch 2.6.0+cpu", nil
	}
	br := EvalBenchRun{PromptIDs: []int{9707, 11, 1879}, GeneratedIDs: []int{220, 248046, 198, 999}}
	k, txt := evalCorrectGate(br, model)
	if strings.Join(ran, " ") != "/root/.einsteinOS/judge/transformers-5.20.2-torch-2.6-py3.10.12/bin/python" {
		t.Fatalf("ran %v", ran)
	}
	if k != "integration_wrong_tokens" || !strings.Contains(txt, "transformers 5.20.2 torch 2.6.0+cpu") {
		t.Fatalf("%s: %s", k, txt)
	}
	// the judge environment cannot be built: the machine's gate, and python3 is not tried
	judgeEnvForFn = func(modelDir, arch string) (string, string, error) {
		return "", "", fmt.Errorf("python3 -m venv: exit status 1: ensurepip is not available")
	}
	ran = nil
	k, txt = evalCorrectGate(br, model)
	if k != GateReferenceImplMissing || !strings.Contains(txt, "ensurepip") || len(ran) != 0 {
		t.Fatalf("%s: %s (ran %v)", k, txt, ran)
	}
}

func TestTheJudgeGivesEachPositionsRankAndFirstFive(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3")
	}
	shim := t.TempDir()
	os.MkdirAll(filepath.Join(shim, "torch"), 0o755)
	os.WriteFile(filepath.Join(shim, "torch", "__init__.py"), []byte(`import contextlib
bfloat16 = "bfloat16"
class cuda:
    @staticmethod
    def is_available():
        return False
class T:
    def __init__(self, d):
        self.d = d
    def __getitem__(self, k):
        return T(self.d[k])
    def float(self):
        return self
    def tolist(self):
        return self.d
def tensor(d, device=None):
    return T(d)
def no_grad():
    return contextlib.nullcontext()
`), 0o644)
	os.WriteFile(filepath.Join(shim, "transformers.py"), []byte(`import torch
ROWS = [[0, 1, 5, 2, 0, 0], [3, 0, 0, 1, 4, 0], [0, 0, 0, 0, 0, 7]]
HID = [[[3.0, 4.0], [1.0, 1.0], [0.0, 0.0]], [[0.0, 2.0], [5.0, 5.0], [9.0, 9.0]]]
class Out:
    def __init__(self, n, hid):
        self.logits = torch.T([ROWS[:n]])
        if hid:
            self.hidden_states = [torch.T([h[:n]]) for h in HID]
class Qwen3_5MoeForCausalLM:
    device = None
    @classmethod
    def from_pretrained(cls, path, **kw):
        return cls()
    def eval(self):
        pass
    def __call__(self, input_ids, output_hidden_states=False):
        return Out(len(input_ids.d[0]), output_hidden_states)
AutoModelForCausalLM = Qwen3_5MoeForCausalLM
`), 0o644)
	old := teacherForcedRun
	defer func() { teacherForcedRun = old }()
	teacherForcedRun = func(python, script, spec string) (string, error) {
		cmd := exec.Command(python, script, spec)
		cmd.Env = append(os.Environ(), "PYTHONPATH="+shim)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	evalJudgeRanks = nil
	argmax, class, why := teacherForcedWith("python3", t.TempDir(), "Qwen3_5MoeForCausalLM", []int{1}, []int{3, 4, 9})
	if why != "" || class != "Qwen3_5MoeForCausalLM" || fmt.Sprint(argmax) != "[2 4 5]" {
		t.Fatalf("argmax %v class %q why %q", argmax, class, why)
	}
	r := evalJudgeRanks
	if r == nil || fmt.Sprint(r.Rank) != "[2 1 7]" || r.Prob[2] != 0 || r.Prob[1] <= r.Prob[0] {
		t.Fatalf("ranks %+v", r)
	}
	if r.Top[0][0][0] != 2 || r.Top[0][1][0] != 3 || len(r.Top[0]) != 5 || r.Top[2][0][0] != 5 {
		t.Fatalf("first five %v", r.Top)
	}
	if fmt.Sprint(evalJudgeHidden) != "[[3.5355339059327378 1.4142135623730951] [1 5] [0 9]]" {
		t.Fatalf("hidden-state RMS at the prompt's last position: %v", evalJudgeHidden)
	}
}

func TestEveryWrongTokenIsGivenWithItsRankAndTheFirstFive(t *testing.T) {
	model := filepath.Join(t.TempDir(), "Qwen3.6-35B-A3B")
	os.MkdirAll(model, 0o755)
	os.WriteFile(filepath.Join(model, "config.json"), []byte(`{"architectures":["Qwen3_5MoeForCausalLM"]}`), 0o644)
	br := EvalBenchRun{PromptIDs: []int{248044}, GeneratedIDs: []int{198, 16, 198, 16, 198, 16, 198, 16}}
	old := evalTeacherForcedFn
	defer func() { evalTeacherForcedFn = old }()
	ranks := &judgeRanks{
		Rank: []int{2, 1, 1, 1, 1, 1, 1, 340},
		Prob: []float64{0.31, 0.9, 0.9, 0.9, 0.9, 0.9, 0.9, 0.0001},
		Top:  make([][][2]float64, 8),
	}
	ranks.Top[0] = [][2]float64{{16, 0.62}, {198, 0.31}, {11, 0.02}, {13, 0.01}, {220, 0.01}}
	ranks.Top[7] = [][2]float64{{198, 0.88}, {271, 0.05}, {16, 0.01}, {13, 0.01}, {220, 0.01}}
	evalTeacherForcedFn = func(dir, arch string, p, g []int) ([]int, string, string) {
		evalJudgeRanks = ranks
		return []int{16, 16, 198, 16, 198, 16, 198, 198}, arch, ""
	}
	k, txt := evalCorrectGate(br, model)
	for _, want := range []string{
		"at 2 of 8", "the first, generated token 0: the port 198, Qwen3_5MoeForCausalLM 16",
		"generated token 0: the port 198, the implementation 16; the implementation ranks the port's 198 2 with probability 0.31, its first five: 16 0.62, 198 0.31, 11 0.02, 13 0.01, 220 0.01",
		"generated token 7: the port 16, the implementation 198; the implementation ranks the port's 16 340 with probability 0.0001, its first five: 198 0.88, 271 0.05",
	} {
		if k != "integration_wrong_tokens" || !strings.Contains(txt, want) {
			t.Fatalf("%q missing:\n%s", want, txt)
		}
	}
	if strings.Contains(txt, "generated token 1:") {
		t.Fatalf("an agreeing position is listed:\n%s", txt)
	}
	evalTeacherForcedFn = func(dir, arch string, p, g []int) ([]int, string, string) {
		return []int{16, 16, 198, 16, 198, 16, 198, 198}, arch, ""
	}
	if _, txt := evalCorrectGate(br, model); !strings.Contains(txt, "generated token 7: the port 16, the implementation 198") || strings.Contains(txt, "ranks the port's") {
		t.Fatalf("without the judge's ranks:\n%s", txt)
	}
}

func TestThePortsOwnLogitsAreReadAtTheFirstGeneratedToken(t *testing.T) {
	model := filepath.Join(t.TempDir(), "Qwen3.6-35B-A3B")
	os.MkdirAll(model, 0o755)
	os.WriteFile(filepath.Join(model, "config.json"), []byte(`{"architectures":["Qwen3_5MoeForCausalLM"]}`), 0o644)
	old := evalTeacherForcedFn
	defer func() { evalTeacherForcedFn = old }()
	evalTeacherForcedFn = func(dir, arch string, p, g []int) ([]int, string, string) {
		return []int{16, 198, 16}, arch, ""
	}
	br := EvalBenchRun{PromptIDs: []int{248044}, GeneratedIDs: []int{198, 16, 198}, PortLogits: [][2]float64{{198, 12.5}, {220, 3}, {16, 11.25}}}
	_, txt := evalCorrectGate(br, model)
	if !strings.Contains(txt, "generated token 0 in the port's \"logits:\" line for it: the implementation's 16 ranked 2 of 3, 1.25 below the port's first, 198") || evalPortRank != 2 || evalPortGap != 1.25 {
		t.Fatalf("rank %d gap %v:\n%s", evalPortRank, evalPortGap, txt)
	}
	br.PortLogits = [][2]float64{{198, 12.5}, {220, 3}}
	if _, txt := evalCorrectGate(br, model); !strings.Contains(txt, "the implementation's 16 not among its 2, the port's first 198") || evalPortRank != 3 || evalPortGap != -1 {
		t.Fatalf("absent, rank %d gap %v:\n%s", evalPortRank, evalPortGap, txt)
	}
	br.PortLogits = nil
	if _, txt := evalCorrectGate(br, model); !strings.Contains(txt, "generated token 0: the runner printed 0 \"logits: <id>:<logit> …\" line(s), the k-th read as generated token k's, none for it, where its own logits rank the implementation's 16 not measured") || evalPortRank != 0 {
		t.Fatalf("no line:\n%s", txt)
	}
	br.GeneratedIDs = []int{16, 16, 198}
	br.PortLogits = [][2]float64{{16, 12.5}}
	if _, txt := evalCorrectGate(br, model); !strings.Contains(txt, "generated token 1: the runner printed 1 \"logits:") || evalPortRank != 0 {
		t.Fatalf("generated token 0 agreeing:\n%s", txt)
	}
}

func TestTheFirstHiddenStateApartFromTheImplementationsIsGiven(t *testing.T) {
	model := filepath.Join(t.TempDir(), "Qwen3.6-35B-A3B")
	os.MkdirAll(model, 0o755)
	os.WriteFile(filepath.Join(model, "config.json"), []byte(`{"architectures":["Qwen3_5MoeForCausalLM"]}`), 0o644)
	old := evalTeacherForcedFn
	defer func() { evalTeacherForcedFn = old }()
	hidden := []float64{0.0123, 0.82, 1.1, 2.4}
	evalTeacherForcedFn = func(dir, arch string, p, g []int) ([]int, string, string) {
		evalJudgeHidden = nil
		if hidden != nil {
			evalJudgeHidden = [][]float64{hidden, hidden}
		}
		return []int{16, 198}, arch, ""
	}
	br := EvalBenchRun{PromptIDs: []int{248044}, GeneratedIDs: []int{198, 198}, PortHidden: []HiddenValue{{"0", 0.0123}, {"1", 0.83}, {"2", 3.4}, {"3", 2.4}}}
	_, txt := evalCorrectGate(br, model)
	if !strings.Contains(txt, "first apart by more than 2% at layer1.out, the implementation 1.1, the port 3.4; each, the implementation/the port: embed:0.0123/0.0123 layer0.out:0.82/0.83 layer1.out:1.1/3.4 norm.out:2.4/2.4") || evalHiddenAgreed != 2 || !evalHiddenMeasured {
		t.Fatalf("agreed %d:\n%s", evalHiddenAgreed, txt)
	}
	br.PortHidden = []HiddenValue{{"0", 0.0123}, {"1", 0.82}, {"2", 1.1}, {"3", 2.41}}
	if _, txt := evalCorrectGate(br, model); !strings.Contains(txt, "within 2% at each") || evalHiddenAgreed != 4 {
		t.Fatalf("all within, agreed %d:\n%s", evalHiddenAgreed, txt)
	}
	br.PortHidden = []HiddenValue{{"0", 0.0123}, {"2", 1.1}}
	if _, txt := evalCorrectGate(br, model); !strings.Contains(txt, "at layer0.out, the implementation 0.82, the port none") || evalHiddenAgreed != 1 {
		t.Fatalf("i=1 not printed, agreed %d:\n%s", evalHiddenAgreed, txt)
	}
	br.PortHidden = []HiddenValue{{"embed", 0.0123}, {"layer0.out", 0.82}, {"layer1.out", 1.6}, {"norm.out", 2.4}}
	if _, txt := evalCorrectGate(br, model); !strings.Contains(txt, "at layer1.out, the implementation 1.1, the port 1.6") || evalHiddenAgreed != 2 {
		t.Fatalf("by name, agreed %d:\n%s", evalHiddenAgreed, txt)
	}
	br.PortHidden = nil
	if _, txt := evalCorrectGate(br, model); !strings.Contains(txt, "hidden-state RMS at the position generated token 0 is ranked from: the runner printed 0 \"hidden: <name>:<rms> …\" line(s), the k-th read as generated token k's, none for it; the implementation's: embed:0.0123 layer0.out:0.82 layer1.out:1.1 norm.out:2.4") || evalHiddenMeasured {
		t.Fatalf("no line:\n%s", txt)
	}
	hidden = nil
	if _, txt := evalCorrectGate(br, model); strings.Contains(txt, "hidden-state") {
		t.Fatalf("the judge gave no hidden states:\n%s", txt)
	}
	hidden = []float64{0.0123}
	br.GeneratedIDs = []int{16, 16}
	if _, txt := evalCorrectGate(br, model); !strings.Contains(txt, "hidden-state RMS at the position generated token 1 is ranked from") {
		t.Fatalf("generated token 0 agreeing:\n%s", txt)
	}
}

func TestTheImplementationsHiddenStatesAreNamed(t *testing.T) {
	n := hiddenNames(41)
	if n[0] != "embed" || n[1] != "layer0.out" || n[39] != "layer38.out" || n[40] != "norm.out" {
		t.Fatalf("names: %v", n)
	}
}

func TestTheFirstGeneratedTokenThatDiffersIsWhereThePortsLinesAreRead(t *testing.T) {
	model := filepath.Join(t.TempDir(), "Qwen3.6-35B-A3B")
	os.MkdirAll(model, 0o755)
	os.WriteFile(filepath.Join(model, "config.json"), []byte(`{"architectures":["Qwen3_5MoeForCausalLM"]}`), 0o644)
	old := evalTeacherForcedFn
	defer func() { evalTeacherForcedFn = old }()
	evalTeacherForcedFn = func(dir, arch string, p, g []int) ([]int, string, string) {
		evalJudgeHidden = [][]float64{{0.0115, 0.03248, 2.341}, {0.02, 0.05, 2.2}, {0.03, 0.06, 2.1}}
		return []int{16, 17, 13}, arch, ""
	}
	br := EvalBenchRun{PromptIDs: []int{248044}, GeneratedIDs: []int{16, 16, 13},
		PortLogitsBy: [][][2]float64{{{16, 12.5}, {198, 10}}, {{16, 11}, {13, 10.9}, {17, 10.5}}},
		PortHiddenBy: [][]HiddenValue{{{"embed", 0.0115}, {"layer0.out", 0.03248}, {"norm.out", 2.341}}, {{"embed", 0.02}, {"layer0.out", 0.07}, {"norm.out", 2.2}}}}
	_, txt := evalCorrectGate(br, model)
	for _, want := range []string{
		"generated token 1 in the port's \"logits:\" line for it: the implementation's 17 ranked 3 of 3, 0.5 below the port's first, 16",
		"hidden-state RMS at the position generated token 1 is ranked from: first apart by more than 2% at layer0.out, the implementation 0.05, the port 0.07",
	} {
		if !strings.Contains(txt, want) {
			t.Fatalf("%q missing:\n%s", want, txt)
		}
	}
	if evalPortRank != 3 || evalHiddenAgreed != 1 || !evalHiddenMeasured {
		t.Fatalf("rank %d agreed %d", evalPortRank, evalHiddenAgreed)
	}
}

func TestTheJudgeGivesEachModuleOfEachLayerByItsName(t *testing.T) {
	old := teacherForcedRun
	defer func() { teacherForcedRun = old }()
	teacherForcedRun = func(python, script, spec string) (string, error) {
		if b, _ := os.ReadFile(script); !strings.Contains(string(b), "register_forward_pre_hook(pre, with_kwargs=True)") {
			t.Fatalf("the script watches no module")
		}
		return `{"class": "Qwen3_5MoeForCausalLM", "argmax": [16], "rank": [12515], "prob": [7.874e-06], "top": [[[16, 0.02619]]], "hidden": [[0.0115, 0.03248]],` +
			` "modules": [[["layer0.input_layernorm.in", 0.0115], ["layer0.linear_attn", 0.021], ["layer0.post_attention_layernorm.in", 0.026], ["layer0.mlp.shared_expert", 0.012], ["layer0.mlp", 0.018]]]}`, nil
	}
	evalJudgeModules = nil
	if _, _, why := teacherForcedWith("python3", t.TempDir(), "Qwen3_5MoeForCausalLM", []int{248044}, []int{198}); why != "" {
		t.Fatal(why)
	}
	if len(evalJudgeModules) != 1 || len(evalJudgeModules[0]) != 5 || evalJudgeModules[0][2] != (NamedRMS{"layer0.post_attention_layernorm.in", 0.026}) {
		t.Fatalf("modules: %v", evalJudgeModules)
	}
}

func TestInsideTheFirstLayerApartTheFirstModuleApartIsGiven(t *testing.T) {
	model := filepath.Join(t.TempDir(), "Qwen3.6-35B-A3B")
	os.MkdirAll(model, 0o755)
	os.WriteFile(filepath.Join(model, "config.json"), []byte(`{"architectures":["Qwen3_5MoeForCausalLM"]}`), 0o644)
	old := evalTeacherForcedFn
	defer func() { evalTeacherForcedFn = old }()
	mods := []NamedRMS{{"layer0.input_layernorm.in", 0.0115}, {"layer0.linear_attn", 0.021}, {"layer0.post_attention_layernorm.in", 0.026},
		{"layer0.mlp.shared_expert", 0.012}, {"layer0.mlp", 0.018}, {"layer1.linear_attn", 0.05}}
	evalTeacherForcedFn = func(dir, arch string, p, g []int) ([]int, string, string) {
		evalJudgeHidden = [][]float64{{0.0115, 0.03248, 0.05174, 2.341}}
		evalJudgeModules = [][]NamedRMS{mods}
		return []int{16}, arch, ""
	}
	br := EvalBenchRun{PromptIDs: []int{248044}, GeneratedIDs: []int{198},
		PortHidden: []HiddenValue{{"embed", 0.0115}, {"layer0.out", 0.01667}, {"layer0.input_layernorm.in", 0.0115},
			{"layer0.linear_attn", 0.0211}, {"layer0.post_attention_layernorm.in", 0.026}, {"layer0.mlp.shared_expert", 0.0001}}}
	_, txt := evalCorrectGate(br, model)
	want := "inside layer0 at the position generated token 0 is ranked from, each module's RMS, the implementation/the port (the port's read from its \"hidden:\" line under the same name): " +
		"layer0.input_layernorm.in:0.0115/0.0115 layer0.linear_attn:0.021/0.0211 layer0.post_attention_layernorm.in:0.026/0.026 layer0.mlp.shared_expert:0.012/0.0001 layer0.mlp:0.018/none; " +
		"first apart by more than 2% at layer0.mlp.shared_expert, the implementation 0.012, the port 0.0001"
	if !strings.Contains(txt, want) || strings.Contains(txt, "layer1.linear_attn") || !evalModulesOffered {
		t.Fatalf("%q missing (offered %v):\n%s", want, evalModulesOffered, txt)
	}
	br.PortHidden = br.PortHidden[:2]
	if _, txt := evalCorrectGate(br, model); !strings.Contains(txt, "layer0.mlp:0.018/none; the port's \"hidden:\" line gives none of them") {
		t.Fatalf("none given:\n%s", txt)
	}
	br.PortHidden = []HiddenValue{{"embed", 0.0115}, {"layer0.out", 0.01667}, {"layer0.linear_attn", 0.021}}
	if _, txt := evalCorrectGate(br, model); !strings.Contains(txt, "; within 2% at each of the 1 the port gives") {
		t.Fatalf("all given within:\n%s", txt)
	}
	br.PortHidden = []HiddenValue{{"embed", 0.0115}, {"layer0.out", 0.03248}, {"layer1.out", 0.07}}
	if _, txt := evalCorrectGate(br, model); !strings.Contains(txt, "inside layer1 at the position") || !strings.Contains(txt, "layer1.linear_attn:0.05/none") {
		t.Fatalf("layer1 apart:\n%s", txt)
	}
	br.PortHidden = []HiddenValue{{"embed", 0.02}}
	if _, txt := evalCorrectGate(br, model); strings.Contains(txt, "inside ") || evalModulesOffered {
		t.Fatalf("embed apart has no modules:\n%s", txt)
	}
}

// 12/22 06:49:45 the first module apart in layer17 was layer17.linear_attn, which holds
// in_proj_b and out_proj, both apart, and norm, not: the modules holding none apart are given
func TestTheModulesApartInsideTheFirstModuleApartAreGiven(t *testing.T) {
	ref := []NamedRMS{{"layer17.input_layernorm.in", 0.05549}, {"layer17.input_layernorm", 0.9144}, {"layer17.linear_attn.in", 0.9144},
		{"layer17.linear_attn", 0.01671}, {"layer17.linear_attn.in_proj_qkv", 1.3}, {"layer17.linear_attn.in_proj_z", 1.967},
		{"layer17.linear_attn.in_proj_b", 1.836}, {"layer17.linear_attn.in_proj_a", 0.9081}, {"layer17.linear_attn.norm", 0.01732},
		{"layer17.linear_attn.out_proj", 0.01671}, {"layer17.mlp.in", 0.8469}, {"layer17.mlp", 0.01154},
		{"layer17.mlp.shared_expert", 0.04447}, {"layer17.mlp.gate", 5.785}, {"layer18.linear_attn", 0.02}}
	port := []HiddenValue{{"layer17.input_layernorm.in", 0.05635}, {"layer17.input_layernorm", 0.9155}, {"layer17.linear_attn", 0.01602},
		{"layer17.linear_attn.in_proj_qkv", 1.295}, {"layer17.linear_attn.in_proj_z", 1.961}, {"layer17.linear_attn.in_proj_b", 1.881},
		{"layer17.linear_attn.in_proj_a", 0.9231}, {"layer17.linear_attn.norm", 0.0173}, {"layer17.linear_attn.out_proj", 0.01602},
		{"layer17.mlp", 0.01152}, {"layer17.mlp.shared_expert", 0.03997}, {"layer17.mlp.gate", 5.761}, {"layer18.linear_attn", 0.5}}
	txt, _, _ := modulesText("layer17", ref, port, 13)
	if !strings.Contains(txt, "first apart by more than 2% at layer17.linear_attn,") {
		t.Fatalf("the first apart:\n%s", txt)
	}
	want := fmt.Sprintf(gateWrongTokensModulesLeavesFmt, 3, 2.0,
		"layer17.linear_attn.in_proj_b 1.836/1.881, layer17.linear_attn.out_proj 0.01671/0.01602, layer17.mlp.shared_expert 0.04447/0.03997")
	if !strings.HasSuffix(txt, want) {
		t.Fatalf("want %q at the end of:\n%s", want, txt)
	}
	// the first apart holding nothing: nothing more is said
	txt, _, _ = modulesText("layer17", ref[10:14], port[9:12], 13)
	if strings.Contains(txt, "holding no module") {
		t.Fatalf("said for a first module apart that holds none:\n%s", txt)
	}
}
