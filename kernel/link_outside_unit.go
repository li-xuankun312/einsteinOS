package kernel

import (
	"fmt"
	"path"
	"sort"
	"strings"
	"time"
)

// GateLinkOutsideUnit: the verification's link failed on functions that the links of other units
// of this run failed on too, and the unit's own changes write in none of the files the
// workspace's sources write those functions in — the failure is of the tree the unit was given,
// not of what the unit wrote, and no conversation on the unit is its owner. 12/11 between 12:46
// and 13:0x u4decb4e657, u5e0736f9b8, u649794726a and u8d6745405d each failed to link three times
// on baloon::attn_kernels::native_flash_attn_step, called in src/kernels/gpu/flash_short.cu (the
// integration unit's of commit 0) and defined in src/native_flash_attn.cu (u52d156705c's), and
// each attempt was counted against its unit.
const GateLinkOutsideUnit = "link_outside_unit"

// linkOutsideUnit: the gate's text and the files it holds on, "" when the link output out (the
// build's) does not fail so — no function it found no definition of, one no other unit's link of
// this run failed on (undefinedElsewhere, d31c8063, records them), one written nowhere in the
// workspace ws (the unit may be the one to write it), or one written in a file changed, the
// unit's own changes.
func linkOutsideUnit(ws, unitID string, changed []string, out string) (string, []string) {
	var names []string
	for _, m := range undefinedRefRe.FindAllStringSubmatch(out, -1) {
		if b := funcBaseName(m[1]); b != "" && !containsStr(names, b) {
			names = append(names, b)
		}
	}
	if len(names) == 0 {
		return "", nil
	}
	own := map[string]bool{}
	for _, f := range changed {
		if isBuildScript(f) {
			return "", nil // what is compiled into the link is the unit's to change
		}
		own[f] = true
	}
	owners := wsPortFileOwners(ws)
	var b strings.Builder
	var files []string
	for _, name := range names {
		others := undefinedOthers(unitID, name)
		if len(others) == 0 || len(undefinedPassedOthers(unitID, name)) > 0 {
			return "", nil // another unit's link of it passed: the fix is in what a unit can change
		}
		defs := defsOfName(ws, lastName(name))
		if len(defs) == 0 {
			return "", nil
		}
		b.WriteString(fmt.Sprintf(linkOutsideNameFmt, name, strings.Join(others, ", ")))
		var order []string // each file once, with every line of it writing the function
		lines := map[string][]string{}
		for _, d := range defs {
			if own[d.file] {
				return "", nil
			}
			if lines[d.file] == nil {
				order = append(order, d.file)
			}
			lines[d.file] = append(lines[d.file], fmt.Sprint(d.n))
		}
		for _, f := range order {
			whose := linkOutsideNoMap
			if us := owners[f]; len(us) > 0 {
				whose = fmt.Sprintf(linkOutsideMapFmt, strings.Join(us, ", "))
			}
			b.WriteString(fmt.Sprintf(linkOutsideFileFmt, f, strings.Join(lines[f], ","), whose))
			if !containsStr(files, f) {
				files = append(files, f)
			}
		}
	}
	sort.Strings(files)
	return fmt.Sprintf(linkOutsideFmt, unitID, b.String()), files
}

// isBuildScript: whether the file decides what a build compiles and links — a unit's
// build.sh (.einsteinOS/verify/<unit>/build.sh), a Makefile or a CMakeLists.txt. 12/12 u8d6745405d
// changed .einsteinOS/verify/pd9efd3692a/build.sh and .einsteinOS/verify/uintegration01529aaa82b9/
// build.sh and its link of native_flash_attn_step passed at 00:56:07, and u4decb4e657 the same at
// 01:16:33: the link the gate held outside the unit was the unit's to fix, in a build script.
func isBuildScript(f string) bool {
	switch path.Base(f) {
	case "build.sh", "Makefile", "makefile", "GNUmakefile", "CMakeLists.txt":
		return true
	}
	return strings.HasSuffix(f, ".cmake") || strings.HasSuffix(f, ".mk")
}

// undefinedOthers: the other units whose links failed in this run on the function name, with
// when, sorted.
func undefinedOthers(unitID, name string) []string {
	undefinedSeenMu.Lock()
	defer undefinedSeenMu.Unlock()
	var out []string
	for u, at := range undefinedSeen[name] {
		if u != unitID {
			out = append(out, fmt.Sprintf(undefinedElsewhereUnitFmt, u, at.Format("15:04:05")))
		}
	}
	sort.Strings(out)
	return out
}

