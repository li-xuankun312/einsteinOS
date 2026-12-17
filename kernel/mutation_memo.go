package kernel

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// mutationResult: what the check of a unit's kernels found, and when.
type mutationResult struct {
	key                     string
	unchecked, inconclusive []string
	at                      time.Time
}

var (
	mutationMemoMu sync.Mutex
	mutationMemo   = map[string]mutationResult{}
)

// mutationKey: what the check of a unit's kernels depends on — the text of every file it
// rebuilds and tests, the unit's files, its build.sh and test.sh, and the kernels checked in
// which files — "" when a file cannot be read.
func mutationKey(ws string, files []string, kernels map[string][]string) string {
	h := sha256.New()
	fs := append([]string(nil), files...)
	sort.Strings(fs)
	for _, f := range fs {
		fh, err := os.Open(filepath.Join(ws, filepath.FromSlash(f)))
		if err != nil {
			if os.IsNotExist(err) {
				io.WriteString(h, "-"+f+"\n")
				continue
			}
			return ""
		}
		io.WriteString(h, f+"\n")
		_, err = io.Copy(h, fh)
		fh.Close()
		if err != nil {
			return ""
		}
	}
	ks := make([]string, 0, len(kernels))
	for k := range kernels {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	for _, k := range ks {
		io.WriteString(h, "k "+k)
		for _, f := range kernels[k] {
			io.WriteString(h, " "+f)
		}
		io.WriteString(h, "\n")
	}
	return hex.EncodeToString(h.Sum(nil))
}

// mutationReused: the check of unitID's kernels already made on the same files (key), when
// there is one. A pass on the last build's directory is verified again from nothing
// (devVerifyOnly): the build is run again, and the check, which builds copies of their own and
// depends on the files alone, is not. 12/13 u25c78c49e6's check ran at 09:13:18 and at 10:21:06 on
// one tree, "6 copies … built 6 at a time in 44m10s, tested one after another in 13m47s" twice.
func mutationReused(unitID, key string) (mutationResult, bool) {
	if key == "" {
		return mutationResult{}, false
	}
	mutationMemoMu.Lock()
	defer mutationMemoMu.Unlock()
	r, ok := mutationMemo[unitID]
	return r, ok && r.key == key
}

// noteMutation keeps the check of unitID's kernels on the files key.
func noteMutation(unitID, key string, unchecked, inconclusive []string, at time.Time) {
	if key == "" {
		return
	}
	mutationMemoMu.Lock()
	mutationMemo[unitID] = mutationResult{key: key, unchecked: unchecked, inconclusive: inconclusive, at: at}
	mutationMemoMu.Unlock()
}

// %[1]s the unit, %[2]s when the check was made
const mutationReusedFmt = "dev_verify: unit %[1]s: the check of its kernels made at %[2]s on the same files is taken — not made again"
