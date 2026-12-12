package kernel

import (
	"errors"
	"fmt"
	"strings"
)

// errMergeConflict: the verified tree on a unit's wip branch and the dev branch changed the same
// lines of the same files — no push can bring it in, and no retry of the push changes that.
var errMergeConflict = errors.New("the dev branch and the unit's tree changed the same lines")

// mergeConflictError: which branch would not merge into which, and the files both changed.
type mergeConflictError struct {
	From, To string
	Files    []string
}

func (e *mergeConflictError) Error() string {
	return fmt.Sprintf(mergeConflictErrFmt, e.From, e.To, strings.Join(e.Files, " "))
}

func (e *mergeConflictError) Unwrap() error { return errMergeConflict }

// %[1]s the unit's branch, %[2]s the dev branch, %[3]s the files
const mergeConflictErrFmt = "merge %[1]s into %[2]s: both changed the same lines of %[3]s"

// gitMergeConflicts: the files a merge of from into the checked-out branch of dir leaves in
// conflict, the merge then aborted, the clone as it was.
func gitMergeConflicts(dir, from string) []string {
	runLocalGit(fmt.Sprintf("cd %q && git -c user.email=einsteinOS@kernel -c user.name=einsteinOS merge --no-ff --no-commit %q >/dev/null 2>&1", dir, from), dir)
	files := strings.Fields(gitLine(dir, "diff", "--name-only", "--diff-filter=U"))
	runLocalGit(fmt.Sprintf("cd %q && git merge --abort 2>/dev/null", dir), dir)
	return files
}

// FailMergeConflict: an attempt whose verified tree would not merge into the dev branch — not
// counted against the unit (its tree passed), and not the network's failure.
const FailMergeConflict = "merge_conflict"

// mergeConflictFailure: the failure an attempt ends with when its verdict's push met a merge
// conflict (err), the next attempt continuing from the unit's branch that holds its verified
// tree; false when err is not one. 12/12 11:25:31 u4decb4e657's verified tree would not merge,
// and the push error was taken for the network's: the unit requeued, to be verified again for an
// hour and meet the same conflict, until six in a row stopped the run.
func mergeConflictFailure(err error, devRepo string) (DevFailure, bool) {
	var mc *mergeConflictError
	if !errors.As(err, &mc) {
		return DevFailure{}, false
	}
	return DevFailure{Kind: FailMergeConflict, Text: mc.Error(), BaseRef: mc.From, BaseSHA: KernelPushed(devRepo, mc.From)}, true
}

// %[1]s the repo, %[2]s the unit, %[3]v the conflict
const mergeConflictLogFmt = "dev_from_theorems: %[1]s unit %[2]s: %[3]v — the attempt ends on it, not counted against the unit; the next continues from its branch"

// mergeBranchIntoUnit merges the dev branch to into the unit's branch from, the files both
// changed taken as the dev branch holds them and every other change of the unit's kept, pushes
// from, and returns its new commit: the tree the unit's next attempt continues from, which then
// merges into the dev branch, verified again as any attempt's tree is. 12/12 11:25:31
// u4decb4e657's tree would not merge for two build scripts u8d6745405d's merged tree had changed,
// and its next attempt would have continued from the same tree to the same conflict.
func mergeBranchIntoUnit(cloneDir, devRepo, from, to string) (string, error) {
	if err := gitUseBranchFromRemote(cloneDir, from, to); err != nil {
		return "", err
	}
	msg := fmt.Sprintf(mergeBranchIntoUnitMsgFmt, to, from)
	if err := runLocalGit(fmt.Sprintf("cd %q && git -c user.email=einsteinOS@kernel -c user.name=einsteinOS merge --no-ff -X theirs %q -m %q 2>&1", cloneDir, "origin/"+to, msg), cloneDir); err != nil {
		runLocalGit(fmt.Sprintf("cd %q && git merge --abort 2>/dev/null", cloneDir), cloneDir)
		return "", fmt.Errorf("merge origin/%s into %s: %w", to, from, err)
	}
	if err := devGitPush(cloneDir, devRepo, from, 20); err != nil {
		return "", err
	}
	sha := gitLine(cloneDir, "rev-parse", "HEAD")
	noteKernelPush(devRepo, from, sha)
	return sha, nil
}

