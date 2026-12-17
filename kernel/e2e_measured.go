package kernel

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// What the last end-to-end run of an integration unit measured, kept for the rows of its port map
// that name a kernel of the port's own (port_gate.go): the kernels its processes launched (the
// launch probe), whether its tokens are what the model's implementation generates, and, at the
// position the first token apart is ranked from, each module of the implementation's decoder
// layers beside the port's value under the same name (eval_correct.go). 12/08 18:56 to 21:40 the
// rows missing:…self_attn.k_proj.weight → src/driver/q35_attn.cu q35_kv_append_bf16_kernel and six
// like them counted only by k_proj written in the arguments of the kernel's launch, a kernel that
// reads the K already computed and no k_proj weight; the integration's conversation put
// portmap_groups into q35_attn.hpp and looked for static const char k_proj[] to have the name
// written there, while the runner launched the kernel at each of five end-to-end runs.

// e2eModule: one module's RMS, the implementation's and the port's (Given: the port printed it).
type e2eModule struct {
	Ref, Port float64
	Given     bool
}

type e2eMeasure struct {
	At          time.Time
	Kernels     map[string]bool // the kernels the run's processes launched, by name
	TokensAgree bool
	Generated   int
	Pos         int                  // the position the first generated token apart is ranked from
	Modules     map[string]e2eModule // layerN.<module> and layerN.<module>.in, and embed, norm.out
	Order       []string             // the modules in the order the implementation runs them
	// the last run after this one whose tokens were not judged, and the first gate it failed
	UnjudgedAt  time.Time
	UnjudgedWhy string
	// Rate: the tok/s the kernel measured for the run's generated tokens (e2eMeasuredLabel), 0
	// when it measured none. 12/09 15:57:48 and 12/10 01:56:26 the runs' tokens agreed at 5.28 and
	// 1.88 tok/s, and what was kept of either held no rate to tell them apart by
	Rate float64 `json:",omitempty"`
	// RateLife: the seconds Rate was measured over its runner's life (EvalBenchRun.RateLife)
	RateLife float64 `json:",omitempty"`
	// NoRunner: no process of the run was its runner — none launched a kernel of every unit the
	// model's forward uses (e2eRunner) — so no kernel it launched counts; LaunchedBy: each kernel
	// its processes launched, with the executable that launched it. 12/16 22:08:50
	// build/generate_model launched k_attn, k_gemv and twelve more and kernels of 6 of 23 units,
	// and the rows naming them were refused as the run having "launched 0 distinct kernel(s)",
	// beside integration_e2e_not_port listing the 14 it launched
	NoRunner   bool              `json:",omitempty"`
	LaunchedBy map[string]string `json:",omitempty"`
}

var (
	e2eMeasureMu sync.Mutex
	e2eMeasureBy = map[string]e2eMeasure{}
)

