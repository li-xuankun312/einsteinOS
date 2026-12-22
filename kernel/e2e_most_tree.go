package kernel

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// The integration unit's verification whose end-to-end run generated the most tokens agreeing with
// the model's implementation from the first, short of all of them, and what the unit's files hold
// now that it did not. 12/22 05:32:18 and 05:51:38 generate_cli's first 29 tokens were
// Qwen3_5MoeForCausalLM's, 1 of 64 apart; the run of 06:49:45, src/model/qwen35_gdn.cu changed since,
// agreed on 13, 2 apart — the position and the implementation's probabilities of 12/21 17:47:51 —
// and the text sent back said the direction's 29 in its list of directions alone, nothing of this
// run having fewer, nor of what had changed since the run that had more. A tree whose tokens all
// agreed is e2e_agreed_tree.go's.

// e2eMostTree: the files of the verification whose run agreed on the most tokens, how many, when.
type e2eMostTree struct {
	At     time.Time
	Agreed int
	Of     int               // the tokens that run generated
	Files  map[string]string // path → sha256 of its contents (wholeTreeOf)
	Branch string            // the dev repo branch its files were pushed to (devMostBranch), "" when not
	Commit string            // the commit pushed there
}

var (
	e2eMostMu sync.Mutex
	e2eMostBy = map[string]e2eMostTree{}
)

