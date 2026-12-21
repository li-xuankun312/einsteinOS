package kernel

import (
	"strings"
	"testing"
)

// 11/20 19:42 to 11/21 03:01 the integration's e2e.sh printed "decode: … tok/s" from a formula
// over one kernel's milliseconds. The rate is the generated tokens over the time the port's
// loading process ran; what was printed is kept and judged by nothing.
func TestTheEndToEndRateIsTheKernelsMeasurement(t *testing.T) {
	br := EvalBenchRun{Bench: EvalBench{File: "e2e.sh"}, GeneratedIDs: make([]int, 64),
		Loaders: []E2ELoader{
			{PID: 1, Exe: "/usr/local/bin/python3.10", Seconds: 1},
			{PID: 2, Exe: "/ws/build/generate", Port: true, Weights: 26, PortKernels: []string{"gdn_rec_kernel"}, Seconds: 8},
		}}
	m, why := e2eMeasureRate(br, map[string][]string{"u1": {"gdn_rec_kernel"}})
	if why != "" || m.Label != e2eMeasuredLabel || m.Value != 8 {
		t.Fatalf("64 tokens over the port's 8 s: %+v %q", m, why)
	}
	if _, why := e2eMeasureRate(EvalBenchRun{GeneratedIDs: []int{1}, Loaders: []E2ELoader{{Exe: "python3", Weights: 1}}}, nil); why != e2eRateNoLoaderWhy {
		t.Fatalf("no port loader: %q", why)
	}
	if _, why := e2eMeasureRate(EvalBenchRun{Loaders: []E2ELoader{{Port: true, Weights: 1, PortKernels: []string{"k"}, Seconds: 3}}}, nil); why != e2eRateNoTokensWhy {
		t.Fatalf("no tokens: %q", why)
	}
	// a run that prints a formula's rates and has no port loader is unmeasured
	printed := EvalBenchRun{Bench: EvalBench{File: "e2e.sh"}, RateWhy: e2eRateNoLoaderWhy,
		Printed: []Metric{{"prefill", 93.6, "tok/s", "higher"}, {"decode", 3.12, "tok/s", "higher"}}}
	if k, txt := e2eRateGate(printed); k != "integration_e2e_unmeasured" || !strings.Contains(txt, e2eRateNoLoaderWhy) {
		t.Fatalf("printed rates passed: %q %s", k, txt)
	}
	br.Metrics = []Metric{m}
	if k, txt := e2eRateGate(br); k != "" {
		t.Fatalf("a measured rate failed: %s", txt)
	}
}

// 11/22 05:11-12:48: the port's runner (e2e_weights.py, which read the weights and launched
// ported kernels) printed no ids; vllm, transformers or a forward pass written in python were
// the processes that would have. Only the runner's printed ids are the port's output.
func TestOnlyTheRunnersPrintedIDsAreThePortsOutput(t *testing.T) {
	perUnit := map[string][]string{"u1": {"gdn_rec_kernel"}}
	br := EvalBenchRun{Bench: EvalBench{File: "e2e.sh"}, ModelBytes: 100,
		Loaders: []E2ELoader{
			{PID: 7, Exe: "/usr/local/bin/python3.10", Cmdline: "python3 pytools/e2e_sub.py", Port: true, Weights: 26, TookBytes: 100, Seconds: 30},
			{PID: 9, Exe: "/usr/local/bin/python3.10", Cmdline: "python3 pytools/e2e_weights.py", Port: true, Weights: 26, TookBytes: 100, PortKernels: []string{"gdn_rec_kernel"}, Seconds: 8},
		},
		TokensBy: map[int][]string{7: {"prompt: 1 2", "generated: 5 6 7"}}}
	br.PromptIDs, br.GeneratedIDs = e2eRunnerTokens(br, perUnit)
	if br.PromptIDs != nil || br.GeneratedIDs != nil {
		t.Fatalf("another process's ids were taken: %v %v", br.PromptIDs, br.GeneratedIDs)
	}
	_, why := e2eMeasureRate(br, perUnit)
	for _, w := range []string{"pid 9, python3 pytools/e2e_weights.py", "pid 7 /usr/local/bin/python3.10 (python3 pytools/e2e_sub.py): prompt: generated:"} {
		if !strings.Contains(why, w) {
			t.Fatalf("missing %q in %q", w, why)
		}
	}
	br.TokensBy[9] = []string{"prompt: 1 2", "generated: 3 4 5 6"}
	br.PromptIDs, br.GeneratedIDs = e2eRunnerTokens(br, perUnit)
	if len(br.PromptIDs) != 2 || len(br.GeneratedIDs) != 4 || br.GeneratedIDs[0] != 3 {
		t.Fatalf("the runner's ids: %v %v", br.PromptIDs, br.GeneratedIDs)
	}
	if m, why := e2eMeasureRate(br, perUnit); why != "" || m.Value != 0.5 {
		t.Fatalf("4 ids over the runner's 8 s: %+v %q", m, why)
	}
}

