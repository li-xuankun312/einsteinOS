package kernel

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	// %[1]s the lines
	redefinedTwiceFmt = "[THE SAME DEFINITION WRITTEN TWICE IN THE FILES THE UNIT CHANGED — measured from their text; the compile stops at the first file it fails in, so the others are not yet named by it]\n%[1]s"
	// %[1]s the file, %[2]d and %[3]d the lines, %[4]s the definition as the second writes it
	redefinedTwiceLineFmt = "  %[1]s: line %[2]d and line %[3]d define the same: %[4]s\n"
	redefinedTwiceMax     = 30
)

var (
	redefinitionErrRe = regexp.MustCompile(`error: redefinition of '`)
	// a macro whose whole expansion is an attribute: #define IG_UNUSED [[maybe_unused]]
	attrMacroRe = regexp.MustCompile(`(?m)^[ \t]*#[ \t]*define[ \t]+([A-Za-z_][A-Za-z0-9_]*)[ \t]+(\[\[[^\]]*\]\]|__attribute__\(\(.*\)\))[ \t]*$`)
	// a definition at file scope: starts at column 0, not a preprocessor line, not a brace or label
	fileScopeDefRe = regexp.MustCompile(`^(?:static|const|constexpr|inline|extern|struct|class|using|typedef|template|unsigned|signed|int|long|short|char|bool|float|double|void|auto|std::|[A-Za-z_][A-Za-z0-9_:<>]*[ \t*&]+[A-Za-z_])`)
)

// redefinedTwice: when the compile failed on a redefinition, the files the unit changed (changed)
// that write one file-scope definition twice — two lines the same once attribute macros and
// [[…]] are set aside — each with its two lines. 12/21 08:07:41 to 09:06:52 the integration unit's
// compiles failed on controller_test.cpp's `name`, then ple_reader_test.cpp's `k` and `ng`, then
// pool_test.cpp's `cpu`, one file a compile of four minutes, each file of the 23 a script had
// given both a "reference-name definitions" block and a "reference-name aliases" block writing the
// same definitions.
func redefinedTwice(ws string, changed []string, out string) string {
	if !redefinitionErrRe.MatchString(out) {
		return ""
	}
	files := append([]string(nil), changed...)
	sort.Strings(files)
	var b strings.Builder
	n := 0
	for _, f := range files {
		switch strings.ToLower(filepath.Ext(f)) {
		case ".c", ".cc", ".cpp", ".cxx", ".cu", ".cuh", ".h", ".hh", ".hpp", ".inl", ".inc":
		default:
			continue
		}
		raw, err := os.ReadFile(filepath.Join(ws, f))
		if err != nil {
			continue
		}
		for _, d := range sameDefinitionTwice(string(raw)) {
			if n == redefinedTwiceMax {
				break
			}
			b.WriteString(fmt.Sprintf(redefinedTwiceLineFmt, f, d.first, d.second, d.text))
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf(redefinedTwiceFmt, b.String())
}

type twiceDef struct {
	first, second int
	text          string
}

// sameDefinitionTwice: the file-scope definition lines of text written twice, attribute macros
// and [[…]] set aside, with the line of each (1-based), in the order of the second.
func sameDefinitionTwice(text string) []twiceDef {
	attrs := map[string]bool{}
	for _, m := range attrMacroRe.FindAllStringSubmatch(text, -1) {
		attrs[m[1]] = true
	}
	seen := map[string]int{}
	var got []twiceDef
	for i, l := range strings.Split(stripCComments(text), "\n") {
		if l == "" || l[0] == ' ' || l[0] == '\t' || l[0] == '#' || l[0] == '}' || l[0] == '{' {
			continue
		}
		t := strings.TrimSpace(l)
		for {
			if strings.HasPrefix(t, "[[") {
				if j := strings.Index(t, "]]"); j > 0 {
					t = strings.TrimSpace(t[j+2:])
					continue
				}
			}
			tok := t
			if j := strings.IndexAny(t, " \t"); j > 0 {
				tok = t[:j]
			}
			if attrs[tok] {
				t = strings.TrimSpace(t[len(tok):])
				continue
			}
			break
		}
		if !fileScopeDefRe.MatchString(t) || !(strings.HasSuffix(t, ";") || strings.HasSuffix(t, "}")) {
			continue
		}
		if !strings.Contains(t, "=") && !strings.Contains(t, "{") {
			continue // a declaration, which may be written twice
		}
		key := strings.Join(strings.Fields(t), " ")
		if first, ok := seen[key]; ok {
			got = append(got, twiceDef{first, i + 1, key})
			continue
		}
		seen[key] = i + 1
	}
	return got
}
