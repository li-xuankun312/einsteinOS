package kernel

// mirror_verify.go — an integration unit's mirror is verified when it changes, not only at its
// conversation's done line.
//
// 11/23 20:43 to 23:05 the integration's conversation wrote nothing and gave no done line, and
// its six parts went on for 38 rounds rewriting the mirror; the one way a verification ran was
// the integration conversation's done line, so none ran, and no part learned on this machine
// what its work compiled to. A command that changes the mirror now starts its verification when
// none is running; what it finds is carried to every conversation of the unit with its next
// command's result.

import (
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"
)

type mirrorVerifier struct {
	mu      sync.Mutex
	fn      func() (bool, string) // the unit's done-line check (dev_run.go)
	running bool
	dirty   bool     // the mirror changed since the running verification began
	during  []string // what was written since the running verification began, with whose and when
	report  string
	seq     int
	heard   map[string]int // conv -> the report it was given
	heardAt map[string]time.Time
	// kinds: the gates that failed at the verification report is of, and pending those of the
	// verification running, noted by the check (noteMirrorVerifyGates)
	kinds, pending []string
}

var (
	mirrorVerifiersMu sync.Mutex
	mirrorVerifiers   = map[string]*mirrorVerifier{}
)

// registerMirrorVerify sets (nil clears) the check a change of unitID's mirror runs.
func registerMirrorVerify(unitID string, fn func() (bool, string)) {
	mirrorVerifiersMu.Lock()
	defer mirrorVerifiersMu.Unlock()
	if fn == nil {
		delete(mirrorVerifiers, unitID)
		return
	}
	mirrorVerifiers[unitID] = &mirrorVerifier{fn: fn, heard: map[string]int{}, heardAt: map[string]time.Time{}}
}

func mirrorVerifierOf(unitID string) *mirrorVerifier {
	mirrorVerifiersMu.Lock()
	defer mirrorVerifiersMu.Unlock()
	return mirrorVerifiers[unitID]
}

const (
	// %[1]s unit
	mirrorVerifyStartFmt = "mirror: integration unit %[1]s: its mirror changed — verifying it, with no done line"
	// %[1]s when, %[2]s the report
	mirrorVerifyReportFmt = "\n[THE KERNEL'S VERIFICATION OF THE UNIT'S MIRROR — run at %[1]s because the mirror changed]\n%[2]s"
	// %[1]s when
	mirrorVerifyPassedFmt = "the verification of the mirror let the attempt end at %[1]s"
	// %[1]s the gate
	mirrorEndUnchangedFmt   = "the mirror's files are those of the last rejected verification (gate=%[1]s) again; the attempt ends and the tree is judged"
	mirrorEndBranchMovedFmt = "the branch changed files of the mirror's delta since the unit started; nothing written now can be verified, and the unit runs again"
	// %[1]s when it began, %[2]d how many, %[3]s the writes
	mirrorVerifyDuringFmt = "\n[WRITTEN AFTER THIS VERIFICATION BEGAN AT %[1]s — not in what it ran on; another verification follows]\n%[2]d write(s): %[3]s\n"
	// %[1]s the file, %[2]s whose, %[3]s when
	mirrorVerifyDuringItemFmt = "%[1]s by %[2]s at %[3]s"
	mirrorVerifyDuringMax     = 12 // writes named at most
)

// mirrorChanged starts unitID's verification when none runs, or marks the running one stale so
// that another follows it; wrote is what the change wrote, each "file by whose".
func mirrorChanged(unitID string, wrote ...string) {
	v := mirrorVerifierOf(unitID)
	if v == nil {
		return
	}
	v.mu.Lock()
	if v.running {
		v.dirty = true
		now := time.Now().UTC().Format("15:04:05")
		for _, w := range wrote {
			f, who, _ := strings.Cut(w, " by ")
			v.during = append(v.during, fmt.Sprintf(mirrorVerifyDuringItemFmt, f, who, now))
		}
		v.mu.Unlock()
		return
	}
	v.running = true
	v.mu.Unlock()
	go func() {
		for {
			log.Printf(mirrorVerifyStartFmt, unitID)
			began := time.Now().UTC().Format("15:04:05")
			end, report := v.fn()
			at := time.Now().UTC().Format("15:04:05")
			if end && report == "" {
				report = fmt.Sprintf(mirrorVerifyPassedFmt, at)
			}
			v.mu.Lock()
			if report != "" {
				// what was written while it ran is not in it: 11/25 12:23:44 the verification
				// begun about 12:16 passed its compile, and embed (b10706e5) had written
				// embed_parity.cu's second e2e_embed_main since — 12:32:45 failed on it
				if len(v.during) > 0 {
					report += fmt.Sprintf(mirrorVerifyDuringFmt, began, len(v.during), shortList(v.during, mirrorVerifyDuringMax))
				}
				v.seq++
				v.report = fmt.Sprintf(mirrorVerifyReportFmt, at, report)
				v.kinds, v.pending = v.pending, nil
			}
			v.during = nil
			again := v.dirty
			v.dirty = false
			if !again {
				v.running = false
				v.mu.Unlock()
				return
			}
			v.mu.Unlock()
		}
	}()
}

