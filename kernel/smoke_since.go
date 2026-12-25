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

// A unit's test.sh may fail on a test of the unit's own code a verification before it passed.
// 12/22 08:33:56 the integration unit's test.sh passed; at 09:19:07 it failed on gdn_parity,
// "FAIL: gdn_step output = decay, contract, rank-1 update, read with updated state (6.08992004 vs
// 20.8768143)", gdn_step being the unit's own and no kernel another unit's port map writes, so
// that [KERNELS OTHER UNITS PORTED THAT DIFFER FROM THE BRANCH …] (f49ce093) said nothing of it;
// the text gave the failing lines alone, nothing of test.sh having passed at 08:33 nor of the
// files changed since, and at 09:31:17 the conversation changed tests/k60_integration/gdn_parity.cu.

// smokePassedTree: the files of the unit's last verification whose test.sh passed, and when.
type smokePassedTree struct {
	At    time.Time
	Files map[string]string // path → sha256 of its contents (wholeTreeOf)
}

var (
	smokePassedMu sync.Mutex
	smokePassedBy = map[string]smokePassedTree{}
)

// smokePassedDir: where it is kept across a restart — the crash directory when one is set, else
// ~/.einsteinos/smoke_passed.
var smokePassedDir = func() string {
	if d := crashDir(); d != "" {
		return filepath.Join(d, "smoke_passed")
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(h, ".einsteinos", "smoke_passed")
}

func smokePassedLoadLocked(unitID string) {
	if _, ok := smokePassedBy[unitID]; ok {
		return
	}
	d := smokePassedDir()
	if d == "" {
		return
	}
	b, err := os.ReadFile(filepath.Join(d, unitID+".json"))
	if err != nil {
		return
	}
	var t smokePassedTree
	if json.Unmarshal(b, &t) == nil && t.Files != nil {
		smokePassedBy[unitID] = t
	}
}

const (
	// %[1]s when test.sh last passed, %[2]d files, %[3]s them
	smokeSinceFmt = "\n[TEST.SH PASSED AT THIS UNIT'S VERIFICATION OF %[1]s — measured]\n%[2]d file(s) of the unit differ from what that verification built:\n%[3]s\n"
	// %[1]s the file
	smokeSinceChangedFmt = "  %[1]s: changed since"
	smokeSinceAddedFmt   = "  %[1]s: written since, that verification's tree had no such file"
	smokeSinceRemovedFmt = "  %[1]s: taken out since, that verification's tree held it"
	smokeSinceShownMax   = 12
)

// noteSmoke: a verification of unitID built whole and its test.sh ended smoke ("pass", "fail" or
// another). A pass is kept; a fail is given, when a verification of the unit passed test.sh
// before, when that was and the files that differ from what it built.
func noteSmoke(unitID string, whole map[string]string, at time.Time, smoke string) string {
	smokePassedMu.Lock()
	defer smokePassedMu.Unlock()
	smokePassedLoadLocked(unitID)
	switch smoke {
	case "pass":
		kept := make(map[string]string, len(whole))
		for f, c := range whole {
			kept[f] = c
		}
		smokePassedBy[unitID] = smokePassedTree{At: at, Files: kept}
		if d := smokePassedDir(); d != "" && os.MkdirAll(d, 0o755) == nil {
			if b, err := json.Marshal(smokePassedBy[unitID]); err == nil {
				_ = os.WriteFile(filepath.Join(d, unitID+".json"), b, 0o644)
			}
		}
		return ""
	case "fail":
	default:
		return ""
	}
	t, had := smokePassedBy[unitID]
	if !had {
		return ""
	}
	apart := treeApart(t.Files, whole, smokeSinceChangedFmt, smokeSinceAddedFmt, smokeSinceRemovedFmt)
	if len(apart) == 0 {
		return ""
	}
	shown := apart
	if len(shown) > smokeSinceShownMax {
		shown = append(append([]string(nil), shown[:smokeSinceShownMax]...), fmt.Sprintf("  (+%d more)", len(apart)-smokeSinceShownMax))
	}
	return fmt.Sprintf(smokeSinceFmt, t.At.UTC().Format("01/02 15:04:05"), len(apart), strings.Join(shown, "\n"))
}

// treeApart: the files of now that then did not hold as they are, each in changed, added or
// removed, sorted.
func treeApart(then, now map[string]string, changed, added, removed string) []string {
	var apart []string
	for f, c := range now {
		was, had := then[f]
		switch {
		case !had:
			apart = append(apart, fmt.Sprintf(added, f))
		case was != c:
			apart = append(apart, fmt.Sprintf(changed, f))
		}
	}
	for f := range then {
		if _, has := now[f]; !has {
			apart = append(apart, fmt.Sprintf(removed, f))
		}
	}
	sort.Strings(apart)
	return apart
}