// noteE2EMeasure keeps what br measured for unitID. judged: evalCorrectGate ran on br just before,
// and the judge's values it left (evalTokensAgreed, evalJudgeModules, evalJudgeHidden) are br's;
// otherwise only the kernels are kept.
func noteE2EMeasure(unitID string, br EvalBenchRun, judged bool, at time.Time) {
	m := e2eMeasure{At: at, Kernels: map[string]bool{}, Generated: len(br.GeneratedIDs), Modules: map[string]e2eModule{}, Pos: -1, Rate: e2eRateOf(br), RateLife: br.RateLife}
	// the kernels the runner launched, whose tokens are judged — not another process of the
	// run's: 12/11 the integration unit's e2e.sh ran build/pfexp_smoke, build/e2e_all_check and
	// three more after generate_cli, each "|| true", "so the kernel tracker counts", launching
	// ported kernels on zero-filled 4x4 inputs, and its review answered FAIL at 10:15:18 for the
	// kernel gates being met by them
	kernels := br.Kernels
	if br.TokensBy != nil {
		kernels = br.RunnerKernels
		if len(br.RunnerKernels) == 0 && len(br.Kernels) > 0 {
			m.NoRunner, m.LaunchedBy = true, map[string]string{}
			for _, l := range br.Loaders {
				for _, k := range l.PortKernels {
					if b := symbolBase(k); m.LaunchedBy[b] == "" {
						m.LaunchedBy[b] = e2eExeName(l.Exe)
					}
				}
			}
			for _, k := range br.Kernels {
				if b := symbolBase(k); m.LaunchedBy[b] == "" {
					m.LaunchedBy[b] = "a process of the run"
				}
			}
		}
	}
	for _, k := range kernels {
		m.Kernels[symbolBase(k)] = true
	}
	if !judged {
		// a run whose tokens were not judged does not replace one whose were: 12/09 04:25:35 e2e.sh
		// ran a second program beside the runner, no rate was measured and its tokens not judged, and
		// the kernels alone it kept put away the modules the judge measured at 03:49:25 — every row
		// was refused as the judge having measured none, and the text said no run had been measured
		// a judged run whose tokens agreed keeps no module (none is apart), and stays as well:
		// 12/09 15:25:16 the tokens agreed, and the next run not judged would have put it away
		if prev, ok := e2eMeasureOf(unitID); ok && (len(prev.Order) > 0 || prev.TokensAgree) {
			return
		}
		keepE2EMeasure(unitID, m)
		return
	}
	m.TokensAgree = len(br.GeneratedIDs) > 0 && evalTokensAgreed == len(br.GeneratedIDs)
	m.Pos = evalTokensAgreed
	hiddenBy := br.PortHiddenBy
	if len(hiddenBy) == 0 && len(br.PortHidden) > 0 {
		hiddenBy = [][]HiddenValue{br.PortHidden}
	}
	got := map[string]float64{}
	if m.Pos >= 0 && m.Pos < len(hiddenBy) {
		var names []string
		if m.Pos < len(evalJudgeHidden) {
			names = hiddenNames(len(evalJudgeHidden[m.Pos]))
		}
		for _, p := range hiddenBy[m.Pos] {
			if i, err := strconv.Atoi(p.Key); err == nil && i >= 0 && i < len(names) {
				got[names[i]] = p.V
			} else {
				got[p.Key] = p.V
			}
		}
	}
	put := func(name string, ref float64) {
		p, ok := got[name]
		if _, had := m.Modules[name]; !had {
			m.Order = append(m.Order, name)
		}
		m.Modules[name] = e2eModule{Ref: ref, Port: p, Given: ok}
	}
	if m.Pos >= 0 && m.Pos < len(evalJudgeHidden) {
		h := evalJudgeHidden[m.Pos]
		// every hidden state: embed, each layer's output (layerN.out, the module holding all the
		// layer's others) and norm.out
		names := hiddenNames(len(h))
		for i := range h {
			if i < len(names) {
				put(names[i], h[i])
			}
		}
	}
	if m.Pos >= 0 && m.Pos < len(evalJudgeModules) {
		for _, r := range evalJudgeModules[m.Pos] {
			put(r.Name, r.V)
		}
	}
	keepE2EMeasure(unitID, m)
}

// noteEvalE2E keeps what the integration's evaluation measured of its end-to-end run, as the preview's
// run is kept (e2e_preview.go): its tokens judged when the evaluation's last gate, the judge's, ran
// on them — every gate passed (kind ""), or they are not the implementation's. The preview runs only
// while a gate of the unit fails: 12/10 02:52:06, 03:40:51 and 03:59:20, every gate passed, the
// evaluation's runs generated the implementation's 8 tokens at 1.88 tok/s, and what the unit kept
// was still the run of 01:44:40.
func noteEvalE2E(unitID string, br EvalBenchRun, kind string, at time.Time) {
	noteE2EMeasure(unitID, br, kind == "" || kind == "integration_wrong_tokens", at)
}

// e2eRateOf: the rate the kernel measured for br's generated tokens, 0 when it measured none.
func e2eRateOf(br EvalBenchRun) float64 {
	for _, m := range br.Metrics {
		if m.Label == e2eMeasuredLabel {
			return m.Value
		}
	}
	return 0
}

