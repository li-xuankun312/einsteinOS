package kernel

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// A tree an attempt starts from may define a file-scope variable twice in one file, word for word:
// a command of an earlier attempt or run wrote it, before mirror_writes wrote such a command back.
// 12/03 04:45:31, 04:50:47, 05:03:09 and 05:10:07 the compile of the integration unit failed on the
// seven static constexpr names src/core/weights.cpp of the parked tree defined twice, each second
// line the first's to the byte, and no conversation took one out in 25 minutes.

// dropRepeatedDefinitions: in each CUDA or C++ file of dir, every line defining at file or namespace
// scope a variable the file defined before on a line identical to it, taken out — the program the
// file is, the same — and the files and names so changed.
func dropRepeatedDefinitions(dir string) []string {
	var out []string
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "build" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !isCudaOrCxx(p) {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		kept, names := withoutRepeatedVarLines(string(b))
		if len(names) == 0 {
			return nil
		}
		if os.WriteFile(p, []byte(kept), d.Type().Perm()|0o644) == nil {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, fmt.Sprintf("%s (%s)", filepath.ToSlash(rel), strings.Join(names, " ")))
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// withoutRepeatedVarLines: src less each line defining at file or namespace scope a variable an
// earlier line of the same text, in the same namespace, defined; and the names taken out.
func withoutRepeatedVarLines(src string) (string, []string) {
	lines := strings.Split(src, "\n")
	seen := map[string]bool{}
	drop := map[int]bool{}
	var names []string
	for _, d := range fileScopeVarLines(src) {
		id := d.key + "\x00" + strings.TrimSpace(lines[d.line])
		if seen[id] {
			drop[d.line] = true
			names = append(names, strings.TrimPrefix(d.key, "::"))
			continue
		}
		seen[id] = true
	}
	if len(drop) == 0 {
		return src, nil
	}
	var keep []string
	for i, l := range lines {
		if !drop[i] {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n"), names
}

// %[1]s repo, %[2]s unit, %[3]d files, %[4]s each file and the names
const dropRepeatedLogFmt = "dev_run: %[1]s integration unit %[2]s: %[3]d file(s) of its mirror defined a file-scope variable twice on identical lines, which does not compile — each second line taken out: %[4]s"