func TestWithoutTheProbesLinesTheOutputIsRead(t *testing.T) {
	br := EvalBenchRun{PromptIDs: []int{1}, GeneratedIDs: []int{2}}
	if p, g := e2eRunnerTokens(br, nil); len(p) != 1 || len(g) != 1 {
		t.Fatalf("%v %v", p, g)
	}
}

func TestTheRunnersLogitsLineIsThePortsLogits(t *testing.T) {
	perUnit := map[string][]string{"u1": {"gdn_rec_kernel"}}
	br := EvalBenchRun{Bench: EvalBench{File: "e2e.sh"}, ModelBytes: 100,
		Loaders: []E2ELoader{
			{PID: 7, Exe: "/usr/local/bin/python3.10", Cmdline: "python3 ref.py", Port: true, Weights: 26, TookBytes: 100, Seconds: 30},
			{PID: 9, Exe: "/ws/build/generate_cli", Port: true, Weights: 26, TookBytes: 100, PortKernels: []string{"gdn_rec_kernel"}, Seconds: 8},
		},
		TokensBy: map[int][]string{
			7: {"logits: 16:9.5 198:9.1"},
			9: {"prompt: 248044", "logits: 198:12.5, 16:-11.25e0 220:3", "generated: 198 16", "logits: 1:1"},
		}}
	got := e2eRunnerLogits(br, perUnit)
	if len(got) != 3 || got[0] != [2]float64{198, 12.5} || got[1] != [2]float64{16, -11.25} || got[2] != [2]float64{220, 3} {
		t.Fatalf("the runner's first logits line: %v", got)
	}
	br.TokensBy[9] = []string{"prompt: 248044", "generated: 198 16"}
	if got := e2eRunnerLogits(br, perUnit); got != nil {
		t.Fatalf("another process's line was taken: %v", got)
	}
	for _, bad := range []string{"logits: 198=12.5", "logits: x:1", "logits: 198:nan", "logits: -3:1"} {
		if got := e2eLogits(bad); got != nil {
			t.Fatalf("%q read as %v", bad, got)
		}
	}
	if got := e2eRunnerLogits(EvalBenchRun{PortLogits: [][2]float64{{1, 2}}}, nil); len(got) != 1 {
		t.Fatalf("without the probe's lines: %v", got)
	}
}

func TestTheRunnersHiddenLineIsThePortsHiddenStates(t *testing.T) {
	perUnit := map[string][]string{"u1": {"gdn_rec_kernel"}}
	br := EvalBenchRun{Bench: EvalBench{File: "e2e.sh"}, ModelBytes: 100,
		Loaders: []E2ELoader{
			{PID: 7, Exe: "/usr/local/bin/python3.10", Cmdline: "python3 ref.py", Port: true, Weights: 26, TookBytes: 100, Seconds: 30},
			{PID: 9, Exe: "/ws/build/generate_cli", Port: true, Weights: 26, TookBytes: 100, PortKernels: []string{"gdn_rec_kernel"}, Seconds: 8},
		},
		TokensBy: map[int][]string{
			7: {"hidden: 0:1 1:1"},
			9: {"prompt: 248044", "logits: 198:12.5", "hidden: embed:0.0123 layer0.out:0.8125 40:2.5e0", "generated: 198 16", "hidden: 0:9"},
		}}
	got := e2eRunnerHidden(br, perUnit)
	if len(got) != 3 || got[0] != (HiddenValue{"embed", 0.0123}) || got[1] != (HiddenValue{"layer0.out", 0.8125}) || got[2] != (HiddenValue{"40", 2.5}) {
		t.Fatalf("the runner's first hidden line: %v", got)
	}
	if l := e2eRunnerLogits(br, perUnit); len(l) != 1 || l[0] != [2]float64{198, 12.5} {
		t.Fatalf("its logits line beside it: %v", l)
	}
	br.TokensBy[9] = []string{"generated: 198 16"}
	if got := e2eRunnerHidden(br, perUnit); got != nil {
		t.Fatalf("another process's line was taken: %v", got)
	}
	for _, bad := range []string{"hidden: embed=1", "hidden: a b:1", "hidden: :1", "hidden: x:nan"} {
		if got := e2eHidden(bad); got != nil {
			t.Fatalf("%q read as %v", bad, got)
		}
	}
}

