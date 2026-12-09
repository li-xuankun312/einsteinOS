package kernel

import (
	"strconv"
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
}

var (
	e2eMeasureMu sync.Mutex
	e2eMeasureBy = map[string]e2eMeasure{}
)

// noteE2EMeasure keeps what br measured for unitID. judged: evalCorrectGate ran on br just before,
// and the judge's values it left (evalTokensAgreed, evalJudgeModules, evalJudgeHidden) are br's;
// otherwise only the kernels are kept.
func noteE2EMeasure(unitID string, br EvalBenchRun, judged bool, at time.Time) {
	m := e2eMeasure{At: at, Kernels: map[string]bool{}, Generated: len(br.GeneratedIDs), Modules: map[string]e2eModule{}, Pos: -1}
	for _, k := range br.Kernels {
		m.Kernels[symbolBase(k)] = true
	}
	if !judged {
		e2eMeasureMu.Lock()
		e2eMeasureBy[unitID] = m
		e2eMeasureMu.Unlock()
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
		if names := hiddenNames(len(h)); len(h) > 1 {
			put(names[0], h[0])
			put(names[len(h)-1], h[len(h)-1])
		}
	}
	if m.Pos >= 0 && m.Pos < len(evalJudgeModules) {
		for _, r := range evalJudgeModules[m.Pos] {
			put(r.Name, r.V)
		}
	}
	e2eMeasureMu.Lock()
	e2eMeasureBy[unitID] = m
	e2eMeasureMu.Unlock()
}

func e2eMeasureOf(unitID string) (e2eMeasure, bool) {
	e2eMeasureMu.Lock()
	defer e2eMeasureMu.Unlock()
	m, ok := e2eMeasureBy[unitID]
	return m, ok
}
