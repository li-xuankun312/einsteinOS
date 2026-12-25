package kernel

// link_inputs.go — a link that found no definition of a function the workspace's sources
// define is told what build.sh did with the file that defines it: no process of the build
// read it (it is compiled into nothing), or the object compiled from it is not one the failing
// link read, or the link read that object and it holds no such symbol. The probe on build.sh's
// processes (EINSTEINOS_PROBE_FILES=1, verify_build_memo.go) records every file each process
// opened to read and to write, so each of the three is measured, not guessed.
//
// 12/16 18:23 to 20:43 forty verifications of uintegratione5509707730d failed, 1m43s of build
// each, on generate_cli.cpp's undefined references to baloon::model_backend::load, reset and
// forward_step, then (after a rename) gen_mb_load_, gen_mb_reset_ and gen_mb_fwd_. The text
// sent back listed every function named load or reset in the workspace — the tokenizer's, the
// weights', core_device's — and, at 20:36, src/model/gen_mb_impl.cpp:28 defining gen_mb_load_;
// nothing said build.sh compiled no gen_mb_impl.cpp, and the conversation found it at 20:33
// by grepping build.sh, two hours and twenty minutes in.

import (
	"bufio"
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	linkInputsHead = "\n[WHAT build.sh DID WITH THE FILES THAT DEFINE WHAT THE LINK FOUND NO DEFINITION OF — measured by the probe on build.sh's processes: the files each opened to read and to write]\n"
	// %[1]s the reference, %[2]s file:line of the definition
	linkNotCompiledFmt = "  %[1]s: defined at %[2]s — no process of build.sh read this file, so it is compiled into nothing the link could take\n"
	// %[3]s the objects compiled from it, %[4]s the objects the failing link read for the reference
	linkNotLinkedFmt = "  %[1]s: defined at %[2]s — compiled into %[3]s; the link that read %[4]s did not read it\n"
	// %[3]s the object the link read
	linkNoSymbolFmt = "  %[1]s: defined at %[2]s — compiled into %[3]s, which the link read, and %[3]s holds no definition of it (an #if not taken where it is written, or another namespace or class)\n"
	linkInputsMax   = 8
	linkSourcesMax  = 4000
)

var (
	// "generate_cli.cpp:(.text+0x2d8): undefined reference to ..." — the source of the object referring
	linkRefSourceRe = regexp.MustCompile(`(?m)([\w./+-]+)\.(?:c|cc|cpp|cxx|cu|C):\(\.text`)
	// "/usr/bin/ld: build/obj/generate_cli.o: in function `main':" — the object referring
	linkRefObjectRe = regexp.MustCompile(`(?m)([^\s:]+\.o(?:bj)?): in function`)
	linkSourceExts  = map[string]bool{".c": true, ".cc": true, ".cpp": true, ".cxx": true, ".cu": true, ".C": true}
)

// linkWanted: one function the link found no definition of — its name with the scope it is
// in, the scope's last name ("model_backend"), and its own name ("load").
type linkWanted struct {
	ref, base, scope, last string
}

func linkWantedOf(out string) []linkWanted {
	var ws []linkWanted
	seen := map[string]bool{}
	for _, m := range undefinedRefRe.FindAllStringSubmatch(out, -1) {
		b := funcBaseName(m[1])
		if b == "" || seen[b] {
			continue
		}
		seen[b] = true
		w := linkWanted{ref: m[1], base: b, last: lastName(b)}
		if i := strings.LastIndex(b, "::"); i >= 0 {
			w.scope = lastName(b[:i])
		}
		ws = append(ws, w)
	}
	return ws
}

