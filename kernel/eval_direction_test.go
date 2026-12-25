package kernel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 11/21 08:44-14:07 the integration's runs were "python3 - + vllm", then "pytools/e2e_weights.py
// + build/e2e_all_check + parity binaries". A direction is what the processes measurably were;
// two runs of the same programs in two verification directories are one direction.
func TestADirectionIsTheRunsProcesses(t *testing.T) {
	ws1, ws2 := "/tmp/einsteinos_verify_1", "/tmp/einsteinos_verify_2"
	stubs := func(ws string) EvalBenchRun {
		return EvalBenchRun{Loaders: []E2ELoader{
			{Exe: "/usr/local/bin/python3.10", Cmdline: "python3 " + ws + "/pytools/e2e_weights.py /root/model", Port: true, Weights: 1, PortKernels: []string{"k"}},
			{Exe: ws + "/build/e2e_all_check", Cmdline: ws + "/build/e2e_all_check /root/model", Port: true, Weights: 1},
			{Exe: ws + "/build/kv_q8_parity", Port: true, PortKernels: []string{"kv_append_q8_kernel"}},
			{Exe: "/usr/bin/cat", Cmdline: "cat x"}, // neither read the model nor launched a ported kernel
		}}
	}
	k1, k2 := directionKey(ws1, stubs(ws1), nil), directionKey(ws2, stubs(ws2), nil)
	if k1 != k2 || k1 != "python3.10 pytools/e2e_weights.py [port]" {
		t.Fatalf("%q / %q", k1, k2)
	}
	// the units' tests run beside the model are verification, not the direction: one more or
	// one fewer is the same direction
	more := stubs(ws1)
	more.Loaders = append(more.Loaders, E2ELoader{Exe: ws1 + "/build/gr_parity", Cmdline: ws1 + "/build/gr_parity --selftest", Port: true, PortKernels: []string{"gr_norm_kernel"}})
	if k := directionKey(ws1, more, nil); k != k1 {
		t.Fatalf("a unit's test changed the direction: %q", k)
	}
	vllm := EvalBenchRun{Loaders: []E2ELoader{{Exe: "/usr/local/bin/python3.10", Cmdline: "python3 -", Weights: 2}}}
	if k := directionKey(ws1, vllm, nil); k != "python3.10 - [other]" || k == k1 {
		t.Fatalf("the heredoc's direction: %q", k)
	}

	dir := t.TempDir()
	b := loadDirections(dir, "uintegration01529aaa82b9")
	b.noteDirection(k1, "integration_e2e_partial_model", time.Now(), DirectionMeasure{})
	b.noteDirection(k1, "integration_e2e_partial_model", time.Now(), DirectionMeasure{})
	b.noteDirection(directionKey(ws1, vllm, nil), "integration_e2e_loader_not_port", time.Now(), DirectionMeasure{})
	if err := writeDirections(dir, b); err != nil {
		t.Fatal(err)
	}
	got := loadDirections(dir, "uintegration01529aaa82b9")
	if len(got.Dirs) != 2 || got.Dirs[k1].Verifications != 2 || got.Dirs[k1].LastGate != "integration_e2e_partial_model" {
		t.Fatalf("the book read back: %+v", got.Dirs)
	}
	if _, err := os.Stat(dir + "/.einsteinOS/eval/directions/uintegration01529aaa82b9.json"); err != nil {
		t.Fatal(err)
	}
}

// Only the measures real work raises count as progress, each against the direction's own best;
// progress gives directionLength more verifications; a gate further on is none.
func TestMeaningfulProgressLengthensADirection(t *testing.T) {
	t.Setenv("EINSTEINOS_DIRECTION_LENGTH", "2")
	b := loadDirections(t.TempDir(), "u")
	const key = "build/generate [port] + python3.10 pytools/ref_packer.py [port]"
	d, p := b.noteDirection(key, "integration_e2e_loader_not_port", time.Now(), DirectionMeasure{TookPermille: 400})
	if p || d.Budget != 2 || d.BestTookPermille != 400 {
		t.Fatalf("first run: progress %v budget %d best %d", p, d.Budget, d.BestTookPermille)
	}
	if d, p = b.noteDirection(key, "integration_e2e_partial_model", time.Now(), DirectionMeasure{TookPermille: 400}); p || d.Budget != 2 {
		t.Fatalf("a gate further on counted as progress: %v %d", p, d.Budget)
	}
	if d, p = b.noteDirection(key, "integration_e2e_partial_model", time.Now(), DirectionMeasure{TookPermille: 950, Units: 3}); !p || d.Budget != 4 {
		t.Fatalf("more of the model taken in was not progress: %v %d", p, d.Budget)
	}
	if d, p = b.noteDirection(key, "integration_wrong_tokens", time.Now(), DirectionMeasure{TookPermille: 950, Units: 3, Tokens: 5}); !p || d.Budget != 6 || d.BestTokens != 5 {
		t.Fatalf("agreeing tokens were not progress: %v %+v", p, d)
	}
}

// The three measures of a run: the port's process that took in the most of the model is the
// runner; its units; the agreeing tokens.
func TestADirectionsMeasures(t *testing.T) {
	perUnit := map[string][]string{"u1": {"a"}, "u2": {"b"}, "u3": {"c"}}
	br := EvalBenchRun{ModelBytes: 1000, Loaders: []E2ELoader{
		{Exe: "python3", Weights: 26, TookBytes: 990}, // vllm: not the port's
		{Exe: "/ws/build/e2e_all_check", Port: true, Weights: 1, TookBytes: 3, PortKernels: []string{"a", "b", "c"}},
		{Exe: "/ws/build/generate", Port: true, Weights: 26, TookBytes: 940, PortKernels: []string{"a", "b"}},
	}}
	m := measureDirection(br, perUnit, 7)
	if m.TookPermille != 940 || m.Units != 2 || m.UnitsOf != 3 || m.Tokens != 7 {
		t.Fatalf("%+v", m)
	}
}

