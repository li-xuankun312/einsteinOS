package kernel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestADefinitionWrittenTwiceInAFileTheUnitChangedIsGiven: on a redefinition error, every file the
// unit changed that writes one definition twice (an attribute macro aside) is given with both
// lines, the files the compile had not reached among them. 12/21 08:07:41 to 09:06:52 the
// compiles failed on controller_test.cpp, ple_reader_test.cpp and pool_test.cpp one after another.
func TestADefinitionWrittenTwiceInAFileTheUnitChangedIsGiven(t *testing.T) {
	ws := t.TempDir()
	put := func(p, s string) {
		os.MkdirAll(filepath.Dir(filepath.Join(ws, p)), 0o755)
		os.WriteFile(filepath.Join(ws, p), []byte(s), 0o644)
	}
	head := "#include <vector>\n#define IG_UNUSED [[maybe_unused]]\nstatic const int ig_k = 4;\n"
	put("tests/k60_integration/ple_reader_test.cpp", head+"// defs\nstatic const int k = ig_k;\n// aliases\nIG_UNUSED static const int k = ig_k;\nint main() { return k; }\n")
	put("tests/k60_integration/pool_test.cpp", head+"static const unsigned cpu = 4;\nstatic double now_ms() { return 0; }\n[[maybe_unused]] static const unsigned cpu = 4;\nint main() { return 0; }\n")
	put("tests/k60_integration/ok_test.cpp", head+"int f(int a);\nint f(int a);\nstatic int g(int a) { return a; }\nstatic int g(long a) { return (int)a; }\nint main() {\n  int x = 1;\n  int x2 = 1;\n  return x + x2;\n}\n")
	put("README.md", "static const int k = 1;\nstatic const int k = 1;\n")
	changed := []string{"tests/k60_integration/pool_test.cpp", "tests/k60_integration/ple_reader_test.cpp", "tests/k60_integration/ok_test.cpp", "README.md"}
	out := "tests/k60_integration/ple_reader_test.cpp:7:28: error: redefinition of 'k'\n"
	got := redefinedTwice(ws, changed, out)
	for _, w := range []string{
		"tests/k60_integration/ple_reader_test.cpp: line 5 and line 7 define the same: static const int k = ig_k;",
		"tests/k60_integration/pool_test.cpp: line 4 and line 6 define the same: static const unsigned cpu = 4;",
	} {
		if !strings.Contains(got, w) {
			t.Fatalf("missing %q in\n%s", w, got)
		}
	}
	if strings.Contains(got, "ok_test") || strings.Contains(got, "README") {
		t.Fatalf("a declaration, an overload, a local or a non-source given:\n%s", got)
	}
	if redefinedTwice(ws, changed, "x.cpp:1:1: error: use of undeclared identifier 'y'\n") != "" {
		t.Fatal("given without a redefinition error")
	}
}
