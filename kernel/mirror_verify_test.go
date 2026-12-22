package kernel

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// 11/23 20:43-23:05 the parts rewrote the mirror for 38 rounds and no verification ran: the
// integration conversation gave no done line. A command that changes the mirror starts its
// verification, a change during one has another follow it, and each conversation's next command
// carries the report once
func TestTheMirrorIsVerifiedWhenItChanges(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	noteMirrorConv("uint", dir, "8c680f2c", "")
	noteMirrorConv("uint", dir, "25f1be30", "gdn: x")
	var calls int32
	release := make(chan bool, 4)
	registerMirrorVerify("uint", func() (bool, string) {
		n := atomic.AddInt32(&calls, 1)
		<-release
		return false, "compile=fail (call " + string(rune('0'+n)) + ")"
	})
	defer registerMirrorVerify("uint", nil)
	if out := MirrorCommand("25f1be30", func() string { return "read" }); out != "read" {
		t.Fatalf("a command changing nothing: %q", out)
	}
	MirrorCommand("25f1be30", func() string { os.WriteFile(filepath.Join(dir, "a.cu"), []byte("1"), 0o644); return "" })
	MirrorCommand("25f1be30", func() string { os.WriteFile(filepath.Join(dir, "a.cu"), []byte("22"), 0o644); return "" })
	release <- true
	release <- true
	deadline := time.Now().Add(5 * time.Second)
	for atomic.LoadInt32(&calls) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	for mirrorVerifierOf("uint").seq < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if atomic.LoadInt32(&calls) != 2 {
		t.Fatalf("%d verifications for two changes, the second during the first", calls)
	}
	out := MirrorCommand("8c680f2c", func() string { return "" })
	if !strings.Contains(out, "[THE KERNEL'S VERIFICATION OF THE UNIT'S MIRROR") || !strings.Contains(out, "compile=fail (call 2)") {
		t.Fatalf("%q", out)
	}
	if out := MirrorCommand("8c680f2c", func() string { return "" }); strings.Contains(out, "VERIFICATION") {
		t.Fatalf("told twice: %q", out)
	}
}

// 11/25 04:23:56 a done line's verification held test.sh on the router part's file and its
// text reached the integration conversation alone: it goes to the unit's other conversations
// with their next command's result, and not again to the unit's own
func TestADoneLinesVerificationGoesToTheUnitsParts(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	defer registerMirrorVerify("uint", nil)
	dir := t.TempDir()
	registerMirrorVerify("uint", func() (bool, string) { return false, "" })
	noteMirrorConv("uint", dir, "8c680f2c", "")
	noteMirrorConv("uint", dir, "a6d47c28", "router: z")
	mirrorVerifyShare("uint", "machine_down_during_test: x")
	got := mirrorVerifyNews("uint", "a6d47c28")
	if !strings.Contains(got, "at the done line of the unit's own conversation]\nmachine_down_during_test: x") {
		t.Fatalf("part: %q", got)
	}
	if again := mirrorVerifyNews("uint", "a6d47c28"); again != "" {
		t.Fatalf("given twice: %q", again)
	}
	if own := mirrorVerifyNews("uint", "8c680f2c"); own != "" {
		t.Fatalf("the unit's own conversation had it as its done line's answer: %q", own)
	}
}