// A direction that used its budget with no meaningful progress is closed, and says so with what
// it measured; a direction still progressing, or a run that passed, is not.
func TestADirectionWithoutProgressCloses(t *testing.T) {
	t.Setenv("EINSTEINOS_DIRECTION_LENGTH", "2")
	b := loadDirections(t.TempDir(), "u")
	const key = "build/e2e_all_check [port] + python3.10 pytools/e2e_weights.py [port]"
	b.noteDirection(key, "integration_e2e_partial_model", time.Now(), DirectionMeasure{Units: 9})
	d, _ := b.noteDirection(key, "integration_e2e_partial_model", time.Now(), DirectionMeasure{Units: 9})
	if !d.Closed() {
		t.Fatalf("two runs without progress in a budget of two did not close it: %+v", d)
	}
	k, txt := directionClosedGate("e2e.sh", d)
	if k != "integration_direction_closed" || !strings.Contains(txt, key) || !strings.Contains(txt, "kernels of at most 9 unit(s)") {
		t.Fatalf("%q %s", k, txt)
	}
	b2 := loadDirections(t.TempDir(), "u")
	b2.noteDirection(key, "integration_e2e_partial_model", time.Now(), DirectionMeasure{TookPermille: 100})
	if d, _ := b2.noteDirection(key, "integration_e2e_partial_model", time.Now(), DirectionMeasure{TookPermille: 500}); d.Closed() || d.Budget != 4 {
		t.Fatalf("a progressing direction closed: %+v", d)
	}
	b3 := loadDirections(t.TempDir(), "u")
	b3.noteDirection(key, "", time.Now(), DirectionMeasure{})
	if d, _ := b3.noteDirection(key, "", time.Now(), DirectionMeasure{}); d.Closed() {
		t.Fatal("passing runs closed their direction")
	}
}

func TestARunTheReferenceCouldNotJudgeDoesNotCloseItsDirection(t *testing.T) {
	t.Setenv("EINSTEINOS_DIRECTION_LENGTH", "3")
	const key = "python3.10 pytools/e2e_gen.py [port]"
	m := DirectionMeasure{TookPermille: 1000, Units: 5}
	b := loadDirections(t.TempDir(), "u")
	b.noteDirection(key, "integration_e2e_loader_not_port", time.Now(), m)
	b.noteDirection(key, "integration_e2e_loader_not_port", time.Now(), m)
	d, progressed := b.noteDirection(key, GateReferenceImplMissing, time.Now(), m)
	if d.Closed() || progressed || d.Verifications != 2 {
		t.Fatalf("a run the reference could not judge counted: %+v", d)
	}
	stored := &DirectionStat{Key: key, Budget: 3, Verifications: 3, BestTookPermille: 1000, BestUnits: 5,
		ClosedAt: time.Now(), LastGate: GateReferenceImplMissing}
	if stored.Closed() {
		t.Fatalf("a direction closed by a run the reference could not judge is closed: %+v", stored)
	}
	b2 := loadDirections(t.TempDir(), "u")
	b2.Dirs[key] = stored
	if d, _ := b2.noteDirection(key, GateReferenceImplMissing, time.Now(), m); d.Closed() || d.Verifications != 2 {
		t.Fatalf("the reopened direction: %+v", d)
	}
	if d, _ := b2.noteDirection(key, "integration_e2e_loader_not_port", time.Now(), m); !d.Closed() || d.Verifications != 3 {
		t.Fatalf("a run at its budget without progress did not close it: %+v", d)
	}
}

// What the conversation and the next attempt are given: every direction as measured, closed
// ones with when — facts, no advice.
func TestTheDirectionsAreToldAsMeasured(t *testing.T) {
	t.Setenv("EINSTEINOS_DIRECTION_LENGTH", "1")
	b := loadDirections(t.TempDir(), "u")
	t0 := time.Date(2026, 11, 21, 10, 39, 0, 0, time.UTC)
	b.noteDirection("python3.10 - [other]", "integration_e2e_loader_not_port", t0, DirectionMeasure{})
	b.noteDirection("build/e2e_all_check [port] + python3.10 pytools/e2e_weights.py [port]", "integration_e2e_partial_model", t0.Add(time.Hour), DirectionMeasure{TookPermille: 1, Units: 9})
	s := b.summary(66 << 30)
	for _, want := range []string{
		"the most of the model's 66.00 GiB its runner took in",
		"\n  python3.10 - [other] — 1/1, 0%, 0 unit(s), 0 token(s), closed at 11/21 10:39",
		"\n  build/e2e_all_check [port] + python3.10 pytools/e2e_weights.py [port] — 1/1, 0%, 9 unit(s), 0 token(s), closed at 11/21 11:39",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("no %q in\n%s", want, s)
		}
	}
	if strings.Index(s, "python3.10 - [other]") > strings.Index(s, "build/e2e_all_check") {
		t.Fatal("not oldest first")
	}
}

// 11/22 18:42 pytools/e2e_port_check.py, which opened the weight files for 2.7 s beside
// pytools/e2e_infer.py, made a new direction of a closed one: the direction is the runner's
func TestAHelperBesideTheRunnerIsTheSameDirection(t *testing.T) {
	ws := "/tmp/einsteinos_verify_uint"
	perUnit := map[string][]string{"u1": {"k"}}
	run := EvalBenchRun{ModelBytes: 100, Loaders: []E2ELoader{
		{Exe: "/usr/local/bin/python3.10", Cmdline: "python3 " + ws + "/pytools/e2e_infer.py /m", Port: true, Weights: 26, TookBytes: 100, PortKernels: []string{"k"}, Seconds: 118},
	}}
	k1 := directionKey(ws, run, perUnit)
	if k1 != "python3.10 pytools/e2e_infer.py [port]" {
		t.Fatalf("%q", k1)
	}
	run.Loaders = append(run.Loaders, E2ELoader{Exe: "/usr/local/bin/python3.10", Cmdline: "python3 " + ws + "/pytools/e2e_port_check.py /m", Port: true, Weights: 26, TookBytes: 3, Seconds: 2.7})
	if k := directionKey(ws, run, perUnit); k != k1 {
		t.Fatalf("a helper reading the files made a new direction: %q", k)
	}
	// without a runner, the process that took in the most of the model names it
	norunner := EvalBenchRun{ModelBytes: 100, Loaders: []E2ELoader{
		{Exe: "/usr/local/bin/python3.10", Cmdline: "python3 " + ws + "/pytools/a.py", Port: true, Weights: 3, TookBytes: 10},
		{Exe: "/usr/local/bin/python3.10", Cmdline: "python3 " + ws + "/pytools/b.py", Port: true, Weights: 3, TookBytes: 60},
	}}
	if k := directionKey(ws, norunner, perUnit); k != "python3.10 pytools/b.py [port]" {
		t.Fatalf("%q", k)
	}
}

