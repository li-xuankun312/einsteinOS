package kernel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 12/09 15:57:48 the run's 8 tokens were the implementation's; the attn and moe parts then rewrote
// their files and the seven verifications of 16:15 to 17:16 failed to compile, with nothing saying
// a tree whose tokens agreed had come before them
func TestWhatDiffersFromTheTreeWhoseTokensAgreedIsSaid(t *testing.T) {
	t.Cleanup(func() { e2eAgreedMu.Lock(); delete(e2eAgreedBy, "uint_ag"); e2eAgreedMu.Unlock() })
	none := func(string) (string, bool) { return "", false }
	if s := e2eAgreedSince("uint_ag", map[string]string{"a.cu": "x\n"}, none, none, 0); s != "" {
		t.Fatalf("no tree whose tokens agreed: %s", s)
	}
	at := time.Date(2026, 12, 9, 15, 57, 48, 0, time.Local)
	noteE2EAgreedTree("uint_ag", map[string]string{
		"src/driver/q35_attn.cu":            "a\nb\nc\n",
		"src/kernels/gpu/moe_bf16_layer.cu": "m1\nm2\n",
		"gone.cu":                           "g\n",
	}, at, 5.28)
	if s := e2eAgreedSince("uint_ag", map[string]string{
		"src/driver/q35_attn.cu":            "a\nb\nc\n",
		"src/kernels/gpu/moe_bf16_layer.cu": "m1\nm2\n",
		"gone.cu":                           "g\n",
	}, none, none, 0); s != "" {
		t.Fatalf("the same files: %s", s)
	}
	// the digests are the files' sha256; their text is read: the kept tree's from its commit,
	// the mirror's from the mirror
	then := func(f string) (string, bool) {
		if f == "src/driver/q35_attn.cu" {
			return "a\nb\nc\n", true
		}
		return "", false
	}
	nowText := func(f string) (string, bool) {
		if f == "src/driver/q35_attn.cu" {
			return "a\nb\nc\nd\ne\n", true
		}
		return "", false
	}
	s := e2eAgreedSince("uint_ag", map[string]string{
		"src/driver/q35_attn.cu":            "a\nb\nc\nd\ne\n",
		"src/kernels/gpu/moe_bf16_layer.cu": "m1\nm2\n",
		"new.cu":                            "n\n",
	}, then, nowText, 0)
	if !strings.Contains(s, "the verification at 15:57:48") || !strings.Contains(s, "3 file(s) of the unit differ") {
		t.Fatal(s)
	}
	if !strings.Contains(s, "src/driver/q35_attn.cu: 2 line(s) put in, 0 taken out since") ||
		!strings.Contains(s, "new.cu: written since") || !strings.Contains(s, "gone.cu: taken out since") {
		t.Fatal(s)
	}
	if strings.Contains(s, "moe_bf16_layer.cu") {
		t.Fatalf("a file that did not change is not named: %s", s)
	}
	if in, out := lineDelta("a\nb\nc\n", "a\nc\nd\n"); in != 1 || out != 1 {
		t.Fatal(in, out)
	}
}

// the tree whose tokens agreed is told from a later one by its files, and where it was parked is
// kept, so an attempt continuing the unit starts from it
func TestTheParkedTreeWhoseTokensAgreedIsTheOneToContinueFrom(t *testing.T) {
	e2eAgreedMu.Lock()
	delete(e2eAgreedBy, "up")
	delete(e2eAgreedParkBy, "up")
	e2eAgreedMu.Unlock()
	files := map[string]string{"a.cu": "one\ntwo\n", "b.hpp": "x\n"}
	at := time.Date(2026, 12, 9, 15, 57, 48, 0, time.Local)
	noteE2EAgreedTree("up", files, at, 5.28)
	if !e2eAgreedParks("up", map[string]string{"a.cu": "one\ntwo\n", "b.hpp": "x\n"}) {
		t.Fatal("the same files are the agreeing tree")
	}
	if e2eAgreedParks("up", map[string]string{"a.cu": "one\nthree\n", "b.hpp": "x\n"}) ||
		e2eAgreedParks("up", map[string]string{"a.cu": "one\ntwo\n"}) {
		t.Fatal("a later tree is not")
	}
	if _, had := e2eAgreedParkOf("up"); had {
		t.Fatal("nothing parked yet")
	}
	noteE2EAgreedPark("up", "b-wip-up-cont", "abc1234567", at)
	p, had := e2eAgreedParkOf("up")
	if !had || p.Branch != "b-wip-up-cont" || p.SHA != "abc1234567" {
		t.Fatalf("%+v %v", p, had)
	}
}