// 11/25 12:23:44 the verification begun about 12:16 passed its compile, and embed (b10706e5)
// had written embed_parity.cu's second e2e_embed_main since: what was written while a
// verification ran is named with its report, whose and when, as not in it
func TestWhatWasWrittenWhileAVerificationRanIsNamedWithIt(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	noteMirrorConv("uint", dir, "a3e69c50", "")
	noteMirrorConv("uint", dir, "b10706e5", "embed: the token embedding")
	began := make(chan bool, 1)
	release := make(chan bool, 4)
	var calls int32
	registerMirrorVerify("uint", func() (bool, string) {
		if atomic.AddInt32(&calls, 1) == 1 {
			began <- true
		}
		<-release
		return false, "compile=pass smoke=pass gate=kernel_unported"
	})
	defer registerMirrorVerify("uint", nil)
	MirrorCommand("a3e69c50", func() string { os.WriteFile(filepath.Join(dir, "a.cu"), []byte("1"), 0o644); return "" })
	<-began
	MirrorCommand("b10706e5", func() string {
		os.MkdirAll(filepath.Join(dir, "tests"), 0o755)
		os.WriteFile(filepath.Join(dir, "tests/embed_parity.cu"), []byte("int e2e_embed_main() { return 0; }\n"), 0o644)
		return ""
	})
	release <- true
	deadline := time.Now().Add(5 * time.Second)
	for mirrorVerifierOf("uint").seq < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	v := mirrorVerifierOf("uint")
	v.mu.Lock()
	first := v.report
	v.mu.Unlock()
	release <- true
	if !strings.Contains(first, "[WRITTEN AFTER THIS VERIFICATION BEGAN AT ") ||
		!strings.Contains(first, "1 write(s): tests/embed_parity.cu by embed (conversation b10706e5) at ") {
		t.Fatalf("%q", first)
	}
	for mirrorVerifierOf("uint").seq < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	v.mu.Lock()
	second := v.report
	v.mu.Unlock()
	if strings.Contains(second, "WRITTEN AFTER") {
		t.Fatalf("the verification that ran on them still said them: %q", second)
	}
}

// 11/29 20:14 to 11/30 00:48 each report of kernel_unported, port_map_of_other_unit and
// port_extra on the unit's port map went whole to every part, and generate_driver's commands
// changed the port maps 22 times and src/driver/generate_cli.cpp never: a part is given the
// verdict, the compiler's errors and the gates naming its files, the others by kind; the unit's
// own conversation gets the whole report
func TestAPartIsGivenTheGatesThatNameItsFiles(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	defer registerMirrorVerify("uint", nil)
	dir := t.TempDir()
	registerMirrorVerify("uint", func() (bool, string) { return false, "" })
	noteMirrorConv("uint", dir, "8c680f2c", "")
	noteMirrorConv("uint", dir, "6c9da839", "generate_driver: decode loop")
	noteMirrorPartFiles("uint", map[string][]string{"generate_driver": {"src/driver/generate_cli.cpp"}})
	report := "compile=pass smoke=pass gate=kernel_unported\n" +
		"kernel_unported: 2 file(s): src/ix_gdn.cu (gdn_step_kernel); src/kernels/gpu/moe_native.cu (x)\n" +
		"port_map_of_other_unit: .einsteinOS/port/pcd027bc02f.tsv: 99 line(s) in\n" +
		"entry_stubbed: src/driver/generate_cli.cpp:12 inline int main_entry() { return 0; }\n" +
		"the 3 file(s) this was run on, the only ones the kernel has from you:\na\nb\nc\n"
	noteMirrorVerifyGates("uint", []string{"kernel_unported", "port_map_of_other_unit", "entry_stubbed"})
	mirrorVerifyShare("uint", report)
	got := MirrorCommand("6c9da839", func() string { return "" })
	if !strings.Contains(got, "compile=pass smoke=pass gate=kernel_unported\n") ||
		!strings.Contains(got, "entry_stubbed: src/driver/generate_cli.cpp:12") ||
		strings.Contains(got, "src/ix_gdn.cu") || strings.Contains(got, "pcd027bc02f") ||
		!strings.Contains(got, "2 failed gate(s) whose text names none of this part's files, given to the unit's own conversation: kernel_unported, port_map_of_other_unit\n") ||
		!strings.HasSuffix(got, "the 3 file(s) this was run on, the only ones the kernel has from you:\na\nb\nc\n") {
		t.Fatalf("%q", got)
	}
	// the unit's own conversation is given the whole report once a mirror change's
	// verification has it
	noteMirrorConv("uint", dir, "fb2a8fd3", "")
	if whole := mirrorVerifyNews("uint", "fb2a8fd3"); !strings.Contains(whole, "src/ix_gdn.cu") || !strings.Contains(whole, "pcd027bc02f") {
		t.Fatalf("%q", whole)
	}
}

