package kernel

import (
	"path"
	"strings"
)

// PartsMirrorRemovedBy: the mirror an integration unit's parts share that command, run from
// workDir, removes — rm of the mirror, of a directory holding it, or of a pattern matching it —
// "" when it removes none. Such a command is not run here: the mirror holds the work of every
// part, and a clone after the removal is a no-op here, the mirror then primed again from the
// commit it was first primed from (ReprimeClonedMirror). 12/04 02:11:22 the part gdn (ddae6a9e)
// ran "cd /home/claude && rm -rf baloon-uintegration01529aaa82b9 && git clone --branch …", and
// 699 files of the mirror went back to that commit, theory.md and every unit's build.sh and
// test.sh among them, the parts' own files written back after it.
func PartsMirrorRemovedBy(command, workDir string) string {
	partMirrorMu.Lock()
	var mirrors []string
	for _, m := range partMirrorPath {
		if m != "" {
			mirrors = append(mirrors, path.Clean(m))
		}
	}
	partMirrorMu.Unlock()
	if len(mirrors) == 0 {
		return ""
	}
	cwd := workDir
	for _, seg := range splitSegments(command) {
		seg = strings.TrimSpace(strings.Trim(strings.TrimSpace(seg), "(){}"))
		toks := stripRedirections(splitArgs(seg))
		for len(toks) > 0 && (envAssignRe.MatchString(toks[0]) || toks[0] == "sudo" || toks[0] == "command") {
			toks = toks[1:]
		}
		if len(toks) == 0 {
			continue
		}
		if toks[0] == "cd" {
			if len(toks) >= 2 {
				cwd = resolveDir(cwd, toks[1])
			}
			continue
		}
		if toks[0] != "rm" && toks[0] != "rmdir" {
			continue
		}
		for _, a := range toks[1:] {
			if strings.HasPrefix(a, "-") {
				continue
			}
			p := resolveDir(cwd, strings.TrimRight(a, "/"))
			if p == "" {
				continue
			}
			for _, m := range mirrors {
				if m == p || strings.HasPrefix(m, p+"/") {
					return m
				}
				if ok, _ := path.Match(p, m); ok {
					return m
				}
			}
		}
	}
	return ""
}
