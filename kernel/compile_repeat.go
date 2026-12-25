package kernel

// compile_repeat.go — a failed compile whose errors are those of the failed compiles before it.

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// compileRepeatErrRe: an error line — its file, line, column and message.
var compileRepeatErrRe = regexp.MustCompile(`^(\S+?):(\d+):(\d+): (?:fatal )?error: (.*)$`)

// compileRepeat: the unit's failed compiles in a row whose errors were the same.
type compileRepeat struct {
	errs  []string          // the error lines, the file by its base name (a build's temporary directory differs)
	at    []time.Time       // each compile that gave them
	files map[string]string // the mirror's files the errors name → sha256 at the first of them
}

var (
	compileRepeatMu sync.Mutex
	compileRepeatBy = map[string]*compileRepeat{}
)

// compileErrKeys: the distinct error lines of a build's output, and the files they name as given.
func compileErrKeys(out string) ([]string, []string) {
	seen := map[string]bool{}
	var keys, files []string
	for _, l := range strings.Split(out, "\n") {
		m := compileRepeatErrRe.FindStringSubmatch(strings.TrimSpace(l))
		if m == nil {
			continue
		}
		k := path.Base(filepath.ToSlash(m[1])) + ":" + m[2] + ":" + m[3] + ": error: " + m[4]
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
			files = append(files, filepath.ToSlash(m[1]))
		}
	}
	sort.Strings(keys)
	return keys, files
}

const (
	// %[1]d the compiles before this one, %[2]d the error lines, %[3]s when they were, %[4]s the files
	// changed since the first of them (compileRepeatChangedFmt) or compileRepeatUnchanged
	compileRepeatFmt = "\n[THE SAME COMPILER ERRORS AS THE LAST %[1]d FAILED COMPILE(S) — measured from build.sh's output and the unit's mirror]\nthe %[2]d error line(s) of this compile are those of the compiles at %[3]s; %[4]s\n"
	// %[1]s the time of the first, %[2]s the files
	compileRepeatChangedFmt = "the files they name changed since %[1]s, the errors the same: %[2]s"
	compileRepeatUnchanged  = "no file they name changed since the first of them"
)

// compileRepeatText: what this failed compile (out, at) has of the unit's failed compiles before it —
// the same error lines, at which times, and which of the mirror's files the errors name changed since
// the first of them ("" when the errors differ from the last failed compile's, which starts the count
// again). 12/14 04:11:29, 04:15:44 and 04:18:28 the compiles gave the same three errors at lines 9,
// 11 and 13 of include/baloon/gdn_vwin_fwd.hpp, the file in the 14 changed at 04:18:28, and each was
// sent back as a first.
func compileRepeatText(unitID, mirror, out string, at time.Time) string {
	keys, named := compileErrKeys(out)
	if len(keys) == 0 {
		return ""
	}
	digests := map[string]string{}
	for _, f := range named {
		if filepath.IsAbs(f) || mirror == "" {
			continue
		}
		if d := fileSHA(filepath.Join(mirror, filepath.FromSlash(f))); d != "" {
			digests[f] = d
		}
	}
	compileRepeatMu.Lock()
	defer compileRepeatMu.Unlock()
	r := compileRepeatBy[unitID]
	if r == nil || strings.Join(r.errs, "\n") != strings.Join(keys, "\n") {
		compileRepeatBy[unitID] = &compileRepeat{errs: keys, at: []time.Time{at}, files: digests}
		return ""
	}
	// the same errors with a quota wait over the whole time since the last of them: no conversation
	// could have changed them, and the count is not added to (quota_wait.go)
	if _, waited := quotaWaitOver(r.at[len(r.at)-1], at); waited {
		return ""
	}
	var times []string
	for _, t := range r.at {
		times = append(times, t.UTC().Format("15:04:05"))
	}
	var changed []string
	for f, d := range digests {
		if was, had := r.files[f]; had && was != d {
			changed = append(changed, f)
		}
	}
	sort.Strings(changed)
	since := compileRepeatUnchanged
	if len(changed) > 0 {
		since = fmt.Sprintf(compileRepeatChangedFmt, r.at[0].UTC().Format("15:04:05"), strings.Join(changed, ", "))
	}
	r.at = append(r.at, at)
	return fmt.Sprintf(compileRepeatFmt, len(times), len(keys), strings.Join(times, ", "), since)
}

// compileRepeatReset: a compile that did not fail ends the unit's run of the same errors.
func compileRepeatReset(unitID string) {
	compileRepeatMu.Lock()
	delete(compileRepeatBy, unitID)
	compileRepeatMu.Unlock()
}