// linkDefinitionIn: the line (1-based) of src where a function named w.last is defined, in
// w.scope when it has one; 0 for none. A definition is the name followed by its parameters and
// then its body, on the line or the next; a call or a declaration ending in ';' is not one.
func linkDefinitionIn(src string, w linkWanted) int {
	if w.scope != "" && !regexp.MustCompile(`(?:namespace|class|struct)\s+`+regexp.QuoteMeta(w.scope)+`\b|\b`+regexp.QuoteMeta(w.scope)+`::`+regexp.QuoteMeta(w.last)+`\b`).MatchString(src) {
		return 0
	}
	nameRe := regexp.MustCompile(`\b` + regexp.QuoteMeta(w.last) + `\s*\(`)
	lines := strings.Split(src, "\n")
	for i, l := range lines {
		loc := nameRe.FindStringIndex(l)
		if loc == nil {
			continue
		}
		pre := strings.TrimSpace(l[:loc[0]])
		if strings.HasPrefix(pre, "#") || strings.HasPrefix(pre, "//") || strings.ContainsAny(pre, "=(;.>") && !strings.HasSuffix(pre, "::") && !strings.Contains(pre, "<") {
			continue
		}
		if f := strings.Fields(pre); len(f) > 0 && (f[0] == "return" || f[0] == "if" || f[0] == "else" || f[0] == "while" || f[0] == "for" || f[0] == "case") {
			continue
		}
		after := l[loc[0]:] // the name, its parameters and what follows them
		head := after
		if b := strings.Index(after, "{"); b >= 0 {
			head = after[:b]
		}
		if strings.Contains(head, ";") {
			continue // a declaration, or a call in a statement
		}
		if strings.Contains(after, "{") {
			return i + 1
		}
		for j := i + 1; j < len(lines) && j <= i+3; j++ {
			t := strings.TrimSpace(lines[j])
			if t == "" {
				continue
			}
			if strings.HasPrefix(t, "{") || strings.HasPrefix(t, ":") {
				return i + 1
			}
			break
		}
	}
	return 0
}

// linkObjectOf: the object path a file written by a compile names — clang and gcc write
// "<out>.o" or a temporary "<out>.o-xxxx" or "<out>.o.tmp" renamed to it; "" for not an object.
func linkObjectOf(p string) string {
	for _, ext := range []string{".o", ".obj"} {
		if i := strings.LastIndex(p, ext); i >= 0 {
			rest := p[i+len(ext):]
			if rest == "" || rest[0] == '-' || rest[0] == '.' {
				return p[:i+len(ext)]
			}
		}
	}
	return ""
}

// linkObjectsFrom: the objects compiled from what the processes readers read. A compile can
// pass through files of its own before the object — gcc's cc1plus writes a .s that as reads
// and turns into the .o, nvcc's stages likewise — so a file the readers wrote that is not an
// object is followed to the processes that read it, three stages at most.
func linkObjectsFrom(pl probeLog, readers []int) []string {
	var objs []string
	seenObj, seenPid := map[string]bool{}, map[int]bool{}
	front := readers
	for stage := 0; stage < 4 && len(front) > 0; stage++ {
		var next []int
		for _, pid := range front {
			if seenPid[pid] {
				continue
			}
			seenPid[pid] = true
			for _, w := range pl.WroteBy[pid] {
				if o := linkObjectOf(w); o != "" {
					if !seenObj[o] {
						seenObj[o] = true
						objs = append(objs, o)
					}
					continue
				}
				next = append(next, pl.ReadBy[w]...)
			}
		}
		front = next
	}
	sort.Strings(objs)
	return objs
}

// linkObjectDefines: whether nm finds base defined in obj; true when nm cannot be asked, so
// nothing is said on it.
func linkObjectDefines(obj, base string) bool {
	nm, err := exec.LookPath("nm")
	if err != nil {
		return true
	}
	b, err := exec.Command(nm, "-C", "--defined-only", obj).Output()
	if err != nil {
		return true
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) >= 3 && funcBaseName(strings.Join(f[2:], " ")) == base {
			return true
		}
	}
	return false
}