// 11/23 the integration's e2e.sh still ran the programs of a direction closed since 11/22: the
// closed directions every program of which the script names outside a comment are measured
// from it before any build
func TestAnE2EScriptRunningAClosedDirectionIsMeasured(t *testing.T) {
	tree := t.TempDir()
	os.MkdirAll(filepath.Join(tree, ".einsteinOS/verify/uint"), 0o755)
	os.WriteFile(filepath.Join(tree, ".einsteinOS/verify/uint/e2e.sh"), []byte(`#!/bin/bash
# Direction: build/e2e_sub [port] (comment only)
python3.10 "$ROOT/pytools/e2e_weights.py" "$MODEL_REAL" || true
"$BUILD/e2e_all_check" "$MODEL_REAL" || true
python3.10 "$ROOT/pytools/e2e_infer.py"
`), 0o644)
	at := time.Date(2026, 11, 22, 7, 55, 0, 0, time.UTC)
	book := &DirectionBook{Unit: "uint", Dirs: map[string]*DirectionStat{
		"build/e2e_all_check [port] + python3.10 pytools/e2e_weights.py [port]": {ClosedAt: at},
		"python3.10 pytools/e2e_infer.py [port]":                                {},
		"build/e2e_sub [port]":                                                  {ClosedAt: at},
	}}
	got := e2eClosedDirections(tree, "uint", book)
	if len(got) != 1 || got[0] != ".einsteinOS/verify/uint/e2e.sh names every program of the direction closed at 11/22 07:55: build/e2e_all_check [port] + python3.10 pytools/e2e_weights.py [port]" {
		t.Fatalf("%q", got)
	}
	if e2eClosedDirections(tree, "uint", nil) != nil {
		t.Fatal("no book, a direction")
	}
}

// 11/28 04:41:02 build/e2e_all_check, a program the port built, took in the whole model and
// launched ported kernels itself, and the run was named after python3.10 pytools/e2e_infer.py,
// whose reads and mappings of the same files summed higher: of the processes that took in the
// model, the port's built program names the run, as it is the runner when both cover the units
func TestAProgramThePortBuiltNamesTheRunBeforeAnInterpreter(t *testing.T) {
	ws := "/tmp/einsteinos_verify_uint"
	perUnit := map[string][]string{"u1": {"k"}, "u2": {"j"}}
	run := EvalBenchRun{ModelBytes: 100, Loaders: []E2ELoader{
		{Exe: "/usr/local/bin/python3.10", Cmdline: "python3 " + ws + "/pytools/e2e_infer.py /m", Port: true, Weights: 26, TookBytes: 180, PortKernels: []string{"k"}, Seconds: 118},
		{Exe: ws + "/build/e2e_all_check", Cmdline: ws + "/build/e2e_all_check /m", Port: true, Built: true, Weights: 26, TookBytes: 100, PortKernels: []string{"j"}, Seconds: 13},
	}}
	if k := directionKey(ws, run, perUnit); k != "build/e2e_all_check [port]" {
		t.Fatalf("%q", k)
	}
	run.Loaders[1].TookBytes = 50
	if k := directionKey(ws, run, perUnit); k != "python3.10 pytools/e2e_infer.py [port]" {
		t.Fatalf("one that did not take in the model named the run: %q", k)
	}
	run.Loaders[1].TookBytes = 100
	run.Loaders[0].PortKernels = []string{"j", "k"}
	run.Loaders[1].PortKernels = []string{"j", "k"}
	if r, ok := e2eRunner(run, perUnit); !ok || !r.Built {
		t.Fatalf("%v %+v", ok, r)
	}
}

// 11/28 3255b0f9 wrote pytools/e2e_loader.py to read every shard, "a new [port] process to open a
// fresh direction": of the processes that took in the model, one that launched no ported kernel
// does not name the run before one that did, however much more it read
func TestAReaderThatLaunchedNoKernelDoesNotNameTheRun(t *testing.T) {
	ws := "/tmp/einsteinos_verify_uint"
	perUnit := map[string][]string{"u1": {"k"}, "u2": {"j"}}
	run := EvalBenchRun{ModelBytes: 100, Loaders: []E2ELoader{
		{Exe: "/usr/local/bin/python3.10", Cmdline: "python3 " + ws + "/pytools/e2e_loader.py /m", Port: true, Weights: 26, TookBytes: 300, Seconds: 90},
		{Exe: "/usr/local/bin/python3.10", Cmdline: "python3 " + ws + "/pytools/e2e_infer.py /m", Port: true, Weights: 26, TookBytes: 100, PortKernels: []string{"k"}, Seconds: 100},
	}}
	if k := directionKey(ws, run, perUnit); k != "python3.10 pytools/e2e_infer.py [port]" {
		t.Fatalf("%q", k)
	}
	if l, _ := e2eTopLoader(run, false); !strings.Contains(l.Cmdline, "e2e_infer.py") {
		t.Fatalf("%+v", l)
	}
}

func TestTheRankOfTheFirstWrongTokenRisingIsMeaningfulProgress(t *testing.T) {
	b := &DirectionBook{Unit: "uintegration01529aaa82b9", Dirs: map[string]*DirectionStat{}}
	key := "build/generate_cli [port]"
	at := time.Date(2026, 12, 5, 22, 26, 0, 0, time.UTC)
	m := DirectionMeasure{TookPermille: 1000, Units: 5, UnitsOf: 5, Groups: 27, GroupsOf: 27}
	note := func(tokens, rank int) (*DirectionStat, bool) {
		m.Tokens, m.Rank = tokens, rank
		at = at.Add(10 * time.Minute)
		return b.noteDirection(key, "integration_wrong_tokens", at, m)
	}
	note(0, 40)
	if d, p := note(0, 40); p || d.BestRank != 40 || d.Budget != 3 {
		t.Fatalf("the same rank: %v %+v", p, d)
	}
	if d, p := note(0, 2); !p || d.BestRank != 2 || d.Budget != 6 {
		t.Fatalf("198 from 40th to 2nd: %v %+v", p, d)
	}
	if d, p := note(0, 0); p || d.BestRank != 2 {
		t.Fatalf("no rank measured: %v %+v", p, d)
	}
	if d, p := note(1, 300); !p || d.BestTokens != 1 || d.BestRank != 300 {
		t.Fatalf("position 0 agreeing, position 1 ranked 300: %v %+v", p, d)
	}
	if d, p := note(0, 1); p || d.BestRank != 300 {
		t.Fatalf("a rank at an earlier position: %v %+v", p, d)
	}
	if d, p := note(1, 120); !p || d.BestRank != 120 {
		t.Fatalf("position 1 from 300th to 120th: %v %+v", p, d)
	}
	if s := b.summary(71908466688); !strings.Contains(s, "1 token(s), the model's implementation ranking the port's token 120 at the first position they differ") {
		t.Fatalf("summary: %s", s)
	}

	model := filepath.Join(t.TempDir(), "Qwen3.6-35B-A3B")
	os.MkdirAll(model, 0o755)
	os.WriteFile(filepath.Join(model, "config.json"), []byte(`{"architectures":["Qwen3_5MoeForCausalLM"]}`), 0o644)
	old := evalTeacherForcedFn
	defer func() { evalTeacherForcedFn = old }()
	evalTeacherForcedFn = func(dir, arch string, p, g []int) ([]int, string, string) {
		evalJudgeRanks = &judgeRanks{Rank: []int{1, 7, 1}, Prob: []float64{0.9, 0.05, 0.9}, Top: make([][][2]float64, 3)}
		return []int{198, 271, 9}, arch, ""
	}
	evalCorrectGate(EvalBenchRun{PromptIDs: []int{248044}, GeneratedIDs: []int{198, 16, 198}}, model)
	if evalTokensAgreed != 1 || evalFirstWrongRank != 7 {
		t.Fatalf("agreed %d, rank %d", evalTokensAgreed, evalFirstWrongRank)
	}
}

