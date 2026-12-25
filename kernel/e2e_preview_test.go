package kernel

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// from 11/29 to 12/03 the integration unit passed compile and smoke and was held by kernel_unported
// and kernel_copied alone, and no end-to-end run was measured: while only those fail, the run is
// measured, at most once in 30 minutes, and its rate said; any other failing gate, or a failed
// compile, measures nothing
func TestTheEndToEndRunIsMeasuredWhileOnlyThePortsBookkeepingFails(t *testing.T) {
	RegisterIntegrationEval("uint", func(string, []EvalBench) (string, string) { return "", "" })
	defer UnregisterIntegrationEval("uint")
	runs := 0
	oldJudge := evalTeacherForcedFn
	evalTeacherForcedFn = func(_, arch string, _, g []int) ([]int, string, string) { return g, arch, "" }
	defer func() { evalTeacherForcedFn = oldJudge }()
	old := e2ePreviewRun
	e2ePreviewRun = func(ws, unitID string) EvalBenchRun {
		runs++
		return EvalBenchRun{Metrics: []Metric{{Label: e2eMeasuredLabel, Value: 3.5, Unit: "tok/s"}}, PromptIDs: []int{1, 2}, GeneratedIDs: []int{3, 4, 5},
			ModelBytes: 72 << 30, Loaders: []E2ELoader{{PID: 1, TookBytes: 71 << 30}, {PID: 2}}}
	}
	defer func() { e2ePreviewRun = old }()
	e2ePreviewMu.Lock()
	delete(e2ePreviewLast, "uint")
	e2ePreviewMu.Unlock()
	res := VerifyResult{Compile: "pass", Smoke: "pass", Gates: []string{"kernel_unported", "kernel_copied"}}
	got := e2ePreview(t.TempDir(), "uint", res)
	if !strings.Contains(got, "[THE END-TO-END RUN, MEASURED WHILE kernel_unported, kernel_copied FAIL") ||
		!strings.Contains(got, ".einsteinOS/verify/uint/e2e.sh ran 0s; the most of the model a process of it took in: 71.00 GiB of 72.00 GiB\n3.5 tok/s, measured by the kernel; prompt 2 token(s), generated 3") || runs != 1 {
		t.Fatalf("%q runs=%d", got, runs)
	}
	if again := e2ePreview(t.TempDir(), "uint", res); again != "" || runs != 1 {
		t.Fatalf("measured again within 30 minutes: %q", again)
	}
	e2ePreviewMu.Lock()
	e2ePreviewLast["uint"] = time.Now().Add(-time.Hour)
	e2ePreviewMu.Unlock()
	for _, r := range []VerifyResult{
		{Compile: "pass", Smoke: "pass", Gates: []string{"kernel_unported", "port_extra"}},
		{Compile: "fail", Smoke: "skipped"},
		{Compile: "pass", Smoke: "pass"},
	} {
		if p := e2ePreview(t.TempDir(), "uint", r); p != "" {
			t.Fatalf("%+v: %q", r, p)
		}
	}
	if p := e2ePreview(t.TempDir(), "uother", res); p != "" {
		t.Fatalf("a unit with no evaluation measured: %q", p)
	}
	// 12/04 07:54:20 the verification was held by weak_definition alone: the run is measured
	if p := e2ePreview(t.TempDir(), "uint", VerifyResult{Compile: "pass", Smoke: "pass", Gates: []string{"weak_definition"}}); !strings.Contains(p, "MEASURED WHILE weak_definition FAIL") || runs != 2 {
		t.Fatalf("held by weak_definition alone, not measured: %q runs=%d", p, runs)
	}
	// 12/04 12:38:30 the verification was held by lean_unproved alone: the run is measured
	e2ePreviewLast["uint"] = time.Now().Add(-time.Hour)
	if p := e2ePreview(t.TempDir(), "uint", VerifyResult{Compile: "pass", Smoke: "pass", Gates: []string{"lean_unproved"}}); !strings.Contains(p, "MEASURED WHILE lean_unproved FAIL") || runs != 3 {
		t.Fatalf("held by lean_unproved alone, not measured: %q runs=%d", p, runs)
	}
}

