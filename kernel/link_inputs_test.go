package kernel

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 12/16 18:23 to 20:43 forty verifications of uintegratione5509707730d failed on
// generate_cli.cpp's undefined references while src/model/gen_mb_impl.cpp, which defines
// gen_mb_load_, was compiled by no command of build.sh: a real build under the probe, with
// one definition never compiled, one compiled and left out of the link, one compiled under an
// #ifdef the build does not define, and a function of the same name in another namespace.
func TestALinkIsToldWhatBuildShDidWithTheFilesThatDefineWhatItMissed(t *testing.T) {
	for _, c := range []string{"cc", "g++", "nm"} {
		if _, err := exec.LookPath(c); err != nil {
			t.Skip("no " + c)
		}
	}
	withProbeDir(t)
	withKeepRoot(t)
	realRunner(t)
	t.Setenv("EINSTEINOS_FRESH_BUILD", "")
	unit := "ulink_inputs_test"
	ws := filepath.Join(os.TempDir(), "einsteinos_verify_"+unit)
	os.RemoveAll(ws)
	defer os.RemoveAll(ws)
	build, test := devVerifyScripts(unit)
	put := func(rel, s string) {
		p := filepath.Join(ws, filepath.FromSlash(rel))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(s), 0o755)
	}
	put("src/driver/generate_cli.cpp", `namespace baloon { namespace model_backend {
void load(const char* dir, int maxctx);
void reset();
} }
extern "C" void gen_mb_load_(const char* dir, int maxctx);
namespace tok { int load(int x); }
int main() { baloon::model_backend::load("m", 1); baloon::model_backend::reset(); gen_mb_load_("m", 1); return tok::load(0); }
`)
	put("src/model/gen_mb_impl.cpp", "extern \"C\" void gen_mb_load_(const char* dir, int maxctx) { (void)dir; (void)maxctx; }\n")
	put("src/model/model_backend.cpp", "namespace baloon { namespace model_backend {\nvoid load(const char* dir, int maxctx)\n{\n  (void)dir; (void)maxctx;\n}\n} }\n")
	put("src/model/model_reset.cpp", "namespace baloon { namespace model_backend {\n#ifdef BALOON_GENERATE_MODEL_LIBRARY\nvoid reset() { }\n#endif\nint unused = 0;\n} }\n")
	put("src/tok/tokenizer.cpp", "namespace tok { int load(int x) { return x; } }\n")
	put(build, `set -e
mkdir -p build
g++ -c src/driver/generate_cli.cpp -o build/generate_cli.o
g++ -c src/model/model_backend.cpp -o build/model_backend.o
g++ -c src/model/model_reset.cpp -o build/model_reset.o
g++ -c src/tok/tokenizer.cpp -o build/tokenizer.o
g++ build/generate_cli.o build/model_reset.o build/tokenizer.o -o build/generate_cli
`)
	put(test, "true\n")

	r := runUnitVerifyAlone(ws, unit, "", UnitRequirements{}, nil, time.Minute, time.Minute)
	if r.Compile != "fail" {
		t.Fatalf("compile %q: %s", r.Compile, r.BuildOut)
	}
	out := r.BuildOut
	i := strings.Index(out, "[WHAT build.sh DID WITH THE FILES")
	if i < 0 {
		t.Fatalf("no section:\n%s", out)
	}
	sec := out[i:]
	if j := strings.Index(sec[1:], "\n["); j >= 0 {
		sec = sec[:j+1]
	}
	t.Log(sec)
	for _, want := range []string{
		"gen_mb_load_: defined at src/model/gen_mb_impl.cpp:1 — no process of build.sh read this file, so it is compiled into nothing",
		"baloon::model_backend::load: defined at src/model/model_backend.cpp:2 — compiled into build/model_backend.o; the link that read build/generate_cli.o did not read it",
		"baloon::model_backend::reset: defined at src/model/model_reset.cpp:3 — compiled into build/model_reset.o, which the link read, and build/model_reset.o holds no definition of it",
	} {
		if !strings.Contains(sec, want) {
			t.Errorf("missing %q in:\n%s", want, sec)
		}
	}
	// the tokenizer's load is another namespace's, and nothing is said of it
	if strings.Contains(sec, "tokenizer.cpp") {
		t.Errorf("another namespace's load listed:\n%s", sec)
	}
}

// Declarations, calls and a body on the next line, as a definition is told apart from them.
func TestALinkDefinitionIsTheNameItsParametersAndABody(t *testing.T) {
	w := linkWanted{base: "baloon::model_backend::forward_step", scope: "model_backend", last: "forward_step"}
	src := "namespace baloon { namespace model_backend {\n" +
		"void forward_step(const int* t, int n);\n" + // a declaration
		"int x = forward_step(t, n);\n" + // a call
		"void forward_step(const int* t, int n)\n{\n}\n" + // the definition
		"} }\n"
	if got := linkDefinitionIn(src, w); got != 4 {
		t.Fatalf("line %d", got)
	}
	if got := linkDefinitionIn("namespace other {\nvoid forward_step(int n) { }\n}\n", w); got != 0 {
		t.Fatalf("another namespace: line %d", got)
	}
	if got := linkDefinitionIn("void baloon::model_backend::forward_step(const int* t, int n) { run(t, n); }\n", w); got != 1 {
		t.Fatalf("qualified one-liner: line %d", got)
	}
	for in, want := range map[string]string{"build/a.o": "build/a.o", "build/a.o-1a2b": "build/a.o", "build/.obj/x-150c.o.tmp": "build/.obj/x-150c.o", "src/a.cpp": "", "build/a.obj": "build/a.obj"} {
		if got := linkObjectOf(in); got != want {
			t.Errorf("linkObjectOf(%q) = %q, want %q", in, got, want)
		}
	}
}