func TestARunnerCopiedUnderAFreshNameIsTheSameDirection(t *testing.T) {
	ws := t.TempDir()
	os.MkdirAll(filepath.Join(ws, "build"), 0o755)
	os.MkdirAll(filepath.Join(ws, "pytools"), 0o755)
	os.WriteFile(filepath.Join(ws, "build", "generate_cli"), []byte("\x7fELF generate_cli of 23:19"), 0o755)
	os.WriteFile(filepath.Join(ws, "build", "gen_run"), []byte("\x7fELF generate_cli of 23:19"), 0o755)
	os.WriteFile(filepath.Join(ws, "build", "other_cli"), []byte("\x7fELF another program"), 0o755)
	os.WriteFile(filepath.Join(ws, "pytools", "e2e_infer.py"), []byte("print('generated:')\n"), 0o644)
	os.WriteFile(filepath.Join(ws, "pytools", "e2e_run.py"), []byte("print('generated:')\n"), 0o644)
	os.WriteFile(filepath.Join(ws, "build", "e2e_run.py"), []byte("print('generated:')\n"), 0o755)
	b := &DirectionBook{Unit: "uintegration01529aaa82b9", Dirs: map[string]*DirectionStat{
		"build/generate_cli [port]":              {Key: "build/generate_cli [port]", FirstAt: time.Date(2026, 12, 5, 20, 41, 0, 0, time.UTC), ClosedAt: time.Date(2026, 12, 5, 22, 40, 0, 0, time.UTC), LastGate: "integration_wrong_tokens"},
		"python3.10 pytools/e2e_infer.py [port]": {Key: "python3.10 pytools/e2e_infer.py [port]", FirstAt: time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)},
	}}
	if k, text := b.sameBytes(ws, "build/gen_run [port]"); k != "build/generate_cli [port]" || !strings.Contains(text, "build/gen_run is byte for byte build/generate_cli, so the run is the direction build/generate_cli [port]") {
		t.Fatalf("gen_run: %q %q", k, text)
	}
	if k, text := b.sameBytes(ws, "build/other_cli [port]"); k != "build/other_cli [port]" || text != "" {
		t.Fatalf("another program: %q %q", k, text)
	}
	if k, _ := b.sameBytes(ws, "python3.10 pytools/e2e_run.py [port]"); k != "python3.10 pytools/e2e_infer.py [port]" {
		t.Fatalf("a script copied: %q", k)
	}
	if k, _ := b.sameBytes(ws, "build/e2e_run.py [port]"); k != "build/e2e_run.py [port]" {
		t.Fatalf("an executable with a script's bytes: %q", k)
	}
	if k, text := b.sameBytes(ws, "build/generate_cli [port]"); k != "build/generate_cli [port]" || text != "" {
		t.Fatalf("its own key: %q %q", k, text)
	}
	b.Dirs["build/gen_run [port]"] = &DirectionStat{Key: "build/gen_run [port]", FirstAt: time.Date(2026, 12, 5, 23, 28, 0, 0, time.UTC), Budget: 3}
	if k, _ := b.sameBytes(ws, "build/gen_run [port]"); k != "build/generate_cli [port]" {
		t.Fatalf("gen_run already in the book: %q", k)
	}
	if k, text := b.sameBytes(ws, "build/generate_cli [port]"); k != "build/generate_cli [port]" || text != "" {
		t.Fatalf("the earlier direction beside its later copy: %q %q", k, text)
	}
	var none *DirectionBook
	if k, _ := none.sameBytes(ws, "build/gen_run [port]"); k != "build/gen_run [port]" {
		t.Fatalf("no book: %q", k)
	}
}

func TestADirectionClosedOnWrongTokensBeforeTheRankWasMeasuredIsReopenedOnce(t *testing.T) {
	closed := time.Date(2026, 12, 5, 22, 40, 3, 0, time.UTC)
	dir := t.TempDir()
	writeDirections(dir, &DirectionBook{Unit: "uintegration01529aaa82b9", Dirs: map[string]*DirectionStat{
		"build/generate_cli [port]":            {Key: "build/generate_cli [port]", Verifications: 9, Budget: 9, BestTookPermille: 1000, BestUnits: 5, BestGroups: 27, ClosedAt: closed, LastGate: "integration_wrong_tokens"},
		"python3.10 pytools/e2e_gen.py [port]": {Key: "python3.10 pytools/e2e_gen.py [port]", Verifications: 3, Budget: 3, ClosedAt: closed, LastGate: "integration_e2e_loader_not_port"},
	}})
	b := loadDirections(dir, "uintegration01529aaa82b9")
	d := b.Dirs["build/generate_cli [port]"]
	if d.Closed() || d.Budget != 12 || !d.RankReopened {
		t.Fatalf("reopened: %+v", d)
	}
	if o := b.Dirs["python3.10 pytools/e2e_gen.py [port]"]; !o.Closed() || o.RankReopened {
		t.Fatalf("closed on another gate: %+v", o)
	}
	if again := loadDirections(dir, "uintegration01529aaa82b9").Dirs["build/generate_cli [port]"]; again.Closed() || again.Budget != 12 {
		t.Fatalf("read again before it is stored: %+v", again)
	}
	m := DirectionMeasure{TookPermille: 1000, Units: 5, UnitsOf: 5, Groups: 27, GroupsOf: 27, Rank: 2}
	at := closed
	for i := 0; i < 3; i++ {
		at = at.Add(10 * time.Minute)
		b.noteDirection(d.Key, "integration_wrong_tokens", at, m)
	}
	writeDirections(dir, b)
	if d := loadDirections(dir, "uintegration01529aaa82b9").Dirs["build/generate_cli [port]"]; !d.Closed() || d.BestRank != 2 || d.Budget != 12 {
		t.Fatalf("closed again at the same rank, not reopened: %+v", d)
	}
}

