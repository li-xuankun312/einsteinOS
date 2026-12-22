package kernel

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 11/25 22:50:31 router_top10_parity.cu:44 "use of undeclared identifier 'ix_router_top10_wave'"
// with #include "ix_router_top10_wave.cu" 67 lines before: where the name is written and the #if
// standing over it are given
func TestWhereAnUndeclaredNameIsWrittenIsGiven(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		"src/ix_router_top10_wave.cu": "#include <cuda.h>\n" +
			"#ifdef __ILUVATAR_WAVE64__\n" +
			"cudaError_t ix_router_top10_wave(const float* lg, int n) { return cudaSuccess; }\n" +
			"#endif\n",
		"tests/k39_integration/router_top10_parity.cu": "#include \"ix_router_top10_wave.cu\"\n" +
			"// ix_router_top10_wave(x) in a comment\n" +
			"int main() { return 0; }\n",
	})
	out := "tests/k39_integration/router_top10_parity.cu:44:8: error: use of undeclared identifier 'ix_router_top10_wave'\n" +
		"    ok(ix_router_top10_wave(d_lg, 1, NE, K, d_ids_wave, d_wt_wave) == cudaSuccess && sync_ok(),\n"
	got := undeclaredNear(ws, out)
	for _, want := range []string{
		"  ix_router_top10_wave:\n",
		"    src/ix_router_top10_wave.cu:3: cudaError_t ix_router_top10_wave(const float* lg, int n) { return cudaSuccess; }\n",
		"      under ifdef __ILUVATAR_WAVE64__\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "in a comment") || strings.Contains(got, "#include") {
		t.Fatalf("a comment or the include given as a definition:\n%s", got)
	}
	// a name nothing writes
	if got := undeclaredNear(ws, "a.cu:1:1: error: use of undeclared identifier 'nowhere_at_all'\n"); !strings.Contains(got, "no source of the workspace writes nowhere_at_all") {
		t.Fatalf("%s", got)
	}
	if undeclaredNear(ws, "a.cu:1:1: error: something else\n") != "" {
		t.Fatal("no undeclared identifier, something said")
	}
}

// 12/07 09:47:40 the text said no source of the workspace writes GDN_HV, a constant, only
// "GDN_HV(" having been looked for; 09:31:07 "unknown type name 'GdnState'" was not looked up.
func TestANameDeclaredAsNoFunctionIsFoundWhereItIsWritten(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		"include/baloon/q35_model.hpp": "#pragma once\nconstexpr int GDN_HV = 32;\n#define GDN_S 128\nstruct GdnState {\n  float* conv;\n};\nusing GdnPtr = GdnState*;\nenum Kind { GDN_QKV = 8192, OTHER };\ntypedef unsigned short GdnBf16;\nstatic const size_t GDN_VDIM{4096};\n",
		"src/driver/q35_gdn.cu":        "constexpr int GDN_AB = 2 * GDN_HV; // GDN_S\nint x = GDN_HV == 3;\nint f() { return GDN_HV; }\n  return GDN_HV;\n",
	})
	out := "include/baloon/q35_gdn.hpp:15:28: error: use of undeclared identifier 'GDN_HV'\n" +
		"src/driver/q35_gdn.cu:1:29: error: unknown type name 'GdnState'\n" +
		"src/driver/q35_gdn.cu:3:39: error: use of undeclared identifier 'GDN_S'\n" +
		"src/driver/q35_gdn.cu:4:39: error: use of undeclared identifier 'GDN_QKV'\n" +
		"src/driver/q35_gdn.cu:4:59: error: use of undeclared identifier 'GdnPtr'\n" +
		"src/driver/q35_gdn.cu:5:59: error: use of undeclared identifier 'GdnBf16'\n"
	got := undeclaredNear(ws, out)
	for _, w := range []string{
		"  GDN_HV:\n    include/baloon/q35_model.hpp:2: constexpr int GDN_HV = 32;\n      it is declared there, not used\n  GdnState:",
		"  GdnState:\n    include/baloon/q35_model.hpp:4: struct GdnState {",
		"include/baloon/q35_model.hpp:3: #define GDN_S 128",
		"include/baloon/q35_model.hpp:8: enum Kind { GDN_QKV = 8192, OTHER };",
		"include/baloon/q35_model.hpp:7: using GdnPtr = GdnState*;",
		"include/baloon/q35_model.hpp:9: typedef unsigned short GdnBf16;",
	} {
		if !strings.Contains(got, w) {
			t.Fatalf("missing %q in:\n%s", w, got)
		}
	}
	if strings.Contains(got, "q35_gdn.cu:1: constexpr int GDN_AB") || strings.Contains(got, "q35_gdn.cu:2:") || strings.Contains(got, "q35_gdn.cu:3:") || strings.Contains(got, "q35_gdn.cu:4:") {
		t.Fatalf("a use was taken for where the name is written:\n%s", got)
	}
	if !strings.Contains(undeclaredNear(ws, "a.cu:1:1: error: use of undeclared identifier 'GDN_NONE'\n"), "no source of the workspace writes GDN_NONE outside a comment") {
		t.Fatal("a name written nowhere")
	}
	if got := defsOfName(ws, "GDN_VDIM"); len(got) != 1 {
		t.Fatalf("a brace-initialized constant: %+v", got)
	}
}

