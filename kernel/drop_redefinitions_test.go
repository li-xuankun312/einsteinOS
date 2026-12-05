package kernel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 12/03 04:45 to 05:10 four compiles failed on seven static constexpr names src/core/weights.cpp of
// the parked tree defined twice, word for word, and no conversation took one out: each second
// identical line is taken out at the attempt's start; a second definition that differs, or one in
// another namespace, or a function's local, is left for the compiler to name
func TestRepeatedFileScopeDefinitionsAreTakenOut(t *testing.T) {
	dir := t.TempDir()
	src := "namespace baloon {\n" +
		"/* a\n   comment */\n" +
		"[[maybe_unused]] static constexpr const char* _pkc_wl_gdn_a_log = \"linear_attn.A_log\";\n" +
		"static constexpr int kN = 1;\n" +
		"int f() {\n  int n = 0;\n  return n;\n}\n" +
		"// ADD-ONLY: weight_loader\n" +
		"[[maybe_unused]] static constexpr const char* _pkc_wl_gdn_a_log = \"linear_attn.A_log\";\n" +
		"static constexpr int kN = 2;\n" +
		"int g() {\n  int n = 0;\n  return n;\n}\n" +
		"}  // namespace baloon\n" +
		"namespace other {\nstatic constexpr const char* _pkc_wl_gdn_a_log = \"linear_attn.A_log\";\n}\n"
	putTree(t, dir, map[string]string{"src/core/weights.cpp": src, "README.md": src})
	got := dropRepeatedDefinitions(dir)
	if len(got) != 1 || got[0] != "src/core/weights.cpp (baloon::_pkc_wl_gdn_a_log)" {
		t.Fatalf("%q", got)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "src/core/weights.cpp"))
	want := strings.Replace(src, "// ADD-ONLY: weight_loader\n[[maybe_unused]] static constexpr const char* _pkc_wl_gdn_a_log = \"linear_attn.A_log\";\n", "// ADD-ONLY: weight_loader\n", 1)
	if string(b) != want {
		t.Fatalf("%s", b)
	}
	if r, _ := os.ReadFile(filepath.Join(dir, "README.md")); string(r) != src {
		t.Fatalf("a file not C++ changed")
	}
	if again := dropRepeatedDefinitions(dir); len(again) != 0 {
		t.Fatalf("again: %q", again)
	}
}

// 12/03 07:56:57 the rejected tree was not parked: the delta named tests/unit18/zz_tmp_session_check.cpp,
// which a conversation had taken out of the mirror after it was measured — a file of the delta gone
// from the mirror is gone from the tree the delta is laid on, and the rest of it is laid on
func TestADeltaFileGoneFromTheMirrorIsGoneFromTheTree(t *testing.T) {
	mirror, dst := t.TempDir(), t.TempDir()
	putTree(t, mirror, map[string]string{"src/driver/generate_cli.cpp": "int main(){}\n"})
	putTree(t, dst, map[string]string{"tests/unit18/zz_tmp_session_check.cpp": "old\n"})
	if err := applyDelta(mirror, dst, []string{"tests/unit18/zz_tmp_session_check.cpp", "src/driver/generate_cli.cpp"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, "tests/unit18/zz_tmp_session_check.cpp")); !os.IsNotExist(err) {
		t.Fatalf("the gone file kept: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "src/driver/generate_cli.cpp")); string(b) != "int main(){}\n" {
		t.Fatalf("the rest not laid on: %q", b)
	}
}

// 12/03 10:10:00 part f90858c2 rewrote the loader's tensor names to model.l_model: a tree holding the
// outbound words as code has them read back at the attempt's start; a name of its own with l_model
// in it is left
func TestTheOutboundWordsInATreeAreReadBack(t *testing.T) {
	dir := t.TempDir()
	putTree(t, dir, map[string]string{
		"include/baloon/safetensors_loader.hpp": "static const char* k = \"model.l_model.layers.\"; // 4 G&PUs\nint l_model_dim = 2;\n",
		"src/x.cu":                              "int y; // /dev/i&luvatar0\n",
		"README.md":                             "model.l_model.layers\n",
		"src/clean.cpp":                         "int z;\n",
		"build.sh":                              "/usr/local/c&orex/bin/n&vcc -V\nx=$((a&b))\n",
	})
	got := readBackOutboundWords(dir)
	if strings.Join(got, " ") != "build.sh include/baloon/safetensors_loader.hpp src/x.cu" {
		t.Fatalf("%q", got)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "include/baloon/safetensors_loader.hpp")); string(b) != "static const char* k = \"model.language_model.layers.\"; // 4 GPUs\nint l_model_dim = 2;\n" {
		t.Fatalf("%q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "build.sh")); string(b) != "/usr/local/corex/bin/nvcc -V\nx=$((a&b))\n" {
		t.Fatalf("%q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "README.md")); string(b) != "model.l_model.layers\n" {
		t.Fatalf("a file not of code changed")
	}
}