// mirrorVerifyNews: the latest verification's report, once to each conversation.
func mirrorVerifyNews(unitID, conv string) string {
	v := mirrorVerifierOf(unitID)
	if v == nil {
		return ""
	}
	v.mu.Lock()
	if v.seq == 0 || v.heard[conv] >= v.seq {
		v.mu.Unlock()
		return ""
	}
	v.heard[conv] = v.seq
	v.heardAt[conv] = time.Now()
	report := v.report
	v.mu.Unlock()
	convRoundCond.Broadcast()
	return report
}

func mirrorHeardAt(unitID, conv string) time.Time {
	v := mirrorVerifierOf(unitID)
	if v == nil {
		return time.Time{}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.heardAt[conv]
}

// noteMirrorVerifyGates: the gates that failed at the verification unitID's check has just run,
// for the report that verification gives (a part's share of it, mirrorVerifyPartNews).
func noteMirrorVerifyGates(unitID string, kinds []string) {
	v := mirrorVerifierOf(unitID)
	if v == nil {
		return
	}
	v.mu.Lock()
	v.pending = append([]string(nil), kinds...)
	v.mu.Unlock()
}

// %[1]d how many, %[2]s their kinds
const mirrorVerifyElsewhereFmt = "%[1]d failed gate(s) whose text names none of this part's files, given to the unit's own conversation: %[2]s\n"

// mirrorVerifyTailRe: where what follows the gates' text in a report begins — the files it ran
// on, or that there were none, or what was written while it ran.
var mirrorVerifyTailRe = regexp.MustCompile(`(?m)^(the \d+ file\(s\) this was run on|you have changed no file the kernel can see|\[WRITTEN AFTER THIS VERIFICATION BEGAN)`)

// mirrorVerifyPartNews: mirrorVerifyNews for a part's conversation — the report with the text of
// each failed gate that names none of the part's files left out, their kinds said in its place.
// 11/29 20:14 to 11/30 00:48 every report, 25151 bytes of kernel_unported, port_map_of_other_unit
// and port_extra on the unit's port map, went to each of the five parts with its next command's
// result, and of the files their commands changed the parts generate_driver, prefill_kernels,
// session_graphs and spec_controller changed only .einsteinOS/port/*.tsv — generate_driver 22
// times, src/driver/generate_cli.cpp never.
func mirrorVerifyPartNews(unitID, conv string, files []string, resolve ...func(string) (string, string)) string {
	v := mirrorVerifierOf(unitID)
	if v == nil {
		return ""
	}
	v.mu.Lock()
	kinds := v.kinds
	v.mu.Unlock()
	report := mirrorVerifyNews(unitID, conv)
	if report != "" && len(resolve) > 0 && resolve[0] != nil {
		if s, ok := compileElsewhere(report, files, resolve[0]); ok {
			return s
		}
	}
	if report == "" || len(kinds) == 0 {
		return report
	}
	tail := ""
	if loc := mirrorVerifyTailRe.FindStringIndex(report); loc != nil {
		report, tail = report[:loc[0]], report[loc[0]:]
	}
	// the end-to-end run measured with the gates (e2e_preview.go) is no gate's text: a part is given
	// it whole when it names one of the part's files, else its heading and verdict
	run := ""
	if i := strings.Index(report, e2ePreviewHead); i >= 0 {
		report, run = report[:i], report[i:]
		named := false
		for _, f := range files {
			if strings.Contains(run, f) {
				named = true
				break
			}
		}
		if !named {
			// its heading and first line, and the lines saying what the run measured of the whole
			// model — its rate, or why none, and whether its tokens are the implementation's.
			// 12/09 15:25:16 the run's 8 tokens were the implementation's at 5.32 tok/s, and a part's
			// share of the run ended at the line saying how long e2e.sh ran: the lines after it,
			// the rate's and the tokens', were left out with the processes' lines
			head, rest, _ := strings.Cut(run, "\n")
			lines := strings.Split(rest, "\n")
			kept := []string{head}
			for i, l := range lines {
				if i == 0 || strings.Contains(l, e2ePreviewRateWords) || strings.HasPrefix(l, e2ePreviewNoRate) ||
					strings.Contains(l, e2ePreviewTokensAgreeWords) || strings.HasPrefix(l, e2ePreviewTokensJudged) {
					kept = append(kept, l)
				}
			}
			run = strings.Join(kept, "\n") + "\n"
		}
		tail = run + tail
	}
	parts := gatesParts(report, kinds)
	if len(parts) < 2 {
		return report + tail
	}
	keep := []string{parts[0]}
	var left []string
	for _, p := range parts[1:] {
		named := false
		for _, f := range files {
			if strings.Contains(p, f) {
				named = true
				break
			}
		}
		if named {
			keep = append(keep, p)
			continue
		}
		k, _, _ := strings.Cut(p, ": ")
		left = append(left, k)
	}
	out := strings.Join(keep, "\n")
	if len(left) > 0 {
		out = strings.TrimRight(out, "\n") + "\n" + fmt.Sprintf(mirrorVerifyElsewhereFmt, len(left), strings.Join(left, ", "))
	}
	return out + tail
}

// %[1]s repo, %[2]s unit, %[3]s the last gate — 11/24 09:11:01 a change of the mirror that left its
// delta as the last verification had it counted as a done line with nothing changed (1 of 3),
// the third of which ends the attempt
const preVerifyMirrorSameFmt = "dev_preverify: %[1]s unit %[2]s: the mirror changed but its files are those of the last rejected verification (gate=%[3]q) — not verified again, and not a done line"

// %[1]s when, %[2]s the report
const mirrorVerifyDoneReportFmt = "\n[THE KERNEL'S VERIFICATION OF THE UNIT'S MIRROR — run at %[1]s at the done line of the unit's own conversation]\n%[2]s"

// mirrorVerifyShare: the report of a verification run at the done line of the unit's own
// conversation, carried to the unit's other conversations with their next command's result —
// the unit's own conversation had it as its done line's answer. 11/25 04:23:56 the verification
// held test.sh on src/ix_router_top10_wave.cu and its text went to the integration conversation
// alone; a mirror change's verification went to every conversation of the unit.
func mirrorVerifyShare(unitID, report string) {
	v := mirrorVerifierOf(unitID)
	if v == nil || report == "" {
		return
	}
	var own []string
	mirrorUnitsMu.Lock()
	u := mirrorUnits[unitID]
	mirrorUnitsMu.Unlock()
	if u != nil {
		u.mu.Lock()
		for conv, part := range u.part {
			if part == "" {
				own = append(own, conv)
			}
		}
		u.mu.Unlock()
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.seq++
	v.report = fmt.Sprintf(mirrorVerifyDoneReportFmt, time.Now().UTC().Format("15:04:05"), report)
	v.kinds, v.pending = v.pending, nil
	for _, c := range own {
		v.heard[c] = v.seq
	}
}

const (
	mirrorVerifyCompileElsewhereFmt = "[THE FAILED COMPILE — its errors name %[1]d file(s), none of this part's; the unit's own conversation has them whole]\n%[2]s\n"
	mirrorVerifyCompileFileFmt      = "%[1]s (%[2]s)"
	mirrorVerifyCompileUnnamedFmt   = "%[1]d error line(s) naming no file of the mirror\n"
	mirrorVerifyCompileShared       = "shared"
)

var (
	compileErrorFileRe  = regexp.MustCompile(`^(\S+?):\d+:\d+: (?:fatal )?error:`)
	compileLinkerFileRe = regexp.MustCompile(`(?:^|\s)(\S+?\.(?:c|cc|cpp|cxx|cu)):\(\.`)
	compileSectionEndRe = regexp.MustCompile(`\n\[[A-Z]{2,}[A-Z' ]* `)
)

func compileElsewhere(report string, files []string, resolve func(string) (string, string)) (string, bool) {
	at := strings.Index(report, compileErrorsHead)
	if at < 0 {
		return "", false
	}
	block := report[at:]
	if loc := compileSectionEndRe.FindStringIndex(block[1:]); loc != nil {
		block = block[:loc[0]+1]
	}
	mine := map[string]bool{}
	for _, f := range files {
		mine[f] = true
	}
	owners := map[string]string{}
	var order []string
	unnamed := 0
	for _, l := range strings.Split(block, "\n") {
		var p string
		if m := compileErrorFileRe.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
			p = m[1]
		} else if m := compileLinkerFileRe.FindStringSubmatch(l); m != nil {
			p = m[1]
		} else if strings.Contains(l, "undefined reference") || strings.Contains(l, "multiple definition of") {
			unnamed++
			continue
		} else {
			continue
		}
		f, owner := resolve(p)
		if f == "" {
			unnamed++
			continue
		}
		if mine[f] {
			return "", false
		}
		if _, ok := owners[f]; !ok {
			order = append(order, f)
			owners[f] = owner
		}
	}
	if len(order) == 0 {
		return "", false
	}
	var each []string
	for _, f := range order {
		each = append(each, fmt.Sprintf(mirrorVerifyCompileFileFmt, f, owners[f]))
	}
	out := report[:at] + fmt.Sprintf(mirrorVerifyCompileElsewhereFmt, len(order), strings.Join(each, ", "))
	if unnamed > 0 {
		out += fmt.Sprintf(mirrorVerifyCompileUnnamedFmt, unnamed)
	}
	return out, true
}