// 12/03 05:55:01 the run's text, cut at 1500 bytes, ended in the third process it listed: the
// first gate's text is given whole, and the port's counterpart of the reference's rate program is
// said when no process of the run ran it
func TestTheEndToEndRunsTextIsWholeAndNamesTheRateProgramNotRun(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{".einsteinOS/port/uint.tsv": "src/program/generate.cpp\tmain\tsrc/driver/generate_cli.cpp\tmain\n"})
	RegisterIntegrationEval("uint", func(string, []EvalBench) (string, string) { return "", "" })
	defer UnregisterIntegrationEval("uint")
	RegisterIntegrationRatePrograms("uint", []RateProgram{{Target: "strata", Sources: []string{"src/program/generate.cpp"}}})
	defer RegisterIntegrationRatePrograms("uint", nil)
	long := strings.Repeat("pid 1 /tmp/x/build/kv_q8_parity: the port's: true; model weight files 0; ", 60)
	old := e2ePreviewRun
	e2ePreviewRun = func(ws, unitID string) EvalBenchRun {
		return EvalBenchRun{Tail: long, Programs: map[string]string{"/tmp/x/build/kv_q8_parity": "abc"}}
	}
	defer func() { e2ePreviewRun = old }()
	e2ePreviewMu.Lock()
	delete(e2ePreviewLast, "uint")
	e2ePreviewMu.Unlock()
	got := e2ePreview(ws, "uint", VerifyResult{Compile: "pass", Smoke: "pass", Gates: []string{"kernel_unported"}})
	if !strings.Contains(got, "src/driver/generate_cli.cpp, in the port the counterpart of the program of the theory's module strata") ||
		!strings.Contains(got, "ran as no executable of the run's processes; the workspace's executables they ran: kv_q8_parity") ||
		strings.Contains(got, "...") && len(got) < 2000 {
		t.Fatalf("%q", got)
	}
}

// 12/03 08:37:05 no port map mapped the main of src/program/generate.cpp, and the run's text said
// nothing of the rate program: a rate program with no counterpart is said, with its sources
func TestARateProgramWithNoCounterpartIsSaid(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{".einsteinOS/port/uint.tsv": "src/kernels/gdn.cu\tgdn_step\tsrc/ix_gdn.cu\tgdn_step\n"})
	got := e2eRateCounterpartText(ws, []RateProgram{{Target: "generate_driver", Sources: []string{"src/program/generate.cpp", "src/program/main.cpp"}}},
		EvalBenchRun{Programs: map[string]string{"/tmp/x/build/kv_q8_parity": "a", "/tmp/x/build/ref-device": "b"}}, ProcTrace{})
	want := "\nthe program of the theory's module generate_driver (src/program/generate.cpp src/program/main.cpp), which prints the rate it generates tokens at, has no counterpart in the port: no port map maps its main; the workspace's executables the run's processes ran: kv_q8_parity ref-device"
	if got != want {
		t.Fatalf("%q", got)
	}
}

// 12/03 09:34:07 the run's text said nothing of the rate program: with none known, it says so
func TestNoRateProgramKnownIsSaid(t *testing.T) {
	if got := e2eRateCounterpartText(t.TempDir(), nil, EvalBenchRun{}, ProcTrace{}); got != e2eRateNoneKnown {
		t.Fatalf("%q", got)
	}
}

func TestTheRateProgramsAreShownWithTheirSources(t *testing.T) {
	if got := rateProgramsShown(nil); got != "none" {
		t.Fatalf("%q", got)
	}
	if got := rateProgramsShown([]RateProgram{{Target: "generate_driver", Sources: []string{"src/program/generate.cpp"}}}); got != "generate_driver (src/program/generate.cpp)" {
		t.Fatalf("%q", got)
	}
}

// 12/03 14:20:51 generate_cli ran in no process of e2e.sh, build.sh having compiled it into a
// directory of mktemp's: where the build put the rate program's counterpart, and whether it is
// there now, is said
// 12/04 00:30:38 the counterpart was said compiled into …/bu... and not there: the -o of a command
// longer than a process's cut Cmdline is read from the build's whole command lines
func TestWhereTheBuildPutTheRateProgramsCounterpartIsReadFromTheWholeCommand(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/uint.tsv": "src/program/generate.cpp\tmain\tsrc/driver/generate_cli.cpp\tmain\n",
		"build/bin/generate_cli":    "elf",
	})
	progs := []RateProgram{{Target: "generate_driver", Sources: []string{"src/program/generate.cpp"}}}
	whole := "/usr/local/corex/bin/clang++ -std=c++17 -O2 -Wall -Wextra -ffp-contract=off -pthread -Iinclude -Itests/k39_integration " +
		"-mavx512bw -mavx512dq -mavx512f -mavx512vbmi -mavx512vl -mavx512vnni src/driver/generate_cli.cpp -o " + filepath.Join(ws, "build/bin/generate_cli")
	build := ProcTrace{Cmdlines: []string{whole}, Processes: []ProcSeen{{Cmdline: truncStr(whole, 200)}}}
	want := "\nsrc/driver/generate_cli.cpp, the rate program's counterpart, was compiled by build.sh into " + filepath.Join(ws, "build/bin/generate_cli") + " — there after build.sh ended"
	if got := rateBuiltText(ws, progs, build); got != want {
		t.Fatalf("%q", got)
	}
}

