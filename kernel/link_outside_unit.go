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
		for _, d := range defs {
			if own[d.file] {
				return "", nil
			}
			whose := linkOutsideNoMap
			if us := owners[d.file]; len(us) > 0 {
				whose = fmt.Sprintf(linkOutsideMapFmt, strings.Join(us, ", "))
			}
			b.WriteString(fmt.Sprintf(linkOutsideFileFmt, d.file, d.n, whose))
			if !containsStr(files, d.file) {
				files = append(files, d.file)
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
	// %[1]s the file, %[2]d its line, %[3]s whose port maps write into it
	linkOutsideFileFmt = "    %[1]s:%[2]d — %[3]s\n"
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
