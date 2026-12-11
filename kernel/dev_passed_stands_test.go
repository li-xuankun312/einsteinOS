package kernel

import (
	"os/exec"
	"strings"
	"testing"
)

func passedStandsGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(c.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// 12/11 1de153fd recorded only the branch a passed tree was pushed into: a record outliving a
// set-back of the branch, or kept from another pipeline's dev branch, still had the unit reviewed.
func TestARecordOfAPushedTreeStandsOnlyWhileItsCommitIsInTheRunsBranch(t *testing.T) {
	dir := t.TempDir()
	passedStandsGit(t, dir, "init", "-q")
	passedStandsGit(t, dir, "commit", "-q", "--allow-empty", "-m", "a")
	pushed := passedStandsGit(t, dir, "rev-parse", "HEAD")
	passedStandsGit(t, dir, "commit", "-q", "--allow-empty", "-m", "b")
	tip := passedStandsGit(t, dir, "rev-parse", "HEAD")
	passedStandsGit(t, dir, "checkout", "-q", "--orphan", "side")
	passedStandsGit(t, dir, "commit", "-q", "--allow-empty", "-m", "elsewhere")
	other := passedStandsGit(t, dir, "rev-parse", "HEAD")
	const branch = "einsteinOS/dev-3b59928b8f"
	passedStandsGit(t, dir, "update-ref", "refs/remotes/origin/"+branch, tip)

	for _, c := range []struct {
		name string
		d    DevPassedPush
		want bool
	}{
		{"its commit under the tip", DevPassedPush{Pushed: branch, SHA: pushed}, true},
		{"the tip itself", DevPassedPush{Pushed: branch, SHA: tip}, true},
		{"set back: its commit not in the branch", DevPassedPush{Pushed: branch, SHA: other}, false},
		{"no commit recorded", DevPassedPush{Pushed: branch}, false},
		{"another pipeline's branch", DevPassedPush{Pushed: "einsteinOS/dev-c880662efd", SHA: pushed}, false},
	} {
		ok, why := passedPushStands(dir, branch, c.d)
		if ok != c.want {
			t.Errorf("%s: stands=%v (%s), want %v", c.name, ok, why, c.want)
		}
		if !ok && why == "" {
			t.Errorf("%s: no reason given", c.name)
		}
	}
	if ok, _ := passedPushStands(dir, "einsteinOS/dev-gone", DevPassedPush{Pushed: "einsteinOS/dev-gone", SHA: pushed}); ok {
		t.Error("a branch the clone does not hold stands")
	}
}

func TestTheCommitOfAWonPushIsTheOneOntoItsBase(t *testing.T) {
	noteKernelPush("o/r", "dev", "1111")
	noteKernelPush("o/r", "dev-wip-u1", "2222")
	if got := wonPushSHA("o/r", "dev", "dev-wip-u1"); got != "2222" {
		t.Errorf("onto its wip base: %q", got)
	}
	if got := wonPushSHA("o/r", "dev", "dev"); got != "1111" {
		t.Errorf("onto the dev branch: %q", got)
	}
}
