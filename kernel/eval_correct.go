package kernel

// eval_correct.go — what the integration's end-to-end run generated, checked against the
// implementation the model's own config.json names, run here on the same model.
//
// The model directory's config.json names its architecture ("architectures":
// ["Qwen3_5MoeForCausalLM"]) — the class its publisher ships it for, in transformers. The
// kernel runs that class on the same weights, given the prompt the port was given and the
// tokens it generated (teacher forcing: one forward pass over prompt + generated[:-1]), and
// takes at each position the token it ranks first. The port's run passes only when every
// token it generated is that one. Nobody picks the judge: the model names it; nothing is
// tolerated: one different token fails.

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// GateReferenceImplMissing: the implementation the model names cannot be run on this
	// machine — a fact about the machine, which no conversation can change (gateIsMachine)
	GateReferenceImplMissing      = "integration_reference_impl_missing"
	gateReferenceImplMissingFmt   = GateReferenceImplMissing + ": %[1]s, the implementation %[2]s/config.json names, could not be run on it here, so what the port generated could not be checked: %[3]s"
	gateWrongTokensFmt            = "integration_wrong_tokens: given the same prompt and the tokens before it, %[1]s (the implementation the model's config.json names) ranks first another token than the port generated at %[2]d of %[3]d position(s); the first, generated token %[4]d: the port %[5]d, %[1]s %[6]d"
	gateWrongTokensAtFmt          = "\n  generated token %[1]d: the port %[2]d, the implementation %[3]d"
	gateWrongTokensPortFmt        = "\n  generated token %[6]d in the port's \"logits:\" line for it: the implementation's %[1]d ranked %[2]d of %[3]d, %.4[4]g below the port's first, %[5]d"
	gateWrongTokensPortAbsentFmt  = "\n  generated token %[4]d in the port's \"logits:\" line for it: the implementation's %[1]d not among its %[2]d, the port's first %[3]d"
	gateWrongTokensNoPortFmt      = "\n  generated token %[2]d: the runner printed %[3]d \"logits: <id>:<logit> …\" line(s), the k-th read as generated token k's, none for it, where its own logits rank the implementation's %[1]d not measured"
	gateWrongTokensHiddenFmt      = "\n  hidden-state RMS at the position generated token %[6]d is ranked from: first apart by more than %[1]g%% at %[2]s, the implementation %.4[3]g, the port %[4]s; each, the implementation/the port: %[5]s"
	gateWrongTokensHiddenSameFmt  = "\n  hidden-state RMS at the position generated token %[3]d is ranked from: within %[1]g%% at each; each, the implementation/the port: %[2]s"
	gateWrongTokensNoHiddenFmt    = "\n  hidden-state RMS at the position generated token %[2]d is ranked from: the runner printed %[3]d \"hidden: <name>:<rms> …\" line(s), the k-th read as generated token k's, none for it; the implementation's: %[1]s"
	gateWrongTokensModulesFmt     = "\n  inside %[1]s at the position generated token %[2]d is ranked from, each module's RMS, the implementation/the port (the port's read from its \"hidden:\" line under the same name): %[3]s; first apart by more than %[4]g%% at %[5]s, the implementation %.4[6]g, the port %.4[7]g"
	gateWrongTokensModulesSameFmt = "\n  inside %[1]s at the position generated token %[2]d is ranked from, each module's RMS, the implementation/the port (the port's read from its \"hidden:\" line under the same name): %[3]s; within %[4]g%% at each of the %[5]d the port gives"
	// %[1]d how many, %[2]g the share, %[3]s each, "name implementation/port"
	gateWrongTokensModulesLeavesFmt = "; of the modules holding no module the judge names, %[1]d the port gives more than %[2]g%% apart: %[3]s"
	gateWrongTokensModulesNoneFmt   = "\n  inside %[1]s at the position generated token %[2]d is ranked from, each module's RMS, the implementation/the port (the port's read from its \"hidden:\" line under the same name): %[3]s; the port's \"hidden:\" line gives none of them"
	gateWrongTokensRankFmt          = "; the implementation ranks the port's %[1]d %[2]d with probability %.4[3]g, its first five: %[4]s"
	evalCorrectScriptName           = "einsteinos_teacher_forced.py"
	evalCorrectUnavailableMarker    = "unavailable:"
)