// 11/29 20:14 to 23:10 the unit's conversation and three parts changed pcd027bc02f's map 24 times,
// 99 lines the verification never counted: a command of any conversation of the unit that
// changes or makes another unit's map has it written back, and is told; its own map is its own
func TestNoConversationOfTheUnitChangesAnotherUnitsMap(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	verified := "a\tb\tc\td\n"
	putTree(t, dir, map[string]string{".einsteinOS/port/pcd027bc02f.tsv": verified, ".einsteinOS/port/uint.tsv": "x\n"})
	noteMirrorConv("uint", dir, "fb2a8fd3", "")
	noteMirrorConv("uint", dir, "9263105f", "generate_driver: loop")
	own := "x\n"
	for _, conv := range []string{"fb2a8fd3", "9263105f"} {
		own += "y-" + conv + "\n" // a row added: the parts add to the unit's map and take none out
		out := MirrorCommand(conv, func() string {
			os.WriteFile(filepath.Join(dir, ".einsteinOS/port/pcd027bc02f.tsv"), []byte(verified+"e\tf\tg\th\n"), 0o644)
			os.WriteFile(filepath.Join(dir, ".einsteinOS/port/u9.tsv"), []byte("new\n"), 0o644)
			os.WriteFile(filepath.Join(dir, ".einsteinOS/port/uint.tsv"), []byte(own), 0o644)
			return ""
		})
		if b, _ := os.ReadFile(filepath.Join(dir, ".einsteinOS/port/pcd027bc02f.tsv")); string(b) != verified {
			t.Fatalf("%s: %q", conv, b)
		}
		if _, err := os.Stat(filepath.Join(dir, ".einsteinOS/port/u9.tsv")); err == nil {
			t.Fatalf("%s: a map of another unit made", conv)
		}
		if b, _ := os.ReadFile(filepath.Join(dir, ".einsteinOS/port/uint.tsv")); string(b) != own {
			t.Fatalf("%s: its own map: %q", conv, b)
		}
		if !strings.Contains(out, ".einsteinOS/port/pcd027bc02f.tsv (a port map of another unit, which the verification reads as the dev branch holds it") {
			t.Fatalf("%s: %q", conv, out)
		}
	}
}

// 12/03 01:50:44 weight_loader appended to src/ilu_gdn_prep.cu kernels the file already defined
// with the same parameters, and the compiles of 01:52:37 and 01:57:49 failed on six
// redefinitions: such a command is written back and told so; an overload with other parameter
// types, or a declaration, is kept
func TestACommandRedefiningAKernelOfTheFileIsWrittenBack(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	orig := "__global__ void _ilu_l2_norm(float* __restrict__ x, int cols, float eps, int /*_tag*/ = 0) {\n  x[0] = 0;\n}\n"
	putTree(t, dir, map[string]string{"src/ilu_gdn_prep.cu": orig})
	noteMirrorConv("uint", dir, "fb2a8fd3", "")
	noteMirrorConv("uint", dir, "0d21b174", "weight_loader: loads")
	p := filepath.Join(dir, "src/ilu_gdn_prep.cu")
	out := MirrorCommand("0d21b174", func() string {
		os.WriteFile(p, []byte(orig+"// ADD-ONLY\n__global__ void _ilu_l2_norm(float* x, int cols, float eps, int _t = 0) {\n  x[1] = 0;\n}\n"), 0o644)
		return ""
	})
	if b, _ := os.ReadFile(p); string(b) != orig {
		t.Fatalf("kept: %q", b)
	}
	if !strings.Contains(out, "src/ilu_gdn_prep.cu (it would define 1 kernel(s) or file-scope variable(s) the file already defines — a kernel with the same parameter types, a variable with the same name in the same namespace — which does not compile: _ilu_l2_norm(float*, int, float, int))") {
		t.Fatalf("%q", out)
	}
	// an overload of other parameter types and a declaration are kept, by the unit's conversation
	more := orig + "__global__ void _ilu_l2_norm(float* x, int cols);\n__global__ void _ilu_l2_norm(double* x, int cols) {\n}\n"
	MirrorCommand("fb2a8fd3", func() string { os.WriteFile(p, []byte(more), 0o644); return "" })
	if b, _ := os.ReadFile(p); string(b) != more {
		t.Fatalf("an overload written back: %q", b)
	}
}