// 12/09 15:57:48 the tokens agreed at 5.28 tok/s, 12/10 01:56:26 at 1.88: the faster tree stays, a
// tree as fast or faster replaces it, and where the replaced one was parked is no longer the kept one's
func TestASlowerTreeWhoseTokensAgreeDoesNotReplaceAFasterOne(t *testing.T) {
	e2eAgreedMu.Lock()
	delete(e2eAgreedBy, "us")
	delete(e2eAgreedParkBy, "us")
	e2eAgreedMu.Unlock()
	fast := map[string]string{"moe.cu": "fast\n"}
	at := time.Date(2026, 12, 9, 15, 57, 48, 0, time.Local)
	if !noteE2EAgreedTree("us", fast, at, 5.28) {
		t.Fatal("the first tree whose tokens agree is kept")
	}
	noteE2EAgreedPark("us", "b-wip-us", "aaa", at)
	if noteE2EAgreedTree("us", map[string]string{"moe.cu": "slow\n"}, at.Add(10*time.Hour), 1.88) {
		t.Fatal("a slower tree replaced the faster one")
	}
	if k, _ := e2eAgreedTreeOf("us"); k.Rate != 5.28 || k.Files["moe.cu"] != "fast\n" {
		t.Fatalf("%+v", k)
	}
	if _, had := e2eAgreedParkOf("us"); !had {
		t.Fatal("the kept tree's park stays")
	}
	if !noteE2EAgreedTree("us", map[string]string{"moe.cu": "faster\n"}, at.Add(11*time.Hour), 6.1) {
		t.Fatal("a faster tree is kept")
	}
	if _, had := e2eAgreedParkOf("us"); had {
		t.Fatal("the replaced tree's park is not the new tree's")
	}
}

// an attempt continuing from the parked tree whose tokens agreed has that tree for its base and an
// empty delta: by the whole tree it is still the tree whose tokens agreed, and nothing differs
func TestTheTreeWhoseTokensAgreedIsToldAcrossAttemptsWithOtherBases(t *testing.T) {
	e2eAgreedMu.Lock()
	delete(e2eAgreedBy, "ub")
	e2eAgreedMu.Unlock()
	baseA := fileDigest{"a.cu": "h1", "b.cu": "h2", "old.cu": "h3"}
	delta := map[string]string{"a.cu": "h9", "old.cu": "", "new.cu": "h4"}
	agreed := wholeTreeOf(baseA, delta)
	if len(agreed) != 3 || agreed["a.cu"] != "h9" || agreed["new.cu"] != "h4" || agreed["b.cu"] != "h2" {
		t.Fatalf("%v", agreed)
	}
	if _, had := agreed["old.cu"]; had {
		t.Fatal("a removed file is not in the tree")
	}
	noteE2EAgreedTree("ub", agreed, time.Date(2026, 12, 9, 15, 57, 48, 0, time.Local), 5.28)
	// the next attempt's base is the parked tree: no delta
	baseB := fileDigest{"a.cu": "h9", "b.cu": "h2", "new.cu": "h4"}
	now := wholeTreeOf(baseB, map[string]string{})
	if !e2eAgreedParks("ub", now) {
		t.Fatal("the same tree under another base is the tree whose tokens agreed")
	}
	none := func(string) (string, bool) { return "", false }
	if s := e2eAgreedSince("ub", now, none, none, 0); s != "" {
		t.Fatalf("nothing differs: %s", s)
	}
	if s := e2eAgreedSince("ub", wholeTreeOf(baseB, map[string]string{"b.cu": "h5"}), none, none, 0); !strings.Contains(s, "1 file(s) of the unit differ") || !strings.Contains(s, "b.cu") {
		t.Fatal(s)
	}
}