// 12/07 09:31:07 q35_gdn.cu failed on GdnState and GDN_* names after the gdn part had rewritten
// it: the lines that wrote them when the conversations began, and are gone, are said, with whose
// commands changed the file.
func TestANameTakenOutOfTheMirrorSinceTheConversationsBeganIsSaid(t *testing.T) {
	unit := "uonce"
	dir := t.TempDir()
	putTree(t, dir, map[string]string{
		"src/driver/q35_gdn.cu":      "// q35_gdn.cu\nconstexpr int GDN_HV = 32;\nstruct GdnState { float* conv; };\nint keep = 1;\n",
		"include/baloon/q35_gdn.hpp": "#pragma once\n",
	})
	gdn := "5b1ff658-0000-0000"
	noteMirrorConv(unit, dir, "b54c6bed-own", "")
	noteMirrorConv(unit, dir, gdn, "gdn")
	t.Cleanup(func() {
		mirrorUnitsMu.Lock()
		delete(mirrorUnits, unit)
		mirrorUnitsMu.Unlock()
	})
	os.WriteFile(filepath.Join(dir, "src/driver/q35_gdn.cu"), []byte("cudaError_t gdn_state_alloc(GdnState& st) { return 0; }\nint keep = 1;\n"), 0o644)
	u := mirrorUnitNamed(unit)
	u.mu.Lock()
	u.writes = append(u.writes, mirrorWrite{File: "src/driver/q35_gdn.cu", Conv: gdn})
	u.mu.Unlock()
	out := "src/driver/q35_gdn.cu:1:29: error: unknown type name 'GdnState'\n" +
		"include/baloon/q35_gdn.hpp:15:28: error: use of undeclared identifier 'GDN_HV'\n" +
		"x.cu:1:1: error: use of undeclared identifier 'keep'\n"
	got := undeclaredOnceWritten(unit, out)
	for _, w := range []string{
		"[WHERE THE NAMES THE COMPILER CALLS UNDECLARED WERE WRITTEN WHEN THE UNIT'S CONVERSATIONS BEGAN, AND ARE NO LONGER",
		"  GdnState:\n    src/driver/q35_gdn.cu:3: struct GdnState { float* conv; }; — changed since by gdn (conversation 5b1ff658)",
		"  GDN_HV:\n    src/driver/q35_gdn.cu:2: constexpr int GDN_HV = 32; — changed since by gdn (conversation 5b1ff658)",
	} {
		if !strings.Contains(got, w) {
			t.Fatalf("missing %q in:\n%s", w, got)
		}
	}
	if strings.Contains(got, "keep") {
		t.Fatalf("a line the file still holds was said:\n%s", got)
	}
	if undeclaredOnceWritten("uno-such-unit", out) != "" {
		t.Fatal("a unit with no mirror")
	}
}

