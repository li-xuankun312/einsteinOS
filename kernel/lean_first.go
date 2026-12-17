package kernel

// lean_first.go — a verification whose changed files hold Lean checks the Lean before
// build.sh. lean_copied and lean_unproved read the .lean files alone (the theory in the
// workspace and Axle's answer on each file), nothing the build writes; a unit's Lean that
// either rejects fails the verification whatever the build and test would have said, so
// neither is run, and the conversation is told in seconds instead of after the build.
//
// 12/15 18:15 to 12/16 11:05 thirty-two verifications of u1af344a465, ua9684a588f and
// ue063fb297c ended on lean_copied or lean_unproved, each after its build.sh had run for
// 6m47s to 11m1s (4.1 hours in all; ua9684a588f's 1274 clang compiles a time), though only
// lean/*.lean had changed: the unit's build.sh greps each .lean file for sorry and
// native_decide, so the build memo (verify_build_memo.go) rightly held the build's inputs
// changed, and the Lean gates were reached only after build.sh and test.sh had run.

import (
	"fmt"
	"log"
	"strings"
)

// leanBeforeBuildFmt: %[1]s the unit, %[2]s the gate, %[3]d .lean files changed, %[4]s build.sh
const leanBeforeBuildFmt = "dev_verify: unit %[1]s: %[2]s on the %[3]d .lean file(s) it changed, checked before %[4]s — neither build.sh nor test.sh is run"

// leanBeforeBuild: the Lean gates the unit's own Lean fails, judged on its changed .lean
// files before any script runs. Axle not answering (lean_unchecked) is the machine's, not
// the unit's, so it does not stop the build: the gates after the test ask again.
func leanBeforeBuild(ws string, changed []string) (kind, text string, files int) {
	for _, f := range changed {
		if strings.HasSuffix(f, ".lean") {
			files++
		}
	}
	if files == 0 {
		return "", "", 0
	}
	if c := unitLeanCopied(ws, changed); len(c) > 0 {
		return "lean_copied", fmt.Sprintf(gateLeanCopiedFmt, len(c), linesList(c, 40)), files
	}
	if k, t := leanGate(ws, changed); k == "lean_unproved" {
		return k, t, files
	}
	return "", "", files
}

// leanGateBeforeBuild sets res to the Lean gate that fails before the build, if one does.
func leanGateBeforeBuild(res *VerifyResult, ws, unitID, build string, changed []string) bool {
	kind, text, files := leanBeforeBuild(ws, changed)
	if kind == "" {
		return false
	}
	res.Compile, res.Smoke = "skipped", "skipped"
	res.Gates, res.Gate, res.GateText = []string{kind}, kind, text
	log.Printf(leanBeforeBuildFmt, unitID, kind, files, build)
	return true
}