func TestWhereTheBuildPutTheRateProgramsCounterpartIsSaid(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/uint.tsv": "src/program/generate.cpp\tmain\tsrc/driver/generate_cli.cpp\tmain\n",
		"build/generate_cli":        "elf",
	})
	progs := []RateProgram{{Target: "generate_driver", Sources: []string{"src/program/generate.cpp"}}}
	build := ProcTrace{Processes: []ProcSeen{
		{Cmdline: "/usr/local/corex/bin/clang++ -std=c++17 -O2 -Iinclude src/driver/generate_cli.cpp -o /tmp/tmp.6BnAJptqyc/generate_cli"},
		{Cmdline: "clang++ -c src/driver/generate_cli.cpp -o build/obj/generate_cli.o"},
		{Cmdline: "clang++ -Iinclude src/driver/generate_cli.cpp -o build/generate_cli"},
		{Cmdline: "clang++ src/other.cpp -o build/other"},
	}}
	got := rateBuiltText(ws, progs, build)
	want := "\nsrc/driver/generate_cli.cpp, the rate program's counterpart, was compiled by build.sh into /tmp/tmp.6BnAJptqyc/generate_cli — not there after build.sh ended, outside the workspace e2e.sh runs in" +
		"\nsrc/driver/generate_cli.cpp, the rate program's counterpart, was compiled by build.sh into build/generate_cli — there after build.sh ended"
	if got != want {
		t.Fatalf("%q", got)
	}
	if got := rateBuiltText(ws, progs, ProcTrace{}); got != "\nsrc/driver/generate_cli.cpp, the rate program's counterpart, was compiled by no process of build.sh" {
		t.Fatalf("%q", got)
	}
}

// 12/07 05:54:38 build/gen_run12 generated 8 tokens at a measured rate while kernel_unported
// failed, and no text said whether they were the model's: the evaluation's token gates are run
// on them and said.
func TestTheEndToEndRunMeasuredWhileAGateFailsSaysWhetherItsTokensAreTheModels(t *testing.T) {
	RegisterIntegrationEval("uint", func(string, []EvalBench) (string, string) { return "", "" })
	defer UnregisterIntegrationEval("uint")
	oldJudge := evalTeacherForcedFn
	defer func() { evalTeacherForcedFn = oldJudge }()
	old := e2ePreviewRun
	defer func() { e2ePreviewRun = old }()
	e2ePreviewRun = func(ws, unitID string) EvalBenchRun {
		return EvalBenchRun{Metrics: []Metric{{Label: e2eMeasuredLabel, Value: 4, Unit: "tok/s"}}, PromptIDs: []int{248044}, GeneratedIDs: []int{13, 220, 16},
			ModelBytes: 72 << 30, Loaders: []E2ELoader{{PID: 1, TookBytes: 72 << 30}}}
	}
	res := VerifyResult{Compile: "pass", Smoke: "pass", Gates: []string{"kernel_unported"}}
	for _, c := range []struct {
		want []int
		says string
	}{
		{[]int{17, 220, 16}, "the generated tokens, as the evaluation will judge them — integration_wrong_tokens: "},
		{[]int{13, 220, 16}, "the 3 generated token(s) are those the model's implementation generates"},
	} {
		want := c.want
		evalTeacherForcedFn = func(_, arch string, _, g []int) ([]int, string, string) { return want, arch, "" }
		e2ePreviewMu.Lock()
		delete(e2ePreviewLast, "uint")
		e2ePreviewMu.Unlock()
		if got := e2ePreview(t.TempDir(), "uint", res); !strings.Contains(got, c.says) {
			t.Fatalf("missing %q in %q", c.says, got)
		}
	}
}

// 12/14 05:24:37 build/generate_cli exited 3 at once, "--model needs the real-model build
// (-DBALOON_REAL_MODEL with src/model linked)", its command having no -DBALOON_REAL_MODEL: the macros
// the counterpart tests are said with which of them the command defined
func TestTheMacrosTheCounterpartTestsAreSaidWithWhichTheCommandDefined(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/uint.tsv": "src/program/generate.cpp\tmain\tsrc/driver/generate_cli.cpp\tmain\n",
		"build/generate_cli":        "elf",
		"src/driver/generate_cli.cpp": "#define LOCAL_ONE 1\n#ifdef BALOON_REAL_MODEL\n#include \"model.hpp\"\n#endif\n" +
			"#if defined(BALOON_FAST) && !defined(__CUDACC__)\n#endif\n#ifdef LOCAL_ONE\n#endif\n" +
			"int main(){\n#ifndef BALOON_REAL_MODEL\n  return 3;\n#endif\n}\n",
	})
	progs := []RateProgram{{Target: "generate_driver", Sources: []string{"src/program/generate.cpp"}}}
	build := ProcTrace{Cmdlines: []string{"clang++ -std=c++17 -DBALOON_FAST=1 -Iinclude src/driver/generate_cli.cpp -o build/generate_cli"}}
	got := rateBuiltText(ws, progs, build)
	want := "\n  its conditional compilation tests BALOON_REAL_MODEL (line 2, 10), BALOON_FAST (line 5); the command that compiled it defined BALOON_FAST, not BALOON_REAL_MODEL"
	if !strings.HasSuffix(got, want) {
		t.Fatalf("%q", got)
	}
	build = ProcTrace{Cmdlines: []string{"clang++ -Iinclude src/driver/generate_cli.cpp -o build/generate_cli"}}
	if got := rateBuiltText(ws, progs, build); !strings.HasSuffix(got, "; the command that compiled it defined none of them") {
		t.Fatalf("%q", got)
	}
}
