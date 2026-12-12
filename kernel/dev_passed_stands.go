package kernel

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime/debug"
	"sync"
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

// kernelBuild: what tells this kernel's build from another's — the commit it was built from,
// when the build recorded one (go build), else the digest of its executable (go run records
// none). A restart is how a new gate reaches the run (12/11 30346539, 4e0a81ca).
func kernelBuild() string {
	kernelBuildOnce.Do(func() {
		if bi, ok := debug.ReadBuildInfo(); ok {
			for _, s := range bi.Settings {
				if s.Key == "vcs.revision" && s.Value != "" {
					kernelBuildID = "commit " + shortSHA(s.Value)
					return
				}
			}
		}
		exe, err := os.Executable()
		if err != nil {
			return
		}
		f, err := os.Open(exe)
		if err != nil {
			return
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err == nil {
			kernelBuildID = "executable " + hex.EncodeToString(h.Sum(nil))[:12]
		}
	})
	return kernelBuildID
}

var (
	kernelBuildOnce sync.Once
	kernelBuildID   string
)

// passedPushReviewFacts: what the review of a unit resumed from its record is given of the
// verification behind it — that a kernel of another build measured its gates, when it did, so
// the verdict is read as given on that build's gates, not this one's. Returns the status entries
// and the log line's text, "" when the build is this one.
func passedPushReviewFacts(d DevPassedPush, now string) (map[string]string, string) {
	if d.Kernel == now {
		return nil, ""
	}
	then := d.Kernel
	if then == "" {
		then = passedPushKernelUnrecorded
	}
	text := fmt.Sprintf(passedPushOtherKernelFmt, d.At.UTC().Format("01/02 15:04:05"), then, now)
	return map[string]string{"gates_measured_by": text}, text
}

const (
	// %[1]s when its tree was taken, %[2]s the build that measured it, %[3]s this one
	passedPushOtherKernelFmt   = "the gates of the tree taken at %[1]s were measured by the kernel's build %[2]s; this review is run by %[3]s, and a gate this build has that that one did not was not measured on the tree"
	passedPushKernelUnrecorded = "not recorded"
)

// passedPushStatus: the status a record of a pushed tree keeps — the verification's, and the
// attempt's conversation as dev_conv, the key a review reads it by (pr_exec.go). 12/11 1de153fd
// resumed a unit's review from its record with no conversation: the review of 08:37:23 that
// day, given none, answered FAIL for what it could not read.
func passedPushStatus(st map[string]string, conv string) map[string]string {
	out := make(map[string]string, len(st)+1)
	for k, v := range st {
		out[k] = v
	}
	if conv != "" {
		out["dev_conv"] = conv
	}
	return out
}

// wonOutcomeFromRecord: the outcome a unit resumed from its record of a pushed tree is reviewed
// with — verified, passed, pushed where the record says, with the record's status and files —
// in place of a verification run again.
func wonOutcomeFromRecord(d DevPassedPush) UnitVerifyOutcome {
	out := UnitVerifyOutcome{Verified: true, Pushed: d.Pushed, Status: map[string]string{}, Changed: d.Changed, Removed: d.Removed, Result: VerifyResult{Compile: "pass", Smoke: "pass"}}
	for k, v := range d.Status {
		out.Status[k] = v
	}
	return out
}

// wonVerdict: the outcome of an attempt one of whose trees passed every gate — the push made
// when it passed, or, that push not made, the push made now (push).
func wonVerdict(pushed bool, pushedOut UnitVerifyOutcome, push func() UnitVerifyOutcome) UnitVerifyOutcome {
	if pushed {
		return pushedOut
	}
	return push()
}