// 12/09 15:57:48 the tokens agreed at 5.28 tok/s and the restart of 12/10 01:41 began with nothing
// of that tree: the kept tree and where it was parked are read back after a restart
func TestTheTreeWhoseTokensAgreedAndItsParkAreReadBackAfterARestart(t *testing.T) {
	old := e2eAgreedDir
	dir := t.TempDir()
	e2eAgreedDir = func() string { return dir }
	t.Cleanup(func() { e2eAgreedDir = old })
	forget := func() {
		e2eAgreedMu.Lock()
		delete(e2eAgreedBy, "ur")
		delete(e2eAgreedParkBy, "ur")
		delete(e2eAgreedLoaded, "ur")
		e2eAgreedMu.Unlock()
	}
	forget()
	at := time.Date(2026, 12, 9, 15, 57, 48, 0, time.UTC)
	noteE2EAgreedTree("ur", map[string]string{"moe.cu": "h1"}, at, 5.28)
	noteE2EAgreedPark("ur", "b-wip-ur-best", "abc123", at)
	forget() // the restart
	k, had := e2eAgreedTreeOf("ur")
	if !had || k.Rate != 5.28 || k.Files["moe.cu"] != "h1" || !k.At.Equal(at) {
		t.Fatalf("%+v %v", k, had)
	}
	if p, had := e2eAgreedParkOf("ur"); !had || p.Branch != "b-wip-ur-best" || p.SHA != "abc123" {
		t.Fatalf("%+v %v", p, had)
	}
	forget()
	// a slower tree after the restart does not replace the one read back
	if noteE2EAgreedTree("ur", map[string]string{"moe.cu": "h2"}, at.Add(10*time.Hour), 1.88) {
		t.Fatal("a slower tree replaced the one kept before the restart")
	}
}

// 12/09 15:58:17 the tree whose tokens agreed was parked on the wip branch and the seven trees of
// 16:15 to 17:16 were parked over it there: it is pushed to a branch of its own, as its run built it
// — a file the conversations went on writing while the build ran is not what is pushed
func TestTheTreeWhoseTokensAgreedIsPushedToItsOwnBranchAsItsRunBuiltIt(t *testing.T) {
	if b := devBestBranch("einsteinOS/dev-c880662efd", "uintegration01529aaa82b9"); b != "einsteinOS/dev-c880662efd-wip-uintegration01529aaa82b9-best" {
		t.Fatal(b)
	}
	b := "einsteinOS/dev-x"
	if devBestBranch(b, "u") == devWipBranch(b, "u") || devBestBranch(b, "u") == devContBranch(b, "u") || parkTarget(b, devBestBranch(b, "u"), "u") == devBestBranch(b, "u") {
		t.Fatal("no park goes onto the best branch")
	}
	mirror := t.TempDir()
	write := func(f, c string) {
		p := filepath.Join(mirror, f)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(c), 0o644)
	}
	write("src/moe.cu", "fast\n")
	delta := map[string]string{"src/moe.cu": "h", "gone.cu": ""}
	dir, changed, removed := keepVerifiedDelta(mirror, delta)
	if dir == "" {
		t.Fatal("not kept")
	}
	defer os.RemoveAll(dir)
	write("src/moe.cu", "rewritten while the build ran\n")
	got, _ := os.ReadFile(filepath.Join(dir, "src/moe.cu"))
	if string(got) != "fast\n" || len(changed) != 1 || changed[0] != "src/moe.cu" || len(removed) != 1 || removed[0] != "gone.cu" {
		t.Fatalf("%q %v %v", got, changed, removed)
	}
}

// the tree pushed to the best branch stays there while later trees are parked on the wip branch
func TestParksOverTheWipBranchLeaveTheBestBranchAsItWas(t *testing.T) {
	bare, clone := setupRemote(t)
	const dev = "einsteinOS/dev-7"
	wip, best := devWipBranch(dev, "ub2"), devBestBranch(dev, "ub2")
	mirror := t.TempDir()
	write(t, mirror, "src/moe.cu", "fast")
	held, changed, removed := keepVerifiedDelta(mirror, map[string]string{"src/moe.cu": "h"})
	defer os.RemoveAll(held)
	if err := commitDelta(clone, "o/r", dev, wip, mirror, []string{"src/moe.cu"}, nil, "park 15:58"); err != nil {
		t.Fatal(err)
	}
	if err := commitDelta(clone, "o/r", dev, best, held, changed, removed, "best 15:57"); err != nil {
		t.Fatal(err)
	}
	write(t, mirror, "src/moe.cu", "does not compile")
	if err := commitDelta(clone, "o/r", dev, wip, mirror, []string{"src/moe.cu"}, nil, "park 16:15"); err != nil {
		t.Fatal(err)
	}
	if got := git(t, clone, "--git-dir", bare, "show", wip+":src/moe.cu"); got != "does not compile" {
		t.Fatalf("wip: %q", got)
	}
	if got := git(t, clone, "--git-dir", bare, "show", best+":src/moe.cu"); got != "fast" {
		t.Fatalf("the best branch was parked over: %q", got)
	}
}