// evalCorrectScript: one forward pass of the class config.json names over prompt +
// generated[:-1], the first-ranked token at each generated position printed as JSON. Exit 3
// with "unavailable: …" when the class cannot be loaded here.
const evalCorrectScript = `import json, sys
spec = json.load(open(sys.argv[1]))
try:
    import torch, transformers
    cls = getattr(transformers, spec["arch"], None) or transformers.AutoModelForCausalLM
    cuda = torch.cuda.is_available()
    model = cls.from_pretrained(spec["model"], torch_dtype=torch.bfloat16, low_cpu_mem_usage=True,
                                device_map="auto" if cuda else None)
except Exception as e:
    print("unavailable: %s: %s" % (type(e).__name__, e))
    sys.exit(3)
model.eval()
p, g = spec["prompt"], spec["generated"]
ids = torch.tensor([p + g[:-1]], device=model.device)
n = len(p) + len(g) - 1
seen, rows = [], {}
def per_position(t):
    if isinstance(t, (tuple, list)):
        t = t[0] if t else None
    if not torch.is_tensor(t) or not t.is_floating_point():
        return None
    t = t.detach().float()
    if t.dim() >= 3 and t.shape[0] == 1 and t.shape[1] == n:
        t = t[0].reshape(n, -1)
    elif t.dim() == 3 and t.shape[0] == 1 and t.shape[2] == n:
        t = t[0].transpose(0, 1)
    elif t.dim() == 2 and t.shape[0] % n == 0:
        t = t.reshape(n, -1)
    else:
        return None
    return t.pow(2).mean(-1).sqrt().tolist()
def watch(name, top):
    def pre(m, args, kwargs):
        if top:
            seen.append(name + ".in")
            r = per_position(args[0] if args else kwargs.get("hidden_states"))
            if r is not None:
                rows[name + ".in"] = r
        seen.append(name)
    def post(m, args, out):
        r = per_position(out)
        if r is not None:
            rows[name] = r
    return pre, post
try:
    layers = None
    for path in ("model.layers", "model.language_model.layers", "language_model.model.layers"):
        o = model
        try:
            for a in path.split("."):
                o = getattr(o, a)
            layers = o
            break
        except AttributeError:
            pass
    for li, layer in enumerate(layers or []):
        for name, mod in layer.named_modules():
            if not name or name.count(".") > 1 or not any(True for _ in mod.parameters()):
                continue
            pre, post = watch("layer%d.%s" % (li, name), "." not in name)
            mod.register_forward_pre_hook(pre, with_kwargs=True)
            mod.register_forward_hook(post)
except Exception:
    seen, rows = [], {}
with torch.no_grad():
    out = model(input_ids=ids, output_hidden_states=True)
modules = []
for k in range(len(g) if rows else 0):
    at = len(p) - 1 + k
    modules.append([[name, rows[name][at]] for name in dict.fromkeys(seen) if name in rows])
logits = out.logits[0]
import math
hidden = []
states = getattr(out, "hidden_states", None) or []
for k in range(len(g) if states else 0):
    at = []
    for h in states:
        v = h[0][len(p) - 1 + k].float().tolist()
        at.append(math.sqrt(sum(x * x for x in v) / len(v)))
    hidden.append(at)
argmax, rank, prob, top = [], [], [], []
for i, row in enumerate(logits[len(p) - 1:].float().tolist()):
    m = max(row)
    z = sum(math.exp(v - m) for v in row)
    order = sorted(range(len(row)), key=lambda j: -row[j])
    argmax.append(order[0])
    if 0 <= g[i] < len(row):
        rank.append(1 + sum(1 for v in row if v > row[g[i]]))
        prob.append(math.exp(row[g[i]] - m) / z)
    else:
        rank.append(len(row) + 1)
        prob.append(0.0)
    top.append([[j, math.exp(row[j] - m) / z] for j in order[:5]])
print(json.dumps({"class": type(model).__name__, "argmax": argmax, "rank": rank, "prob": prob, "top": top, "hidden": hidden, "modules": modules}))
`