// 12/07 10:34:41 q35_gdn.hpp:15 used GDN_HV, written at q35_gdn.hpp:30, and the text did not say
// that 30 comes after 15.
func TestANameWrittenAfterTheLineThatUsesItIsSaidToComeAfter(t *testing.T) {
	ws := t.TempDir()
	hdr := strings.Repeat("// pad\n", 14) + "constexpr int GDN_AB = 2 * GDN_HV;\n" + strings.Repeat("// pad\n", 14) + "constexpr int GDN_HV = 32;\n"
	putTree(t, ws, map[string]string{"include/baloon/q35_gdn.hpp": hdr, "include/baloon/other.hpp": "constexpr int GDN_HV = 32;\n"})
	got := undeclaredNear(ws, "include/baloon/q35_gdn.hpp:15:28: error: use of undeclared identifier 'GDN_HV'\nconstexpr int GDN_AB = 2 * GDN_HV;\n")
	if !strings.Contains(got, "    include/baloon/q35_gdn.hpp:30: constexpr int GDN_HV = 32;\n      line 30 of the same file comes after line 15, where the compiler calls it undeclared\n") {
		t.Fatalf("%s", got)
	}
	if strings.Count(got, "comes after") != 1 {
		t.Fatalf("another file's line was said to come after:\n%s", got)
	}
	// the same name written before its use: nothing said
	putTree(t, ws, map[string]string{"include/baloon/q35_gdn.hpp": "constexpr int GDN_HV = 32;\n" + hdr})
	if got := undeclaredNear(ws, "include/baloon/q35_gdn.hpp:16:28: error: use of undeclared identifier 'GDN_HV'\n"); strings.Contains(got, "q35_gdn.hpp:1: constexpr int GDN_HV = 32;\n      line") {
		t.Fatalf("%s", got)
	}
}

// 12/08 08:51:57 q35_bf16_to_f32 was given at 4 places, each a call; 09:16:30
// check_norm_kernel_form at its one call — whether any place declares the name was not said
func TestThePlacesThatDeclareAnUndeclaredNameComeFirstAndNoneIsSaid(t *testing.T) {
	ws := t.TempDir()
	os.MkdirAll(filepath.Join(ws, "include", "baloon"), 0o755)
	var calls strings.Builder
	for i := 0; i < 5; i++ {
		calls.WriteString("    sum += q35_bf16_to_f32(w_bf16[k]);\n")
	}
	os.WriteFile(filepath.Join(ws, "include", "baloon", "q35_model.hpp"), []byte(calls.String()+
		"    if (!is_zero_centred_norm(name)) continue;\n"+
		"    return check_norm_kernel_form(m, err);\n"), 0o644)
	os.WriteFile(filepath.Join(ws, "include", "baloon", "zz_bf16.hpp"), []byte(
		"static inline float q35_bf16_to_f32(uint16_t b) { return compose::bf16_to_f32(b); }\n"+
			"#define is_zero_centred_norm(n) ((n)[0] == 'z')\n"), 0o644)
	out := "src/baloon/../../include/baloon/q35_model.hpp:1:43: error: use of undeclared identifier 'q35_bf16_to_f32'; did you mean 'compose::bf16_to_f32'?\n" +
		"src/baloon/../../include/baloon/q35_model.hpp:6:14: error: use of undeclared identifier 'is_zero_centred_norm'\n" +
		"src/baloon/../../include/baloon/q35_model.hpp:7:12: error: use of undeclared identifier 'check_norm_kernel_form'\n"
	got := undeclaredNear(ws, out)
	for _, want := range []string{
		"  q35_bf16_to_f32:\n    include/baloon/zz_bf16.hpp:1: static inline float q35_bf16_to_f32(uint16_t b) { return compose::bf16_to_f32(b); }\n      it is declared there, not used\n",
		"  is_zero_centred_norm:\n    include/baloon/zz_bf16.hpp:2: #define is_zero_centred_norm(n) ((n)[0] == 'z')\n      it is declared there, not used\n",
		"  check_norm_kernel_form:\n    none of the 1 place(s) the workspace writes it declares it: each uses it\n    include/baloon/q35_model.hpp:7: return check_norm_kernel_form(m, err);\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("lacks %q:\n%s", want, got)
		}
	}
	if strings.Count(got, "it is declared there") != 2 {
		t.Fatalf("a call said to declare it:\n%s", got)
	}
}