// da932087 counted the lines of each file differing from its sha256: every file was one line put
// in and one taken out. The text is read, the kept tree's from the commit it was pushed as
func TestTheLinesSinceTheTreeWhoseTokensAgreedAreCountedFromTheFilesText(t *testing.T) {
	bare, clone := setupRemote(t)
	_ = bare
	const dev = "einsteinOS/dev-7"
	best := devBestBranch(dev, "ul")
	mirror := t.TempDir()
	write(t, mirror, "src/moe.cu", "a\nb\nc\n")
	if err := commitDelta(clone, "o/r", dev, best, mirror, []string{"src/moe.cu"}, nil, "best"); err != nil {
		t.Fatal(err)
	}
	e2eAgreedMu.Lock()
	delete(e2eAgreedBy, "ul")
	delete(e2eAgreedParkBy, "ul")
	e2eAgreedMu.Unlock()
	noteE2EAgreedTree("ul", map[string]string{"src/moe.cu": "h1"}, time.Date(2026, 12, 9, 15, 57, 48, 0, time.Local), 5.28)
	noteE2EAgreedPark("ul", best, KernelPushed("o/r", best), time.Now())
	write(t, mirror, "src/moe.cu", "a\nx\ny\nz\n")
	s := e2eAgreedSince("ul", map[string]string{"src/moe.cu": "h2"}, e2eAgreedTextIn(clone, "ul"), mirrorText(mirror), 0)
	if !strings.Contains(s, "src/moe.cu: 3 line(s) put in, 2 taken out since") {
		t.Fatal(s)
	}
	// the kept tree's text not to be read: the file is said to differ, nothing counted
	s = e2eAgreedSince("ul", map[string]string{"src/moe.cu": "h2"}, func(string) (string, bool) { return "", false }, mirrorText(mirror), 0)
	if !strings.Contains(s, "src/moe.cu: differs from it") || strings.Contains(s, "line(s)") {
		t.Fatal(s)
	}
}

// 12/10 01:56:26 the tokens agreed at 1.88 tok/s, and nothing sent back said a tree whose tokens
// agreed had run at 5.28: both rates are said, as measured
func TestTheRateOfTheTreeWhoseTokensAgreedIsSaidBesideThisRunsRate(t *testing.T) {
	e2eAgreedMu.Lock()
	delete(e2eAgreedBy, "urt")
	delete(e2eAgreedParkBy, "urt")
	e2eAgreedMu.Unlock()
	noteE2EAgreedTree("urt", map[string]string{"moe.cu": "h1"}, time.Date(2026, 12, 9, 15, 57, 48, 0, time.Local), 5.28)
	none := func(string) (string, bool) { return "", false }
	s := e2eAgreedSince("urt", map[string]string{"moe.cu": "h2"}, none, none, 1.8812)
	if !strings.Contains(s, "at 5.28 tok/s, the fastest whose tokens agreed") || !strings.Contains(s, "this verification's end-to-end run: 1.88 tok/s, the tree above's 5.28") {
		t.Fatal(s)
	}
	if s := e2eAgreedSince("urt", map[string]string{"moe.cu": "h2"}, none, none, 0); strings.Contains(s, "this verification's") {
		t.Fatalf("no run measured in this verification: %s", s)
	}
}