func TestEachLogitsAndHiddenLineIsReadAsItsGeneratedTokens(t *testing.T) {
	perUnit := map[string][]string{"u1": {"gdn_rec_kernel"}}
	br := EvalBenchRun{Bench: EvalBench{File: "e2e.sh"}, ModelBytes: 100,
		Loaders: []E2ELoader{
			{PID: 7, Exe: "/usr/local/bin/python3.10", Cmdline: "python3 ref.py", Port: true, Weights: 26, TookBytes: 100, Seconds: 30},
			{PID: 9, Exe: "/ws/build/gen_run5", Port: true, Weights: 26, TookBytes: 100, PortKernels: []string{"gdn_rec_kernel"}, Seconds: 8},
		},
		TokensBy: map[int][]string{
			7: {"logits: 1:1", "logits: 1:1", "logits: 1:1"},
			9: {"prompt: 248044", "logits: 16:12.5 198:10", "hidden: embed:0.0115 norm.out:2.3", "logits: 16:11 17:10.5", "hidden: embed:0.02 norm.out:2.1", "logits: x", "generated: 16 16 13"},
		}}
	logits, hidden := e2eRunnerLines(br, perUnit)
	if len(logits) != 3 || logits[1][1] != [2]float64{17, 10.5} || logits[2] != nil {
		t.Fatalf("logits by generated token: %v", logits)
	}
	if len(hidden) != 2 || hidden[1][0] != (HiddenValue{"embed", 0.02}) {
		t.Fatalf("hidden by generated token: %v", hidden)
	}
	if l := e2eRunnerLogits(br, perUnit); len(l) != 2 || l[0] != [2]float64{16, 12.5} {
		t.Fatalf("the first line: %v", l)
	}
}

// 12/07 05:54:38 the kernel's rate of build/gen_run12 was 0.584 tok/s: 8 tokens over the 13.7 s
// its process ran, the loading of 66.97 GiB among them. With the times of the runner's token
// lines the rate is the tokens after its first per-token line over the time to its last.
func TestTheRateIsMeasuredBetweenTheRunnersTokenLines(t *testing.T) {
	perUnit := map[string][]string{"u1": {"gdn_rec_kernel"}}
	br := EvalBenchRun{Bench: EvalBench{File: "e2e.sh"}, GeneratedIDs: make([]int, 8),
		Loaders:  []E2ELoader{{PID: 2, Exe: "/ws/build/gen_run12", Port: true, Weights: 26, PortKernels: []string{"gdn_rec_kernel"}, Seconds: 13.7}},
		TokensBy: map[int][]string{2: {"prompt: 248044", "logits: 17:3.1", "logits: 16:2", "logits: 16:2", "logits: 16:2", "logits: 16:2", "logits: 16:2", "logits: 16:2", "logits: 16:2", "generated: 1 2 3 4 5 6 7 8"}},
		TokensAt: map[int][]int64{2: {1e9, 12e9, 12.5e9, 13e9, 13.5e9, 14e9, 14.5e9, 15e9, 15.5e9, 15.6e9}}}
	m, why := e2eMeasureRate(br, perUnit)
	if why != "" || m.Value != 2 {
		t.Fatalf("7 tokens after the first logits line over 3.5 s: %+v %q", m, why)
	}
	how := e2eRateHow(br, perUnit)
	for _, w := range []string{`"logits:" line (8 lines, 7 token(s) generated after the first)`, "over the 3.5 s", "seen running 13.7 s"} {
		if !strings.Contains(how, w) {
			t.Fatalf("missing %q in %q", w, how)
		}
	}
	// "generated:" lines one per token: their ids after the first line
	br.TokensBy[2] = []string{"generated: 5", "generated: 6 7", "generated: 8"}
	br.TokensAt[2] = []int64{10e9, 11e9, 12e9}
	if m, _ := e2eMeasureRate(br, perUnit); m.Value != 1.5 {
		t.Fatalf("3 ids after the first generated line over 2 s: %+v", m)
	}
}

// Without two token lines of one kind with times the rate stays the tokens over the process's
// time, and says that its loading is among it.
func TestARateWithoutTimedTokenLinesSaysTheLoadingIsInIt(t *testing.T) {
	perUnit := map[string][]string{"u1": {"gdn_rec_kernel"}}
	br := EvalBenchRun{Bench: EvalBench{File: "e2e.sh"}, GeneratedIDs: make([]int, 8),
		Loaders:  []E2ELoader{{PID: 2, Exe: "/ws/build/gen_run12", Port: true, Weights: 26, PortKernels: []string{"gdn_rec_kernel"}, Seconds: 13.7}},
		TokensBy: map[int][]string{2: {"logits: 17:3.1", "generated: 1 2 3 4 5 6 7 8"}},
		TokensAt: map[int][]int64{2: {12e9, 15e9}}}
	m, _ := e2eMeasureRate(br, perUnit)
	if m.Value < 0.58 || m.Value > 0.59 {
		t.Fatalf("8 tokens over 13.7 s: %+v", m)
	}
	if how := e2eRateHow(br, perUnit); !strings.Contains(how, "its loading of the model among them") || !strings.Contains(how, "2 token line(s) with a time") {
		t.Fatalf("%q", how)
	}
}

