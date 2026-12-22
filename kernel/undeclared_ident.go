package kernel

// undeclared_ident.go — where a name the compiler calls undeclared is written.
//
// 11/25 22:50:31 tests/k39_integration/router_top10_parity.cu:44 failed with "use of undeclared
// identifier 'ix_router_top10_wave'", the file having put in `#include "ix_router_top10_wave.cu"`
// 67 lines before. Nothing the conversation was given said where that name is written or that a
// #if stands over it.

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	// a name used and not declared, or a type named and not declared: 12/07 09:31:07
	// src/driver/q35_gdn.cu:1:29 failed with "unknown type name 'GdnState'", and nothing was
	// looked up for it
	//
	// A name the compiler looks up in a namespace and finds no declaration of is one too: 12/20
	// 07:22:25 to 08:33:40 src/driver/generate_cli.cpp failed eight times with "no member named
	// 'genmodel' in namespace 'baloon'", include/baloon/model_weights.hpp declaring that namespace,
	// and nothing was looked up for it; and so is one looked up as ::name: 12/21 06:05:32 and
	// 06:11:51 it failed on "no member named 'init' in the global namespace" ('reset', 'step'),
	// include/baloon/model_weights.hpp declaring them in baloon::genmodel, and nothing was
	// looked up for them
	undeclaredRe = regexp.MustCompile(`error: (?:(?:use of undeclared identifier|unknown type name) '([A-Za-z_][A-Za-z0-9_]*)'|no member named '([A-Za-z_][A-Za-z0-9_]*)' in (?:namespace '[A-Za-z_][A-Za-z0-9_:]*'|the global namespace))`)
	ifOpenRe     = regexp.MustCompile(`^\s*#\s*(if|ifdef|ifndef)\b\s*(.*)$`)
	ifElseRe     = regexp.MustCompile(`^\s*#\s*(else|elif)\b\s*(.*)$`)
	ifEndRe      = regexp.MustCompile(`^\s*#\s*endif\b`)
)

const (
	undeclaredNamesMax = 6 // names given at most
	undeclaredDefsMax  = 4 // places given for one name at most
	undeclaredScanMax  = 1 << 20
	// %[1]s the places
	undeclaredNearFmt = "[WHERE THE NAMES THE COMPILER CALLS UNDECLARED ARE WRITTEN — measured from the workspace's sources]\n%[1]s"
	// %[1]s the name
	undeclaredHeadFmt = "  %[1]s:\n"
	// %[1]s the file, %[2]d the line, %[3]s the line
	undeclaredDefFmt = "    %[1]s:%[2]d: %[3]s\n"
	// %[1]s the conditions
	undeclaredUnderFmt = "      under %[1]s\n"
	// %[1]d the line it is written at, %[2]d the line the compiler calls it undeclared at
	undeclaredAfterFmt = "      line %[1]d of the same file comes after line %[2]d, where the compiler calls it undeclared\n"
	// %[1]s the name
	undeclaredNoneFmt = "    no source of the workspace writes %[1]s outside a comment\n"
	// a place that declares the name: a type is written before it, or it is declared as no
	// function is (typedDecl)
	undeclaredDeclaresFmt = "      it is declared there, not used\n"
	// %[1]s the file the compiler calls the name undeclared in, %[2]s the files its own #include
	// lines name
	undeclaredNotIncludedFmt = "      %[1]s, where the compiler calls it undeclared, does not #include this file itself; its #include lines name: %[2]s\n"
	// %[1]s the namespace the compiler's "did you mean" names the name in
	undeclaredSuggestedFmt = "      in namespace %[1]s, the one the compiler's \"did you mean\" names\n"
	// %[1]s the file, its #include lines given above
	undeclaredNotIncludedAgainFmt = "      %[1]s does not #include this file itself either\n"
	// %[1]d the places
	undeclaredNoDeclFmt = "    none of the %[1]d place(s) the workspace writes it declares it: each uses it\n"
	// %[1]d the line the block opens at, %[2]d the line it closes at, %[3]d the line the compiler
	// calls the name undeclared at
	undeclaredScopeEndsFmt = "      the block it is declared in opens at line %[1]d and closes at line %[2]d, before line %[3]d, where the compiler calls it undeclared\n"
	// %[1]d the line the block opens at, %[2]d the line it closes at (0: not in the file), %[3]d the
	// line the compiler calls the name undeclared at
	undeclaredScopeHoldsFmt = "      the block it is declared in, opened at line %[1]d, holds line %[3]d, where the compiler calls it undeclared\n"
)

