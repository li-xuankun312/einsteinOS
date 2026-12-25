package kernel

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 11/05 02:47 a fix ended and then failed the kernel's port gate; at 02:55 one ended on an
// exit code a pipe had taken from tail. The kernel's verdict is given at the done line.
func TestTheDoneLineIsCheckedByTheKernelsOwnVerification(t *testing.T) {
	if ran, _, _ := PreVerify("dev_unit_x"); ran {
		t.Fatal("nothing registered: nothing runs")
	}
	fail := UnitVerifyOutcome{Verified: true, Result: VerifyResult{Compile: "pass", Smoke: "pass", Gate: "port_incomplete",
		GateText: "port_incomplete: 2 of the 86 definitions have no counterpart:\n  src/x.cu k1 …"}}
	RegisterPreVerify("dev_unit_x", func() (bool, string) { return false, preVerifyReport(fail) })
	ran, ok, rep := PreVerify("dev_unit_x")
	if !ran || ok || !strings.Contains(rep, "gate=port_incomplete") || !strings.Contains(rep, "2 of the 86") || !strings.Contains(rep, preVerifyTailFmt) || !strings.HasPrefix(rep, "这些问题的每一句话") {
		t.Fatalf("%v %v %s", ran, ok, rep)
	}
	UnregisterPreVerify("dev_unit_x")
	if ran, _, _ := PreVerify("dev_unit_x"); ran {
		t.Fatal("unregistered")
	}

	m := t.TempDir()
	os.WriteFile(filepath.Join(m, "a.cu"), []byte("x"), 0o644)
	d1 := deltaDigest(m, []string{"a.cu"}, nil)
	if d1 != deltaDigest(m, []string{"a.cu"}, nil) {
		t.Fatal("stable")
	}
	os.WriteFile(filepath.Join(m, "a.cu"), []byte("y"), 0o644)
	if d1 == deltaDigest(m, []string{"a.cu"}, nil) {
		t.Fatal("a changed file changes the digest: the verification is not reused")
	}
}