// e2eMeasureDir: where what a unit's last end-to-end run measured is kept across a restart — the
// crash directory when one is set, else ~/.einsteinos/e2e_measured. A run is measured at most once
// in e2ePreviewEvery and only while kernel_unported, kernel_copied or weak_definition alone fail:
// kept in memory alone, every row of the port's own kernels would be refused after a restart until
// such a run came again.
var e2eMeasureDir = func() string {
	if d := crashDir(); d != "" {
		return filepath.Join(d, "e2e_measured")
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(h, ".einsteinos", "e2e_measured")
}

func keepE2EMeasure(unitID string, m e2eMeasure) {
	e2eMeasureMu.Lock()
	e2eMeasureBy[unitID] = m
	e2eMeasureMu.Unlock()
	d := e2eMeasureDir()
	if d == "" || os.MkdirAll(d, 0o755) != nil {
		return
	}
	if b, err := json.Marshal(m); err == nil {
		_ = os.WriteFile(filepath.Join(d, unitID+".json"), b, 0o644)
	}
}

// e2eMeasureOf: what the unit's last end-to-end run measured, read back from e2eMeasureDir after a
// restart.
func e2eMeasureOf(unitID string) (e2eMeasure, bool) {
	e2eMeasureMu.Lock()
	defer e2eMeasureMu.Unlock()
	if m, ok := e2eMeasureBy[unitID]; ok {
		return m, true
	}
	d := e2eMeasureDir()
	if d == "" {
		return e2eMeasure{}, false
	}
	b, err := os.ReadFile(filepath.Join(d, unitID+".json"))
	if err != nil {
		return e2eMeasure{}, false
	}
	var m e2eMeasure
	if json.Unmarshal(b, &m) != nil || m.Kernels == nil {
		return e2eMeasure{}, false
	}
	e2eMeasureBy[unitID] = m
	return m, true
}

// moduleApart: the port's value more than hiddenApartShare from the implementation's, as the
// judge's own comparison reads it (hiddenText, modulesText).
func moduleApart(v e2eModule) bool {
	return !v.Given || math.Abs(v.Port-v.Ref) > hiddenApartShare*math.Abs(v.Ref) && math.Abs(v.Port-v.Ref) > 1e-6
}

// groupModule: the module of the implementation a tensor group of the model's text path belongs to,
// as the judge names its modules without the layer — model.language_model.layers.{i}.self_attn.k_proj.weight
// is self_attn.k_proj.weight, embed_tokens is embed, the last norm norm.out — "" for any other.
func groupModule(group string) string {
	if i := strings.Index(group, "layers.{i}."); i >= 0 {
		return group[i+len("layers.{i}."):]
	}
	if strings.Contains(group, "embed_tokens") {
		return "embed"
	}
	if strings.HasSuffix(group, "norm.weight") && !strings.Contains(group, "layers") {
		return "norm.out"
	}
	return ""
}

const (
	// %[1]s the kernel, %[2]s when the run was measured, %[3]d the kernels it launched
	e2eRowNotRunFmt      = " (no end-to-end run of the unit has been measured since the kernel started, so nothing measured whether its runner launches %[1]s)"
	e2eRowNotLaunchedFmt = " (the end-to-end run measured at %[2]s launched %[3]d distinct kernel(s), %[1]s not among them)"
	// %[1]s the kernel, %[2]s the run's time, %[3]s what launched the kernel in it
	e2eRowNoRunnerLaunchedFmt = " (in the end-to-end run measured at %[2]s %[3]s launched %[1]s, but the run had no runner — no process of it launched a kernel of every unit the model's forward uses, as its direction line says — so no kernel it launched counts)"
	e2eRowNoRunnerFmt         = " (the end-to-end run measured at %[2]s had no runner — no process of it launched a kernel of every unit the model's forward uses — and no process of it launched %[1]s)"
	// %[1]s the module, %[2]s the modules the judge measured
	e2eRowNoModuleFmt = " (the judge measured no module %[1]s of the implementation; it measured %[2]s)"
	// %[1]s the module's name, %[2]s the run's time
	e2eRowNotGivenFmt = " (the run measured at %[2]s printed no \"hidden:\" line named %[1]s, the judge's value for which is what this row is judged by)"
	// %[1]s the module, %[2]g the share, %[3].4g the implementation, %[4].4g the port, %[5]s the run's time
	e2eRowApartFmt = " (at the run measured at %[5]s %[1]s is more than %[2]g%% apart: the implementation %.4[3]g, the port %.4[4]g)"
	// %[1]s the module, %[2]s the first input apart, %[3].4g its implementation value, %[4].4g the port's
	e2eRowInputApartFmt = " (every %[1]s the judge measured takes an input already apart, first %[2]s, the implementation %.4[3]g, the port %.4[4]g — the module is judged once what goes into it agrees)"
)

// e2eRowVerdict: whether a row naming kernel, of the port's own, for module (the judge's name
// without the layer, or a tensor group's: groupModule) counts by the unit's last measured
// end-to-end run — the run's processes launched the kernel, and either the run's tokens are what
// the model's implementation generates, or the module, in every layer whose input agreed, gives
// what the implementation's gives — and, when it does not, why, measured.
func e2eRowVerdict(unitID, module, kernel string) (bool, string) {
	ok, why := e2eRowVerdictOf(unitID, module, kernel)
	if !ok {
		if m, had := e2eMeasureOf(unitID); had && strings.HasSuffix(why, ")") {
			if st := e2eRowStale(m); st != "" {
				why = strings.TrimSuffix(why, ")") + st + ")"
			}
		}
	}
	return ok, why
}

func e2eRowVerdictOf(unitID, module, kernel string) (bool, string) {
	m, ok := e2eMeasureOf(unitID)
	if !ok {
		return false, fmt.Sprintf(e2eRowNotRunFmt, kernel)
	}
	at := m.At.Format("15:04:05")
	if m.NoRunner {
		if by := m.LaunchedBy[symbolBase(kernel)]; by != "" {
			return false, fmt.Sprintf(e2eRowNoRunnerLaunchedFmt, kernel, at, by)
		}
		return false, fmt.Sprintf(e2eRowNoRunnerFmt, kernel, at)
	}
	if !m.Kernels[symbolBase(kernel)] {
		return false, fmt.Sprintf(e2eRowNotLaunchedFmt, kernel, at, len(m.Kernels))
	}
	if m.TokensAgree {
		return true, ""
	}
	if module == "embed" || module == "norm.out" {
		v, ok := m.Modules[module]
		switch {
		case !ok:
			return false, fmt.Sprintf(e2eRowNoModuleFmt, module, e2eModuleNames(m))
		case !v.Given:
			return false, fmt.Sprintf(e2eRowNotGivenFmt, module, at)
		case moduleApart(v):
			return false, fmt.Sprintf(e2eRowApartFmt, module, hiddenApartShare*100, v.Ref, v.Port, at)
		}
		return true, ""
	}
	// per layer, the longest module the judge measured that holds module and the port printed a
	// "hidden:" line for — else the longest the judge measured, which the port is then said not to
	// have printed. 12/09 03:49:25 the port printed layer0.mlp and not layer0.mlp.experts, and
	// eleven rows of the experts' groups were refused for the line it had not printed, while the
	// module holding them was measured
	best, given := map[string]string{}, map[string]string{}
	for _, name := range m.Order {
		layer, rest, ok := strings.Cut(name, ".")
		if !ok || !strings.HasPrefix(layer, "layer") || strings.HasSuffix(rest, ".in") || rest == "in" {
			continue
		}
		// layerN.out, the layer's output, holds every module of the layer, the least specific:
		// 12/09 06:31:04 the port printed no module of any attention layer and every layer's output
		// up to layer33 within 0.5% of the implementation's, and the rows of k_proj and v_proj were
		// refused for the layer3.self_attn.k_proj it had not printed
		spec := func(r string) int {
			if r == "out" {
				return 0
			}
			return len(r) + 1
		}
		if module == rest || strings.HasPrefix(module, rest+".") || rest == "out" {
			if b, had := best[layer]; !had || spec(rest) > spec(strings.TrimPrefix(b, layer+".")) {
				best[layer] = name
			}
			if g, had := given[layer]; m.Modules[name].Given && (!had || spec(rest) > spec(strings.TrimPrefix(g, layer+"."))) {
				given[layer] = name
			}
		}
	}
	// a layer's output stands for a module only in the layers where the judge measured that module:
	// the gated DeltaNet layers hold no self_attn
	for layer, name := range best {
		if strings.TrimPrefix(name, layer+".") == "out" {
			delete(best, layer)
		}
	}
	for layer, name := range given {
		if _, ok := best[layer]; ok {
			best[layer] = name
		}
	}
	if len(best) == 0 {
		return false, fmt.Sprintf(e2eRowNoModuleFmt, module, e2eModuleNames(m))
	}
	var judged []string
	for _, name := range m.Order {
		layer, _, _ := strings.Cut(name, ".")
		if best[layer] == name {
			judged = append(judged, name)
		}
	}
	// a layer whose module the port printed no "hidden:" line for is not measured, not apart:
	// 12/09 02:57:43 the port gave layer0's modules alone and every layer's output up to layer33
	// within 0.5% of the implementation's
	firstIn, firstNotGiven := "", ""
	agreed := 0
	// the hidden state before each layer's output: its input
	prevOut := map[string]string{}
	last := ""
	for _, name := range m.Order {
		if layer, rest, ok := strings.Cut(name, "."); ok && rest == "out" && strings.HasPrefix(layer, "layer") {
			prevOut[name] = last
			last = name
		} else if name == "embed" {
			last = name
		}
	}
	for _, name := range judged {
		top, _, _ := strings.Cut(strings.TrimPrefix(name, strings.SplitN(name, ".", 2)[0]+"."), ".")
		in := strings.SplitN(name, ".", 2)[0] + "." + top + ".in"
		if top == "out" {
			in = prevOut[name]
		}
		if v, ok := m.Modules[in]; ok && v.Given && moduleApart(v) {
			if firstIn == "" {
				firstIn = in
			}
			continue
		}
		// the layer's own input, the hidden state before its output, apart: every module of the
		// layer takes it. 12/09 07:42:53 layer38.out was 15% apart and the rows of k_proj and v_proj
		// were refused for layer39.self_attn.k_proj and v_proj, which the port printed without their
		// input
		// layerN's input is layer(N-1).out, embed for layer0 — the last layer has no .out of its
		// own, its output being read after the final norm (norm.out)
		layerIn := "embed"
		if n, err := strconv.Atoi(strings.TrimPrefix(strings.SplitN(name, ".", 2)[0], "layer")); err == nil && n > 0 {
			layerIn = fmt.Sprintf("layer%d.out", n-1)
		}
		if v, ok := m.Modules[layerIn]; ok && v.Given && moduleApart(v) {
			if firstIn == "" {
				firstIn = layerIn
			}
			continue
		}
		v := m.Modules[name]
		if !v.Given {
			if firstNotGiven == "" {
				firstNotGiven = name
			}
			continue
		}
		if moduleApart(v) {
			return false, fmt.Sprintf(e2eRowApartFmt, name, hiddenApartShare*100, v.Ref, v.Port, at)
		}
		agreed++
	}
	if agreed == 0 && firstNotGiven != "" {
		return false, fmt.Sprintf(e2eRowNotGivenFmt, firstNotGiven, at)
	}
	if agreed == 0 {
		v := m.Modules[firstIn]
		return false, fmt.Sprintf(e2eRowInputApartFmt, module, firstIn, v.Ref, v.Port)
	}
	return true, ""
}

// e2eModuleNames: the modules the judge measured, the layer taken off, each once.
func e2eModuleNames(m e2eMeasure) string {
	seen := map[string]bool{}
	for _, name := range m.Order {
		if layer, rest, ok := strings.Cut(name, "."); ok && strings.HasPrefix(layer, "layer") {
			if !strings.HasSuffix(rest, ".in") && rest != "out" {
				seen[rest] = true
			}
			continue
		}
		seen[name] = true
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	if len(out) == 0 {
		return "none"
	}
	return strings.Join(out, ", ")
}

// regateAfterE2E: once the end-to-end run was measured, a verification held on kernel_unported is
// judged again on its gates, the rows of the port's own kernels now counted by that run. 12/09
// 01:52:15 the run of e2e.sh was measured and judged, and the gates' text sent back in the same
// verification, written before it, refused twelve rows as no end-to-end run of the unit having
// been measured.
func regateAfterE2E(res *VerifyResult, regate func() ([]string, []string)) {
	if !hasString(res.Gates, "kernel_unported") {
		return
	}
	kinds, texts := regate()
	res.Gates = kinds
	if len(kinds) == 0 {
		res.Gate, res.GateText = "", ""
		return
	}
	res.Gate, res.GateText = kinds[0], strings.Join(texts, "\n")
}

// e2eUnjudgedWhy: the gate a run whose tokens were not judged failed, read from the preview's text
// ("the evaluation would fail <gate>:", or the tokens' gate before the judge).
func e2eUnjudgedWhy(text string) string {
	for _, marker := range []string{"the evaluation would fail ", "the generated tokens, as the evaluation will judge them — "} {
		if i := strings.Index(text, marker); i >= 0 {
			rest := text[i+len(marker):]
			if j := strings.IndexAny(rest, ": \n"); j > 0 {
				return rest[:j]
			}
		}
	}
	return "no rate measured"
}

// noteE2EUnjudged: a run whose tokens were not judged came after the unit's last judged one.
func noteE2EUnjudged(unitID, why string, at time.Time) {
	m, ok := e2eMeasureOf(unitID)
	if !ok || len(m.Order) == 0 {
		return
	}
	m.UnjudgedAt, m.UnjudgedWhy = at, why
	keepE2EMeasure(unitID, m)
}

// %[1]s the time of the last run not judged, %[2]s the gate it failed
const e2eRowStaleFmt = "; every end-to-end run since it, the last at %[1]s, failed %[2]s and was not judged, so this measure stands until one is"

// e2eRowStale: the words a refused row is given when the run it is judged by is older than a run
// whose tokens were not judged. 12/09 10:54 to 12:47 seven verifications refused the experts' rows
// at the run measured at 07:42:53, while each end-to-end run of 11:06, 11:46 and 12:29 failed
// integration_e2e_loader_not_port and was not judged — nothing said the measure was that old or why.
func e2eRowStale(m e2eMeasure) string {
	if m.UnjudgedAt.IsZero() || !m.UnjudgedAt.After(m.At) {
		return ""
	}
	return fmt.Sprintf(e2eRowStaleFmt, m.UnjudgedAt.Format("15:04:05"), m.UnjudgedWhy)
}

// e2eOwnByTokens: whether the unit's last judged end-to-end run launched kernel and generated the
// tokens the model's implementation generates — a kernel of the port's own then counts as measured
// by the whole model, whatever row of the port map names it. 12/09 15:25:16 generate_cli's 8 tokens
// were the implementation's at 5.32 tok/s, and kernel_unported held q35_attn.cu's three kernels and
// bf16_moe_gu_kernel, launched by that run, for rows naming reference kernels of other signatures.
func e2eOwnByTokens(unitID, kernel string) bool {
	m, ok := e2eMeasureOf(unitID)
	return ok && m.TokensAgree && m.Kernels[symbolBase(kernel)]
}

// e2eExeName: an executable of the run as its text names it — under a verification's
// workspace, the path in the workspace (build/generate_model), else the file's name.
func e2eExeName(exe string) string {
	if i := strings.Index(exe, "/einsteinos_verify_"); i >= 0 {
		if j := strings.Index(exe[i+1:], "/"); j >= 0 {
			return exe[i+1+j+1:]
		}
	}
	return filepath.Base(exe)
}