// a unit that passes is merged into the dev branch: its best branch is deleted like its wip branches
func TestAPassedUnitLeavesNoBestBranchBehind(t *testing.T) {
	bare, clone := setupRemote(t)
	const dev = "einsteinOS/dev-7"
	const unit = "ubp"
	best := devBestBranch(dev, unit)
	mirror := t.TempDir()
	git(t, clone, "checkout", "-q", "-B", dev, "origin/"+dev)
	write(t, mirror, "src/moe.cu", "fast")
	if err := commitDelta(clone, "o/r", dev, best, mirror, []string{"src/moe.cu"}, nil, "best"); err != nil {
		t.Fatal(err)
	}
	e2eAgreedMu.Lock()
	delete(e2eAgreedBy, unit)
	delete(e2eAgreedParkBy, unit)
	e2eAgreedMu.Unlock()
	noteE2EAgreedTree(unit, map[string]string{"src/moe.cu": "h"}, time.Now(), 5.28)
	noteE2EAgreedPark(unit, best, KernelPushed("o/r", best), time.Now())
	if !remoteHasBranch(bare, best) {
		t.Fatal("not pushed")
	}
	if _, err := devPushVerdict(clone, mirror, "o/r", dev, dev, unit, []string{"src/moe.cu"}, nil, "pass", true); err != nil {
		t.Fatal(err)
	}
	if remoteHasBranch(bare, best) {
		t.Fatal("the best branch was left behind")
	}
	if !remoteHas(t, bare, dev, "src/moe.cu") {
		t.Fatal("not on the dev branch")
	}
}

// 12/09 15:36:13 the moe part started eleven minutes after the run of 15:25:16 generated the
// implementation's tokens at 5.32 tok/s, with its scope and no word of that run: a part starting
// is told the mirror's files are that tree's, or which of them differ from it
func TestAPartStartingIsToldOfTheTreeWhoseTokensAgreed(t *testing.T) {
	e2eAgreedMu.Lock()
	delete(e2eAgreedBy, "upb")
	delete(e2eAgreedParkBy, "upb")
	e2eAgreedMu.Unlock()
	mirror := t.TempDir()
	write(t, mirror, "src/kernels/gpu/moe_bf16_layer.cu", "fast\n")
	write(t, mirror, "src/driver/q35_attn.cu", "attn\n")
	if s := e2eAgreedPartBlock("upb", mirror); s != "" {
		t.Fatalf("no tree whose tokens agreed: %s", s)
	}
	snap, err := snapshotTree(mirror)
	if err != nil {
		t.Fatal(err)
	}
	noteE2EAgreedTree("upb", snap, time.Date(2026, 12, 9, 15, 25, 16, 0, time.Local), 5.32)
	s := e2eAgreedPartBlock("upb", mirror)
	if !strings.Contains(s, "the unit's files are those of the tree the end-to-end run of the verification at 15:25:16 ran on") || !strings.Contains(s, "at 5.32 tok/s") {
		t.Fatal(s)
	}
	write(t, mirror, "src/kernels/gpu/moe_bf16_layer.cu", "rewritten\n")
	s = e2eAgreedPartBlock("upb", mirror)
	if !strings.Contains(s, "1 file(s) of the unit differ") || !strings.Contains(s, "src/kernels/gpu/moe_bf16_layer.cu: differs from it") {
		t.Fatal(s)
	}
}

// 12/10 02:52:06 to 05:26:33 the evaluations' runs generated the implementation's tokens and were
// compared with nothing: the unit's fastest run whose tokens agreed is what a run is compared with
func TestARunComparedWithNothingIsComparedWithTheUnitsFastestRunWhoseTokensAgreed(t *testing.T) {
	e2eAgreedMu.Lock()
	delete(e2eAgreedBy, "ubest")
	e2eAgreedMu.Unlock()
	run := func(r float64) EvalBenchRun {
		return EvalBenchRun{Metrics: []Metric{{Label: e2eMeasuredLabel, Value: r, Unit: "tok/s", Better: "higher"}}}
	}
	if _, _, _, ok := evalAgainstBest("ubest", run(5.29)); ok {
		t.Fatal("no kept tree: nothing to compare with")
	}
	noteE2EAgreedTree("ubest", map[string]string{"a": "h"}, time.Date(2026, 12, 10, 5, 26, 12, 0, time.UTC), 5.286335546764065)
	c, k, _, ok := evalAgainstBest("ubest", run(5.2863))
	if !ok || k != "" || c.Worse || c.Other == nil || c.Other.Value != 5.286335546764065 {
		t.Fatalf("as fast: %+v %q %v", c, k, ok)
	}
	if _, k, _, ok := evalAgainstBest("ubest", run(5.20)); !ok || k != "" {
		t.Fatalf("within the share: %q", k)
	}
	c, k, text, ok := evalAgainstBest("ubest", run(1.8812))
	if !ok || k != "integration_below_best" || !c.Worse || !strings.Contains(text, "the port 1.8812 tok/s") || !strings.Contains(text, "5.286335546764065 tok/s") || !strings.Contains(text, "12/10 05:26:12") {
		t.Fatalf("slower: %+v %q %s", c, k, text)
	}
	if _, _, _, ok := evalAgainstBest("ubest", EvalBenchRun{}); ok {
		t.Fatal("a run without the kernel's rate is not compared")
	}
}