func containsStr(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

const (
	// %[1]s the unit, %[2]s the functions
	linkOutsideFmt = "link_outside_unit: the link of unit %[1]s found no definition of functions the links of other units of this run found none of either, and the unit's changes write in none of the files the workspace's sources write them in — measured:\n%[2]s"
	// %[1]s the function, %[2]s the other units, with when
	linkOutsideNameFmt = "  %[1]s — the links of %[2]s failed on it too; written in:\n"
	// %[1]s the file, %[2]s its lines writing the function, %[3]s whose port maps write into it
	linkOutsideFileFmt = "    %[1]s:%[2]s — %[3]s\n"
	// %[1]s the units
	linkOutsideMapFmt = "the port map of %[1]s writes into it"
	linkOutsideNoMap  = "no unit's port map writes into it"
)

// linkGate sets res's gate to link_outside_unit when the failed link's output out measures so
// (linkOutsideUnit): the attempt is not counted against the unit, its conversation may end, and
// the run stops on it as on any gate outside the unit (dev_schedule.go), the decision whose fix it
// is left to a person.
func linkGate(res *VerifyResult, ws, unitID string, changed []string, out string) {
	text, files := linkOutsideUnit(ws, unitID, changed, out)
	if text == "" {
		return
	}
	res.Gates, res.Gate, res.GateText, res.GateFiles = []string{GateLinkOutsideUnit}, GateLinkOutsideUnit, text, files
}

// linkPass: a unit's link that had failed on a function passing, when, with the unit's changes
type linkPass struct {
	at      time.Time
	changed []string
}

// undefinedPassed: per function, the units of this run whose link failed on it and later passed
var undefinedPassed = map[string]map[string]linkPass{}

// undefinedLinkPassed records that unitID's build passed (now, with its changes changed): each
// function its link had failed on in this run (undefinedSeen) moves to undefinedPassed.
func undefinedLinkPassed(unitID string, changed []string, now time.Time) {
	undefinedSeenMu.Lock()
	defer undefinedSeenMu.Unlock()
	for name, units := range undefinedSeen {
		if _, failed := units[unitID]; !failed {
			continue
		}
		delete(units, unitID)
		if undefinedPassed[name] == nil {
			undefinedPassed[name] = map[string]linkPass{}
		}
		undefinedPassed[name][unitID] = linkPass{at: now, changed: append([]string(nil), changed...)}
	}
}

// undefinedPassedOthers: the other units whose link failed on name in this run and later passed,
// sorted by unit.
func undefinedPassedOthers(unitID, name string) []string {
	undefinedSeenMu.Lock()
	defer undefinedSeenMu.Unlock()
	var out []string
	for u := range undefinedPassed[name] {
		if u != unitID {
			out = append(out, u)
		}
	}
	sort.Strings(out)
	return out
}

// undefinedPassedNear: for each function the failed link out found no definition of, the other
// units of this run whose link had failed on it and passed since — when, and the files their
// changes wrote — the changes that made the same link pass. 12/12 u5e0736f9b8's link of
// native_flash_attn_step was failing still at 01:17, after u8d6745405d's had passed at 00:56:07
// with its changes to .einsteinOS/verify/pd9efd3692a/build.sh and
// .einsteinOS/verify/uintegration01529aaa82b9/build.sh, which u5e0736f9b8 was not given.
func undefinedPassedNear(unitID, out string) string {
	var names []string
	for _, m := range undefinedRefRe.FindAllStringSubmatch(out, -1) {
		if b := funcBaseName(m[1]); b != "" && !containsStr(names, b) {
			names = append(names, b)
		}
	}
	undefinedSeenMu.Lock()
	defer undefinedSeenMu.Unlock()
	var b strings.Builder
	for _, name := range names {
		var units []string
		for u := range undefinedPassed[name] {
			if u != unitID {
				units = append(units, u)
			}
		}
		sort.Strings(units)
		for _, u := range units {
			p := undefinedPassed[name][u]
			files := p.changed
			more := ""
			if len(files) > undefinedPassedFilesMax {
				more = fmt.Sprintf(undefinedPassedMoreFmt, len(files)-undefinedPassedFilesMax)
				files = files[:undefinedPassedFilesMax]
			}
			b.WriteString(fmt.Sprintf(undefinedPassedLineFmt, name, u, p.at.Format("15:04:05"), strings.Join(files, " "), more))
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return fmt.Sprintf(undefinedPassedFmt, b.String())
}

const (
	undefinedPassedFilesMax = 12
	// %[1]s the lines
	undefinedPassedFmt = "[THE LINKS OF OTHER UNITS OF THIS RUN THAT FAILED ON THESE FUNCTIONS AND PASSED SINCE — with the files their changes wrote]\n%[1]s"
	// %[1]s the function, %[2]s the unit, %[3]s when its build passed, %[4]s the files, %[5]s how many more
	undefinedPassedLineFmt = "  %[1]s — unit %[2]s's link passed at %[3]s; its changes: %[4]s%[5]s\n"
	// %[1]d how many more files
	undefinedPassedMoreFmt = " (+%[1]d more)"
)
