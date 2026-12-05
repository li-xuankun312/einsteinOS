package kernel

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// 11/30 a part's git show of the branch's port map into /tmp/int_start.tsv had nothing to read
// in the mirror here, which holds no .git: __eos_git_dir names the clone a mirror was primed from
func TestAMirrorsGitDirIsTheCloneItWasPrimedFrom(t *testing.T) {
	mirror, clone := t.TempDir(), t.TempDir()
	RegisterMirrorTip(mirror, clone, "abc")
	defer UnregisterMirrorTip(mirror)
	os.MkdirAll(filepath.Join(mirror, "src", "x"), 0o755)
	for dir, want := range map[string]string{mirror: clone, filepath.Join(mirror, "src", "x"): clone, t.TempDir(): ""} {
		out, err := exec.Command("bash", "-c", MirrorCloneShellFunc()+`__eos_git_dir "$1"`, "_", dir).Output()
		if err != nil || strings.TrimSpace(string(out)) != want {
			t.Fatalf("%s: %q %v, want %q", dir, out, err, want)
		}
	}
}
