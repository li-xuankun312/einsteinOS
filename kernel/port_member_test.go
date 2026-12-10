package kernel

import (
	"os"
	"path/filepath"
	"testing"
)

// 12/10 12:51:28 unit u0e60a9f272 was reopened with Controller::choose "not defined in" the
// header that defines it, at its line 215, in the body of class Controller. A member defined in
// its class's body is a counterpart; one only declared there, or defined in another class, is
// not.
func TestAMemberDefinedInItsClassBodyIsACounterpart(t *testing.T) {
	const unit = "u0e60a9f272_member_test"
	sym := []RefSymbol{{File: "src/spec/controller.cpp", Kind: "func", Name: "Controller::choose"}}
	check := func(header string) []string {
		ws := t.TempDir()
		put := func(p, s string) {
			os.MkdirAll(filepath.Dir(filepath.Join(ws, p)), 0o755)
			os.WriteFile(filepath.Join(ws, p), []byte(s), 0o644)
		}
		put(PortMapPath(unit), "src/spec/controller.cpp\tController::choose\tinclude/baloon/spec_controller.hpp\tController::choose\n")
		put("include/baloon/spec_controller.hpp", header)
		return portMissing(ws, unit, sym)
	}
	inClass := "#pragma once\nnamespace baloon::spec {\n// S1: choose { scans }\nclass Controller {\npublic:\n    struct Choice { int k; };\n    [[nodiscard]] Choice choose(uint64_t mtp_k_max, uint64_t lookup_avail, uint64_t lookup_match) const {\n        Choice c{0};\n        if (mtp_k_max > 0) { c.k = 1; }\n        return c;\n    }\n};\n}  // namespace baloon::spec\n"
	if got := check(inClass); len(got) != 0 {
		t.Fatalf("defined in the body of class Controller: %v", got)
	}
	declared := "namespace baloon::spec {\nclass Controller {\npublic:\n    struct Choice { int k; };\n    Choice choose(uint64_t a, uint64_t b, uint64_t c) const;\n};\n}\n"
	if got := check(declared); len(got) != 1 {
		t.Fatalf("only declared in the class: %v", got)
	}
	other := "namespace baloon::spec {\nclass Drafter {\n    int choose(int k) const { return k; }\n};\nclass Controller {\n    int admit(int k) { return k; }\n};\n}\n"
	if got := check(other); len(got) != 1 {
		t.Fatalf("choose defined in class Drafter, not Controller: %v", got)
	}
	outOfClass := "namespace baloon::spec {\nclass Controller { int choose(int k) const; };\nint Controller::choose(int k) const {\n    return k;\n}\n}\n"
	if got := check(outOfClass); len(got) != 0 {
		t.Fatalf("defined out of the class, as before: %v", got)
	}
}