// 12/03 04:14:07 the compile failed on src/core/weights.cpp defining _pkc_wl_gdn_a_log and six
// more static constexpr names a second time: a command defining again a variable the file defines
// at file or namespace scope is written back; the same name in another namespace, or a local of
// a function, is kept
func TestACommandRedefiningAFileScopeVariableIsWrittenBack(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	orig := "namespace baloon {\n[[maybe_unused]] static constexpr const char* _pkc_wl_gdn_a_log = \"linear_attn.A_log\";\nint f() {\n  int n = 0;\n  return n;\n}\n}  // namespace baloon\n"
	putTree(t, dir, map[string]string{"src/core/weights.cpp": orig})
	noteMirrorConv("uint", dir, "fb2a8fd3", "")
	p := filepath.Join(dir, "src/core/weights.cpp")
	out := MirrorCommand("fb2a8fd3", func() string {
		os.WriteFile(p, []byte(orig+"namespace baloon {\n[[maybe_unused]] static constexpr const char* _pkc_wl_gdn_a_log = \"linear_attn.A_log\";\n}\n"), 0o644)
		return ""
	})
	if b, _ := os.ReadFile(p); string(b) != orig || !strings.Contains(out, "which does not compile: baloon::_pkc_wl_gdn_a_log") {
		t.Fatalf("%q\n%q", b, out)
	}
	kept := orig + "namespace other {\nstatic constexpr const char* _pkc_wl_gdn_a_log = \"x\";\n}\nint g() {\n  int n = 1;\n  return n;\n}\n"
	MirrorCommand("fb2a8fd3", func() string { os.WriteFile(p, []byte(kept), 0o644); return "" })
	if b, _ := os.ReadFile(p); string(b) != kept {
		t.Fatalf("written back: %q", b)
	}
}

// 12/03 05:55:01 the end-to-end run, measured while only kernel_unported and kernel_copied failed,
// sat after kernel_copied's text, and a part whose files no gate named was given none of it: each
// part is given the run's heading and verdict, and the run whole when it names one of its files
func TestThePartsAreGivenTheEndToEndRun(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	defer registerMirrorVerify("uint", nil)
	dir := t.TempDir()
	registerMirrorVerify("uint", func() (bool, string) { return false, "" })
	noteMirrorConv("uint", dir, "8c680f2c", "")
	noteMirrorConv("uint", dir, "6c9da839", "generate_driver: decode loop")
	noteMirrorConv("uint", dir, "0d21b174", "weight_loader: loads")
	noteMirrorPartFiles("uint", map[string][]string{"generate_driver": {"src/driver/generate_cli.cpp"}, "weight_loader": {"src/core/weights.cpp"}})
	report := "compile=pass smoke=pass gate=kernel_unported\n" +
		"kernel_unported: 1 file(s): src/ix_gdn.cu (gdn_step_kernel)\n" +
		"kernel_copied: src/ix_shared_expert.cu _ilu_scale_kernel\n" +
		e2ePreviewHead + "kernel_unported, kernel_copied FAIL — the unit does not pass on it]\n" +
		"no rate measured; the evaluation would fail integration_e2e_loader_not_port: no process of the port took in the weights\n" +
		"  pid 7723 build/ref-device: took in 0.00 GiB\n" +
		"src/driver/generate_cli.cpp, in the port the counterpart of the program of the theory's module strata, ran as no executable of the run's processes\n" +
		"the 3 file(s) this was run on, the only ones the kernel has from you:\na\nb\nc\n"
	noteMirrorVerifyGates("uint", []string{"kernel_unported", "kernel_copied"})
	mirrorVerifyShare("uint", report)
	drv := MirrorCommand("6c9da839", func() string { return "" })
	if !strings.Contains(drv, "pid 7723 build/ref-device") || !strings.Contains(drv, "src/driver/generate_cli.cpp, in the port the counterpart") || strings.Contains(drv, "src/ix_gdn.cu") {
		t.Fatalf("generate_driver: %q", drv)
	}
	wl := MirrorCommand("0d21b174", func() string { return "" })
	if !strings.Contains(wl, e2ePreviewHead) || !strings.Contains(wl, "no rate measured; the evaluation would fail integration_e2e_loader_not_port") || strings.Contains(wl, "pid 7723") ||
		!strings.HasSuffix(wl, "the 3 file(s) this was run on, the only ones the kernel has from you:\na\nb\nc\n") {
		t.Fatalf("weight_loader: %q", wl)
	}
}