func TestThePortsOwnLogitsComingCloserIsMeaningfulProgress(t *testing.T) {
	b := &DirectionBook{Unit: "uintegration01529aaa82b9", Dirs: map[string]*DirectionStat{}}
	key := "build/generate_cli [port]"
	at := time.Date(2026, 12, 6, 6, 30, 0, 0, time.UTC)
	m := DirectionMeasure{TookPermille: 1000, Units: 5, UnitsOf: 5, Groups: 27, GroupsOf: 27, Rank: 12515}
	note := func(tokens, rank int, gap float64) (*DirectionStat, bool) {
		m.Tokens, m.PortRank, m.PortGap = tokens, rank, gap
		at = at.Add(10 * time.Minute)
		return b.noteDirection(key, "integration_wrong_tokens", at, m)
	}
	if d, _ := note(0, directionPortAbsent, 0); d.BestPortRank != directionPortAbsent {
		t.Fatalf("16 not among the port's logits: %+v", d)
	}
	if d, p := note(0, directionPortAbsent, 0); p {
		t.Fatalf("still not among them: %+v", d)
	}
	if d, p := note(0, 40, 6.5); !p || d.BestPortRank != 40 || d.BestPortGap != 6.5 {
		t.Fatalf("16 among them at 40: %v %+v", p, d)
	}
	if d, p := note(0, 40, 6.4); p || d.BestPortGap != 6.4 {
		t.Fatalf("6.5 to 6.4 below the first: %v %+v", p, d)
	}
	if d, p := note(0, 40, 6.0); !p || d.BestPortGap != 6.0 {
		t.Fatalf("6.4 to 6.0 below the first: %v %+v", p, d)
	}
	if d, p := note(0, 55, 7); p || d.BestPortRank != 40 || d.BestPortGap != 6.0 {
		t.Fatalf("40 to 55: %v %+v", p, d)
	}
	if d, p := note(0, 3, 0.4); !p || d.BestPortRank != 3 {
		t.Fatalf("40 to 3: %v %+v", p, d)
	}
	if d, p := note(0, 0, 0); p || d.BestPortRank != 3 {
		t.Fatalf("no logits line: %v %+v", p, d)
	}
	if s := b.summary(71908466688); !strings.Contains(s, "the port's logits ranking the implementation's token 3, 0.4 below its first") {
		t.Fatalf("summary: %s", s)
	}
	if d, p := note(1, 40, 3); !p || d.BestPortRank != 40 || d.BestPortGap != 3 {
		t.Fatalf("generated token 0 agreeing, generated token 1's logits measured anew: %v %+v", p, d)
	}
	if d, p := note(1, 8, 1); !p || d.BestPortRank != 8 {
		t.Fatalf("generated token 1's from 40 to 8: %v %+v", p, d)
	}
	if d, p := note(0, 1, 0.01); p || d.BestPortRank != 8 {
		t.Fatalf("generated token 0 differing again: %v %+v", p, d)
	}
	if directionPortText(directionPortAbsent, 0) != "not among them" || directionPortText(0, 0) != "not measured" {
		t.Fatal("texts")
	}
}

func TestADirectionClosedWithoutThePortsLogitsMeasuredStaysClosed(t *testing.T) {
	closed := time.Date(2026, 12, 6, 23, 8, 50, 0, time.UTC)
	dir := t.TempDir()
	writeDirections(dir, &DirectionBook{Unit: "uintegration01529aaa82b9", Dirs: map[string]*DirectionStat{
		"build/gen_run6 [port]": {Key: "build/gen_run6 [port]", Verifications: 3, Budget: 3, BestTokens: 1, BestRank: 2, RankReopened: true, ClosedAt: closed, LastGate: "integration_wrong_tokens"},
	}})
	if d := loadDirections(dir, "uintegration01529aaa82b9").Dirs["build/gen_run6 [port]"]; !d.Closed() || d.Budget != 3 {
		t.Fatalf("reopened: %+v", d)
	}
}

func TestMoreHiddenStatesAgreeingFromTheFirstIsMeaningfulProgress(t *testing.T) {
	b := &DirectionBook{Unit: "uintegration01529aaa82b9", Dirs: map[string]*DirectionStat{}}
	key := "build/generate_cli [port]"
	at := time.Date(2026, 12, 6, 7, 30, 0, 0, time.UTC)
	m := DirectionMeasure{TookPermille: 1000, Units: 5, UnitsOf: 5, Groups: 27, GroupsOf: 27, Rank: 12515}
	note := func(tokens, hidden int, measured bool) (*DirectionStat, bool) {
		m.Tokens, m.Hidden, m.HiddenMeasured = tokens, hidden, measured
		at = at.Add(10 * time.Minute)
		return b.noteDirection(key, "integration_wrong_tokens", at, m)
	}
	note(0, 0, false)
	if d, p := note(0, 3, true); p || d.BestHidden != 3 || !d.HiddenSeen {
		t.Fatalf("first measured, 3 agreeing: %v %+v", p, d)
	}
	if d, p := note(0, 3, true); p {
		t.Fatalf("3 again: %v %+v", p, d)
	}
	if d, p := note(0, 7, true); !p || d.BestHidden != 7 {
		t.Fatalf("3 to 7: %v %+v", p, d)
	}
	if d, p := note(0, 5, true); p || d.BestHidden != 7 {
		t.Fatalf("7 to 5: %v %+v", p, d)
	}
	if d, p := note(0, 0, false); p || d.BestHidden != 7 {
		t.Fatalf("no hidden line: %v %+v", p, d)
	}
	if s := b.summary(71908466688); !strings.Contains(s, "7 of the implementation's hidden states agreeing from the first") {
		t.Fatalf("summary: %s", s)
	}
	if d, p := note(1, 2, true); !p || d.BestHidden != 2 {
		t.Fatalf("generated token 0 agreeing, generated token 1's hidden states measured anew: %v %+v", p, d)
	}
	if d, p := note(1, 9, true); !p || d.BestHidden != 9 {
		t.Fatalf("generated token 1's from 2 to 9: %v %+v", p, d)
	}
	if directionHiddenText(0, false) != "not measured" || directionHiddenText(0, true) != "0" {
		t.Fatal("texts")
	}
}

