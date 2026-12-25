package kernel

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// what the unit under review did to the other passed units of the plan, as its review is given
// it (reviewOthersFacts)
const (
	// %[1]s the unit, %[2]d how many, %[3]s the port gate's lines
	reviewOthersPortFmt = "unit %[1]s: %[2]d definition(s) its port map names have no counterpart in a file this unit's commits wrote:\n%[3]s"
	// %[1]s the unit, %[2]s its build.sh, %[3]d how many, %[4]s them
	reviewOthersBuildFmt = "unit %[1]s: %[2]s last read %[3]d file(s) this unit's commits wrote, which the branch now holds otherwise: %[4]s"
	reviewOthersShownMax = 12
)

// reviewOthersFileRe: the file a port gate line names after its arrow.
var reviewOthersFileRe = regexp.MustCompile(`→ ([^\s:]+)`)

// reviewOthersFacts measures, on tree (the branch the unit under review was merged into), what
// the files the unit's own commits wrote (own, devUnitPriorFiles) did to the other passed units
// of plan: the definitions their port maps name with no counterpart in one of those files
// (portMissing, as portRecheck measures them when a run starts, against reqFn's requirements),
// and the files of their last builds (memoFn, the build memo) that are among those files and
// hold otherwise now. A review was given none of this: 12/10 12:16:34 the integration unit was
// merged having renamed THREADS of src/kernels/gpu/gemv_bf16.cu, pcd027bc02f's counterpart, to
// GEMV_THREADS and moved the GDN functions of src/ilu_gdn_prep.cu's links under
// BALOON_KG_UNITY; its review passed nothing of it to judge, and at the restart of 12:49
// pcd027bc02f was reopened, and u0e60a9f272's and u52d156705c's build.sh failed to link.
func reviewOthersFacts(plan *DevPlan, unitID, tree string, own []string, reqFn func(DevPlanNode) UnitRequirements, memoFn func(string) (buildMemo, bool)) (port, build []string) {
	mine := map[string]bool{}
	for _, f := range own {
		mine[f] = true
	}
	if len(mine) == 0 {
		return nil, nil
	}
	shown := func(lines []string) string {
		if len(lines) > reviewOthersShownMax {
			lines = append(append([]string{}, lines[:reviewOthersShownMax]...), fmt.Sprintf("  … %d more", len(lines)-reviewOthersShownMax))
		}
		return strings.Join(lines, "\n")
	}
	for _, l := range plan.Leaves() {
		if l.ID == unitID || l.Integration || !plan.UnitPass(l) {
			continue
		}
		if req := reqFn(l); len(req.Symbols) > 0 {
			var lines []string
			for _, m := range portMissing(tree, l.ID, req.Symbols) {
				if f := reviewOthersFileRe.FindStringSubmatch(m); f != nil && mine[f[1]] {
					lines = append(lines, m)
				}
			}
			if len(lines) > 0 {
				port = append(port, fmt.Sprintf(reviewOthersPortFmt, l.ID, len(lines), shown(lines)))
			}
		}
		if m, ok := memoFn(l.ID); ok {
			var files []string
			for rel, sha := range m.Inputs {
				if mine[rel] && fileSHA(filepath.Join(tree, filepath.FromSlash(rel))) != sha {
					files = append(files, rel)
				}
			}
			if len(files) > 0 {
				sort.Strings(files)
				b, _ := devVerifyScripts(l.ID)
				if len(files) > reviewOthersShownMax {
					files = append(files[:reviewOthersShownMax], fmt.Sprintf("… %d more", len(files)-reviewOthersShownMax))
				}
				build = append(build, fmt.Sprintf(reviewOthersBuildFmt, l.ID, b, len(files), strings.Join(files, " ")))
			}
		}
	}
	return port, build
}

// readBuildMemo: the unit's last build as the build memo keeps it (verify_build_memo.go).
func readBuildMemo(unitID string) (buildMemo, bool) {
	var m buildMemo
	b, err := os.ReadFile(filepath.Join(buildMemoDir(unitID), "memo.json"))
	if err != nil || json.Unmarshal(b, &m) != nil {
		return buildMemo{}, false
	}
	return m, true
}