// teacherForcedRun runs the teacher-forcing script with python (a variable for tests).
var teacherForcedRun = func(python, script, spec string) (string, error) {
	return judgeRunFn(judgeEnviron(os.Environ()), python, script, spec)
}

// teacherForcedWith: the first-ranked tokens python's transformers gives, the class it ran,
// and why it could not be run.
func teacherForcedWith(python, modelDir, arch string, prompt, generated []int) (argmax []int, class, unavailable string) {
	dir, err := os.MkdirTemp("", "einsteinos_correct_")
	if err != nil {
		return nil, "", err.Error()
	}
	defer os.RemoveAll(dir)
	spec, _ := json.Marshal(map[string]any{"model": modelDir, "arch": arch, "prompt": prompt, "generated": generated})
	specPath, script := filepath.Join(dir, "spec.json"), filepath.Join(dir, evalCorrectScriptName)
	os.WriteFile(specPath, spec, 0o644)
	os.WriteFile(script, []byte(evalCorrectScript), 0o644)
	out, err := teacherForcedRun(python, script, specPath)
	if err != nil {
		return nil, "", tailText(strings.TrimSpace(out)+" ("+err.Error()+")", 1500)
	}
	var res struct {
		Class   string       `json:"class"`
		Argmax  []int        `json:"argmax"`
		Hidden  [][]float64  `json:"hidden"`
		Modules [][]NamedRMS `json:"modules"`
		judgeRanks
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if json.Unmarshal([]byte(lines[len(lines)-1]), &res) != nil {
		return nil, "", tailText(out, 1500)
	}
	if len(res.Rank) == len(generated) && len(res.Prob) == len(generated) && len(res.Top) == len(generated) {
		evalJudgeRanks = &res.judgeRanks
	}
	if len(res.Hidden) > 0 {
		evalJudgeHidden = res.Hidden
	}
	if len(res.Modules) > 0 {
		evalJudgeModules = res.Modules
	}
	return res.Argmax, res.Class, ""
}

type judgeRanks struct {
	Rank []int          `json:"rank"`
	Prob []float64      `json:"prob"`
	Top  [][][2]float64 `json:"top"`
}

var evalJudgeRanks *judgeRanks

var evalJudgeHidden [][]float64

// NamedRMS: the RMS at one position of what one module of a decoder layer of the model's
// implementation takes in (<name>.in, the layer's own modules) or gives out (<name>), named
// layer<k>.<its path in the layer> as the implementation names it — read from the judge's
// ["<name>", <rms>] pairs, in the order the modules start
type NamedRMS struct {
	Name string
	V    float64
}

func (n *NamedRMS) UnmarshalJSON(b []byte) error {
	var pair [2]json.RawMessage
	if err := json.Unmarshal(b, &pair); err != nil {
		return err
	}
	if err := json.Unmarshal(pair[0], &n.Name); err != nil {
		return err
	}
	return json.Unmarshal(pair[1], &n.V)
}

// evalJudgeModules: at the position each generated token is ranked from, the RMS of each
// module of each decoder layer of the implementation, in the order the modules start
var evalJudgeModules [][]NamedRMS

// judgeEnvForFn: the judge environment for the model, measured and built (eval_judge.go); a
// variable for tests.
var judgeEnvForFn = func(modelDir, arch string) (python, versions string, err error) {
	key := modelDir + "|" + arch
	if why, ok := judgeFailedRecently(key, time.Now()); ok {
		return "", "", why
	}
	started := time.Now()
	python, versions, err = judgeEnvFor(modelDir, arch)
	if err != nil {
		judgeNoteFailed(key, err, started, time.Now())
	}
	return python, versions, err
}

// judgeFailHold: how long a judge environment that could not be measured or built is not tried
// again. 11/22 16:31:53-16:58:29 the integration's verification spent 27 minutes fetching
// transformers wheels through the proxy until one ended in EOF, and the next verification of
// the same tree began the same.
const judgeFailHold = time.Hour

// %[1]v the error, %[2]s when that attempt started, %[3]s how long it took, %[4]s until when
const judgeFailedFmt = "%[1]v (the attempt at %[2]s, %[3]s, failed so; not tried again before %[4]s)"

var (
	judgeFailMu sync.Mutex
	judgeFail   = map[string]struct {
		err      error
		at, took time.Time
	}{}
)

func judgeNoteFailed(key string, err error, started, ended time.Time) {
	judgeFailMu.Lock()
	defer judgeFailMu.Unlock()
	judgeFail[key] = struct {
		err      error
		at, took time.Time
	}{err, started, ended}
}

// judgeFailedRecently: the stored failure of key, when it is younger than judgeFailHold.
func judgeFailedRecently(key string, now time.Time) (error, bool) {
	judgeFailMu.Lock()
	defer judgeFailMu.Unlock()
	f, ok := judgeFail[key]
	if !ok || now.Sub(f.at) >= judgeFailHold {
		return nil, false
	}
	return fmt.Errorf(judgeFailedFmt, f.err, f.at.Format("15:04:05"), f.took.Sub(f.at).Round(time.Second), f.at.Add(judgeFailHold).Format("15:04:05")), true
}

// judgeEnvFor measures the judge's environment for the model and builds it.
func judgeEnvFor(modelDir, arch string) (python, versions string, err error) {
	out, err := judgeRunFn(os.Environ(), "python3", "-c", "import sys; print('%d.%d.%d' % sys.version_info[:3])")
	if err != nil {
		return "", "", fmt.Errorf("python3's version: %v: %s", err, tailText(out, 200))
	}
	mt := modelType(modelDir)
	if mt == "" {
		return "", "", fmt.Errorf("%s/config.json names no model_type", modelDir)
	}
	spec, err := judgeSpecFor(mt, strings.TrimSpace(out))
	if err != nil {
		return "", "", err
	}
	log.Printf("eval_correct: %s is shipped from transformers %s; the judge runs %s (Requires-Python %s, PyTorch >= %s) for python %s",
		mt, spec.FirstWithModel, spec.Transformers, spec.RequiresPython, spec.Torch, spec.Python)
	return buildJudgeEnv(spec, arch)
}

// evalTeacherForcedFn runs the model's named implementation (a variable for tests): the
// first-ranked token at each generated position, the class run, and why it could not be run.
// It runs only in the judge environment built for it (eval_judge.go), a venv of the kernel's
// own under its home: never this machine's python3, whose packages the conversations write to.
// 11/22 23:47 the integration's conversation wrote pytools/patch_import_utils.py into e2e.sh to
// change this machine's transformers until it loaded the model on torch 2.1 — the judge, which
// tried this machine's python3 first, would have checked the port against what the
// conversation had made of the model's implementation.
var evalTeacherForcedFn = func(modelDir, arch string, prompt, generated []int) (argmax []int, class, unavailable string) {
	python, versions, err := judgeEnvForFn(modelDir, arch)
	if err != nil {
		return nil, "", fmt.Sprintf("the judge environment: %v", err)
	}
	argmax, class, un := teacherForcedWith(python, modelDir, arch, prompt, generated)
	if un != "" {
		return nil, "", fmt.Sprintf("%s (%s): %s", python, versions, un)
	}
	log.Printf("eval_correct: the judge ran %s in %s (%s)", arch, python, versions)
	return argmax, fmt.Sprintf("%s (%s, on the CPU)", class, versions), ""
}

// modelArchitecture: the first class the model directory's config.json names.
func modelArchitecture(modelDir string) string {
	b, err := os.ReadFile(filepath.Join(modelDir, "config.json"))
	if err != nil {
		return ""
	}
	var c struct {
		Architectures []string `json:"architectures"`
	}
	if json.Unmarshal(b, &c) != nil || len(c.Architectures) == 0 {
		return ""
	}
	return c.Architectures[0]
}

// evalCorrectGate checks the run's generated tokens against the model's named implementation.
// 11/09 and 11/10 the only check of what the port computed was its own chunked prefill
// against its own sequential prefill; nothing outside the pipeline had looked at its tokens.
// evalTokensAgreed: the generated tokens, from the first, that the last correctness check
// found agreeing with the model's own implementation (a direction's measure, eval_direction.go).
var evalTokensAgreed int

var evalFirstWrongRank int

var evalPortRank int

var evalPortGap float64

var evalHiddenAgreed int

var evalHiddenMeasured bool

// evalModulesAgreed: inside the first layer apart, the modules the port gave within
// hiddenApartShare of the implementation's before the first it gave apart; evalModulesMeasured:
// whether its "hidden:" line gave any of them
var evalModulesAgreed int

var evalModulesMeasured bool

// evalModulesOffered: whether the gate text gave the implementation's modules inside the first
// layer apart
var evalModulesOffered bool

const hiddenApartShare = 0.02

func hiddenNames(n int) []string {
	names := make([]string, n)
	for i := range names {
		switch {
		case i == 0:
			names[i] = "embed"
		case i == n-1:
			names[i] = "norm.out"
		default:
			names[i] = fmt.Sprintf("layer%d.out", i-1)
		}
	}
	return names
}

func hiddenText(ref []float64, port []HiddenValue, k, lines int) (text string, agreed int, measured bool) {
	if len(ref) == 0 {
		return "", 0, false
	}
	names := hiddenNames(len(ref))
	if len(port) == 0 {
		var each []string
		for i, r := range ref {
			each = append(each, fmt.Sprintf("%s:%.4g", names[i], r))
		}
		return fmt.Sprintf(gateWrongTokensNoHiddenFmt, strings.Join(each, " "), k, lines), 0, false
	}
	got := map[string]float64{}
	for _, p := range port {
		if i, err := strconv.Atoi(p.Key); err == nil && i >= 0 && i < len(names) {
			got[names[i]] = p.V
		} else {
			got[p.Key] = p.V
		}
	}
	apart := -1
	var each []string
	for i, r := range ref {
		p, ok := got[names[i]]
		ps := "none"
		if ok {
			ps = fmt.Sprintf("%.4g", p)
		}
		each = append(each, fmt.Sprintf("%s:%.4g/%s", names[i], r, ps))
		if apart < 0 && (!ok || math.Abs(p-r) > hiddenApartShare*math.Abs(r) && math.Abs(p-r) > 1e-6) {
			apart = i
		}
	}
	if apart < 0 {
		return fmt.Sprintf(gateWrongTokensHiddenSameFmt, hiddenApartShare*100, strings.Join(each, " "), k), len(ref), true
	}
	ps := "none"
	if p, ok := got[names[apart]]; ok {
		ps = fmt.Sprintf("%.4g", p)
	}
	return fmt.Sprintf(gateWrongTokensHiddenFmt, hiddenApartShare*100, names[apart], ref[apart], ps, strings.Join(each, " "), k), apart, true
}

// modulesText: inside layer (the first whose output is apart), each module's RMS the judge gave at
// the position generated token k is ranked from beside the port's value under the same name, and
// the first the port gives more than hiddenApartShare apart; agreed counts those the port gives
// within it before that one, measured whether the port gives any.
func modulesText(layer string, ref []NamedRMS, port []HiddenValue, k int) (text string, agreed int, measured bool) {
	got := map[string]float64{}
	for _, p := range port {
		got[p.Key] = p.V
	}
	apart, given := -1, 0
	var each []string
	var in []NamedRMS
	for _, r := range ref {
		if strings.HasPrefix(r.Name, layer+".") {
			in = append(in, r)
		}
	}
	if len(in) == 0 {
		return "", 0, false
	}
	for i, r := range in {
		p, ok := got[r.Name]
		ps := "none"
		if ok {
			ps = fmt.Sprintf("%.4g", p)
			given++
		}
		each = append(each, fmt.Sprintf("%s:%.4g/%s", r.Name, r.V, ps))
		if !ok || apart >= 0 {
			continue
		}
		if math.Abs(p-r.V) > hiddenApartShare*math.Abs(r.V) && math.Abs(p-r.V) > 1e-6 {
			apart = i
		} else {
			agreed++
		}
	}
	all := strings.Join(each, " ")
	switch {
	case given == 0:
		return fmt.Sprintf(gateWrongTokensModulesNoneFmt, layer, k, all), 0, false
	case apart < 0:
		return fmt.Sprintf(gateWrongTokensModulesSameFmt, layer, k, all, hiddenApartShare*100, given), agreed, true
	}
	text = fmt.Sprintf(gateWrongTokensModulesFmt, layer, k, all, hiddenApartShare*100, in[apart].Name, in[apart].V, got[in[apart].Name])
	if leaves := modulesLeavesApart(in, got); len(leaves) > 0 && !(len(leaves) == 1 && strings.HasPrefix(leaves[0], in[apart].Name+" ")) {
		text += fmt.Sprintf(gateWrongTokensModulesLeavesFmt, len(leaves), hiddenApartShare*100, strings.Join(leaves, ", "))
	}
	return text, agreed, true
}

// The first module apart may hold others the judge names: 12/22 06:49:45 the first apart in
// layer17 was layer17.linear_attn, 0.01671 against the port's 0.01602, the module holding
// in_proj_qkv, in_proj_z, in_proj_b, in_proj_a, norm and out_proj, of which in_proj_b (1.836 and
// 1.881) and out_proj (0.01671 and 0.01602) were apart and norm (0.01732 and 0.0173) was not;
// and layer17.mlp.shared_expert, 0.04447 against 0.03997, inside a layer17.mlp that agreed. The
// text named layer17.linear_attn alone.

// modulesLeavesApart: the modules of in that hold none of in's others (an input, "<name>.in", is
// not one), each the port gives more than hiddenApartShare apart, "name implementation/port", in
// in's order.
func modulesLeavesApart(in []NamedRMS, got map[string]float64) []string {
	var out []string
	for _, r := range in {
		if strings.HasSuffix(r.Name, ".in") {
			continue
		}
		holds := false
		for _, o := range in {
			if strings.HasPrefix(o.Name, r.Name+".") && !strings.HasSuffix(o.Name, ".in") {
				holds = true
				break
			}
		}
		p, ok := got[r.Name]
		if holds || !ok {
			continue
		}
		if math.Abs(p-r.V) > hiddenApartShare*math.Abs(r.V) && math.Abs(p-r.V) > 1e-6 {
			out = append(out, fmt.Sprintf("%s %.4g/%.4g", r.Name, r.V, p))
		}
	}
	return out
}

func portRank(logits [][2]float64, want int) (rank int, gap float64, top int) {
	if len(logits) == 0 {
		return 0, 0, 0
	}
	s := append([][2]float64(nil), logits...)
	sort.SliceStable(s, func(i, j int) bool { return s[i][1] > s[j][1] })
	for i, l := range s {
		if int(l[0]) == want {
			return i + 1, s[0][1] - l[1], int(s[0][0])
		}
	}
	return len(s) + 1, -1, int(s[0][0])
}

func evalCorrectGate(br EvalBenchRun, modelDir string) (kind, text string) {
	evalTokensAgreed = 0
	evalJudgeRanks = nil
	evalJudgeHidden = nil
	evalJudgeModules = nil
	evalFirstWrongRank = 0
	evalPortRank, evalPortGap = 0, 0
	evalHiddenAgreed, evalHiddenMeasured = 0, false
	evalModulesAgreed, evalModulesMeasured, evalModulesOffered = 0, false, false
	arch := modelArchitecture(modelDir)
	if arch == "" {
		arch = "AutoModelForCausalLM"
	}
	want, class, unavailable := evalTeacherForcedFn(modelDir, arch, br.PromptIDs, br.GeneratedIDs)
	if class == "" {
		class = arch
	}
	if unavailable != "" || len(want) != len(br.GeneratedIDs) {
		if unavailable == "" {
			unavailable = fmt.Sprintf("it ranked %d position(s) for %d generated token(s)", len(want), len(br.GeneratedIDs))
		}
		return GateReferenceImplMissing, fmt.Sprintf(gateReferenceImplMissingFmt, arch, modelDir, unavailable)
	}
	first, diff := -1, 0
	for i := range want {
		if want[i] != br.GeneratedIDs[i] {
			diff++
			if first < 0 {
				first = i
			}
		}
	}
	evalTokensAgreed = first
	if r := evalJudgeRanks; r != nil && first >= 0 {
		evalFirstWrongRank = r.Rank[first]
	}
	if diff == 0 {
		evalTokensAgreed = len(want)
		return "", ""
	}
	text = fmt.Sprintf(gateWrongTokensFmt, class, diff, len(want), first, br.GeneratedIDs[first], want[first])
	for i := range want {
		if want[i] == br.GeneratedIDs[i] {
			continue
		}
		text += fmt.Sprintf(gateWrongTokensAtFmt, i, br.GeneratedIDs[i], want[i])
		if r := evalJudgeRanks; r != nil {
			var five []string
			for _, c := range r.Top[i] {
				five = append(five, fmt.Sprintf("%d %.4g", int(c[0]), c[1]))
			}
			text += fmt.Sprintf(gateWrongTokensRankFmt, br.GeneratedIDs[i], r.Rank[i], r.Prob[i], strings.Join(five, ", "))
		}
	}
	logitsBy, hiddenBy := br.PortLogitsBy, br.PortHiddenBy
	if len(logitsBy) == 0 && len(br.PortLogits) > 0 {
		logitsBy = [][][2]float64{br.PortLogits}
	}
	if len(hiddenBy) == 0 && len(br.PortHidden) > 0 {
		hiddenBy = [][]HiddenValue{br.PortHidden}
	}
	var logits [][2]float64
	if first < len(logitsBy) {
		logits = logitsBy[first]
	}
	rank, gap, top := portRank(logits, want[first])
	evalPortRank, evalPortGap = rank, gap
	switch {
	case rank == 0:
		text += fmt.Sprintf(gateWrongTokensNoPortFmt, want[first], first, len(logitsBy))
	case gap < 0:
		text += fmt.Sprintf(gateWrongTokensPortAbsentFmt, want[first], len(logits), top, first)
	default:
		text += fmt.Sprintf(gateWrongTokensPortFmt, want[first], rank, len(logits), gap, top, first)
	}
	var ref []float64
	if first < len(evalJudgeHidden) {
		ref = evalJudgeHidden[first]
	}
	var hidden []HiddenValue
	if first < len(hiddenBy) {
		hidden = hiddenBy[first]
	}
	var h string
	h, evalHiddenAgreed, evalHiddenMeasured = hiddenText(ref, hidden, first, len(hiddenBy))
	text += h
	if names := hiddenNames(len(ref)); evalHiddenMeasured && evalHiddenAgreed < len(names) && first < len(evalJudgeModules) {
		if layer, ok := strings.CutSuffix(names[evalHiddenAgreed], ".out"); ok && strings.HasPrefix(layer, "layer") {
			var m string
			m, evalModulesAgreed, evalModulesMeasured = modulesText(layer, evalJudgeModules[first], hidden, first)
			evalModulesOffered = m != ""
			text += m
		}
	}
	return "integration_wrong_tokens", text
}
