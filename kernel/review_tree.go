package kernel

// review_tree.go — the unit's files as the branch holds them after the kernel's push, one
// tar.gz for the reviewer's sandbox beside the attempt's conversation.
//
// 12/11 08:35:24 the integration unit's parked tree passed every gate as it was parked and no
// conversation was started (19422628); its review had no conversation to read, its git clone
// in the sandbox brought nothing, and at 08:37:23 it answered FAIL: "dev repo and .einsteinOS
// artifacts not present in the working environment; results could not be verified" — of the tree
// merged into einsteinOS/dev-c880662efd at 08:35:56.

import (
	"fmt"
	"os/exec"
	"strings"
	"sync"
)

// %[1]s the archive's path, %[2]s the branch, %[3]s how many files
const reviewTreeFmt = "[THE UNIT'S FILES ON %[2]s] %[3]s file(s) the unit's commits wrote, as the branch holds them after the kernel's push: %[1]s (tar.gz)\n"

var (
	reviewTreesMu sync.Mutex
	reviewTrees   = map[string]ForkFile{}
)

func noteReviewTree(unitID string, f ForkFile) {
	reviewTreesMu.Lock()
	defer reviewTreesMu.Unlock()
	reviewTrees[unitID] = f
}

// takeReviewTree: the archive noted for unitID's review, once.
func takeReviewTree(unitID string) (ForkFile, bool) {
	reviewTreesMu.Lock()
	defer reviewTreesMu.Unlock()
	f, ok := reviewTrees[unitID]
	delete(reviewTrees, unitID)
	return f, ok
}

// reviewTreeGit: git run in a clone; a variable for tests.
var reviewTreeGit = func(dir string, args ...string) ([]byte, error) {
	return exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
}

// reviewTreeArchive: a tar.gz of the files unitID's commits wrote on branch (devUnitPriorFiles),
// as the remote branch holds them in the clone dir, and how many.
func reviewTreeArchive(dir, branch, unitID string) (ForkFile, int, bool) {
	prior := devUnitPriorFiles(dir, branch, unitID)
	if len(prior) == 0 {
		return ForkFile{}, 0, false
	}
	// a file a commit of the unit wrote and a later one removed is not on the branch
	held, err := reviewTreeGit(dir, append([]string{"ls-tree", "-r", "--name-only", "origin/" + branch, "--"}, prior...)...)
	if err != nil {
		return ForkFile{}, 0, false
	}
	files := strings.Fields(string(held))
	if len(files) == 0 {
		return ForkFile{}, 0, false
	}
	args := append([]string{"archive", "--format=tar.gz", "origin/" + branch, "--"}, files...)
	b, err := reviewTreeGit(dir, args...)
	if err != nil || len(b) == 0 {
		return ForkFile{}, 0, false
	}
	return ForkFile{Name: fmt.Sprintf("unit_files_%s.tar.gz", unitID), Data: b}, len(files), true
}