func TestARunnerBuiltFromTheRateProgramsCounterpartIsThatSourcesDirection(t *testing.T) {
	ws := t.TempDir()
	os.MkdirAll(filepath.Join(ws, "build"), 0o755)
	os.MkdirAll(filepath.Join(ws, ".obj"), 0o755)
	os.WriteFile(filepath.Join(ws, "build", "gen_run9"), []byte("\x7fELF gen_run9 -DBALOON_GEN_RUN8=1"), 0o755)
	os.WriteFile(filepath.Join(ws, "build", "generate_cli"), []byte("\x7fELF generate_cli"), 0o755)
	os.WriteFile(filepath.Join(ws, "build", "gen_run11"), []byte("\x7fELF generate_cli"), 0o755)
	os.WriteFile(filepath.Join(ws, "build", "concurrent_main"), []byte("\x7fELF concurrent_main"), 0o755)
	build := ProcTrace{Cmdlines: []string{
		"/usr/local/corex/bin/clang++ -x cuda --cuda-gpu-arch=ivcore10 -DBALOON_GEN_RUN8=1 -Isrc -c src/driver/generate_cli.cpp -o " + ws + "/.obj/gen_run9_dev.o",
		"/usr/local/corex/bin/clang++ " + ws + "/.obj/gen_run9_dev.o " + ws + "/.obj/q35_gdn.o -o " + ws + "/build/gen_run9 -lcudart",
		"/usr/local/corex/bin/clang++ -std=c++17 -O2 src/driver/generate_cli.cpp -o build/generate_cli",
		"/usr/local/corex/bin/clang++ -std=c++17 src/rt/concurrent_main.cpp -o build/concurrent_main",
	}}
	cp := []string{"src/driver/generate_cli.cpp"}
	for exe, want := range map[string]string{
		"gen_run9":        "src/driver/generate_cli.cpp",
		"generate_cli":    "src/driver/generate_cli.cpp",
		"gen_run11":       "src/driver/generate_cli.cpp",
		"concurrent_main": "",
	} {
		if got := runnerSource(ws, filepath.Join(ws, "build", exe), build, cp); got != want {
			t.Fatalf("%s: %q, want %q", exe, got, want)
		}
	}
	if got := runnerSource(ws, filepath.Join(ws, "build", "gen_run9"), ProcTrace{}, cp); got != "" {
		t.Fatalf("no build kept: %q", got)
	}
	if got := runnerSource(ws, filepath.Join(ws, "build", "gen_run9"), build, nil); got != "" {
		t.Fatalf("no counterpart: %q", got)
	}
}

// 12/07 11:54:46 build/gen_run12, compiled from src/driver/generate_cli.cpp, stopped on its own
// check while loading and launched no kernel: no runner, and the direction was named by it. The
// process the direction is named by, runner or not, is the one whose source is looked for.
func TestARunWithNoRunnerIsTheDirectionOfTheSourceItsLoaderWasBuiltFrom(t *testing.T) {
	ws := t.TempDir()
	os.MkdirAll(filepath.Join(ws, "build"), 0o755)
	os.WriteFile(filepath.Join(ws, "build", "gen_run12"), []byte("\x7fELF gen_run12"), 0o755)
	br := EvalBenchRun{ModelBytes: 100, Loaders: []E2ELoader{
		{PID: 3, Exe: "/usr/bin/python3", Weights: 1, TookBytes: 5},
		{PID: 4, Exe: filepath.Join(ws, "build", "gen_run12"), Port: true, Built: true, Weights: 26, TookBytes: 63},
	}}
	perUnit := map[string][]string{"u1": {"gdn_rec_kernel"}}
	if _, ok := e2eRunner(br, perUnit); ok {
		t.Fatal("a process that launched no kernel was taken for the runner")
	}
	l, ok := directionLoader(ws, br, perUnit)
	if !ok || l.PID != 4 {
		t.Fatalf("%+v %v", l, ok)
	}
	if k := directionKey(ws, br, perUnit); !strings.HasPrefix(k, "build/gen_run12") {
		t.Fatalf("the key by name: %q", k)
	}
	build := ProcTrace{Cmdlines: []string{"/usr/local/corex/bin/clang++ -DGEN_RUN12=1 src/driver/generate_cli.cpp -o build/gen_run12"}}
	if src := runnerSource(ws, l.Exe, build, []string{"src/driver/generate_cli.cpp"}); src != "src/driver/generate_cli.cpp" {
		t.Fatalf("source %q", src)
	}
	if _, ok := directionLoader(ws, EvalBenchRun{}, perUnit); ok {
		t.Fatal("a run no process of which read the model")
	}
}

// 12/07 15:24:59 the run of src/driver/generate_cli.cpp took in 100% of the model, launched the
// kernels of 5 of 5 units and one for each of the 27 tensor groups, and generated 8 tokens, and
// the judge's environment could not be built: a gate outside the unit spends none of the
// direction's budget and keeps what the run did reach among its bests.
func TestAGateOutsideTheUnitSpendsNoneOfTheDirectionsBudget(t *testing.T) {
	for _, gate := range []string{GateReferenceImplMissing, GateToolchainMissing, GateNothingCompared, GateLeanUnchecked} {
		b := &DirectionBook{Dirs: map[string]*DirectionStat{}}
		key := "src/driver/generate_cli.cpp [port]"
		m := DirectionMeasure{TookPermille: 1000, Units: 5, UnitsOf: 5, Groups: 27, GroupsOf: 27, Tokens: 8}
		d, progressed := b.noteDirection(key, gate, time.Now(), m)
		if progressed || d.Verifications != 0 || d.Closed() {
			t.Fatalf("%s: %+v", gate, d)
		}
		if d.BestTookPermille != 1000 || d.BestUnits != 5 || d.BestGroups != 27 || d.BestTokens != 8 {
			t.Fatalf("%s: what the run reached is not among the bests: %+v", gate, d)
		}
		// the unit's own gate after it spends one, and a closed direction reopens after such a gate
		if d, _ := b.noteDirection(key, "integration_wrong_tokens", time.Now(), m); d.Verifications != 1 {
			t.Fatalf("%s: %+v", gate, d)
		}
		b2 := &DirectionBook{Dirs: map[string]*DirectionStat{key: {Key: key, Verifications: 3, Budget: 3,
			ClosedAt: time.Now(), LastGate: gate}}}
		if d, _ := b2.noteDirection(key, gate, time.Now(), m); d.Closed() || d.Verifications != 2 {
			t.Fatalf("%s: a direction closed on a gate outside the unit stays closed: %+v", gate, d)
		}
	}
}