// e2eMostDir: where the unit's tree whose run agreed on the most tokens is kept across a restart —
// the crash directory when one is set, else ~/.einsteinos/e2e_most.
var e2eMostDir = func() string {
	if d := crashDir(); d != "" {
		return filepath.Join(d, "e2e_most")
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(h, ".einsteinos", "e2e_most")
}

func e2eMostLoadLocked(unitID string) {
	if _, ok := e2eMostBy[unitID]; ok {
		return
	}
	d := e2eMostDir()
	if d == "" {
		return
	}
	b, err := os.ReadFile(filepath.Join(d, unitID+".json"))
	if err != nil {
		return
	}
	var t e2eMostTree
	if json.Unmarshal(b, &t) == nil && t.Files != nil {
		e2eMostBy[unitID] = t
	}
}

const (
	// %[1]d this run's tokens agreeing from the first, %[2]d of how many, %[3]s when the run with the
	// most was, %[4]d its tokens agreeing, %[5]d of how many, %[6]d files, %[7]s them
	e2eMostSinceFmt = "\n[THIS RUN AGREED ON FEWER TOKENS THAN THE UNIT'S RUN THAT AGREED ON THE MOST — measured]\nthis run's first %[1]d of %[2]d generated token(s) agree with the implementation's; the run at %[3]s agreed on its first %[4]d of %[5]d. %[6]d file(s) of the unit differ from what that run's verification built:\n%[7]s\n"
	// %[1]s the file
	e2eMostChangedFmt = "  %[1]s: changed since"
	e2eMostAddedFmt   = "  %[1]s: written since, that run's tree had no such file"
	e2eMostRemovedFmt = "  %[1]s: taken out since, that run's tree held it"
	e2eMostShownMax   = 12
)

// noteE2EMost: a judged run of unitID agreed on its first agreed of of tokens with whole the files
// its verification built; kept when it is the most the unit's runs agreed on (all of them being
// e2e_agreed_tree.go's). Returns, when it agreed on fewer than the kept run, what of the unit's
// files differs from that run's.
func noteE2EMost(unitID string, whole map[string]string, at time.Time, agreed, of int) (since string, keptNow bool) {
	if of <= 0 || agreed < 0 || agreed >= of {
		return "", false
	}
	e2eMostMu.Lock()
	defer e2eMostMu.Unlock()
	e2eMostLoadLocked(unitID)
	t, had := e2eMostBy[unitID]
	if !had || agreed > t.Agreed {
		kept := make(map[string]string, len(whole))
		for f, c := range whole {
			kept[f] = c
		}
		e2eMostBy[unitID] = e2eMostTree{At: at, Agreed: agreed, Of: of, Files: kept}
		e2eMostSaveLocked(unitID)
		return "", true
	}
	if agreed == t.Agreed {
		return "", false
	}
	var apart []string
	for f, c := range whole {
		was, had := t.Files[f]
		switch {
		case !had:
			apart = append(apart, fmt.Sprintf(e2eMostAddedFmt, f))
		case was != c:
			apart = append(apart, fmt.Sprintf(e2eMostChangedFmt, f))
		}
	}
	for f := range t.Files {
		if _, has := whole[f]; !has {
			apart = append(apart, fmt.Sprintf(e2eMostRemovedFmt, f))
		}
	}
	sort.Strings(apart)
	shown := apart
	if len(shown) > e2eMostShownMax {
		shown = append(append([]string(nil), shown[:e2eMostShownMax]...), fmt.Sprintf("  (+%d more)", len(apart)-e2eMostShownMax))
	}
	since = fmt.Sprintf(e2eMostSinceFmt, agreed, of, t.At.UTC().Format("01/02 15:04:05"), t.Agreed, t.Of, len(apart), strings.Join(shown, "\n"))
	if t.Branch != "" {
		since += fmt.Sprintf(e2eMostOnBranchFmt, t.Branch, t.Commit)
	}
	return since, false
}

func e2eMostSaveLocked(unitID string) {
	if d := e2eMostDir(); d != "" && os.MkdirAll(d, 0o755) == nil {
		if b, err := json.Marshal(e2eMostBy[unitID]); err == nil {
			_ = os.WriteFile(filepath.Join(d, unitID+".json"), b, 0o644)
		}
	}
}

// The tree of the run that agreed on the most tokens was kept as hashes alone: 12/22 06:49 the
// integration unit's run agreed on 13 where the run at 05:51 agreed on 29, and no branch held
// what 05:51's verification built for the conversation to take its files from. It is pushed
// where no park goes over it, and the text giving a run with fewer names it.

// devMostBranch: where the unit's tree whose run agreed on the most tokens, short of all, is pushed.
func devMostBranch(branch, unitID string) string { return devWipBranch(branch, unitID) + "-most" }

// noteE2EMostPushed: the tree kept for unitID at at was pushed to branch as commit.
func noteE2EMostPushed(unitID string, at time.Time, branch, commit string) {
	e2eMostMu.Lock()
	defer e2eMostMu.Unlock()
	t, had := e2eMostBy[unitID]
	if !had || !t.At.Equal(at) {
		return
	}
	t.Branch, t.Commit = branch, commit
	e2eMostBy[unitID] = t
	e2eMostSaveLocked(unitID)
}

const (
	// %[1]s the branch, %[2]s the commit
	e2eMostOnBranchFmt = "that run's verification built the files of branch %[1]s, commit %[2]s.\n"
	// %[1]s the unit, %[2]d agreed, %[3]d generated, %[4]s when it was verified
	e2eMostMsgFmt = "unit %[1]s: the tree whose run agreed on its first %[2]d of %[3]d tokens, the most so far [verified at %[4]s]"
	// %[1]s the repo, %[2]s the unit, %[3]s the branch, %[4]v why
	e2eMostPushFailedLogFmt = "dev_preverify: %[1]s unit %[2]s: the tree whose run agreed on the most tokens was not pushed to %[3]s: %[4]v"
	// %[1]s the branch, %[2]s the commit, %[3]s the repo, %[4]s the unit, %[5]d agreed
	e2eMostPushedLogFmt = "dev_preverify: %[3]s unit %[4]s: the tree whose run agreed on %[5]d tokens, the most so far, is on %[1]s at %[2]s"
)

// e2eMostKept: the unit's tree whose run agreed on the most tokens, short of all, when a branch
// holds it.
func e2eMostKept(unitID string) (e2eMostTree, bool) {
	e2eMostMu.Lock()
	defer e2eMostMu.Unlock()
	e2eMostLoadLocked(unitID)
	t, had := e2eMostBy[unitID]
	return t, had && t.Branch != ""
}
