package kernel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func linkOutsideWS(t *testing.T) string {
	t.Helper()
	ws := t.TempDir()
	for f, text := range map[string]string{
		"src/native_flash_attn.cu":                      "namespace baloon { namespace attn_kernels {\nint native_flash_attn_step(const FlashArgs& a, void* stream) {\n  return 0;\n}\n} }\n",
		"src/kernels/gpu/flash_short.cu":                "int run(const FlashArgs& a, void* stream) {\n  return native_flash_attn_step(a, stream);\n}\n",
		"src/q2_rows.cu":                                "void q2_rows() {}\n",
		".einsteinOS/port/u52d156705c.tsv":              "a\tb\tsrc/native_flash_attn.cu\n",
		".einsteinOS/port/uintegration01529aaa82b9.tsv": "a\tb\tsrc/kernels/gpu/flash_short.cu\n",
	} {
		p := filepath.Join(ws, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return ws
}

// 12/11 between 12:46 and 13:0x u4decb4e657, u5e0736f9b8, u649794726a and u8d6745405d each failed
// to link three times on baloon::attn_kernels::native_flash_attn_step, written in files of commit
// 0's units, and each attempt was counted against its unit.
func TestALinkFailingOnFunctionsOtherUnitsLinksFailedOnInFilesTheUnitDidNotChangeIsOutsideTheUnit(t *testing.T) {
	ws := linkOutsideWS(t)
	const fn = "baloon::attn_kernels::native_flash_attn_step"
	out := "flash_short.cu:(.text+0x1f): undefined reference to `" + fn + "(baloon::FlashArgs const&, void*)'\ncollect2: error: ld returned 1 exit status\n"
	undefinedSeenMu.Lock()
	saved := undefinedSeen
	undefinedSeen = map[string]map[string]time.Time{}
	undefinedSeenMu.Unlock()
	defer func() { undefinedSeenMu.Lock(); undefinedSeen = saved; undefinedSeenMu.Unlock() }()

	// the first unit whose link fails on it: no other unit's did
	undefinedElsewhere("u649794726a", []string{fn}, time.Date(2026, 12, 11, 12, 46, 25, 0, time.UTC))
	if text, _ := linkOutsideUnit(ws, "u649794726a", []string{"src/q2_rows.cu"}, out); text != "" {
		t.Fatalf("no other unit failed on it: %s", text)
	}
	// the second: another unit's link failed on it too, and its changes touch neither file
	undefinedElsewhere("u5e0736f9b8", []string{fn}, time.Date(2026, 12, 11, 12, 51, 26, 0, time.UTC))
	text, files := linkOutsideUnit(ws, "u5e0736f9b8", []string{"src/q2_rows.cu"}, out)
	for _, w := range []string{fn, "u649794726a at 12:46:25", "src/native_flash_attn.cu:2", "u52d156705c", "src/kernels/gpu/flash_short.cu:2", "uintegration01529aaa82b9"} {
		if !strings.Contains(text, w) {
			t.Errorf("%q not in:\n%s", w, text)
		}
	}
	if strings.Join(files, " ") != "src/kernels/gpu/flash_short.cu src/native_flash_attn.cu" {
		t.Errorf("files: %v", files)
	}
	// a unit whose changes write in one of the files: the failure may be its own
	if text, _ := linkOutsideUnit(ws, "u5e0736f9b8", []string{"src/kernels/gpu/flash_short.cu"}, out); text != "" {
		t.Errorf("its own file changed: %s", text)
	}
	var res VerifyResult
	linkGate(&res, ws, "u5e0736f9b8", []string{"src/q2_rows.cu"}, out)
	if res.Gate != GateLinkOutsideUnit || !gateOutsideUnit(res.Gate) || !preverifyMayEnd(false, res.Gate) {
		t.Errorf("gate %q: outside the unit %v", res.Gate, gateOutsideUnit(res.Gate))
	}
	p := &DevPlan{}
	p.Fail("u5e0736f9b8", DevFailure{Kind: GateLinkOutsideUnit})
	if p.FixAttempts["u5e0736f9b8"] != 0 {
		t.Errorf("counted against the unit: %d", p.FixAttempts["u5e0736f9b8"])
	}
}

// the run stops on it, as on any gate outside the unit, saying it is the tree's link and not the
// unit's: 12/11 four units spent three attempts each on it.
func TestARunStopsOnALinkOutsideTheUnitSayingItIsTheTrees(t *testing.T) {
	p := &DevPlan{}
	u := DevPlanNode{ID: "u5e0736f9b8"}
	p.Fail(u.ID, DevFailure{Kind: GateLinkOutsideUnit, Text: "link_outside_unit: …", BaseRef: "einsteinOS/dev-3b59928b8f-wip-u5e0736f9b8"})
	r := &devRun{plan: p, repo: "Niko1221/Strata", branch: "einsteinOS/dev-3b59928b8f"}
	err, requeue := r.afterUnit(unitResult{unit: u})
	if err == nil || requeue {
		t.Fatalf("the run went on: %v %v", err, requeue)
	}
	if !strings.Contains(err.Error(), "not the unit") || !strings.Contains(err.Error(), "fix the tree's link") {
		t.Errorf("stop: %v", err)
	}
}

// 12/12 u5e0736f9b8 changed .einsteinOS/verify/pd9efd3692a/build.sh and was held outside the unit
// at 00:09:54; u8d6745405d changing that build.sh and the integration unit's passed its link of
// the same function at 00:56:07, u4decb4e657 the same at 01:16:33.
func TestALinkFailingWhileTheUnitChangedABuildScriptIsTheUnits(t *testing.T) {
	ws := linkOutsideWS(t)
	const fn = "baloon::attn_kernels::native_flash_attn_step"
	out := "flash_short.cu:(.text+0x3d2): undefined reference to `" + fn + "(baloon::FlashArgs const&, void*)'\n"
	undefinedSeenMu.Lock()
	saved := undefinedSeen
	undefinedSeen = map[string]map[string]time.Time{fn: {"u8d6745405d": time.Date(2026, 12, 11, 23, 47, 50, 0, time.UTC)}}
	undefinedSeenMu.Unlock()
	defer func() { undefinedSeenMu.Lock(); undefinedSeen = saved; undefinedSeenMu.Unlock() }()
	for _, f := range []string{".einsteinOS/verify/pd9efd3692a/build.sh", "src/CMakeLists.txt", "Makefile", "cmake/flags.cmake"} {
		if text, _ := linkOutsideUnit(ws, "u5e0736f9b8", []string{"src/q2_rows.cu", f}, out); text != "" {
			t.Errorf("changed %s: held outside the unit", f)
		}
	}
	if text, _ := linkOutsideUnit(ws, "u5e0736f9b8", []string{"src/q2_rows.cu", ".einsteinOS/verify/u5e0736f9b8/test.sh"}, out); text == "" {
		t.Error("a test script changed only: not held outside the unit")
	}
}

// 12/12 u8d6745405d's link of native_flash_attn_step, failed at 23:47:50, passed at 00:56:07: from
// then the same failure in another unit is not the tree's, a unit having fixed it.
func TestALinkFailingOnAFunctionAnotherUnitsLinkPassedSinceIsNotOutsideTheUnit(t *testing.T) {
	ws := linkOutsideWS(t)
	const fn = "baloon::attn_kernels::native_flash_attn_step"
	out := "flash_short.cu:(.text+0x3d2): undefined reference to `" + fn + "(baloon::FlashArgs const&, void*)'\n"
	undefinedSeenMu.Lock()
	saved, savedP := undefinedSeen, undefinedPassed
	undefinedSeen, undefinedPassed = map[string]map[string]time.Time{}, map[string]map[string]linkPass{}
	undefinedSeenMu.Unlock()
	defer func() {
		undefinedSeenMu.Lock()
		undefinedSeen, undefinedPassed = saved, savedP
		undefinedSeenMu.Unlock()
	}()

	undefinedElsewhere("u8d6745405d", []string{fn}, time.Date(2026, 12, 11, 23, 47, 50, 0, time.UTC))
	undefinedElsewhere("u4decb4e657", []string{fn}, time.Date(2026, 12, 11, 23, 58, 0, 0, time.UTC))
	undefinedElsewhere("u5e0736f9b8", []string{fn}, time.Date(2026, 12, 12, 0, 9, 54, 0, time.UTC))
	if text, _ := linkOutsideUnit(ws, "u5e0736f9b8", []string{"src/q2_rows.cu"}, out); text == "" {
		t.Fatal("before any passed: not held outside")
	}
	undefinedLinkPassed("u8d6745405d", []string{".einsteinOS/verify/pd9efd3692a/build.sh"}, time.Date(2026, 12, 12, 0, 56, 7, 0, time.UTC))
	if got := undefinedPassedOthers("u5e0736f9b8", fn); len(got) != 1 || got[0] != "u8d6745405d" {
		t.Fatalf("passed: %v", got)
	}
	if text, _ := linkOutsideUnit(ws, "u5e0736f9b8", []string{"src/q2_rows.cu"}, out); text != "" {
		t.Errorf("another unit's link passed since: held outside the unit:\n%s", text)
	}
	if others := undefinedOthers("u5e0736f9b8", fn); len(others) != 1 || !strings.Contains(others[0], "u4decb4e657") {
		t.Errorf("a unit whose link passed still listed as failing: %v", others)
	}
}

// 12/12 u5e0736f9b8's link of native_flash_attn_step was failing still at 01:17, after
// u8d6745405d's had passed at 00:56:07 with its changes to two build.sh files it was not given.
func TestAFailedLinkIsGivenTheChangesWithWhichAnotherUnitsLinkOfTheSameFunctionPassed(t *testing.T) {
	const fn = "baloon::attn_kernels::native_flash_attn_step"
	out := "flash_short.cu:(.text+0x3d2): undefined reference to `" + fn + "(baloon::FlashArgs const&, void*)'\n"
	undefinedSeenMu.Lock()
	saved, savedP := undefinedSeen, undefinedPassed
	undefinedSeen, undefinedPassed = map[string]map[string]time.Time{}, map[string]map[string]linkPass{}
	undefinedSeenMu.Unlock()
	defer func() {
		undefinedSeenMu.Lock()
		undefinedSeen, undefinedPassed = saved, savedP
		undefinedSeenMu.Unlock()
	}()
	if got := undefinedPassedNear("u5e0736f9b8", out); got != "" {
		t.Fatalf("none passed: %q", got)
	}
	undefinedElsewhere("u8d6745405d", []string{fn}, time.Date(2026, 12, 11, 23, 47, 50, 0, time.UTC))
	undefinedLinkPassed("u8d6745405d", []string{".einsteinOS/verify/pd9efd3692a/build.sh", ".einsteinOS/verify/uintegration01529aaa82b9/build.sh"}, time.Date(2026, 12, 12, 0, 56, 7, 0, time.UTC))
	got := undefinedPassedNear("u5e0736f9b8", out)
	for _, w := range []string{fn, "u8d6745405d", "00:56:07", ".einsteinOS/verify/pd9efd3692a/build.sh", ".einsteinOS/verify/uintegration01529aaa82b9/build.sh"} {
		if !strings.Contains(got, w) {
			t.Errorf("%q not in:\n%s", w, got)
		}
	}
	if undefinedPassedNear("u8d6745405d", out) != "" {
		t.Error("a unit is given its own passed link")
	}
}

// 12/12 00:09:54 the gate's text gave tests/gpu_unit_verify_attn/test_verify_attn_gpu.cu twice, once
// for line 383 and once for 397, its owners repeated.
func TestTheLinkGateGivesEachFileOnceWithEveryLineWritingTheFunction(t *testing.T) {
	ws := linkOutsideWS(t)
	p := filepath.Join(ws, "tests", "gpu_unit_verify_attn", "test_verify_attn_gpu.cu")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte("void a() {\n  native_flash_attn_step(x, s);\n  native_flash_attn_step(y, s);\n}\n"), 0o644)
	const fn = "baloon::attn_kernels::native_flash_attn_step"
	out := "undefined reference to `" + fn + "(baloon::FlashArgs const&, void*)'\n"
	undefinedSeenMu.Lock()
	saved, savedP := undefinedSeen, undefinedPassed
	undefinedSeen, undefinedPassed = map[string]map[string]time.Time{fn: {"u8d6745405d": time.Now()}}, map[string]map[string]linkPass{}
	undefinedSeenMu.Unlock()
	defer func() {
		undefinedSeenMu.Lock()
		undefinedSeen, undefinedPassed = saved, savedP
		undefinedSeenMu.Unlock()
	}()
	text, _ := linkOutsideUnit(ws, "u5e0736f9b8", nil, out)
	if n := strings.Count(text, "test_verify_attn_gpu.cu"); n != 1 {
		t.Fatalf("the file given %d times:\n%s", n, text)
	}
	if !strings.Contains(text, "test_verify_attn_gpu.cu:2,3 ") {
		t.Errorf("its lines not given together:\n%s", text)
	}
}