// %[1]s the dev branch, %[2]s the unit's branch
const mergeBranchIntoUnitMsgFmt = "merge %[1]s into %[2]s: the files both changed as %[1]s holds them"

// %[1]s the repo, %[2]s the unit, %[3]s the dev branch, %[4]s the unit's branch, %[5]s the commit
const mergeBranchIntoUnitLogFmt = "dev_from_theorems: %[1]s unit %[2]s: %[3]s merged into %[4]s (%[5]s), the files both changed as %[3]s holds them — the next attempt continues from it"

// mergeConflictFacts: for each file of a conflict, the commits of the dev branch to that changed
// it since the unit's tree fromSHA left it — when, and their subjects, which name the unit whose
// tree each merged — and the unit's own version as a diff against the version the dev branch
// holds, which its next attempt continues from. 12/12 u4decb4e657's and u8d6745405d's changes to
// .einsteinOS/verify/pd9efd3692a/build.sh were both made to link native_flash_attn_step.
func mergeConflictFacts(cloneDir, fromSHA, to string, files []string) string {
	if fromSHA == "" || len(files) == 0 {
		return ""
	}
	tip := "origin/" + to
	base := gitLine(cloneDir, "merge-base", fromSHA, tip)
	var b strings.Builder
	for _, f := range files {
		commits := ""
		if base != "" {
			commits = gitLine(cloneDir, "log", "--format=    %h %cd %s", "--date=format:%m/%d %H:%M:%S", base+".."+tip, "--", f)
		}
		if commits == "" {
			commits = mergeConflictNoCommits
		}
		diff := gitLine(cloneDir, "diff", tip, fromSHA, "--", f)
		if len(diff) > mergeConflictDiffMax {
			diff = diff[:mergeConflictDiffMax] + "\n…"
		}
		b.WriteString(fmt.Sprintf(mergeConflictFileFmt, f, to, commits, diff))
	}
	return fmt.Sprintf(mergeConflictFactsFmt, to, b.String())
}

const (
	// the attempt's prompt gives a failure's first 3500 bytes (unitPrompt): two files' diffs fit
	mergeConflictDiffMax = 1200
	// %[1]s the dev branch, %[2]s the files
	mergeConflictFactsFmt = "[THE FILES YOUR VERIFIED TREE AND %[1]s BOTH CHANGED — this attempt continues from your tree with them as %[1]s holds them]\n%[2]s"
	// %[1]s the file, %[2]s the dev branch, %[3]s its commits, %[4]s the diff
	mergeConflictFileFmt   = "  %[1]s — changed on %[2]s since your tree left it by:\n%[3]s\n  your version, as a diff from %[2]s's:\n%[4]s\n"
	mergeConflictNoCommits = "    (no commit found)"
)

// passedTreeOnBase: when an attempt's verdict passed and its push put the tree on the unit's
// branch baseRef (its commit there now, not before) but not into the dev branch, where the
// requeued attempt continues — that commit — in place of a tree the attempt had parked before it
// passed. 12/12 u4decb4e657's verified tree was committed onto einsteinOS/dev-3b59928b8f-wip-
// u4decb4e657 at 11:25:23 and its push into the dev branch failed; the requeued attempt, and at
// 14:19:49 the run after a restart, continued from …-wip-u4decb4e657-cont, the tree it had
// rejected for compile_fail before.
func passedTreeOnBase(out UnitVerifyOutcome, baseRef, branch, before, now string) (DevFailure, bool) {
	if !out.Verified || !out.Result.Passed() || baseRef == branch || now == "" || now == before {
		return DevFailure{}, false
	}
	return DevFailure{Kind: passedTreeOnBaseKind, BaseRef: baseRef, BaseSHA: now}, true
}

const passedTreeOnBaseKind = "passed_not_merged"

// %[1]s the repo, %[2]s the unit, %[3]s its branch, %[4]s the commit
const passedTreeOnBaseLogFmt = "dev_from_theorems: %[1]s unit %[2]s: its passed tree is on %[3]s (%[4]s) and not yet in the dev branch — the requeued attempt continues from it"

// %[1]s the repo, %[2]s the unit, %[3]s its branch, %[4]s the commit
const passedTreeResumeLogFmt = "dev_from_theorems: %[1]s unit %[2]s: its last attempt's tree passed every gate and is on %[3]s (%[4]s), not yet in the dev branch — continuing from it"