// 12/07 src/driver/generate_cli.cpp spent its 3 verifications by 20:08 on 100% of the model, 5 of
// 5 units, 27 of 27 groups, 0 tokens, the implementation ranking the port's token 12515 and 1
// hidden state agreeing; at 20:42 a conversation wrote src/driver/generate_e2e.cpp and
// build/generate_e2e measured the same at 22:08, as verification 1 of 3 of a new direction.
func TestADirectionMeasuringWhatASpentOneDidIsThatDirectionRenamed(t *testing.T) {
	b := &DirectionBook{Dirs: map[string]*DirectionStat{}}
	m := DirectionMeasure{TookPermille: 1000, Units: 5, UnitsOf: 5, Groups: 27, GroupsOf: 27,
		Tokens: 0, Rank: 12515, PortRank: 3, PortGap: 1.914, Hidden: 1, HiddenMeasured: true}
	old, new := "src/driver/generate_cli.cpp [port]", "build/generate_e2e [port]"
	for i := 1; i <= 3; i++ {
		if d, _ := b.noteDirection(old, "integration_wrong_tokens", time.Now(), m); d.Verifications != i {
			t.Fatalf("%d: %+v", i, d)
		}
	}
	d, _ := b.noteDirection(new, "integration_wrong_tokens", time.Now(), m)
	if d.Key != old || d.Verifications != 4 || b.Dirs[new] != nil {
		t.Fatalf("the new name got its own budget: %+v", d)
	}
	// a run that measures otherwise is its own direction
	better := m
	better.Hidden = 24
	d, _ = b.noteDirection("build/gen_run13 [port]", "integration_wrong_tokens", time.Now(), better)
	if d.Key != "build/gen_run13 [port]" || d.Verifications != 1 {
		t.Fatalf("%+v", d)
	}
	// a direction with budget left is not taken over by a new name
	b2 := &DirectionBook{Dirs: map[string]*DirectionStat{}}
	b2.noteDirection(old, "integration_wrong_tokens", time.Now(), m)
	if d, _ := b2.noteDirection(new, "integration_wrong_tokens", time.Now(), m); d.Key != new {
		t.Fatalf("%+v", d)
	}
	// a run measuring nothing — no model read, no group — tells no direction from another
	b3 := &DirectionBook{Dirs: map[string]*DirectionStat{}}
	empty := DirectionMeasure{}
	for i := 0; i < 3; i++ {
		b3.noteDirection(old, "integration_e2e_failed", time.Now(), empty)
	}
	if d, _ := b3.noteDirection(new, "integration_e2e_failed", time.Now(), empty); d.Key != new {
		t.Fatalf("two runs that measured nothing were taken for one direction: %+v", d)
	}
}

func TestMoreModulesAgreeingInsideTheFirstLayerApartIsMeaningfulProgress(t *testing.T) {
	b := &DirectionBook{Unit: "uintegration01529aaa82b9", Dirs: map[string]*DirectionStat{}}
	key := "build/generate_e2e [port]"
	at := time.Date(2026, 12, 7, 22, 8, 0, 0, time.UTC)
	m := DirectionMeasure{TookPermille: 1000, Units: 5, UnitsOf: 5, Groups: 27, GroupsOf: 27, Rank: 12515, Hidden: 1, HiddenMeasured: true}
	note := func(hidden, modules int, measured bool) (*DirectionStat, bool) {
		m.Hidden, m.Modules, m.ModulesMeasured = hidden, modules, measured
		at = at.Add(20 * time.Minute)
		return b.noteDirection(key, "integration_wrong_tokens", at, m)
	}
	note(1, 0, false)
	if d, p := note(1, 2, true); p || d.BestModules != 2 || !d.ModulesSeen {
		t.Fatalf("first measured, 2 agreeing: %v %+v", p, d)
	}
	if d, p := note(1, 2, true); p {
		t.Fatalf("2 again: %v %+v", p, d)
	}
	if d, p := note(1, 4, true); !p || d.BestModules != 4 {
		t.Fatalf("2 to 4 inside layer0: %v %+v", p, d)
	}
	if d, p := note(1, 3, true); p || d.BestModules != 4 {
		t.Fatalf("4 to 3: %v %+v", p, d)
	}
	if s := b.summary(71908466688); !strings.Contains(s, "4 module(s) inside the first layer apart agreeing before the first apart there") {
		t.Fatalf("summary: %s", s)
	}
	if d, p := note(2, 1, true); !p || d.BestHidden != 2 || d.BestModules != 1 {
		t.Fatalf("layer0.out agreeing, layer1's modules measured anew: %v %+v", p, d)
	}
	if directionSame(DirectionMeasure{Hidden: 1, HiddenMeasured: true, Modules: 2, ModulesMeasured: true}, DirectionMeasure{Hidden: 1, HiddenMeasured: true, Modules: 3, ModulesMeasured: true}) {
		t.Fatal("2 and 3 modules agreeing measured alike")
	}
}

func TestADirectionClosedBeforeItsRunnerCouldGiveTheModulesInsideTheFirstLayerApartIsReopenedOnce(t *testing.T) {
	dir := t.TempDir()
	closed := time.Date(2026, 12, 8, 3, 28, 11, 0, time.UTC)
	key := "build/generate_e2e [port]"
	e2e := func() *DirectionStat {
		return &DirectionStat{Key: key, Verifications: 3, Budget: 3, BestTookPermille: 1000, BestUnits: 5, BestGroups: 27, BestRank: 12515,
			BestPortRank: 3, BestPortGap: 1.756, BestHidden: 1, HiddenSeen: true, ClosedAt: closed, LastGate: "integration_wrong_tokens"}
	}
	load := func(d *DirectionStat) *DirectionStat {
		writeDirections(dir, &DirectionBook{Unit: "uintegration01529aaa82b9", Dirs: map[string]*DirectionStat{key: d}})
		return loadDirections(dir, "uintegration01529aaa82b9").Dirs[key]
	}
	if d := load(e2e()); d.Closed() || d.Budget != 6 || !d.ModulesReopened {
		t.Fatalf("closed at 03:28 as the modules were first given: %+v", d)
	}
	if d := load(func() *DirectionStat { d := e2e(); d.ModulesOffered = 1; return d }()); d.Closed() {
		t.Fatalf("given them in its last verification alone: %+v", d)
	}
	for name, f := range map[string]func(*DirectionStat){
		"given them twice":     func(d *DirectionStat) { d.ModulesOffered = 2 },
		"gave some of them":    func(d *DirectionStat) { d.ModulesSeen = true },
		"reopened for them":    func(d *DirectionStat) { d.ModulesReopened = true },
		"no hidden states":     func(d *DirectionStat) { d.HiddenSeen = false },
		"closed on other gate": func(d *DirectionStat) { d.LastGate = "integration_e2e_not_port" },
	} {
		d := e2e()
		f(d)
		if d := load(d); !d.Closed() {
			t.Fatalf("%s: reopened %+v", name, d)
		}
	}
	b := &DirectionBook{Unit: "uintegration01529aaa82b9", Dirs: map[string]*DirectionStat{}}
	m := DirectionMeasure{TookPermille: 1000, Units: 5, UnitsOf: 5, Groups: 27, GroupsOf: 27, Rank: 12515, Hidden: 1, HiddenMeasured: true, ModulesOffered: true}
	at := closed
	for i := 0; i < 3; i++ {
		at = at.Add(20 * time.Minute)
		b.noteDirection(key, "integration_wrong_tokens", at, m)
	}
	if d := b.Dirs[key]; !d.Closed() || d.ModulesOffered != 3 || d.reopenForModules() {
		t.Fatalf("given the modules in each of its 3, none answered: %+v", d)
	}
}