// TestANameNoNamespaceMemberIsFoundIsLookedUp: "no member named 'X' in namespace 'Y'" names X as
// a name the compiler finds no declaration of, with the file and line it failed at. 12/20
// 07:22:25 to 08:33:40 src/driver/generate_cli.cpp failed eight times on 'genmodel' in namespace
// 'baloon', and nothing was looked up for it.
func TestANameNoNamespaceMemberIsFoundIsLookedUp(t *testing.T) {
	out := "src/driver/generate_cli.cpp:46:14: error: use of undeclared identifier 'generate'; did you mean 'baloon::generate'?\n" +
		"src/driver/generate_cli.cpp:49:17: error: no member named 'genmodel' in namespace 'baloon'\n" +
		"src/driver/generate_cli.cpp:50:17: error: no member named 'genmodel' in namespace 'baloon'\n" +
		"src/x.cpp:3:5: error: no member named 'size' in 'struct Foo'\n"
	if got := undeclaredNames(out); strings.Join(got, ",") != "generate,genmodel" {
		t.Fatalf("names %q", got)
	}
	if u := undeclaredUses(out)["genmodel"]; u.file != "src/driver/generate_cli.cpp" || u.line != 49 {
		t.Fatalf("use %+v", u)
	}
}

// TestANamespaceIsDeclaredWhereItIsOpened: "namespace name {" — alone, nested on one line, or
// as a nested name — declares name. 12/20 07:22:25 generate_cli.cpp failed on 'generate' and
// 'genmodel', each opened as a namespace in a header the file does not include.
func TestANamespaceIsDeclaredWhereItIsOpened(t *testing.T) {
	ws := t.TempDir()
	os.MkdirAll(filepath.Join(ws, "include/baloon"), 0o755)
	os.MkdirAll(filepath.Join(ws, "src/driver"), 0o755)
	os.WriteFile(filepath.Join(ws, "include/baloon/generate_driver_accounting.hpp"), []byte("#pragma once\nnamespace baloon {\nnamespace generate {\ninline bool size_check(unsigned long a, unsigned long b, unsigned long c) { return a + b <= c; }\n}  // namespace generate\n}\n"), 0o644)
	os.WriteFile(filepath.Join(ws, "include/baloon/model_weights.hpp"), []byte("#pragma once\n#include <string>\nnamespace baloon { namespace genmodel {\nvoid init(const std::string& dir, int ctx);\n}}  // namespace baloon::genmodel\n"), 0o644)
	os.WriteFile(filepath.Join(ws, "src/driver/generate_cli.cpp"), []byte("#include \"baloon/generate_cli.hpp\"\nint main() { baloon::genmodel::init(\"m\", 8); return generate::size_check(1, 2, 3); }\n"), 0o644)
	out := "src/driver/generate_cli.cpp:2:44: error: use of undeclared identifier 'generate'; did you mean 'baloon::generate'?\n" +
		"src/driver/generate_cli.cpp:2:22: error: no member named 'genmodel' in namespace 'baloon'\n"
	got := undeclaredNear(ws, out)
	for _, w := range []string{
		"include/baloon/generate_driver_accounting.hpp:3: namespace generate {",
		"include/baloon/model_weights.hpp:3: namespace baloon { namespace genmodel {",
		"it is declared there, not used",
	} {
		if !strings.Contains(got, w) {
			t.Fatalf("missing %q in\n%s", w, got)
		}
	}
	if strings.Contains(got, "no source of the workspace writes") {
		t.Fatalf("a namespace opened in a header was said written nowhere:\n%s", got)
	}
}

