package kernel

import (
	"fmt"
	"os"
	"path/filepath"
)

// unitTmpDir: the TMPDIR a unit's verification runs its build.sh and test.sh with — one of the
// unit's own, the same for each of its verifications (a build kept for a verification whose
// inputs are the same left there what its test reads), apart from every other verification and
// from the commands conversations run here. A unit's build.sh runs other units' build.sh, and those
// write under ${TMPDIR:-/tmp}: 12/12 14:25:28 u5e0736f9b8's conversation ran its build.sh here,
// which runs u2e9aa362e3's, while from 14:26:38 the kernel's verification of u8d6745405d ran the
// same; both wrote /tmp/baloon_u2e9_prev, and at 14:32:25 u8d6745405d's existing code failed to
// compile on "unable to open output file '/tmp/baloon_u2e9_prev/src__ilu_kv_q8.cu.o': No such
// file or directory".
func unitTmpDir(unitID string) string {
	return filepath.Join(os.TempDir(), "einsteinos_tmp_"+unitID)
}

// unitTmpEnv: the shell prelude giving the unit's verification its own TMPDIR, made if missing.
func unitTmpEnv(unitID string) string {
	d := unitTmpDir(unitID)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return ""
	}
	return fmt.Sprintf("export TMPDIR=%q; ", d)
}
