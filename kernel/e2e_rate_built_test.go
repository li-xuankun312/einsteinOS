package kernel

import "testing"

func TestTheLastBuildThatRanIsKeptForItsUnit(t *testing.T) {
	noteUnitBuild("ukeepbuild", ProcTrace{Cmdlines: []string{"clang++ -c src/driver/generate_cli.cpp -o build/gen_run9_dev.o"}})
	noteUnitBuild("ukeepbuild", ProcTrace{})
	if got := buildCmdlines(lastUnitBuild("ukeepbuild")); len(got) != 1 || got[0] != "clang++ -c src/driver/generate_cli.cpp -o build/gen_run9_dev.o" {
		t.Fatalf("kept: %v", got)
	}
	if len(buildCmdlines(lastUnitBuild("unone"))) != 0 {
		t.Fatal("a unit with no build")
	}
}
