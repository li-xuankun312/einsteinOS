package kernel

// lean_accepted.go — the Lean files Axle checked with no error, by their content, for the review.
//
// 12/15 14:57:57 to 14:58:00 Axle checked u08cb27e0ae's three Lean files with no error and
// lean_unproved passed; at 15:03:01 the review said the proofs "were never verified", its own
// commands to verify them (on /mnt/user-data) not run on this machine and nothing in its prompt
// saying the kernel had.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	leanAcceptedMu sync.Mutex
	leanAcceptedAt = map[string]time.Time{} // sha256 of a file's content -> when Axle accepted it
)

func leanContentKey(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:])
}

func noteLeanAccepted(text string, at time.Time) {
	leanAcceptedMu.Lock()
	leanAcceptedAt[leanContentKey(text)] = at
	leanAcceptedMu.Unlock()
}

func leanAcceptedWhen(text string) (time.Time, bool) {
	leanAcceptedMu.Lock()
	defer leanAcceptedMu.Unlock()
	t, ok := leanAcceptedAt[leanContentKey(text)]
	return t, ok
}

const (
	leanAcceptedHead = "[THE UNIT'S LEAN AS THE KERNEL HAD AXLE CHECK IT — measured, by each file's content as the review is given it]\n"
	// %[1]s the file, %[2]s the environment, %[3]s when
	leanAcceptedLineFmt = "  %[1]s: checked by Axle (%[2]s) with no error at %[3]s, in this content\n"
	// %[1]s the file
	leanNotAcceptedLineFmt = "  %[1]s: not checked by Axle with no error in this content\n"
)

// leanAcceptedBlock: for each Lean file of the unit's modules under mirror, whether Axle checked
// that content with no error and when ("" when the unit has no Lean file there).
func leanAcceptedBlock(mirror string, modules []string) string {
	var files []string
	for _, m := range modules {
		if !strings.HasSuffix(m, ".lean") {
			continue
		}
		got, _ := filepath.Glob(filepath.Join(mirror, "lean", "*", m))
		files = append(files, got...)
	}
	sort.Strings(files)
	if len(files) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(leanAcceptedHead)
	for _, f := range files {
		body, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		rel, _ := filepath.Rel(mirror, f)
		rel = filepath.ToSlash(rel)
		if at, ok := leanAcceptedWhen(string(body)); ok {
			fmt.Fprintf(&b, leanAcceptedLineFmt, rel, leanCheckEnvironment, at.Format("01/02 15:04:05"))
		} else {
			fmt.Fprintf(&b, leanNotAcceptedLineFmt, rel)
		}
	}
	return b.String()
}