// undefinedLinkInputs: for each function the failed link found no definition of, the
// workspace's source files that define it and what build.sh did with each, as the probe
// measured it. "" when the build ran without the probe's file records or nothing is found.
func undefinedLinkInputs(ws, out string, pl probeLog) string {
	if len(pl.ReadBy) == 0 {
		return ""
	}
	wanted := linkWantedOf(out)
	if len(wanted) == 0 {
		return ""
	}
	root := ws
	if r, err := filepath.EvalSymlinks(ws); err == nil {
		root = r
	}
	// the objects the failing link read for the references: the processes that read an
	// object compiled from (or named as) the referring source
	var stems, refObjs []string
	for _, m := range linkRefSourceRe.FindAllStringSubmatch(out, -1) {
		stems = append(stems, filepath.Base(m[1]))
	}
	for _, m := range linkRefObjectRe.FindAllStringSubmatch(out, -1) {
		refObjs = append(refObjs, filepath.Base(m[1]))
	}
	linkers := map[int]bool{}
	var linkRead []string
	for p, pids := range pl.ReadBy {
		if linkObjectOf(p) != p {
			continue
		}
		b := filepath.Base(p)
		hit := false
		for _, s := range stems {
			if strings.HasPrefix(b, s+".") || strings.HasPrefix(b, s+"-") {
				hit = true
			}
		}
		for _, o := range refObjs {
			if b == o {
				hit = true
			}
		}
		if hit {
			linkRead = append(linkRead, rel(root, p))
			for _, pid := range pids {
				linkers[pid] = true
			}
		}
	}
	sort.Strings(linkRead)
	linkerRead := func(obj string) bool {
		for _, pid := range pl.ReadBy[obj] {
			if linkers[pid] {
				return true
			}
		}
		return false
	}

	// the sources that define each, in the workspace
	type def struct {
		w    linkWanted
		file string
		line int
	}
	var defs []def
	n := 0
	_ = filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil || n >= linkSourcesMax {
			return nil
		}
		r := rel(root, p)
		if e.IsDir() {
			if p != root && (e.Name() == ".git" || skipTreeEntry(r, true, 0)) {
				return filepath.SkipDir
			}
			return nil
		}
		if !linkSourceExts[filepath.Ext(p)] {
			return nil
		}
		n++
		b, err := os.ReadFile(p)
		if err != nil || hasNULBytes(p) {
			return nil
		}
		for _, w := range wanted {
			if !strings.Contains(string(b), w.last) {
				continue
			}
			if ln := linkDefinitionIn(string(b), w); ln > 0 {
				defs = append(defs, def{w, p, ln})
			}
		}
		return nil
	})
	sort.Slice(defs, func(i, j int) bool {
		if defs[i].w.base != defs[j].w.base {
			return defs[i].w.base < defs[j].w.base
		}
		return defs[i].file < defs[j].file
	})

	var lb strings.Builder
	shown := 0
	for _, d := range defs {
		if shown == linkInputsMax {
			break
		}
		at := fmt.Sprintf("%s:%d", rel(root, d.file), d.line)
		readers := pl.ReadBy[d.file]
		if len(readers) == 0 {
			lb.WriteString(fmt.Sprintf(linkNotCompiledFmt, d.w.base, at))
			shown++
			continue
		}
		objs := linkObjectsFrom(pl, readers)
		if len(objs) == 0 || len(linkers) == 0 {
			continue // compiled, into what or for which link not measured: nothing said
		}
		sort.Strings(objs)
		var read []string
		for _, o := range objs {
			if linkerRead(o) {
				read = append(read, o)
			}
		}
		if len(read) == 0 {
			lb.WriteString(fmt.Sprintf(linkNotLinkedFmt, d.w.base, at, relAll(root, objs), strings.Join(linkRead, ", ")))
			shown++
			continue
		}
		for _, o := range read {
			if !linkObjectDefines(o, d.w.base) {
				lb.WriteString(fmt.Sprintf(linkNoSymbolFmt, d.w.base, at, rel(root, o)))
				shown++
				break
			}
		}
	}
	if lb.Len() == 0 {
		return ""
	}
	return linkInputsHead + lb.String()
}

func rel(root, p string) string {
	if r, err := filepath.Rel(root, p); err == nil && !strings.HasPrefix(r, "..") {
		return filepath.ToSlash(r)
	}
	return p
}

func relAll(root string, ps []string) string {
	var out []string
	for _, p := range ps {
		out = append(out, rel(root, p))
	}
	return strings.Join(out, ", ")
}
