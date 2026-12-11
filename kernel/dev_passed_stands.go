package kernel

import (
	"fmt"
	"os/exec"
)

// wonPushSHA: the commit devPushWon put the attempt's tree in — the commit onto baseRef when
// the attempt was on another branch than the dev branch (promoted into it), else onto the dev
// branch — as noted when it was pushed (noteKernelPush), or "".
func wonPushSHA(devRepo, branch, baseRef string) string {
	onto := branch
	if baseRef != "" && baseRef != branch {
		onto = baseRef
	}
	return KernelPushed(devRepo, onto)
}

// passedPushStands: whether the tree a unit's record says was pushed after passing every gate is
// still in branch, as the clone's origin holds it — pushed into branch, and its commit an
// ancestor of branch's tip — and, when not, why. 12/11 1de153fd recorded the branch alone: a
// record outliving a set-back of the branch, or a record of another pipeline's dev branch, would
// have had the unit reviewed on a tree the branch no longer holds.
func passedPushStands(cloneDir, branch string, d DevPassedPush) (bool, string) {
	if d.Pushed != branch {
		return false, fmt.Sprintf(passedPushOtherBranchFmt, d.Pushed, branch)
	}
	if d.SHA == "" {
		return false, passedPushNoSHA
	}
	tip := gitLine(cloneDir, "rev-parse", "-q", "--verify", "refs/remotes/origin/"+branch)
	if tip == "" {
		return false, fmt.Sprintf(passedPushNoBranchFmt, branch)
	}
	c := exec.Command("git", "merge-base", "--is-ancestor", d.SHA, tip)
	c.Dir = cloneDir
	if err := c.Run(); err != nil {
		return false, fmt.Sprintf(passedPushNotAncestorFmt, shortSHA(d.SHA), branch, shortSHA(tip))
	}
	return true, ""
}

const (
	// %[1]s the branch recorded, %[2]s the run's dev branch
	passedPushOtherBranchFmt = "it was pushed into %[1]s and this run's dev branch is %[2]s"
	passedPushNoSHA          = "the record holds no commit to find on the branch"
	// %[1]s the branch
	passedPushNoBranchFmt = "%[1]s was not found"
	// %[1]s the commit recorded, %[2]s the branch, %[3]s its tip
	passedPushNotAncestorFmt = "its commit %[1]s is not in %[2]s, whose tip is %[3]s"
)
