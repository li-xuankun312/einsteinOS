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