// TestAHeaderDeclaringANameTheFileDoesNotIncludeIsSaid: the header declaring a name the compiler
// calls undeclared is said not to be included by the file that failed, with the files its own
// #include lines name; a header it includes is not. 12/20 07:22:25 to 08:33:40
// src/driver/generate_cli.cpp failed eight times on genmodel and generate, declared in headers it
// did not include.
func TestAHeaderDeclaringANameTheFileDoesNotIncludeIsSaid(t *testing.T) {
	ws := t.TempDir()
	os.MkdirAll(filepath.Join(ws, "include/baloon"), 0o755)
	os.MkdirAll(filepath.Join(ws, "src/driver"), 0o755)
	os.WriteFile(filepath.Join(ws, "include/baloon/model_weights.hpp"), []byte("#pragma once\nnamespace baloon { namespace genmodel {\nvoid init(int ctx);\n}}\n"), 0o644)
	os.WriteFile(filepath.Join(ws, "include/baloon/generate_model.hpp"), []byte("#pragma once\nnamespace baloon { int generate_model_main(int, char**); }\n"), 0o644)
	cli := "#include <cstdio>\n#include \"baloon/generate_cli.hpp\"\n#ifdef BALOON_HAS_REAL_MODEL\n#include \"baloon/generate_model.hpp\"\n#endif\nint main() { baloon::genmodel::init(8); }\n"
	os.WriteFile(filepath.Join(ws, "src/driver/generate_cli.cpp"), []byte(cli), 0o644)
	out := "src/driver/generate_cli.cpp:6:21: error: no member named 'genmodel' in namespace 'baloon'\n"
	got := undeclaredNear(ws, out)
	w := "src/driver/generate_cli.cpp, where the compiler calls it undeclared, does not #include this file itself; its #include lines name: cstdio, baloon/generate_cli.hpp, baloon/generate_model.hpp"
	if !strings.Contains(got, w) {
		t.Fatalf("missing %q in\n%s", w, got)
	}
	os.WriteFile(filepath.Join(ws, "src/driver/generate_cli.cpp"), []byte("#include \"baloon/model_weights.hpp\"\n"+cli), 0o644)
	if got := undeclaredNear(ws, out); strings.Contains(got, "does not #include") {
		t.Fatalf("an included header said not included:\n%s", got)
	}
}

// TestANameNoGlobalMemberIsFoundIsLookedUp: "no member named 'X' in the global namespace" names
// X as a name the compiler finds no declaration of. 12/21 06:05:32 and 06:11:51
// src/driver/generate_cli.cpp failed on ::init, ::reset and ::step, declared in
// baloon::genmodel, and nothing was looked up for them.
func TestANameNoGlobalMemberIsFoundIsLookedUp(t *testing.T) {
	out := "src/driver/generate_cli.cpp:49:9: error: no member named 'init' in the global namespace; did you mean 'baloon::genmodel::init'?\n" +
		"src/driver/generate_cli.cpp:50:11: error: no member named 'reset' in the global namespace; did you mean 'tzset'?\n" +
		"src/driver/generate_cli.cpp:54:21: error: no member named 'step' in the global namespace\n"
	if got := undeclaredNames(out); strings.Join(got, ",") != "init,reset,step" {
		t.Fatalf("names %q", got)
	}
	if u := undeclaredUses(out)["reset"]; u.file != "src/driver/generate_cli.cpp" || u.line != 50 {
		t.Fatalf("use %+v", u)
	}
}