func TestWhenEachConversationIsGivenTheLatestReportIsKept(t *testing.T) {
	unit := "uheardat"
	registerMirrorVerify(unit, func() (bool, string) { return false, "" })
	t.Cleanup(func() { registerMirrorVerify(unit, nil) })
	if !mirrorHeardAt(unit, "21f8be9f-1aaa-48d2").IsZero() {
		t.Fatal("given before any report")
	}
	mirrorVerifyShare(unit, "integration_wrong_tokens: …")
	before := time.Now()
	if mirrorVerifyNews(unit, "21f8be9f-1aaa-48d2") == "" {
		t.Fatal("the report was not given")
	}
	at := mirrorHeardAt(unit, "21f8be9f-1aaa-48d2")
	if at.Before(before) || time.Since(at) > time.Second {
		t.Fatalf("given at %v", at)
	}
	mirrorVerifyNews(unit, "21f8be9f-1aaa-48d2")
	if mirrorHeardAt(unit, "21f8be9f-1aaa-48d2") != at {
		t.Fatal("the same report given twice moved the time")
	}
}

func TestAFailedCompileGoesWholeOnlyToThePartsWhoseFilesItNames(t *testing.T) {
	unit := "ucompilefilter"
	dir := t.TempDir()
	for _, f := range []string{"src/driver/generate_cli.cpp", "include/baloon/kg_kernels.hpp", "src/rt/concurrent_main.cpp", "src/kernels/gpu/moe_bf16_layer.cu"} {
		os.MkdirAll(filepath.Join(dir, filepath.Dir(f)), 0o755)
		os.WriteFile(filepath.Join(dir, f), []byte("// "+f+"\n"), 0o644)
	}
	registerMirrorVerify(unit, func() (bool, string) { return false, "" })
	t.Cleanup(func() { registerMirrorVerify(unit, nil) })
	own, driver, moe := "b54c6bed-fd2e-4f1d", "f038d8c7-0000-0000", "12e11aa1-0000-0000"
	noteMirrorConv(unit, dir, own, "")
	noteMirrorConv(unit, dir, driver, "driver")
	noteMirrorConv(unit, dir, moe, "moe")
	noteMirrorPartFiles(unit, map[string][]string{"driver": {"src/driver/generate_cli.cpp"}, "moe": {"src/kernels/gpu/moe_bf16_layer.cu"}})
	u := mirrorUnitNamed(unit)
	news := func(conv string) string {
		return mirrorVerifyPartNews(unit, conv, u.partFiles(conv), u.compileFile)
	}
	at0454 := "compile=fail smoke=skipped\n" + compileErrorsHead + " — every 'error:' line of build.sh's whole output]\n" +
		"src/driver/generate_cli.cpp:1158:25: error: use of undeclared identifier 'bf16_round_f32'\n" +
		"                GPU_TRY(bf16_round_f32(D->x, c_.hidden, D->s));\n" +
		"(.text+0x24): undefined reference to `main'\n" +
		"clang-16: error: linker command failed with exit code 1 (use -v to see invocation)\n" +
		"[host] concurrent_main\n" +
		"/usr/bin/ld: concurrent_main.cpp:(.text+0xd2): undefined reference to `baloon::rt::device_count()'\n" +
		"\n[WHOSE FILES THE COMPILER NAMED — measured from its output and the unit's mirror]\n1 file(s):\n"
	mirrorVerifyShare(unit, at0454)
	if got := news(driver); !strings.Contains(got, "bf16_round_f32") {
		t.Fatalf("the driver part, whose file the errors name: %s", got)
	}
	got := news(moe)
	for _, want := range []string{
		"compile=fail smoke=skipped",
		"[THE FAILED COMPILE — its errors name 2 file(s), none of this part's; the unit's own conversation has them whole]\nsrc/driver/generate_cli.cpp (driver), src/rt/concurrent_main.cpp (shared)",
		"1 error line(s) naming no file of the mirror",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("the moe part, %q missing:\n%s", want, got)
		}
	}
	if strings.Contains(got, "bf16_round_f32") {
		t.Fatalf("the moe part was given the driver part's error:\n%s", got)
	}
	at0537 := compileErrorsHead + " — …]\ninclude/baloon/kg_kernels.hpp:42:64: error: redefinition of default argument\n" +
		"cudaError_t bf16_round_f32(float* x, long long n, cudaStream_t s = 0);\n" +
		"include/baloon/kg_kernels.hpp:41:64: note: previous definition is here\n[header] include/baloon/kg_kernels.hpp\n" +
		"In file included from /tmp/baloon_integration_whole/hdr_check.cu:1:\n"
	mirrorVerifyShare(unit, at0537)
	for _, c := range []string{driver, moe} {
		if got := news(c); !strings.Contains(got, "include/baloon/kg_kernels.hpp (shared)") || strings.Contains(got, "redefinition") {
			t.Fatalf("%s, an error in a shared file:\n%s", c, got)
		}
	}
	mirrorVerifyShare(unit, compileErrorsHead+" — …]\n(.text+0x24): undefined reference to `main'\n")
	if got := news(moe); !strings.Contains(got, "undefined reference to `main'") {
		t.Fatalf("errors naming no file of the mirror are given whole:\n%s", got)
	}
}

