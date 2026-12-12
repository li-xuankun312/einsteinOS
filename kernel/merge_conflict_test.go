package kernel

import (
	"errors"
	"strings"
	"testing"
)

// conflictRemote: a remote whose dev branch einsteinOS/dev-7 and the unit's wip branch both
// changed the same line of a build script, as 12/12 u8d6745405d (merged) and u4decb4e657 (verified)
// both changed .einsteinOS/verify/pd9efd3692a/build.sh.
func conflictRemote(t *testing.T) (bare, clone, wip string) {
	bare, clone = setupRemote(t)
	const f = ".einsteinOS/verify/pd9efd3692a/build.sh"
	wip = "einsteinOS/dev-7-wip-u4decb4e657"
	git(t, clone, "checkout", "-q", "-b", wip, "origin/einsteinOS/dev-7")
	write(t, clone, f, "nvcc native_flash_attn.cu -o a\n")
	write(t, clone, "src/gdn_fused.cu", "own\n")
	git(t, clone, "add", "-A")
	git(t, clone, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "-m", "unit")
	git(t, clone, "push", "-q", "origin", wip)
	git(t, clone, "checkout", "-q", "-b", "other", "origin/einsteinOS/dev-7")
	write(t, clone, f, "nvcc native_flash_attn.cu flash_short.cu -o a\n")
	git(t, clone, "add", "-A")
	git(t, clone, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "-m", "merge verified u8d6745405d")
	git(t, clone, "push", "-q", "origin", "other:einsteinOS/dev-7")
	return bare, clone, wip
}

// 12/12 11:25:31 u4decb4e657's verified tree would not merge into the dev branch, and the error
// was taken for the network's: the unit was requeued, to be verified again and conflict again.
func TestAVerifiedTreeThatWouldNotMergeIsAConflictOfItsFilesNotTheNetworks(t *testing.T) {
	_, clone, wip := conflictRemote(t)
	err := promoteBranch(clone, "o/baloon", wip, "einsteinOS/dev-7")
	var mc *mergeConflictError
	if !errors.As(err, &mc) || !errors.Is(err, errMergeConflict) {
		t.Fatalf("not a conflict: %v", err)
	}
	if strings.Join(mc.Files, " ") != ".einsteinOS/verify/pd9efd3692a/build.sh" || mc.From != wip {
		t.Errorf("conflict: %+v", mc)
	}
	if st := gitLine(clone, "status", "--porcelain"); st != "" {
		t.Errorf("the clone is left mid-merge: %q", st)
	}
	f, ok := mergeConflictFailure(err, "o/baloon")
	if !ok || f.Kind != FailMergeConflict || f.BaseRef != wip {
		t.Fatalf("failure: %+v %v", f, ok)
	}
	p := &DevPlan{}
	p.Fail("u4decb4e657", f)
	if p.FixAttempts["u4decb4e657"] != 0 {
		t.Errorf("counted against the unit: %d", p.FixAttempts["u4decb4e657"])
	}
	if p.ResumeFrom("u4decb4e657").BaseRef != wip {
		t.Error("the next attempt does not continue from the unit's branch")
	}
	if _, ok := mergeConflictFailure(errors.New("push: connection reset"), "o/baloon"); ok {
		t.Error("a network error taken for a conflict")
	}
}

// 12/12 u4decb4e657's next attempt would have continued from the same tree to the same conflict.
func TestTheDevBranchIsMergedIntoAUnitsConflictingBranchTakingItsSideOfTheConflict(t *testing.T) {
	bare, clone, wip := conflictRemote(t)
	sha, err := mergeBranchIntoUnit(clone, "o/baloon", wip, "einsteinOS/dev-7")
	if err != nil || sha == "" {
		t.Fatalf("merge: %q %v", sha, err)
	}
	show := func(ref, f string) string {
		return gitLine(bare, "--git-dir", bare, "show", ref+":"+f)
	}
	if got := show(wip, ".einsteinOS/verify/pd9efd3692a/build.sh"); got != "nvcc native_flash_attn.cu flash_short.cu -o a" {
		t.Errorf("the conflicting file: %q", got)
	}
	if got := show(wip, "src/gdn_fused.cu"); got != "own" {
		t.Errorf("the unit's own change: %q", got)
	}
	if err := promoteBranch(clone, "o/baloon", wip, "einsteinOS/dev-7"); err != nil {
		t.Errorf("still does not merge: %v", err)
	}
}

// 12/12 u4decb4e657's and u8d6745405d's changes to the same build script were both made to link
// native_flash_attn_step; the next attempt is told whose commit the dev branch's version is and
// what its own was.
func TestAConflictsNextAttemptIsGivenWhoChangedEachFileOnTheBranchAndItsOwnVersion(t *testing.T) {
	_, clone, wip := conflictRemote(t)
	git(t, clone, "fetch", "-q", "origin")
	own := gitLine(clone, "rev-parse", "origin/"+wip)
	got := mergeConflictFacts(clone, own, "einsteinOS/dev-7", []string{".einsteinOS/verify/pd9efd3692a/build.sh"})
	for _, w := range []string{".einsteinOS/verify/pd9efd3692a/build.sh", "merge verified u8d6745405d", "-nvcc native_flash_attn.cu flash_short.cu -o a", "+nvcc native_flash_attn.cu -o a"} {
		if !strings.Contains(got, w) {
			t.Errorf("%q not in:\n%s", w, got)
		}
	}
	if mergeConflictFacts(clone, "", "einsteinOS/dev-7", []string{"x"}) != "" {
		t.Error("facts with no tree of the unit's")
	}
}

// 12/12 u4decb4e657's verified tree was committed onto …-wip-u4decb4e657 at 11:25:23 and did not
// reach the dev branch; its requeued attempt, and the run after a restart at 14:19:49, continued
// from …-wip-u4decb4e657-cont, the tree it had rejected for compile_fail before.
func TestARequeuedAttemptWhosePassedTreeIsOnItsBranchContinuesFromIt(t *testing.T) {
	passed := UnitVerifyOutcome{Verified: true, Result: VerifyResult{Compile: "pass", Smoke: "pass"}}
	const wip, dev = "einsteinOS/dev-3b59928b8f-wip-u4decb4e657", "einsteinOS/dev-3b59928b8f"
	f, ok := passedTreeOnBase(passed, wip, dev, "aaa", "bbb")
	if !ok || f.BaseRef != wip || f.BaseSHA != "bbb" {
		t.Fatalf("%+v %v", f, ok)
	}
	p := &DevPlan{}
	p.NoteInProgress("u4decb4e657", DevFailure{Kind: "compile_fail", BaseRef: wip + "-cont"})
	p.NoteInProgress("u4decb4e657", f)
	if got := p.ResumeFrom("u4decb4e657"); got.BaseRef != wip || got.BaseSHA != "bbb" {
		t.Errorf("continues from %q", got.BaseRef)
	}
	for name, c := range map[string]struct {
		out          UnitVerifyOutcome
		base, before string
	}{
		"failed verdict":    {UnitVerifyOutcome{Verified: true, Result: VerifyResult{Compile: "fail"}}, wip, "aaa"},
		"nothing committed": {passed, wip, "bbb"},
		"on the dev branch": {passed, dev, "aaa"},
	} {
		if _, ok := passedTreeOnBase(c.out, c.base, dev, c.before, "bbb"); ok {
			t.Errorf("%s: recorded", name)
		}
	}
}