// the check is registered for as long as the conversation runs, not until the fork returns
func TestThePreVerifyCheckOutlivesTheForkCall(t *testing.T) {
	src, err := os.ReadFile("dev_run.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	fork := strings.Index(s, "child, ferr = ForkWithTermination(prompt")
	if fork < 0 {
		t.Fatal("no fork")
	}
	after := s[fork:]
	wait, unreg := strings.Index(after, "\t\tWait(child)\n"), strings.Index(after, "\t\tUnregisterPreVerify(role)\n\t\tif m := getMeta(child)")
	if wait < 0 || unreg < wait {
		t.Fatal("UnregisterPreVerify must come after Wait(child) (and after waitAbandoned)")
	}
}

// 11/25 04:34:25 the log of a failed compile gave the error lines twice: once as the
// verification put them first in build.sh's output, once again over compile_error and that output
func TestTheLogOfAFailedCompileGivesItsErrorLinesOnce(t *testing.T) {
	raw := "a\nx.cu:(.text+0x5): undefined reference to `f()'\nclang-16: error: linker command failed\nb\n"
	put := fmt.Sprintf(compileErrorsFmt, 2, compileErrorLines(raw, compileErrorLinesMax)) + raw
	if got := failedCompileLogText(put); strings.Count(got, compileErrorsHead) != 1 || strings.Count(got, "undefined reference to `f()'") != 2 {
		t.Fatalf("%q", got) // once in the error lines, once in the output's end
	}
	if got := failedCompileLogText(raw); !strings.HasPrefix(got, "x.cu:(.text+0x5)") {
		t.Fatalf("errors not first: %q", got)
	}
}

// 11/25 04:34:25 the same link failure was in build.sh's output twice: it is given once, with
// how many times it was there
func TestAnErrorTheOutputHoldsAgainIsGivenOnce(t *testing.T) {
	one := "x.cu:(.text+0x5): undefined reference to `f()'\nclang-16: error: linker command failed\n\n"
	got := compileErrorLines("a\n"+one+"b\n"+one+"y.cu:3:1: error: z\nq\nr\n", compileErrorLinesMax)
	if strings.Count(got, "undefined reference") != 1 || !strings.Contains(got, fmt.Sprintf(compileErrorRepeatFmt, 2)) || !strings.Contains(got, "y.cu:3:1: error: z\nq\nr\n") {
		t.Fatalf("%q", got)
	}
	if strings.Contains(got, "y.cu:3:1: error: z\nq\nr\n(the") {
		t.Fatalf("a window there once said twice: %q", got)
	}
}

// 11/25 08:08:14 the error lines held "linker command failed" alone: the linker's multiple
// definitions are error lines too
func TestALinkersMultipleDefinitionIsAnErrorLine(t *testing.T) {
	out := "[cuda-pic] src/baloon_e2e_shim.cu\n" +
		"/usr/bin/ld: x/pic_e2e_moe.o: in function `ix_se::__device_stub__swiglu_kernel(float const*, float const*, float*, int)':\n" +
		"moe_parity.cu:(.text+0x0): multiple definition of `ix_se::__device_stub__swiglu_kernel(float const*, float const*, float*, int)'; x/pic_e2e_se.o:test_shared_expert.cu:(.text+0x0): first defined here\n" +
		"clang-16: error: linker command failed with exit code 1\n"
	got := compileErrorLines(out, compileErrorLinesMax)
	if !strings.HasPrefix(got, "moe_parity.cu:(.text+0x0): multiple definition of") {
		t.Fatalf("%q", got)
	}
}

// 11/25 23:05:05 entry_stubbed, port_ref_file_unknown and port_extra failed beside
// kernel_unported, whose 220 refused rows filled the 3000 bytes the log keeps: each failed
// gate keeps its share, so a line of every one of them is logged
func TestEachFailedGateKeepsItsShareOfTheLog(t *testing.T) {
	long := "kernel_unported: 1 file(s) define __global__ kernels: " + strings.Repeat("row; ", 400)
	text := long + "\nentry_stubbed: 1 header definition(s) give, inline and returning a constant, an entry\n  include/baloon/kg_kernels.hpp:201: inline int e2e_embed_main() { return 0; }\nport_extra: 220 row(s) of the port map do not count\n"
	got := gatesLogText(text, []string{"kernel_unported", "entry_stubbed", "port_extra"}, 600)
	for _, want := range []string{"kernel_unported: 1 file(s)", "entry_stubbed: 1 header definition(s)", "port_extra: 220 row(s)"} {
		if !strings.Contains(got, want) {
			t.Fatalf("lacks %q:\n%s", want, got)
		}
	}
	if len(got) > 700 {
		t.Fatalf("%d bytes", len(got))
	}
	// one gate: the whole of the cap is its own
	if got := gatesLogText(text, []string{"kernel_unported"}, 600); !strings.HasPrefix(got, "kernel_unported: 1 file(s)") {
		t.Fatalf("%s", got)
	}
}

// 12/01 12:25:57 a failed build's output was logged cut at "…lo..." before the lines that failed
// it, and no file held the rest: the whole output is written beside the gates' texts
func TestAFailedBuildsWholeOutputIsWritten(t *testing.T) {
	old := gatesTextDir
	dir := t.TempDir()
	gatesTextDir = func() string { return dir }
	defer func() { gatesTextDir = old }()
	out := strings.Repeat("[host] concurrent_main: undefined reference to `baloon::rt::device_count()'\n", 200) + "src/ilu_gdn_warp_step.cu:1: error: the line that failed the build\n"
	at := time.Date(2026, 12, 1, 12, 25, 57, 0, time.UTC)
	line := compileLogLine("Niko1221/Strata", "uint", out, at)
	p := filepath.Join(dir, "uint-compile-20261201-122557.txt")
	b, err := os.ReadFile(p)
	if err != nil || string(b) != out || !strings.Contains(line, p) {
		t.Fatalf("%v %q", err, line)
	}
}

// 12/14 09:20:58 a verification started whose build.sh read no changed file; the delta's files that
// differ from the last verification's are said.
func TestTheFilesThatDifferFromTheLastVerificationAreSaid(t *testing.T) {
	at := time.Date(2026, 12, 14, 9, 4, 27, 0, time.UTC)
	prev := &preVerifyResult{at: at, files: map[string]string{
		".einsteinOS/port/u.tsv": "a", "src/kernels/gpu/x.cu": "b", "src/gone.cu": "c",
	}}
	now := map[string]string{".einsteinOS/port/u.tsv": "a2", "src/kernels/gpu/x.cu": "b", "src/new.cu": "d"}
	got := filesSinceLastLog("Niko1221/Strata", "u", prev, now)
	want := "dev_preverify: Niko1221/Strata unit u: the delta this verification takes differs from the last verification's (started 09:04:27) in 3 file(s): .einsteinOS/port/u.tsv (changed), src/gone.cu (gone from the delta), src/new.cu (new to the delta)"
	if got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	if filesSinceLastLog("r", "u", prev, prev.files) != "" || filesSinceLastLog("r", "u", nil, now) != "" {
		t.Fatal("nothing differs or nothing known: no line")
	}
}
