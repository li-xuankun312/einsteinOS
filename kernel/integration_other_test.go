package kernel

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 12/11 08:55:17 the integration unit of 01529aaa82b9 ran build/generate_cli on the whole model,
// 7 tokens agreeing at 5.57 tok/s; 12/13 the integration unit of 6801c77ff6f7 was given none of it.
func writeOtherBooks(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	at := time.Date(2026, 12, 11, 8, 55, 17, 0, time.UTC)
	agreed := &DirectionBook{Unit: "uintegration01529aaa82b9", Dirs: map[string]*DirectionStat{
		"build/generate_cli [port]":   {Key: "build/generate_cli [port]", LastAt: at, BestTookPermille: 1000, BestUnits: 12, BestTokens: 7, BestRate: 5.57, BestRateCounted: true},
		"pytools/e2e_infer.py [port]": {Key: "pytools/e2e_infer.py [port]", BestTookPermille: 400},
	}}
	none := &DirectionBook{Unit: "uintegrationaaaaaaaaaaaa", Dirs: map[string]*DirectionStat{
		"build/x [port]": {Key: "build/x [port]", BestTookPermille: 1000},
	}}
	self := &DirectionBook{Unit: "uintegration6801c77ff6f7", Dirs: map[string]*DirectionStat{
		"build/generate_model [port]": {Key: "build/generate_model [port]", BestTookPermille: 1000, BestUnits: 10},
	}}
	for _, b := range []*DirectionBook{agreed, none, self} {
		if err := writeDirections(dir, b); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestOtherAgreedDirections(t *testing.T) {
	dir := writeOtherBooks(t)
	got := otherAgreedDirections(dir, "uintegration6801c77ff6f7")
	if len(got) != 1 {
		t.Fatalf("want the one other unit whose tokens agreed, got %+v", got)
	}
	o := got[0]
	if o.Unit != "uintegration01529aaa82b9" || o.Ref != "01529aaa82b9" || o.Key != "build/generate_cli [port]" || o.Tokens != 7 || o.Rate != 5.57 {
		t.Fatalf("got %+v", o)
	}
	b := otherAgreedBlock(got, "")
	for _, w := range []string{"uintegration01529aaa82b9 (reference commit 01529aaa82b9)", "build/generate_cli [port]", "100% of the model", "12 unit(s)", "7 generated token(s) agreed, at 5.57 tok/s", "12/11 08:55:17"} {
		if !strings.Contains(b, w) {
			t.Errorf("block lacks %q:\n%s", w, b)
		}
	}
	if otherAgreedBlock(otherAgreedDirections(dir, "uintegration01529aaa82b9"), "") != "" {
		t.Errorf("the unit whose tokens agreed is given no other unit's: no token of 6801c77ff6f7 agreed")
	}
	if otherAgreedDirections("", "u") != nil {
		t.Error("no state dir, nothing")
	}
}

// 12/13 19:41:54 uintegration6801c77ff6f7's e2e.sh ran build/generate_model and named no generate_cli.
func TestOtherProgramsIn(t *testing.T) {
	tree := t.TempDir()
	write := func(p, body string) {
		t.Helper()
		mkTreeFile(t, tree, p, body)
	}
	write(".einsteinOS/verify/uintegration01529aaa82b9/build.sh", "# builds generate_cli\nnvcc -o build/generate_cli src/driver/generate_cli.cpp\n")
	write(".einsteinOS/verify/uintegration6801c77ff6f7/build.sh", "nvcc -o build/generate_cli_old x.cpp\n")
	write(".einsteinOS/verify/uintegration6801c77ff6f7/e2e.sh", "# not generate_cli\nbuild/generate_model --model /tmp/model --bench\n")
	got := otherProgramsIn(tree, "build/generate_cli [port]")
	want := "    build/generate_cli in this unit's tree: built by 1 build.sh more whose lines naming it define no macro; run by no e2e.sh under .einsteinOS/verify\n"
	if got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	if !strings.Contains(otherAgreedBlock([]otherAgreed{{Unit: "u", Key: "build/generate_cli [port]"}}, tree), want) {
		t.Error("the block gives the program's line under the unit's")
	}
}

func mkTreeFile(t *testing.T, tree, p, body string) {
	t.Helper()
	f := filepath.Join(tree, filepath.FromSlash(p))
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// 12/11 the tree of uintegration01529aaa82b9 whose tokens agreed held its generate_cli.cpp; a tree
// of another reference commit holding another one is told which files differ.
func TestOtherTreeIn(t *testing.T) {
	keep := e2eAgreedDir
	e2eAgreedDir = func() string { return t.TempDir() }
	defer func() { e2eAgreedDir = keep }()
	then := t.TempDir()
	mkTreeFile(t, then, "src/driver/generate_cli.cpp", "int main(){ model_drive(); }\n")
	mkTreeFile(t, then, "src/kernels/gdn.cu", "__global__ void gdn(){}\n")
	mkTreeFile(t, then, "build.sh", "nvcc\n")
	files, err := snapshotTree(then)
	if err != nil {
		t.Fatal(err)
	}
	unit := "uintegrationtestother01"
	at := time.Date(2026, 12, 11, 8, 55, 17, 0, time.UTC)
	noteE2EAgreedTree(unit, files, at, 5.57)
	noteE2EAgreedPark(unit, "einsteinOS/dev-c880662efd-wip-"+unit+"-best", "e63e1d99a8bc0000", at)
	now := t.TempDir()
	mkTreeFile(t, now, "src/driver/generate_cli.cpp", "int main(){ synthetic_drive(); }\n")
	mkTreeFile(t, now, "build.sh", "nvcc\n")
	got := otherTreeIn(now, unit)
	for _, w := range []string{"kept 12/11 08:55:17, pushed to einsteinOS/dev-c880662efd-wip-" + unit + "-best as e63e1d99", "1 of its 3 file(s) differ in this unit's tree, 1 are not in it", "src/driver/generate_cli.cpp: differs", "src/kernels/gdn.cu: not in this unit's tree"} {
		if !strings.Contains(got, w) {
			t.Errorf("lacks %q:\n%s", w, got)
		}
	}
	if strings.Index(got, "generate_cli.cpp: differs") > strings.Index(got, "gdn.cu: not in") {
		t.Errorf("differing files come first:\n%s", got)
	}
	if otherTreeIn(now, "uintegrationnonekept") != "" {
		t.Error("no kept tree, nothing")
	}
}

// 12/13 22:11:33 the parts of uintegration6801c77ff6f7 started with nothing of uintegration01529aaa82b9's run.
func TestOtherAgreedRegistered(t *testing.T) {
	registerOtherAgreed("uintegrationreg01", "block")
	if otherAgreedOf("uintegrationreg01") != "block" {
		t.Fatal("the planner's block is the parts'")
	}
	registerOtherAgreed("uintegrationreg01", "")
	if otherAgreedOf("uintegrationreg01") != "" {
		t.Fatal("a planner given none leaves the parts none")
	}
}

// 12/13 20:17:55 uintegration6801c77ff6f7's build/generate_model: 0 tokens agreeing at 0.33 tok/s.
func TestOtherAgreedBeside(t *testing.T) {
	ws := t.TempDir()
	mkTreeFile(t, ws, ".einsteinOS/verify/uintegration6801c77ff6f7/e2e.sh", "build/generate_model --model /tmp/model --bench\n")
	others := otherAgreedDirections(writeOtherBooks(t), "uintegration6801c77ff6f7")
	got := otherAgreedBeside(ws, "build/generate_model [port]", 0, 0.33, others)
	for _, w := range []string{
		"  this run: build/generate_model [port] — 0 generated token(s) agreed, at 0.33 tok/s\n",
		"uintegration01529aaa82b9 (reference commit 01529aaa82b9): build/generate_cli [port]",
		"7 generated token(s) agreed, at 5.57 tok/s",
		"build/generate_cli in this unit's tree: built by no build.sh under .einsteinOS/verify; run by no e2e.sh under .einsteinOS/verify",
	} {
		if !strings.Contains(got, w) {
			t.Errorf("lacks %q:\n%s", w, got)
		}
	}
	if otherAgreedBeside(ws, "k", 0, 0, nil) != "" {
		t.Error("no other unit, nothing")
	}
}

// 12/11 08:35:56 the best branch of uintegration01529aaa82b9 was deleted as the unit merged.
func TestE2EAgreedMergedNamesTheDevBranch(t *testing.T) {
	keep := e2eAgreedDir
	d := t.TempDir()
	e2eAgreedDir = func() string { return d }
	defer func() { e2eAgreedDir = keep }()
	unit := "uintegrationtestmerged1"
	at := time.Date(2026, 12, 11, 8, 35, 24, 0, time.UTC)
	noteE2EAgreedTree(unit, map[string]string{"a": "1"}, at, 5.55)
	noteE2EAgreedPark(unit, devBestBranch("einsteinOS/dev-c880662efd", unit), "e63e1d99a8bc", at)
	noteE2EAgreedMerged(unit, "einsteinOS/dev-c880662efd")
	p, ok := e2eAgreedParkOf(unit)
	if !ok || p.Branch != "einsteinOS/dev-c880662efd" || p.SHA != "e63e1d99a8bc" {
		t.Fatalf("got %+v", p)
	}
	e2eAgreedMu.Lock()
	delete(e2eAgreedBy, unit)
	delete(e2eAgreedParkBy, unit)
	delete(e2eAgreedLoaded, unit)
	e2eAgreedMu.Unlock()
	if p, _ := e2eAgreedParkOf(unit); p.Branch != "einsteinOS/dev-c880662efd" {
		t.Fatalf("a restart reads the dev branch back, got %+v", p)
	}
	noteE2EAgreedMerged("uintegrationnopark", "b") // no park, nothing
}

// 12/14 03:26:11 the direction kept was src/driver/generate_cli.cpp [port]; e2e.sh runs build/generate_cli.
func TestOtherProgramsInBySource(t *testing.T) {
	tree := t.TempDir()
	mkTreeFile(t, tree, ".einsteinOS/verify/uintegration6801c77ff6f7/e2e.sh", "build/generate_cli --model /tmp/model\n")
	mkTreeFile(t, tree, ".einsteinOS/verify/uintegration6801c77ff6f7/build.sh", "clang++ -o build/generate_cli src/driver/generate_cli.cpp\n")
	got := otherProgramsIn(tree, "src/driver/generate_cli.cpp [port]")
	want := "    src/driver/generate_cli.cpp in this unit's tree: built by 1 build.sh more whose lines naming it define no macro; run by .einsteinOS/verify/uintegration6801c77ff6f7/e2e.sh\n"
	if got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

// 12/14 a2c4a1f8 held no e2e_agreed directory: the record goes on the state branch.
func TestWriteE2EAgreedState(t *testing.T) {
	dir := t.TempDir()
	if err := writeE2EAgreedState(dir, "uintegration01529aaa82b9", []byte(`{"Tree":{}}`)); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, ".einsteinOS", "eval", "e2e_agreed", "uintegration01529aaa82b9.json"))
	if err != nil || string(b) != `{"Tree":{}}` {
		t.Fatalf("got %q %v", b, err)
	}
}

// 12/14 a2c4a1f8: no crash-dir record; the state branch's is read back.
func TestE2EAgreedReadFromStateBranch(t *testing.T) {
	keepDir, keepState := e2eAgreedDir, e2eAgreedStateDir
	empty := t.TempDir()
	repo := t.TempDir()
	e2eAgreedDir = func() string { return empty }
	e2eAgreedStateDir = func() string { return repo }
	defer func() { e2eAgreedDir, e2eAgreedStateDir = keepDir, keepState }()
	git := func(args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q", "-b", devStateBranch)
	unit := "uintegrationtestst01"
	rec := `{"Tree":{"At":"2026-12-11T08:55:17Z","Files":{"src/driver/generate_cli.cpp":"ab"},"Rate":5.57},"Park":{"Branch":"einsteinOS/dev-c880662efd","SHA":"e63e1d99a8bc","At":"2026-12-11T08:55:17Z"}}`
	if err := writeE2EAgreedState(repo, unit, []byte(rec)); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "-q", "-m", "s")
	git("checkout", "-q", "-b", "other")
	os.RemoveAll(filepath.Join(repo, ".einsteinOS"))
	tr, ok := e2eAgreedTreeOf(unit)
	if !ok || tr.Rate != 5.57 || tr.Files["src/driver/generate_cli.cpp"] != "ab" {
		t.Fatalf("got %+v %v", tr, ok)
	}
	if p, ok := e2eAgreedParkOf(unit); !ok || p.Branch != "einsteinOS/dev-c880662efd" {
		t.Fatalf("park %+v", p)
	}
}

// 12/14 05:24:37 the tree held uintegration01529aaa82b9's build.sh compiling generate_cli with
// -DBALOON_REAL_MODEL, and its own without.
func TestOtherProgramsInGivesTheMacrosEachBuildDefines(t *testing.T) {
	tree := t.TempDir()
	mkTreeFile(t, tree, ".einsteinOS/verify/uintegration01529aaa82b9/build.sh", "set -e\n# generate_cli\nclang++ -DBALOON_REAL_MODEL -D BALOON_GPU=1 src/driver/generate_cli.cpp src/model/*.cu -o build/generate_cli\n")
	mkTreeFile(t, tree, ".einsteinOS/verify/uintegration6801c77ff6f7/build.sh", "clang++ src/driver/generate_cli.cpp -o build/generate_cli\n")
	got := otherProgramsIn(tree, "src/driver/generate_cli.cpp [port]")
	for _, w := range []string{
		".einsteinOS/verify/uintegration01529aaa82b9/build.sh (line 3, defining BALOON_REAL_MODEL, BALOON_GPU)",
		"1 build.sh more whose lines naming it define no macro",
	} {
		if !strings.Contains(got, w) {
			t.Errorf("lacks %q: %q", w, got)
		}
	}
}

func TestOtherAgreedListRegistered(t *testing.T) {
	registerOtherAgreedList("uintegrationreg02", []otherAgreed{{Unit: "u"}})
	if len(otherAgreedListOf("uintegrationreg02")) != 1 {
		t.Fatal("the planner's list is the end-to-end runs'")
	}
	registerOtherAgreedList("uintegrationreg02", nil)
	if otherAgreedListOf("uintegrationreg02") != nil {
		t.Fatal("none given, none")
	}
}

// 12/14 08:36:52 3.31 tok/s kept; 15:40 to 18:00 2.84 to 3.22, each over its runner's life.
func TestTheRunsWhoseTokensAgreedAreKept(t *testing.T) {
	keep := e2eAgreedDir
	d := t.TempDir()
	e2eAgreedDir = func() string { return d }
	defer func() { e2eAgreedDir = keep }()
	unit := "uintegrationruns01"
	at := func(h, m, s int) time.Time { return time.Date(2026, 12, 14, h, m, s, 0, time.UTC) }
	noteE2EAgreedRun(unit, at(8, 0, 0), 1, 20, "tree1") // no tree kept yet: nothing
	if noteE2EAgreedTree(unit, map[string]string{"a": "1"}, at(8, 36, 52), 3.31) {
		noteE2EAgreedRun(unit, at(8, 36, 52), 3.31, 21.0, "tree1")
	}
	if noteE2EAgreedTree(unit, map[string]string{"a": "2"}, at(15, 40, 4), 3.16) {
		t.Fatal("a slower run replaced the kept tree")
	}
	noteE2EAgreedRun(unit, at(15, 40, 4), 3.16, 20.2, "tree1")
	noteE2EAgreedRun(unit, at(16, 29, 29), 2.86, 22.4, "tree1")
	tr, _ := e2eAgreedTreeOf(unit)
	if tr.Rate != 3.31 || tr.RateLife != 21.0 || len(tr.Runs) != 3 || tr.Runs[2].Rate != 2.86 || tr.Runs[2].Life != 22.4 {
		t.Fatalf("%+v", tr)
	}
	e2eAgreedMu.Lock()
	delete(e2eAgreedBy, unit)
	delete(e2eAgreedLoaded, unit)
	e2eAgreedMu.Unlock()
	if tr, _ := e2eAgreedTreeOf(unit); len(tr.Runs) != 3 || tr.RateLife != 21.0 {
		t.Fatalf("read back after a restart: %+v", tr)
	}
	if noteE2EAgreedTree(unit, map[string]string{"a": "3"}, at(18, 0, 0), 3.5) {
		if tr, _ := e2eAgreedTreeOf(unit); len(tr.Runs) != 3 {
			t.Fatalf("the runs go with the faster tree: %+v", tr.Runs)
		}
	}
}

// 12/14 15:40 to 18:00: 2.84 to 3.31 tok/s over the runner's life against the kept 3.31.
func TestARateOverTheRunnersLifeIsBoundByTheSpreadOfTheUnitsRuns(t *testing.T) {
	keep := e2eAgreedDir
	d := t.TempDir()
	e2eAgreedDir = func() string { return d }
	defer func() { e2eAgreedDir = keep }()
	unit := "uintegrationlife01"
	at := func(h, m, s int) time.Time { return time.Date(2026, 12, 14, h, m, s, 0, time.UTC) }
	noteE2EAgreedTree(unit, map[string]string{"a": "1"}, at(8, 36, 52), 3.31)
	noteE2EAgreedRun(unit, at(8, 36, 52), 3.31, 21.0, "tree1")
	br := func(rate, life float64) EvalBenchRun {
		return EvalBenchRun{Metrics: []Metric{{Label: e2eMeasuredLabel, Value: rate, Unit: "tok/s", Better: "higher"}}, RateLife: life}
	}
	if _, k, _, _ := evalAgainstBest(unit, br(3.16, 20.2)); k != "integration_below_best" {
		t.Fatalf("one run over its life kept: the 2%% bound, got %q", k)
	}
	noteE2EAgreedRun(unit, at(16, 29, 29), 2.86, 22.4, "tree1")
	if _, k, _, _ := evalAgainstBest(unit, br(3.02, 21.6)); k != "" {
		t.Fatalf("3.31 and 2.86 kept, 13.6%% apart: 3.02 is within, got %q", k)
	}
	if _, k, _, _ := evalAgainstBest(unit, br(2.5, 24)); k != "integration_below_best" {
		t.Fatalf("2.5 is below the spread: %q", k)
	}
	if _, k, _, _ := evalAgainstBest(unit, br(3.02, 0)); k != "integration_below_best" {
		t.Fatalf("a rate between token lines keeps the 2%% bound: %q", k)
	}
}

// 12/14 the text sent back said 3.16 against 3.31, nothing of the 15 s of loading in each.
func TestTheBelowBestTextSaysHowEachRateWasMeasured(t *testing.T) {
	keep := e2eAgreedDir
	d := t.TempDir()
	e2eAgreedDir = func() string { return d }
	defer func() { e2eAgreedDir = keep }()
	unit := "uintegrationlife02"
	at := func(h, m, s int) time.Time { return time.Date(2026, 12, 14, h, m, s, 0, time.UTC) }
	noteE2EAgreedTree(unit, map[string]string{"a": "1"}, at(8, 36, 52), 3.31)
	noteE2EAgreedRun(unit, at(8, 36, 52), 3.31, 21.0, "tree1")
	noteE2EAgreedRun(unit, at(15, 40, 4), 3.16, 20.2, "tree1")
	br := EvalBenchRun{Metrics: []Metric{{Label: e2eMeasuredLabel, Value: 2.5, Unit: "tok/s", Better: "higher"}}, RateLife: 24}
	_, k, text, _ := evalAgainstBest(unit, br)
	for _, w := range []string{
		"this run's rate was measured over the 24.0 s its runner's process was seen running, the loading of the model among them",
		"the kept run's over its runner's 21.0 s",
		"the 2 run(s) of one tree whose tokens agreed, measured over their runner's life, ran 3.16 to 3.31 tok/s, 4.5% apart",
	} {
		if k != "integration_below_best" || !strings.Contains(text, w) {
			t.Fatalf("lacks %q: %q %q", w, k, text)
		}
	}
}

// 12/14 18:00:09 and 18:00:42 one build ran at 2.857 and 3.019 tok/s.
func TestTheSameBuildsRunsAreSaidWithHowFarApart(t *testing.T) {
	keep := e2eAgreedDir
	d := t.TempDir()
	e2eAgreedDir = func() string { return d }
	defer func() { e2eAgreedDir = keep }()
	unit := "uintegrationlife03"
	noteE2EAgreedTree(unit, map[string]string{"a": "1"}, time.Date(2026, 12, 14, 8, 36, 52, 0, time.UTC), 3.31)
	br := EvalBenchRun{Metrics: []Metric{{Label: e2eMeasuredLabel, Value: 3.019, Unit: "tok/s", Better: "higher"}}}
	_, _, text, _ := evalAgainstBest(unit, br, 2.857)
	if !strings.Contains(text, "(the build's runs in this verification: 3.019, 2.857 tok/s, the fastest compared, 5.4% apart)") {
		t.Fatalf("%q", text)
	}
}

// 12/14 19:37:18 the spread of all the unit's runs, 2.86 to 4.92 tok/s over builds of their own, was
// taken as the bound, 41.6%: the runs of one tree alone are.
func TestTheSpreadIsThatOfTheRunsOfOneTree(t *testing.T) {
	keep := e2eAgreedDir
	d := t.TempDir()
	e2eAgreedDir = func() string { return d }
	defer func() { e2eAgreedDir = keep }()
	unit := "uintegrationlife04"
	at := func(h, m, s int) time.Time { return time.Date(2026, 12, 14, h, m, s, 0, time.UTC) }
	noteE2EAgreedTree(unit, map[string]string{"a": "1"}, at(19, 0, 0), 4.92)
	noteE2EAgreedRun(unit, at(16, 29, 29), 2.86, 22.4, "old")
	noteE2EAgreedRun(unit, at(19, 0, 0), 4.92, 13.0, "new")
	noteE2EAgreedRun(unit, at(19, 10, 0), 4.70, 13.6, "new")
	tr, _ := e2eAgreedTreeOf(unit)
	share, text := lifeRateShare(tr, 13)
	if share < 0.044 || share > 0.046 || !strings.Contains(text, "ran 4.70 to 4.92 tok/s, 4.5% apart") {
		t.Fatalf("%v %q", share, text)
	}
}

// TestARateNotCountedIsNotGivenToAnotherUnit: a direction book whose rate was measured before the
// probe counted the launches at the runner's token lines gives its tokens, not its rate. 12/20
// 05:26:28 uintegration07b4a6263ab9 was given uintegratione5509707730d's build/generate_model at
// 102830.62 tok/s, timed over 64 lines printed in 0.61 ms after the generating.
func TestARateNotCountedIsNotGivenToAnotherUnit(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 12, 17, 16, 11, 45, 0, time.UTC)
	b := &DirectionBook{Unit: "uintegratione5509707730d", Dirs: map[string]*DirectionStat{
		"build/generate_model [port]": {Key: "build/generate_model [port]", LastAt: at, BestTookPermille: 1000, BestUnits: 23, BestTokens: 64, BestRate: 102830.62},
	}}
	if err := writeDirections(dir, b); err != nil {
		t.Fatal(err)
	}
	got := otherAgreedBlock(otherAgreedDirections(dir, "uintegration07b4a6263ab9"), "")
	if strings.Contains(got, "102830") || !strings.Contains(got, "64 generated token(s) agreed; its rate was measured without the kernel launches at its token lines counted, and is not given") {
		t.Fatalf("%s", got)
	}
}