// undeclaredNames: the names the output's errors call undeclared, each once.
func undeclaredNames(out string) []string {
	var names []string
	seen := map[string]bool{}
	for _, m := range undeclaredRe.FindAllStringSubmatch(out, -1) {
		name := m[1] + m[2]
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}

// identDef: a place a name is written, with the #if conditions standing over it.
type identDef struct {
	file  string
	n     int
	text  string
	under []string
	// declares: a type is written before the name on its line, or the line declares it as no
	// function is declared
	declares bool
}

// declaresOnLine: whether the line writes a type before name — a definition or a prototype of a
// function — and not a call to it.
func declaresOnLine(code, name string) bool {
	if typedDecl(code, name) {
		return true
	}
	for _, loc := range nameWrittenRe(name).FindAllStringIndex(code, -1) {
		m := strings.TrimSpace(code[loc[0]:loc[1]])
		switch {
		case strings.HasSuffix(m, "("):
			if hostDefinitionHead(code[:loc[0]]) {
				return true
			}
		case strings.HasPrefix(m, "#"), strings.HasPrefix(m, "namespace"), strings.HasPrefix(m, "struct"), strings.HasPrefix(m, "class"), strings.HasPrefix(m, "union"),
			strings.HasPrefix(m, "enum"), strings.HasPrefix(m, "using"), strings.HasPrefix(m, "typedef"), strings.HasPrefix(m, "{"), strings.HasPrefix(m, ","):
			return true
		}
	}
	return false
}

// defsOfName: the lines of the workspace's sources that write name followed by "(", outside //
// comments, each with the #if, #ifdef and #ifndef conditions open at that line.
//
// A name is written too where it is declared as no function is: a macro, a type, an alias, a
// variable or constant given a type, an enumerator given a value. 12/07 09:47:40 the compile
// failed on `constexpr int GDN_AB = 2 * GDN_HV;` and the text said no source of the workspace
// writes GDN_HV, a constant, which a line `constexpr int GDN_HV = 32;` would not have changed:
// only "GDN_HV(" was looked for.
func defsOfName(ws, name string) []identDef {
	re := nameWrittenRe(name)
	var out []identDef
	_ = filepath.Walk(ws, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if fi.IsDir() {
			if fi.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		ext := strings.ToLower(filepath.Ext(p))
		if !stubHeaderExts[ext] && ext != ".cu" && ext != ".cpp" && ext != ".cc" && ext != ".c" {
			return nil
		}
		if fi.Size() > undeclaredScanMax {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer f.Close()
		rel, _ := filepath.Rel(ws, p)
		rel = filepath.ToSlash(rel)
		var open []string
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for n := 1; sc.Scan(); n++ {
			l := sc.Text()
			if m := ifOpenRe.FindStringSubmatch(l); m != nil {
				open = append(open, strings.TrimSpace(m[1]+" "+m[2]))
				continue
			}
			if m := ifElseRe.FindStringSubmatch(l); m != nil {
				if len(open) > 0 {
					open[len(open)-1] = strings.TrimSpace(m[1] + " " + m[2])
				}
				continue
			}
			if ifEndRe.MatchString(l) {
				if len(open) > 0 {
					open = open[:len(open)-1]
				}
				continue
			}
			code := l
			if i := strings.Index(code, "//"); i >= 0 {
				code = code[:i]
			}
			if !(re.MatchString(code) || typedDecl(code, name)) || strings.Contains(code, "#include") {
				continue
			}
			d := identDef{file: rel, n: n, text: strings.TrimSpace(l), declares: declaresOnLine(code, name)}
			d.under = append(d.under, open...)
			out = append(out, d)
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].declares != out[j].declares {
			return out[i].declares // the places declaring it first
		}
		if len(out[i].under) != len(out[j].under) {
			return len(out[i].under) < len(out[j].under) // the ones no #if stands over first
		}
		if out[i].file != out[j].file {
			return out[i].file < out[j].file
		}
		return out[i].n < out[j].n
	})
	return out
}

// undeclaredNear: for each name the compiler calls undeclared, where the workspace writes it and
// what #if stands over it.
//
// A name written in the same file as the error, after the line the compiler calls it
// undeclared at, is said to come after it: 12/07 10:34:41 include/baloon/q35_gdn.hpp:15 failed on
// GDN_HV in `constexpr int GDN_AB = 2 * GDN_HV;`, and the text gave q35_gdn.hpp:30 as where
// GDN_HV is written, without saying that line 30 comes after line 15.
func undeclaredNear(ws, out string) string {
	names := undeclaredNames(out)
	if len(names) == 0 {
		return ""
	}
	uses := undeclaredUses(out)
	suggested := undeclaredSuggested(out)
	var b strings.Builder
	for i, name := range names {
		if i == undeclaredNamesMax {
			break
		}
		b.WriteString(fmt.Sprintf(undeclaredHeadFmt, name))
		listed := false // the failing file's #include lines given once for the name
		defs := defsOfName(ws, name)
		ns := suggested[name]
		if ns != "" {
			defs = defsInNamespaceFirst(ws, defs, ns)
		}
		if len(defs) == 0 {
			b.WriteString(fmt.Sprintf(undeclaredNoneFmt, name))
			continue
		}
		if !defs[0].declares {
			b.WriteString(fmt.Sprintf(undeclaredNoDeclFmt, len(defs)))
		}
		for j, d := range defs {
			if j == undeclaredDefsMax {
				break
			}
			b.WriteString(fmt.Sprintf(undeclaredDefFmt, d.file, d.n, truncStr(d.text, 160)))
			if at, ok := uses[name]; ok && d.n > at.line && (at.file == d.file || strings.HasSuffix(at.file, "/"+d.file)) {
				b.WriteString(fmt.Sprintf(undeclaredAfterFmt, d.n, at.line))
			}
			if len(d.under) > 0 {
				b.WriteString(fmt.Sprintf(undeclaredUnderFmt, strings.Join(d.under, ", then ")))
			}
			if at, ok := uses[name]; ok && d.declares && d.n < at.line && (at.file == d.file || strings.HasSuffix(at.file, "/"+d.file)) {
				if open, end, in := declBlock(ws, d.file, d.n); in {
					if end > 0 && end < at.line {
						b.WriteString(fmt.Sprintf(undeclaredScopeEndsFmt, open, end, at.line))
					} else {
						b.WriteString(fmt.Sprintf(undeclaredScopeHoldsFmt, open, end, at.line))
					}
				}
			}
			if d.declares && ns != "" && fileOpensNamespaceBefore(ws, d.file, ns, d.n) {
				b.WriteString(fmt.Sprintf(undeclaredSuggestedFmt, ns))
			}
			if d.declares {
				b.WriteString(undeclaredDeclaresFmt)
				if at, ok := uses[name]; ok {
					if not := undeclaredNotIncluded(ws, at.file, d.file); not != "" && listed {
						b.WriteString(fmt.Sprintf(undeclaredNotIncludedAgainFmt, strings.SplitN(strings.TrimSpace(not), ",", 2)[0]))
					} else if not != "" {
						b.WriteString(not)
						listed = true
					}
				}
			}
		}
	}
	return fmt.Sprintf(undeclaredNearFmt, b.String())
}

// A name declared in the file the compiler calls it undeclared in, before that line, may be declared
// in a block — a function's body, a loop's — that ends before it. 12/22 06:25:32
// src/model/qwen35_moe.cu failed eight times on 'ff' at lines 135 to 151; the text gave
// src/model/qwen35_moe.cu:52, `const int ff = kern::moe_swiglu_ff();`, as declaring it, and said
// nothing of whether the block line 52 is in holds line 135.

// blockOpenRe: what a line opens a namespace or a linkage block with — a scope the whole file's
// later lines may stand in, not a block a declaration ends with
var blockOpenRe = regexp.MustCompile(`^\s*(?:inline\s+)?(?:namespace\b[^{;]*|extern\s*"C(?:\+\+)?"\s*)$`)

// declBlock: the block line n of file (of the workspace) stands in — the line its "{" is written
// at, and the line its "}" is (0 when the file ends first) — with in false when line n stands in
// no block but a namespace's or the file's. Braces are counted outside comments, strings and
// character literals.
func declBlock(ws, file string, n int) (open, end int, in bool) {
	raw, err := os.ReadFile(filepath.Join(ws, file))
	if err != nil {
		return 0, 0, false
	}
	type brace struct {
		line int
		ns   bool
	}
	var stack []brace
	var want = -1 // the depth whose closing brace ends line n's block
	block := false
	pending := "" // the text since the last ; { or }, what a { opens
	lines := strings.Split(string(raw), "\n")
	for i, l := range lines {
		ln := i + 1
		if ln == n {
			for d := len(stack) - 1; d >= 0; d-- {
				if !stack[d].ns {
					open, want, block = stack[d].line, d, true
					break
				}
			}
			if !block {
				return 0, 0, false
			}
		}
		for j := 0; j < len(l); j++ {
			c := l[j]
			switch {
			case c == '/' && j+1 < len(l) && l[j+1] == '/':
				j = len(l)
			case c == '"' || c == '\'':
				for j++; j < len(l) && l[j] != c; j++ {
					if l[j] == '\\' {
						j++
					}
				}
			case c == '{':
				stack = append(stack, brace{ln, blockOpenRe.MatchString(pending)})
				pending = ""
			case c == '}':
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
				pending = ""
				if block && len(stack) == want {
					return open, ln, true
				}
			case c == ';':
				pending = ""
			default:
				pending += string(c)
			}
		}
		pending += " "
	}
	return open, 0, block
}

// undeclaredSuggestRe: clang's "did you mean 'a::b::name'" after an error on name.
var undeclaredSuggestRe = regexp.MustCompile(`error: [^\n]*'([A-Za-z_][A-Za-z0-9_]*)'[^\n]*; did you mean '((?:[A-Za-z_][A-Za-z0-9_]*::)+)([A-Za-z_][A-Za-z0-9_]*)'`)

// undeclaredSuggested: for each name the compiler calls undeclared and suggests a qualified name of
// the same name for, the innermost namespace of that suggestion. 12/21 06:05:32 "no member named
// 'init' in the global namespace; did you mean 'baloon::genmodel::init'?": the places listed for
// init were four class members (core_device.hpp, core_pinned.hpp, ...), and
// include/baloon/generate_model.hpp:11, declaring baloon::genmodel::init, was not among them.
func undeclaredSuggested(out string) map[string]string {
	got := map[string]string{}
	for _, m := range undeclaredSuggestRe.FindAllStringSubmatch(out, -1) {
		if m[1] != m[3] {
			continue
		}
		q := strings.Split(strings.TrimSuffix(m[2], "::"), "::")
		if _, ok := got[m[1]]; !ok {
			got[m[1]] = q[len(q)-1]
		}
	}
	return got
}

// fileOpensNamespaceBefore: file (of the workspace) opens "namespace ns" at or before line n.
func fileOpensNamespaceBefore(ws, file, ns string, n int) bool {
	raw, err := os.ReadFile(filepath.Join(ws, file))
	if err != nil {
		return false
	}
	re := regexp.MustCompile(`\bnamespace\s+(?:[A-Za-z_][A-Za-z0-9_]*::)*` + regexp.QuoteMeta(ns) + `\b`)
	for i, l := range strings.Split(string(raw), "\n") {
		if i >= n {
			break
		}
		if re.MatchString(l) {
			return true
		}
	}
	return false
}

// defsInNamespaceFirst: defs with the places that declare the name inside namespace ns first, the
// order otherwise kept.
func defsInNamespaceFirst(ws string, defs []identDef, ns string) []identDef {
	var in, rest []identDef
	for _, d := range defs {
		if d.declares && fileOpensNamespaceBefore(ws, d.file, ns, d.n) {
			in = append(in, d)
		} else {
			rest = append(rest, d)
		}
	}
	return append(in, rest...)
}

var includeLineRe = regexp.MustCompile(`^\s*#\s*include\s*["<]([^">]+)[">]`)

// undeclaredNotIncluded: when header, a header of the workspace declaring a name, is not named by
// an #include line of file (the file the compiler calls the name undeclared in), that, with the
// files its #include lines name — "" when it is, or either file is not a source and header of the
// workspace. 12/20 07:22:25 to 08:33:40 src/driver/generate_cli.cpp failed eight times on
// baloon::genmodel and generate, declared in include/baloon/model_weights.hpp and
// include/baloon/generate_driver_accounting.hpp, neither of which it included, and no text said
// so.
func undeclaredNotIncluded(ws, file, header string) string {
	if !stubHeaderExts[strings.ToLower(filepath.Ext(header))] {
		return ""
	}
	p := file
	if !filepath.IsAbs(p) {
		p = filepath.Join(ws, p)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	var named []string
	for _, l := range strings.Split(string(raw), "\n") {
		m := includeLineRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		inc := filepath.ToSlash(filepath.Clean(m[1]))
		if header == inc || strings.HasSuffix(header, "/"+inc) {
			return ""
		}
		named = append(named, inc)
	}
	list := "none"
	if len(named) > 0 {
		list = strings.Join(named, ", ")
	}
	rel := file
	if r, err := filepath.Rel(ws, p); err == nil && !strings.HasPrefix(r, "..") {
		rel = filepath.ToSlash(r)
	}
	return fmt.Sprintf(undeclaredNotIncludedFmt, rel, list)
}

// nameWrittenRe: a line that calls or defines name as a function, or declares it as a macro, a
// type, an alias, a namespace or an enumerator given a value; a variable or constant given a type
// is typedDecl's.
//
// A namespace is declared by "namespace name": 12/20 07:22:25 src/driver/generate_cli.cpp failed
// on 'generate', include/baloon/generate_driver_accounting.hpp:11 opening `namespace generate {`,
// and no line of the workspace was found to write it.
func nameWrittenRe(name string) *regexp.Regexp {
	n := regexp.QuoteMeta(name)
	return regexp.MustCompile(`\b` + n + `\s*\(` +
		`|\bnamespace\s+(?:[A-Za-z_][A-Za-z0-9_]*::)*` + n + `\b` +
		`|#\s*define\s+` + n + `\b` +
		`|\b(?:struct|class|union|enum(?:\s+class)?)\s+` + n + `\b` +
		`|\busing\s+` + n + `\s*=` +
		`|\btypedef\b.*\b` + n + `\s*;` +
		`|^\s*` + n + `\s*=[^=]` +
		`|[{,]\s*` + n + `\s*=[^=]`)
}

// typedPrefixRe: what stands before a declared name — a type, maybe qualified, maybe a pointer
// or a reference, with no "=" or "(" before it ("2 * GDN_HV" is a use, not a declaration)
var typedPrefixRe = regexp.MustCompile(`^[^=(]*[A-Za-z_][A-Za-z0-9_:<>,]*(?:\s+|\s*[*&]+\s*)$`)

// typedDecl: the line declares name as a variable or constant of a type.
func typedDecl(code, name string) bool {
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\s*(?:=[^=]|\{|;|\[)`)
	for _, m := range re.FindAllStringIndex(code, -1) {
		pre := code[:m[0]]
		if !typedPrefixRe.MatchString(pre) {
			continue
		}
		words := strings.Fields(strings.NewReplacer("*", " ", "&", " ").Replace(pre))
		if len(words) > 0 && notATypeWord[words[len(words)-1]] {
			continue
		}
		return true
	}
	return false
}

// notATypeWord: words a name follows in a use, not a declaration ("return GDN_HV;").
var notATypeWord = map[string]bool{"return": true, "case": true, "throw": true, "else": true, "do": true,
	"goto": true, "co_return": true, "co_yield": true, "sizeof": true, "delete": true, "new": true, "typeid": true}

// A name the compiler calls undeclared may have been written in a file of the mirror when the
// unit's conversations began, and taken out since. 12/07 09:31:07 src/driver/q35_gdn.cu failed
// on GdnState, GDN_QKV, GDN_HV, GDN_S and more, the gdn part's conversations having rewritten the
// file — 250 of its lines taken out, 108 put in — and no text said where those names had been
// written before the rewrite, or by whose command they went.

const (
	// %[1]s the places
	undeclaredOnceFmt = "[WHERE THE NAMES THE COMPILER CALLS UNDECLARED WERE WRITTEN WHEN THE UNIT'S CONVERSATIONS BEGAN, AND ARE NO LONGER — measured from the unit's mirror]\n%[1]s"
	// %[1]s the file, %[2]d the line, %[3]s the line, %[4]s who changed the file since
	undeclaredOnceDefFmt = "    %[1]s:%[2]d: %[3]s — changed since by %[4]s\n"
)

// undeclaredOnceWritten: for each name the compiler calls undeclared, the lines of the files the
// unit's mirror held when its conversations began that wrote it and that the file holds no more.
func undeclaredOnceWritten(unitID, out string) string {
	names := undeclaredNames(out)
	if len(names) == 0 {
		return ""
	}
	mirrorUnitsMu.Lock()
	u := mirrorUnits[unitID]
	mirrorUnitsMu.Unlock()
	if u == nil {
		return ""
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	var files []string
	for f := range u.start {
		files = append(files, f)
	}
	sort.Strings(files)
	var b strings.Builder
	for i, name := range names {
		if i == undeclaredNamesMax {
			break
		}
		re := nameWrittenRe(name)
		var lines []string
		for _, f := range files {
			now := map[string]bool{}
			if cur, err := os.ReadFile(filepath.Join(u.dir, filepath.FromSlash(f))); err == nil {
				for _, l := range strings.Split(string(cur), "\n") {
					now[strings.TrimSpace(l)] = true
				}
			}
			for n, l := range strings.Split(string(u.start[f]), "\n") {
				code := l
				if j := strings.Index(code, "//"); j >= 0 {
					code = code[:j]
				}
				if !(re.MatchString(code) || typedDecl(code, name)) || strings.Contains(code, "#include") || now[strings.TrimSpace(l)] {
					continue
				}
				if len(lines) < undeclaredDefsMax {
					lines = append(lines, fmt.Sprintf(undeclaredOnceDefFmt, f, n+1, truncStr(strings.TrimSpace(l), 160), u.changedBy(f)))
				}
			}
		}
		if len(lines) > 0 {
			b.WriteString(fmt.Sprintf(undeclaredHeadFmt, name))
			b.WriteString(strings.Join(lines, ""))
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return fmt.Sprintf(undeclaredOnceFmt, b.String())
}

// undeclaredUseRe: an error line calling a name undeclared, with its file and line.
var undeclaredUseRe = regexp.MustCompile(`(?m)^\s*(\S+?):(\d+):\d+: error: (?:(?:use of undeclared identifier|unknown type name) '([A-Za-z_][A-Za-z0-9_]*)'|no member named '([A-Za-z_][A-Za-z0-9_]*)' in (?:namespace '[A-Za-z_][A-Za-z0-9_:]*'|the global namespace))`)

type undeclaredUse struct {
	file string
	line int
}

// undeclaredUses: for each name, the file and line of the first error calling it undeclared.
func undeclaredUses(out string) map[string]undeclaredUse {
	uses := map[string]undeclaredUse{}
	for _, m := range undeclaredUseRe.FindAllStringSubmatch(out, -1) {
		name := m[3] + m[4]
		if _, ok := uses[name]; ok {
			continue
		}
		n, err := strconv.Atoi(m[2])
		if err != nil {
			continue
		}
		uses[name] = undeclaredUse{filepath.ToSlash(m[1]), n}
	}
	return uses
}