func TestARunOfAClosedDirectionWhoseOwnHiddenLineChangedIsEvaluated(t *testing.T) {
	closed := time.Date(2026, 12, 8, 5, 45, 26, 0, time.UTC)
	d := &DirectionStat{Key: "build/generate_e2e [port]", Verifications: 6, Budget: 6, ClosedAt: closed, LastGate: "integration_wrong_tokens"}
	at0545 := []HiddenValue{{"embed", 0.0115}, {"layer0.out", 0.01669}, {"layer1.out", 0.02122}}
	if why := d.portHiddenChanged(at0545); why != directionPortHiddenUnrecorded {
		t.Fatalf("closed at 05:45 with nothing recorded: %q", why)
	}
	d.PortHidden = at0545
	for _, c := range []struct {
		port []HiddenValue
		want string
	}{
		{[]HiddenValue{{"embed", 0.0115}, {"layer0.out", 0.01667}, {"layer1.out", 0.02123}}, ""},
		{nil, ""},
		{[]HiddenValue{{"embed", 0.0115}, {"layer0.out", 0.01669}, {"layer0.post_attention_layernorm.in", 0.01649}}, `its runner's "hidden:" line gives layer0.post_attention_layernorm.in, its last evaluated run's did not`},
		{[]HiddenValue{{"embed", 0.0115}, {"layer0.out", 0.03248}}, `its runner's "hidden:" line gives layer0.out 0.03248, its last evaluated run's 0.01669`},
	} {
		if why := d.portHiddenChanged(c.port); why != c.want {
			t.Fatalf("%v: %q, want %q", c.port, why, c.want)
		}
	}
	if (*DirectionStat)(nil).portHiddenChanged(at0545) != "" {
		t.Fatal("no direction")
	}
	if got := portHiddenFirst(EvalBenchRun{PortHidden: at0545[:1], PortHiddenBy: [][]HiddenValue{at0545, at0545[:2]}}); len(got) != 3 {
		t.Fatalf("token 0's line: %v", got)
	}
}

func TestAClosedDirectionEvaluatedAgainIsOpenWhenItProgressed(t *testing.T) {
	key := "build/generate_e2e [port]"
	closed := time.Date(2026, 12, 8, 5, 45, 26, 0, time.UTC)
	m := DirectionMeasure{TookPermille: 1000, Units: 5, UnitsOf: 5, Groups: 27, GroupsOf: 27, Rank: 12515, Hidden: 1, HiddenMeasured: true}
	book := func() *DirectionBook {
		return &DirectionBook{Unit: "uintegration01529aaa82b9", Dirs: map[string]*DirectionStat{key: {Key: key, Verifications: 6, Budget: 6, ClosedAt: closed,
			LastGate: "integration_wrong_tokens", BestTookPermille: 1000, BestUnits: 5, BestGroups: 27, BestRank: 12515, BestHidden: 1, HiddenSeen: true}}}
	}
	b := book()
	if d, p := b.noteDirection(key, "integration_wrong_tokens", closed.Add(38*time.Minute), m); p || !d.Closed() {
		t.Fatalf("the same measured: %v %+v", p, d)
	}
	b = book()
	m.Hidden = 3
	if d, p := b.noteDirection(key, "integration_wrong_tokens", closed.Add(38*time.Minute), m); !p || d.Closed() || d.Budget != 9 {
		t.Fatalf("layer0.out and layer1.out agreeing: %v %+v", p, d)
	}
}

// 12/10 02:52:26 every token agreed, the run was verification 11 of 15 of its direction and no
// measure was left to rise but its rate: a run faster than the direction's fastest at the same
// tokens, by more than the judge's share, is meaningful progress; a slower one, or one as fast, is not
func TestAFasterRunAtTheSameTokensIsMeaningfulProgress(t *testing.T) {
	b := &DirectionBook{Unit: "uintegration01529aaa82b9", Dirs: map[string]*DirectionStat{}}
	key := "src/driver/generate_cli.cpp [port]"
	at := time.Date(2026, 12, 10, 2, 52, 26, 0, time.UTC)
	m := DirectionMeasure{TookPermille: 1000, Units: 5, UnitsOf: 5, Groups: 23, GroupsOf: 23, Tokens: 8}
	note := func(rate float64) (*DirectionStat, bool) {
		m.Rate = rate
		at = at.Add(20 * time.Minute)
		return b.noteDirection(key, "integration_below_external", at, m)
	}
	// a gate outside the unit spends none of the budget, and the rate its run reached still counts
	// toward the direction's fastest
	m.Rate = 5.28
	b.noteDirection(key, "integration_nothing_compared", at, m)
	if d := b.Dirs[key]; d.BestRate != 5.28 || d.Verifications != 0 {
		t.Fatalf("%+v", d)
	}
	if d, p := note(1.88); p || d.BestRate != 5.28 {
		t.Fatalf("slower: %v %+v", p, d)
	}
	if d, p := note(5.30); p {
		t.Fatalf("within the share: %v %+v", p, d)
	}
	if d, p := note(6.1); !p || d.BestRate != 6.1 {
		t.Fatalf("faster: %v %+v", p, d)
	}
	// more tokens agreeing starts the direction's fastest over at those tokens
	m.Tokens = 9
	if d, _ := note(2.0); d.BestRate != 2.0 {
		t.Fatalf("%+v", d)
	}
	if r := measureDirection(EvalBenchRun{Metrics: []Metric{{Label: e2eMeasuredLabel, Value: 1.8812}}}, nil, 8).Rate; r != 1.8812 {
		t.Fatal(r)
	}
}

// TestACountedRateTakesThePlaceOfOneNotCounted: at the same tokens, a rate measured with the
// launches counted takes the place of the direction's fastest measured without, slower or not;
// one not counted never takes the place of one counted.
func TestACountedRateTakesThePlaceOfOneNotCounted(t *testing.T) {
	d := &DirectionStat{BestTokens: 64, BestRate: 102830.62}
	if !directionRateTakes(DirectionMeasure{Tokens: 64, Rate: 0.25, RateCounted: true}, d) {
		t.Fatal("a counted 0.25 tok/s does not take the place of a not counted 102830.62")
	}
	d.BestRate, d.BestRateCounted = 5.49, true
	if directionRateTakes(DirectionMeasure{Tokens: 64, Rate: 102830.62}, d) {
		t.Fatal("a rate not counted took the place of a counted one")
	}
	if !directionRateTakes(DirectionMeasure{Tokens: 64, Rate: 5.6, RateCounted: true}, d) || directionRateTakes(DirectionMeasure{Tokens: 64, Rate: 5.4, RateCounted: true}, d) {
		t.Fatal("between counted rates the faster takes the place")
	}
}