// 12/10 05:50:36 the tree whose tokens agreed was pushed to the best branch as 748d4b50, the plan
// still held ec355e3d, and at 06:05:47 the branch was set back as not the kernel's: the push is the
// plan's tree to continue from
func TestTheBestBranchsPushIsThePlansTreeToContinueFrom(t *testing.T) {
	const unit = "ubip"
	best := devBestBranch("einsteinOS/dev-c880662efd", unit)
	plan := &DevPlan{}
	plan.NoteInProgress(unit, DevFailure{Kind: "kernel_unported", BaseRef: best, BaseSHA: "ec355e3d"})
	noteBestInProgress(plan, unit, VerifyResult{Gate: GateNothingCompared, GateText: GateNothingCompared + ": nothing"}, best, "748d4b50")
	f := plan.ResumeFrom(unit)
	if f.BaseRef != best || f.BaseSHA != "748d4b50" || f.Kind != GateNothingCompared {
		t.Fatalf("%+v", f)
	}
	noteBestInProgress(plan, unit, VerifyResult{}, best, "")
	if plan.ResumeFrom(unit).BaseSHA != "748d4b50" {
		t.Fatal("a push whose commit is unknown leaves the plan as it was")
	}
}

// 12/11 06:47:20 and 06:49:16 the integration unit's build of 06:46:01 ran at 5.559 and 5.426 tok/s,
// its tokens the implementation's both times, and the second alone was compared with the kept
// 5.554: integration_below_best by 0.3% past the 2%. The same build's runs in the verification are
// compared by the fastest, each rate told; a build slower in every run is still below.
func TestTheSameBuildsRunsAreComparedByTheFastest(t *testing.T) {
	e2eAgreedMu.Lock()
	delete(e2eAgreedBy, "usame")
	e2eAgreedMu.Unlock()
	noteE2EAgreedTree("usame", map[string]string{"a": "h"}, time.Date(2026, 12, 11, 3, 9, 9, 0, time.UTC), 5.554081810803069)
	run := func(r float64) EvalBenchRun {
		return EvalBenchRun{Metrics: []Metric{{Label: e2eMeasuredLabel, Value: r, Unit: "tok/s", Better: "higher"}}}
	}
	if _, k, _, ok := evalAgainstBest("usame", run(5.426226368127206)); !ok || k != "integration_below_best" {
		t.Fatalf("the evaluation's run alone: %q", k)
	}
	if _, k, _, ok := evalAgainstBest("usame", run(5.426226368127206), 5.559364757279941); !ok || k != "" {
		t.Fatalf("the same build ran at 5.559 too: %q", k)
	}
	_, k, text, _ := evalAgainstBest("usame", run(5.30), 5.31)
	if k != "integration_below_best" || !strings.Contains(text, "5.3, 5.31 tok/s") {
		t.Fatalf("every run below: %q %q", k, text)
	}
	// a preview of another build, or of another workspace, is not this build's
	noteE2EPreviewRate("usame", "/tmp/ws", 5.559, time.Now())
	if _, _, ok := e2ePreviewRateOf("usame", "/tmp/other"); ok {
		t.Fatal("another workspace's run")
	}
	noteUnitBuild("usame", ProcTrace{Cmdlines: []string{"bash build.sh"}})
	if _, _, ok := e2ePreviewRateOf("usame", "/tmp/ws"); ok {
		t.Fatal("a run of the build before the last")
	}
}
