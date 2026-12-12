package kernel

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// The words a message to the proxy is written with (model/claudeweb/outbound.go) are read back
// before a conversation's command runs here; a tree written before that may hold them as code. 12/03
// 10:10:00 part f90858c2, told the tensors as model.l_model.…, rewrote the loader's names to
// model.l_model, and the parked tree kept it.
var outboundBackWords = []struct{ from, to string }{
	{"C&UDA", "CUDA"},
	{"I&X-ML", "IX-ML"},
	{"G&PU", "GPU"},
	{"I&luvatar", "Iluvatar"},
	{"i&luvatar", "iluvatar"},
	{"B*I-V&100", "BI-V100"},
	{"Q&wen", "Qwen3"},
	{"Moe&For&CausalLM", "MoeForCausalLM"},
}

var outboundBackModelRe = regexp.MustCompile(`(model\\{0,2}\.)l_model\b`)

// outboundBackPathRe: a path's name written with an & after its first letter (/c&orex/bin/n&vcc).
var outboundBackPathRe = regexp.MustCompile(`/([A-Za-z])&([A-Za-z0-9+._-])`)

// readBackOutboundWords: in each source, header, script and config file of dir, the outbound words
// read back as the words they stand for, and the files so changed.
func readBackOutboundWords(dir string) []string {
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
		switch strings.ToLower(filepath.Ext(p)) {
		case ".cu", ".cuh", ".cpp", ".cc", ".cxx", ".h", ".hpp", ".hh", ".inl", ".inc", ".py", ".sh", ".json", ".tsv", ".txt", ".cmake":
		default:
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		s := string(b)
		for _, w := range outboundBackWords {
			s = strings.ReplaceAll(s, w.from, w.to)
		}
		s = outboundBackPathRe.ReplaceAllString(s, "/${1}${2}")
		s = outboundBackModelRe.ReplaceAllString(s, "${1}language_model")
		if s == string(b) {
			return nil
		}
		info, _ := d.Info()
		mode := os.FileMode(0o644)
		if info != nil {
			mode = info.Mode().Perm()
		}
		if os.WriteFile(p, []byte(s), mode) == nil {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// %[1]s repo, %[2]s unit, %[3]d files, %[4]s them
const readBackLogFmt = "dev_run: %[1]s integration unit %[2]s: %[3]d file(s) of its mirror held the words messages to the proxy are written with as code — read back as the words they stand for: %[4]s"
