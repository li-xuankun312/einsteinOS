package kernel

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The files a verdict names are matched to the unit that wrote them (its port map) or whose
// measured sources they are; 11/08 unit pf7b804cf95's three verdicts named files of
// u41e2bf114f and u4decb4e657.
func TestAReviewsFilesAreMatchedToTheUnitThatOwnsThem(t *testing.T) {
	ws := t.TempDir()
	os.MkdirAll(filepath.Join(ws, filepath.Dir(PortMapPath("x"))), 0o755)
	os.WriteFile(filepath.Join(ws, PortMapPath("u41e2bf114f")),
		[]byte("src/prefill/kernels.cu\tkv_append\tsrc/prefill/kernels.cu\tkv_append\nsrc/prefill/prefill.cpp\tbytes_needed\tsrc/prefill/prefill_host.cpp\tbytes_needed\n"), 0o644)
	os.WriteFile(filepath.Join(ws, PortMapPath("u4decb4e657")),
		[]byte("src/kernels/cuda/gr.cu\tgr_norm\tsrc/kernels/gpu/gr_core.cu\tgr_norm\n"), 0o644)
	git := func(args ...string) {
		c := exec.Command("git", args...)
		c.Dir = ws
		c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q", "-b", "dev-x")
	git("add", "-A")
	git("commit", "-qm", "maps")
	// the maps are read from the branch, not from the working tree
	os.RemoveAll(filepath.Join(ws, filepath.Dir(PortMapPath("x"))))
	written := portMapOwners(ws, "dev-x")
	if got := written["src/prefill/kernels.cu"]; len(got) != 1 || got[0] != "u41e2bf114f" {
		t.Fatalf("port map owners: %v", written)
	}

	verdict := "FAIL: gr_norm (src/kernels/gpu/gr_core.cu) normalizes jointly over all 4 streams, and kv_append in src/prefill/kernels.cu writes f32 scales; include/strata/prefill/gemm.hpp is fine"
	sources := map[string][]string{"pf7b804cf95": {"include/strata/prefill/gemm.hpp", "include/strata/prefill/kernels.hpp"}}
	owners := reviewOwners(verdict, written, sources)
	if len(owners) != 3 || owners["src/kernels/gpu/gr_core.cu"][0] != "u4decb4e657" || owners["include/strata/prefill/gemm.hpp"][0] != "pf7b804cf95" {
		t.Fatalf("owners: %v", owners)
	}
	blames := reviewBlames("pf7b804cf95", owners)
	if strings.Join(blames, ",") != "u41e2bf114f,u4decb4e657" {
		t.Fatalf("blames: %v", blames)
	}
	if b := reviewBlames("pf7b804cf95", reviewOwners("FAIL: include/strata/prefill/gemm.hpp is wrong", written, sources)); len(b) != 0 {
		t.Fatalf("its own file blames nobody: %v", b)
	}
	if n := len(reviewPaths("FAIL: the test only checks chunk-invariance")); n != 0 {
		t.Fatalf("a verdict naming no file: %d", n)
	}
}

// A verdict that names no file is attributed by the definition it names: the unit whose
// written file holds that definition's body. The port map lines and file text are the ones on
// zeng-bin3123/baloon einsteinOS/dev-3b59928b8f (11/08).
func TestAVerdictWithoutAPathIsAttributedByTheDefinitionItNames(t *testing.T) {
	entries := []portMapEntry{
		{Unit: "pf7b804cf95", File: "include/baloon/prefill_kernels_api.hpp", Sym: "gr_norm"},
		{Unit: "u41e2bf114f", File: "src/prefill/kernels.cu", Sym: "gr_norm"},
		{Unit: "u4decb4e657", File: "src/kernels/gpu/gr_core.cu", Sym: "gr_norm_kernel"},
	}
	files := map[string]string{
		"include/baloon/prefill_kernels_api.hpp": "int gr_norm(const float* x, float* out, int T, float eps);                                  // rms over the 4 streams of a token\n",
		"src/prefill/kernels.cu":                 "int gr_norm(const float* x, float* out, int T, float eps) {\n    if (!x || !out || T <= 0) return -1;\n    gr_norm_kernel<<<(unsigned)T, 256>>>(x, out, eps);\n",
		"src/kernels/gpu/gr_core.cu":             "__global__ void gr_norm_kernel(const float* x, float* out, float eps) {\n}\n",
	}
	verdict := "gr_norm normalizes jointly over all 4 streams (D=10240) but theory/decode reference norm each stream row (N=2560) separately, and the unit test cannot detect it"
	if p := reviewPaths(verdict); len(p) != 0 {
		t.Fatalf("the verdict names no file: %v", p)
	}
	owners := reviewSymbolOwners(verdict, entries, func(f string) string { return files[f] })
	if len(owners) != 1 || len(owners["src/prefill/kernels.cu"]) != 1 || owners["src/prefill/kernels.cu"][0] != "u41e2bf114f" {
		t.Fatalf("owners: %v", owners)
	}
	if b := reviewBlames("pf7b804cf95", owners); len(b) != 1 || b[0] != "u41e2bf114f" {
		t.Fatalf("blames: %v", b)
	}
}

// 12/10 12:17:42 the integration unit's verdict named no file and no definition; its word
// "commit" was taken for the commit of src/core/verify.cpp, written by unit u52d156705c, which
// was reopened. A word of prose names a definition only when the verdict writes it as code; a
// name only code has is still attributed.
func TestAWordOfProseInAVerdictIsNotTakenForADefinition(t *testing.T) {
	entries := []portMapEntry{
		{Unit: "u52d156705c", File: "src/core/verify.cpp", Sym: "commit"},
		{Unit: "u41e2bf114f", File: "src/prefill/kernels.cu", Sym: "gr_norm"},
	}
	files := map[string]string{
		"src/core/verify.cpp":    "int commit(Window* w, int n) {\n    return w->accept(n);\n}\n",
		"src/prefill/kernels.cu": "int gr_norm(const float* x, float* out, int T, float eps) {\n    return 0;\n}\n",
	}
	read := func(f string) string { return files[f] }
	verdict := "dev session only hand-edited the port map and build.sh (no code ported, unmeasured/duplicated mappings, commit never pushed or verified by the kernel, and an attempt to use withheld push credentials)"
	if owners := reviewSymbolOwners(verdict, entries, read); len(owners) != 0 {
		t.Fatalf("a verdict of prose was attributed to %v", owners)
	}
	for _, v := range []string{
		"`commit` accepts n tokens without checking the window's bound",
		"commit() accepts n tokens without checking the window's bound",
		"Window::commit accepts n tokens without checking the window's bound",
	} {
		if owners := reviewSymbolOwners(v, entries, read); len(owners["src/core/verify.cpp"]) != 1 {
			t.Fatalf("%q writes commit as code: owners %v", v, owners)
		}
	}
	if owners := reviewSymbolOwners("gr_norm normalizes jointly over all 4 streams", entries, read); len(owners["src/prefill/kernels.cu"]) != 1 {
		t.Fatalf("a name only code has: owners %v", owners)
	}
}

// 12/24 21:56:07 p30f89d64e6's review found its own tests/k22_core_port/test_core_port.cpp vacuous,
// naming no file and the definitions the test calls; the definitions' port map was uc6b177ad17's,
// which was reopened, and p30f89d64e6 passed. A verdict on the unit's own test is the unit's.
func TestAVerdictOnTheUnitsOwnTestIsTheUnits(t *testing.T) {
	verdict := "FAIL: unit test is vacuous for block_layer/pre/post, `layer_fused_gr`, `layer_verify_compatible` (always-true checks) and never calls `moe_layer`; gutting all four still yields 144/144 PASSED"
	own := []string{".einsteinOS/port/p30f89d64e6.tsv", "tests/k22_core_port/test_core_port.cpp"}
	scripts := "clang++ -Iinclude tests/k22_core_port/test_core_port.cpp src/core/layer.cpp -o t\n./t\n"
	files := map[string]string{"tests/k22_core_port/test_core_port.cpp": "int main(){ CHECK(layer_fused_gr(cfg, 3) || true); }"}
	read := func(f string) string { return files[f] }
	got := reviewOwnTests(verdict, own, scripts, read)
	if len(got) != 1 || got[0] != "tests/k22_core_port/test_core_port.cpp" {
		t.Fatalf("%v", got)
	}
	// a verdict naming the test file by path
	if got := reviewOwnTests("FAIL: tests/k22_core_port/test_core_port.cpp checks nothing", own, scripts, func(string) string { return "" }); len(got) != 1 {
		t.Fatalf("by path: %v", got)
	}
	// a file the unit wrote that its scripts do not name, or a verdict on another definition: not its test
	if got := reviewOwnTests(verdict, own, "clang++ src/x.cpp", read); len(got) != 0 {
		t.Fatalf("not in its scripts: %v", got)
	}
	if got := reviewOwnTests("FAIL: `gr_norm` divides by zero", own, scripts, read); len(got) != 0 {
		t.Fatalf("another definition: %v", got)
	}
}
