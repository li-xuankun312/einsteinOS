package kernel

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Where build.sh put the port's counterpart of the reference's rate program: 12/03 14:20:51 the
// end-to-end run said src/driver/generate_cli.cpp ran as no executable of its processes, and
// build.sh had compiled it — clang++ … src/driver/generate_cli.cpp -o /tmp/tmp.6BnAJptqyc/generate_cli —
// into a directory of mktemp's, gone when build.sh ended, so no executable of it was left for
// e2e.sh to run.

// rateCounterpartFiles: the port's files that a port map maps the main of a source of one of
// progs to.
func rateCounterpartFiles(ws string, progs []RateProgram) []string {
	srcs := map[string]bool{}
	for _, p := range progs {
		for _, f := range rateSources(p) {
			srcs[f] = true
		}
	}
	seen := map[string]bool{}
	var out []string
	maps, _ := filepath.Glob(filepath.Join(ws, ".einsteinOS", "port", "*.tsv"))
	for _, m := range maps {
		for _, e := range readPortMap(ws, strings.TrimSuffix(filepath.Base(m), ".tsv")) {
			if e.refName == "main" && srcs[e.refFile] && !seen[e.file] {
				seen[e.file] = true
				out = append(out, e.file)
			}
		}
	}
	sort.Strings(out)
	return out
}

// outputArgRe: a compiler's output, -o <path> or -o<path>.
var outputArgRe = regexp.MustCompile(`(?:^|\s)-o\s*(\S+)`)

const (
	// %[1]s the counterpart, %[2]s where build.sh wrote it, %[3]s whether it is there now
	rateBuiltFmt = "\n%[1]s, the rate program's counterpart, was compiled by build.sh into %[2]s — %[3]s"
	// %[1]s the counterpart
	rateNotBuiltFmt  = "\n%[1]s, the rate program's counterpart, was compiled by no process of build.sh"
	rateBuiltThere   = "there after build.sh ended"
	rateBuiltGone    = "not there after build.sh ended"
	rateBuiltOutside = ", outside the workspace e2e.sh runs in"
)

// rateBuiltText: for each counterpart of progs, where the build's processes compiled it to and
// whether that file is there now, or that no process of the build compiled it.
func rateBuiltText(ws string, progs []RateProgram, build ProcTrace) string {
	var out strings.Builder
	for _, c := range rateCounterpartFiles(ws, progs) {
		var targets []string
		seen := map[string]bool{}
		for _, cl := range buildCmdlines(build) {
			if !strings.Contains(cl, c) {
				continue
			}
			for _, m := range outputArgRe.FindAllStringSubmatch(cl, -1) {
				if !seen[m[1]] && !strings.HasSuffix(m[1], ".o") {
					seen[m[1]] = true
					targets = append(targets, m[1])
				}
			}
		}
		if len(targets) == 0 {
			fmt.Fprintf(&out, rateNotBuiltFmt, c)
			continue
		}
		for _, t := range targets {
			abs := t
			if !filepath.IsAbs(abs) {
				abs = filepath.Join(ws, t)
			}
			state := rateBuiltGone
			if _, err := os.Stat(abs); err == nil {
				state = rateBuiltThere
			}
			if rel, err := filepath.Rel(ws, abs); err != nil || strings.HasPrefix(rel, "..") {
				state += rateBuiltOutside
			}
			fmt.Fprintf(&out, rateBuiltFmt, c, t, state)
		}
	}
	return out.String()
}

// buildCmdlines: the build's command lines whole, as /proc read them — a process's Cmdline is cut
// at 200 bytes for the text. 12/04 00:30:38 the counterpart was said compiled into
// /tmp/einsteinos_verify_uintegration01529aaa82b9/bu... and not there, the -o of a command longer
// than the cut read from the cut one. A trace with no command lines gives its processes'.
func buildCmdlines(build ProcTrace) []string {
	if len(build.Cmdlines) > 0 {
		return build.Cmdlines
	}
	var out []string
	for _, p := range build.Processes {
		out = append(out, p.Cmdline)
	}
	return out
}

var (
	unitBuildsMu sync.Mutex
	unitBuilds   = map[string]ProcTrace{}
	// unitBuildSeq: how many builds of the unit ran in this process — the build two end-to-end
	// runs ran on is the same when the count is (e2ePreviewRateOf)
	unitBuildSeq = map[string]int{}
)

func noteUnitBuild(unitID string, build ProcTrace) {
	if unitID == "" || len(buildCmdlines(build)) == 0 {
		return
	}
	unitBuildsMu.Lock()
	unitBuilds[unitID] = build
	unitBuildSeq[unitID]++
	unitBuildsMu.Unlock()
}

func unitBuildSeqOf(unitID string) int {
	unitBuildsMu.Lock()
	defer unitBuildsMu.Unlock()
	return unitBuildSeq[unitID]
}

func lastUnitBuild(unitID string) ProcTrace {
	unitBuildsMu.Lock()
	defer unitBuildsMu.Unlock()
	return unitBuilds[unitID]
}