// 12/14 15:40 to 18:00 the integration unit's rate was measured over its runner's 20 to 23 s, the
// model's loading among them: the seconds are kept; a rate between token lines keeps none.
func TestARateOverTheRunnersLifeKeepsItsSeconds(t *testing.T) {
	perUnit := map[string][]string{"u1": {"gdn_rec_kernel"}}
	br := EvalBenchRun{GeneratedIDs: make([]int, 64), Loaders: []E2ELoader{
		{PID: 2, Exe: "/ws/build/generate_cli", Port: true, Weights: 26, PortKernels: []string{"gdn_rec_kernel"}, Seconds: 22.5},
	}}
	if got := e2eRateLifeSeconds(br, perUnit); got != 22.5 {
		t.Fatalf("over its life: %v", got)
	}
	br.TokensBy = map[int][]string{2: {"logits: 1:2", "logits: 3:4", "logits: 5:6"}}
	br.TokensAt = map[int][]int64{2: {1e9, 2e9, 3e9}}
	if got := e2eRateLifeSeconds(br, perUnit); got != 0 {
		t.Fatalf("between token lines: %v", got)
	}
}

// TestTokenLinesWrittenWithNoLaunchBetweenThemAreNotTimed: lines the runner printed after its
// generating, its probe's count of launches the same at each, give no time between tokens, and
// the rate is the tokens over its life. 12/17 16:11:45 build/generate_model's 64 "hidden:" lines
// were 0.61 ms apart end to end and the kernel measured 102830.62 tok/s between them.
func TestTokenLinesWrittenWithNoLaunchBetweenThemAreNotTimed(t *testing.T) {
	perUnit := map[string][]string{"u1": {"gdn_rec_kernel"}}
	hidden := make([]string, 64)
	at := make([]int64, 64)
	launched := make([]int64, 64)
	for i := range hidden {
		hidden[i] = "hidden: layer0.out:0.0167"
		at[i] = 200e9 + int64(i)*9_700 // 0.61 ms over the 64 lines
		launched[i] = 51_200           // every launch before the first of them
	}
	br := EvalBenchRun{Bench: EvalBench{File: "e2e.sh"}, GeneratedIDs: make([]int, 64),
		Loaders:        []E2ELoader{{PID: 2, Exe: "/ws/build/generate_model", Port: true, Weights: 26, PortKernels: []string{"gdn_rec_kernel"}, Seconds: 256}},
		TokensBy:       map[int][]string{2: hidden},
		TokensAt:       map[int][]int64{2: at},
		TokensLaunched: map[int][]int64{2: launched}}
	if n, span, _ := e2eTokenSpan(br, 2); n != 0 || span != 0 {
		t.Fatalf("64 lines with no launch between them timed as %d token(s) over %g s", n, span)
	}
	if m, why := e2eMeasureRate(br, perUnit); why != "" || m.Value != 0.25 {
		t.Fatalf("64 tokens over the 256 s it was seen running: %+v %q", m, why)
	}
	how := e2eRateHow(br, perUnit)
	for _, w := range []string{"over the 256 s its process was seen running", "it wrote 64 token line(s) with a time, of one kind at most 1 with a kernel launched since the one before it: fewer than 2,", `63 of its "hidden:" lines were written with no kernel launched since the one before them (51200 launches counted at each)`, "are not timed"} {
		if !strings.Contains(how, w) {
			t.Fatalf("missing %q in %q", w, how)
		}
	}
	// a runner that prints a line after each step's launches is timed between its lines
	for i := range launched {
		launched[i] = int64(i+1) * 800
		at[i] = 100e9 + int64(i)*200e6
	}
	if m, _ := e2eMeasureRate(br, perUnit); m.Value != 5 {
		t.Fatalf("63 tokens after the first line over 12.6 s: %+v", m)
	}
	// lines from a probe that kept no count (-1) are timed as before
	for i := range launched {
		launched[i] = -1
	}
	if n, _, _ := e2eTokenSpan(br, 2); n != 63 {
		t.Fatalf("lines with no count: %d token(s) timed, want 63", n)
	}
}