// TestThePlaceInTheNamespaceTheCompilerSuggestsComesFirst: when the compiler suggests a qualified
// name of the same name ("did you mean 'baloon::genmodel::init'"), the places declaring the name
// inside that namespace come before class members of the same name, and are said to be in it.
// 12/21 06:05:32 init was given as four class members, and generate_model.hpp:11 was not among
// them.
func TestThePlaceInTheNamespaceTheCompilerSuggestsComesFirst(t *testing.T) {
	ws := t.TempDir()
	os.MkdirAll(filepath.Join(ws, "include/baloon"), 0o755)
	os.MkdirAll(filepath.Join(ws, "src/driver"), 0o755)
	for _, f := range []string{"core_device", "core_pinned", "core_prefill", "core_session", "core_x"} {
		os.WriteFile(filepath.Join(ws, "include/baloon/"+f+".hpp"), []byte("#pragma once\nstruct S {\n  bool init(unsigned long c);\n};\n"), 0o644)
	}
	os.WriteFile(filepath.Join(ws, "include/baloon/generate_model.hpp"), []byte("#pragma once\n#include <string>\nnamespace baloon { namespace genmodel {\nvoid init(const std::string& dir, int maxctx);\n}}\n"), 0o644)
	os.WriteFile(filepath.Join(ws, "src/driver/generate_cli.cpp"), []byte("#include \"baloon/generate_model.hpp\"\nint main() { ::init(\"m\", 8); }\n"), 0o644)
	out := "src/driver/generate_cli.cpp:2:14: error: no member named 'init' in the global namespace; did you mean 'baloon::genmodel::init'?\n"
	if got := undeclaredSuggested(out); got["init"] != "genmodel" {
		t.Fatalf("suggested %v", got)
	}
	got := undeclaredNear(ws, out)
	i := strings.Index(got, "include/baloon/generate_model.hpp:4:")
	if i < 0 || strings.Index(got, "core_") < i {
		t.Fatalf("the place in baloon::genmodel is not first:\n%s", got)
	}
	if !strings.Contains(got, `in namespace genmodel, the one the compiler's "did you mean" names`) {
		t.Fatalf("not said to be in the namespace:\n%s", got)
	}
	if strings.Contains(got, "does not #include this file itself;") && strings.Index(got, "does not #include this file itself;") < strings.Index(got, "core_") {
		t.Fatalf("an included header said not included:\n%s", got)
	}
}

// 12/22 06:25:32 src/model/qwen35_moe.cu failed on 'ff' at lines 135 to 151, its line 52 declaring
// ff in another function's body: the block line 52 is in, and that it closes before the error.
func TestUndeclaredNearGivesTheBlockTheDeclarationIsIn(t *testing.T) {
	ws := t.TempDir()
	src := "#include <cstdio>\n" + // 1
		"namespace baloon {\n" + // 2
		"static int width() {\n" + // 3
		"  const int ff = 640;\n" + // 4
		"  return ff;\n" + // 5
		"}\n" + // 6
		"int experts(int i) {\n" + // 7
		"  const char* s = \"{\"; // a brace in a string\n" + // 8
		"  return i * ff;\n" + // 9
		"}\n" + // 10
		"}  // namespace baloon\n" // 11
	if err := os.MkdirAll(filepath.Join(ws, "src/model"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "src/model/qwen35_moe.cu"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	out := "src/model/qwen35_moe.cu:9:14: error: use of undeclared identifier 'ff'\n"
	got := undeclaredNear(ws, out)
	if !strings.Contains(got, "src/model/qwen35_moe.cu:4: const int ff = 640;") {
		t.Fatalf("the declaring line is not given:\n%s", got)
	}
	want := fmt.Sprintf(undeclaredScopeEndsFmt, 3, 6, 9)
	if !strings.Contains(got, want) {
		t.Fatalf("want %q in:\n%s", want, got)
	}

	// the same name used inside the block it is declared in: the block is said to hold the line
	out = "src/model/qwen35_moe.cu:5:10: error: use of undeclared identifier 'ff'\n"
	got = undeclaredNear(ws, out)
	if want := fmt.Sprintf(undeclaredScopeHoldsFmt, 3, 6, 5); !strings.Contains(got, want) {
		t.Fatalf("want %q in:\n%s", want, got)
	}

	// a name declared at a namespace's scope stands in no block: nothing is said of one
	src2 := "namespace baloon {\nconst int ff = 640;\nint f() { return ff; }\n}\n"
	if err := os.WriteFile(filepath.Join(ws, "src/model/ns.cu"), []byte(src2), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, in := declBlock(ws, "src/model/ns.cu", 2); in {
		t.Fatal("a declaration at a namespace's scope is said to be in a block")
	}
}