// 12/07 09:31:07 the compile failed on src/driver/q35_gdn.cu, shared, which the gdn part's
// conversations had rewritten, and gdn was given only that the errors named a shared file: a
// part whose commands changed a shared file the errors name is given them whole, a part that
// did not change it only the line of whose files they name.
func TestAFailedCompileInASharedFileGoesWholeToThePartsThatChangedIt(t *testing.T) {
	unit := "ucompileshared"
	dir := t.TempDir()
	for _, f := range []string{"src/driver/q35_gdn.cu", "include/baloon/q35_gdn.hpp", "src/kernels/gpu/moe_bf16_layer.cu"} {
		os.MkdirAll(filepath.Join(dir, filepath.Dir(f)), 0o755)
		os.WriteFile(filepath.Join(dir, f), []byte("// "+f+"\n"), 0o644)
	}
	registerMirrorVerify(unit, func() (bool, string) { return false, "" })
	t.Cleanup(func() { registerMirrorVerify(unit, nil) })
	own, gdn, moe := "b54c6bed-fd2e-4f1d", "5b1ff658-0000-0000", "12e11aa1-0000-0000"
	noteMirrorConv(unit, dir, own, "")
	noteMirrorConv(unit, dir, gdn, "gdn")
	noteMirrorConv(unit, dir, moe, "moe")
	noteMirrorPartFiles(unit, map[string][]string{"moe": {"src/kernels/gpu/moe_bf16_layer.cu"}})
	u := mirrorUnitNamed(unit)
	u.mu.Lock()
	if !u.base["src/driver/q35_gdn.cu"] {
		u.mu.Unlock()
		t.Fatal("q35_gdn.cu was in the mirror when the conversations began")
	}
	u.writes = append(u.writes, mirrorWrite{File: "src/driver/q35_gdn.cu", Conv: gdn}, mirrorWrite{File: "include/baloon/q35_gdn.hpp", Conv: moe, Removed: true})
	u.mu.Unlock()
	news := func(conv string) string {
		u.mu.Lock()
		files := append(u.partFiles(conv), u.sharedChangedBy(conv)...)
		u.mu.Unlock()
		return mirrorVerifyPartNews(unit, conv, files, u.compileFile)
	}
	at0931 := "compile=fail smoke=skipped\n" + compileErrorsHead + " — every 'error:' line of build.sh's whole output]\n" +
		"src/driver/q35_gdn.cu:1:29: error: unknown type name 'GdnState'\n" +
		"cudaError_t gdn_state_alloc(GdnState& st) {\n"
	mirrorVerifyShare(unit, at0931)
	if got := news(gdn); !strings.Contains(got, "unknown type name 'GdnState'") {
		t.Fatalf("the gdn part, which rewrote the shared file the errors name:\n%s", got)
	}
	if got := news(moe); strings.Contains(got, "GdnState") || !strings.Contains(got, "src/driver/q35_gdn.cu (shared)") {
		t.Fatalf("the moe part, which did not change it:\n%s", got)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if got := u.sharedChangedBy(moe); len(got) != 1 || got[0] != "include/baloon/q35_gdn.hpp" {
		t.Fatalf("a shared file a part removed is one it changed: %v", got)
	}
}

// 12/09 15:25:16 the run's 8 tokens were the implementation's at 5.32 tok/s, and a part's share of
// the run ended at the line saying how long e2e.sh ran: the rate's and the tokens' lines are kept
func TestAPartsShareOfTheRunKeepsItsRateAndWhetherItsTokensAgree(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	defer registerMirrorVerify("urt2", nil)
	dir := t.TempDir()
	registerMirrorVerify("urt2", func() (bool, string) { return false, "" })
	noteMirrorConv("urt2", dir, "b0979ba4", "")
	noteMirrorConv("urt2", dir, "dfeb4bc3", "attn: the decode step")
	noteMirrorPartFiles("urt2", map[string][]string{"attn": {"src/driver/q35_attn.cu"}})
	report := "compile=pass smoke=pass gate=kernel_unported\n" +
		"kernel_unported: 1 file(s): src/kernels/gpu/moe_bf16_layer.cu (bf16_moe_gu_kernel)\n" +
		"kernel_copied: src/x.cu k\n" +
		e2ePreviewHead + "kernel_unported FAIL — the unit does not pass on it]\n" +
		".einsteinOS/verify/u/e2e.sh ran 1m3s; the most of the model a process of it took in: 66.97 GiB of 66.97 GiB\n" +
		fmt.Sprintf(e2ePreviewRateFmt, 5.324880494296607, "tok/s", 1, 8) + ", over the 1.31 s between the runner's first and last \"logits:\" line\n" +
		"  pid 7723 build/generate_cli: took in 66.97 GiB" +
		fmt.Sprintf(e2ePreviewTokensAgreeFmt, 8, "Qwen3_5MoeForCausalLM") + "\n" +
		"the 3 file(s) this was run on, the only ones the kernel has from you:\na\nb\nc\n"
	noteMirrorVerifyGates("urt2", []string{"kernel_unported", "kernel_copied"})
	mirrorVerifyShare("urt2", report)
	got := MirrorCommand("dfeb4bc3", func() string { return "" })
	if !strings.Contains(got, "5.324880494296607 tok/s, measured by the kernel;") ||
		!strings.Contains(got, "the 8 generated token(s) are those the model's implementation generates (Qwen3_5MoeForCausalLM)") ||
		!strings.Contains(got, "e2e.sh ran 1m3s") || strings.Contains(got, "pid 7723") {
		t.Fatalf("%q", got)
	}
}

// 12/22 05:39:08 a command changed 44 files of the mirror, every one a .bc a compile leaves beside
// its source: a command that writes only a build's outputs starts no verification, and is told
// what it wrote is not verified
func TestBuildOutputsWrittenIntoTheMirrorStartNoVerification(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	noteMirrorConv("uint", dir, "572473aa", "")
	noteMirrorConv("uint", dir, "7a003887", "forward: x")
	var calls int32
	registerMirrorVerify("uint", func() (bool, string) {
		atomic.AddInt32(&calls, 1)
		return false, "compile=fail"
	})
	defer registerMirrorVerify("uint", nil)
	out := MirrorCommand("7a003887", func() string {
		os.MkdirAll(filepath.Join(dir, "src/prefill"), 0o755)
		os.WriteFile(filepath.Join(dir, "src/ilu_gdn_prep.bc"), []byte("BC\xc0\xde\x00"), 0o644)
		os.WriteFile(filepath.Join(dir, "src/prefill/gemm.bc"), []byte("BC\xc0\xde\x00"), 0o644)
		os.WriteFile(filepath.Join(dir, "src/ix_gdn.o"), []byte("\x7fELF\x00"), 0o644)
		return "built"
	})
	want := fmt.Sprintf(mirrorBuiltFmt, 3, "2 .bc, 1 .o", "src/, src/prefill/")
	if !strings.Contains(out, want) {
		t.Fatalf("want %q in %q", want, out)
	}
	if strings.Contains(out, "gemm.bc") {
		t.Fatalf("a build's output named: %q", out)
	}
	if v := mirrorVerifierOf("uint"); v.running || v.dirty {
		t.Fatalf("a verification was started for build outputs: running=%v dirty=%v", v.running, v.dirty)
	}
	// a source written beside them starts one, and the outputs are not among what it names
	MirrorCommand("7a003887", func() string {
		os.WriteFile(filepath.Join(dir, "src/ix_gdn.cu"), []byte("x"), 0o644)
		os.WriteFile(filepath.Join(dir, "src/ix_gdn.bc"), []byte("BC\xc0\xde\x00"), 0o644)
		return ""
	})
	deadline := time.Now().Add(5 * time.Second)
	for atomic.LoadInt32(&calls) < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("%d verification(s) for a source written", calls)
	}
}
