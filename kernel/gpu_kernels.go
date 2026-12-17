package kernel

// gpu_kernels.go — which GPU kernels a unit's CUDA files define.
//
// 11/04: modules named after GPU kernels (FusedGdnKernels, QsaDecodeAttention,
// PrefillGpuKernels) were written as host headers of "index arithmetic … of the … CUDA
// kernels" — a .cu/.cuh file with no kernel in it passes "wrote a CUDA file". A kernel is a
// __global__ function; this is what the unit's CUDA files are measured for.

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	// launchBoundsRe: __launch_bounds__(…) sits between __global__ and the name
	launchBoundsRe = regexp.MustCompile(`__launch_bounds__\s*\([^)]*\)`)
	// globalKernelRe: __global__, then the return type and qualifiers, then the name and "("
	globalKernelRe = regexp.MustCompile(`\b__global__\b[^;{}()]*?\b([A-Za-z_]\w*)\s*\(`)
	lineCommentRe  = regexp.MustCompile(`//[^\n]*`)
	blockCommentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
)

// kernelNamesIn returns the __global__ functions defined or declared in CUDA source text,
// sorted and without duplicates. Comments are ignored: a comment that mentions __global__
// is not a kernel.
func kernelNamesIn(src string) []string {
	names := kernelNamesInText(src)
	// a kernel whose __global__ the file's own macros paste together is a kernel the file
	// defines: 12/11 src/prefill/kernels.cu defined expert_gu_bf16_kernel and
	// expert_down_bf16_kernel under PKEXP_G, PKEXP_G_PASTE(__global, __), "so the gate text scan
	// does not find a literal __global__ on these definitions", and the integration unit's review
	// answered FAIL at 10:15:18 for it
	if strings.Contains(src, "##") {
		if expanded, ok := kernelMacroExpand(src); ok {
			names = mergeSorted(names, kernelNamesInText(expanded))
		}
	}
	return names
}

func mergeSorted(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range [][]string{a, b} {
		for _, x := range l {
			if !seen[x] {
				seen[x] = true
				out = append(out, x)
			}
		}
	}
	sort.Strings(out)
	return out
}

// kernelMacroExpand: src with the macros it defines itself expanded by the C preprocessor, its
// #include lines left out (what they define is not read); a variable for tests.
var kernelMacroExpand = func(src string) (string, bool) {
	var b strings.Builder
	for _, l := range strings.Split(src, "\n") {
		if t := strings.TrimSpace(l); strings.HasPrefix(t, "#include") || strings.HasPrefix(t, "#pragma") {
			b.WriteString("\n")
			continue
		}
		b.WriteString(l + "\n")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "cpp", "-P", "-w", "-nostdinc", "-x", "c++", "-")
	cmd.Stdin = strings.NewReader(b.String())
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		return "", false
	}
	return string(out), true
}

// kernelNamesInText: the __global__ functions the text itself spells out.
func kernelNamesInText(src string) []string {
	src = blockCommentRe.ReplaceAllString(src, " ")
	src = lineCommentRe.ReplaceAllString(src, " ")
	src = launchBoundsRe.ReplaceAllString(src, " ")
	seen := map[string]bool{}
	var out []string
	for _, m := range globalKernelRe.FindAllStringSubmatch(src, -1) {
		name := m[1]
		if name == "void" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// unitKernels reads the unit's changed CUDA files in ws and returns, per file, the kernels
// it defines. Files that cannot be read are absent from the map.
func unitKernels(ws string, changed []string) map[string][]string {
	out := map[string][]string{}
	for _, f := range changedGPUFiles(changed) {
		b, err := os.ReadFile(filepath.Join(ws, filepath.FromSlash(f)))
		if err != nil {
			continue
		}
		out[f] = kernelNamesIn(string(b))
	}
	return out
}

// kernelSet flattens unitKernels' map to the set of kernel names.
func kernelSet(perFile map[string][]string) map[string]bool {
	set := map[string]bool{}
	for _, names := range perFile {
		for _, n := range names {
			set[n] = true
		}
	}
	return set
}

// kernelFilesText lists "file (n kernels)" for the failure text.
func kernelFilesText(perFile map[string][]string) string {
	var files []string
	for f := range perFile {
		files = append(files, f)
	}
	sort.Strings(files)
	var parts []string
	for _, f := range files {
		parts = append(parts, f+" ("+strings.Join(perFile[f], " ")+")")
	}
	return strings.Join(parts, ", ")
}

// repoKernels: every kernel defined in the CUDA files of the working tree ws (not under
// .git or a build directory) — what the integration unit's tests have to choose from.
func repoKernels(ws string) map[string]bool {
	set := map[string]bool{}
	_ = filepath.WalkDir(ws, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "build", "_build", "cmake-build", "node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(p)
		if ext != ".cu" && ext != ".cuh" {
			return nil
		}
		if b, err := os.ReadFile(p); err == nil {
			for _, n := range kernelNamesIn(string(b)) {
				set[n] = true
			}
		}
		return nil
	})
	return set
}

// cuhIncluders: for each changed .cuh, the .cu files of ws whose #include names it.
func cuhIncluders(ws string, changed []string) map[string][]string {
	out := map[string][]string{}
	var cuh []string
	for _, f := range changedGPUFiles(changed) {
		if path.Ext(f) == ".cuh" {
			cuh = append(cuh, f)
			out[f] = nil
		}
	}
	if len(cuh) == 0 {
		return out
	}
	filepath.WalkDir(ws, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if d.IsDir() || filepath.Ext(p) != ".cu" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(ws, p)
		for _, m := range cudaIncludeRe.FindAllStringSubmatch(string(b), -1) {
			for _, h := range cuh {
				if path.Base(m[1]) == path.Base(h) {
					out[h] = append(out[h], filepath.ToSlash(rel))
				}
			}
		}
		return nil
	})
	return out
}

var cudaIncludeRe = regexp.MustCompile(`(?m)^[ \t]*#[ \t]*include[ \t]*["<]([^">]+)[">]`)

// shadowedKernels: kernels the unit's port map names as its counterparts that a test file of
// the unit also defines. The launch probe resolves a launch by name, so a test that defines
// a kernel of the same name and launches that copy satisfies gpu_kernel_not_launched without
// the ported kernel ever running. 11/13 unit ua1c077067b's tests/ua1c077067b/test_gpu.cu
// defined eleven of them (kv_append_kernel, topk_kernel, qsa_attend_kernel and the rest),
// each a line or two printing "launched", and unit u739c93b0c3's defined scale_kernel,
// silu_kernel and rope_neox_kernel.
func shadowedKernels(perFile map[string][]string, portKernels map[string]bool) []string {
	if len(portKernels) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for f, ks := range perFile {
		if !isTestPath(f) {
			continue
		}
		for _, k := range ks {
			if portKernels[k] && !seen[f+" "+k] {
				seen[f+" "+k] = true
				out = append(out, f+": "+k)
			}
		}
	}
	sort.Strings(out)
	return out
}

var (
	paramTokenRe = regexp.MustCompile(`[A-Za-z_]\w*|::|\*|&|\[[^\]]*\]`)
	// builtinTypeWords: the words a parameter's type may end with when it is written unnamed
	builtinTypeWords = map[string]bool{"int": true, "char": true, "short": true, "long": true, "float": true, "double": true,
		"unsigned": true, "signed": true, "bool": true, "void": true, "half": true, "__half": true, "__nv_bfloat16": true}
	paramQualifiers = map[string]bool{"__restrict__": true, "__restrict": true, "restrict": true}
)

// kernelParamTypes: the types of the parameters of the __global__ kernel name in CUDA source
// text, in order, each without its parameter's name, its default and __restrict__ — "const
// float*", "int" — and whether the kernel was found with its parameter list closed.
func kernelParamTypes(src, name string) ([]string, bool) {
	return kernelParams(src, name, false)
}

// kernelRequiredParamTypes: kernelParamTypes less the parameters given a default value — a
// launch with the arguments of a kernel of the other types launches it. 12/02 04:17:17
// src/ilu_gdn_prep.cu defined beta_sigmoid(float* b, int n, int _c = 0) and l2_norm(float* x,
// int cols, float eps, int _c = 0), pcd027bc02f's beta_sigmoid(float*, int) and l2_norm(float*,
// int, float) with one parameter more, and kernel_copied compared them not.
func kernelRequiredParamTypes(src, name string) ([]string, bool) {
	return kernelParams(src, name, true)
}

func kernelParams(src, name string, required bool) ([]string, bool) {
	src = blockCommentRe.ReplaceAllString(src, " ")
	src = lineCommentRe.ReplaceAllString(src, " ")
	src = launchBoundsRe.ReplaceAllString(src, " ")
	re := regexp.MustCompile(`\b__global__\b[^;{}()]*?\b` + regexp.QuoteMeta(name) + `\s*\(`)
	loc := re.FindStringIndex(src)
	if loc == nil {
		return nil, false
	}
	depth, start, end := 1, loc[1], -1
	for i := loc[1]; i < len(src) && end < 0; i++ {
		switch src[i] {
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				end = i
			}
		}
	}
	if end < 0 {
		return nil, false
	}
	var params []string
	depth, from := 0, start
	for i := start; i <= end; i++ {
		if i == end || (src[i] == ',' && depth == 0) {
			params = append(params, src[from:i])
			from = i + 1
			continue
		}
		switch src[i] {
		case '(', '<', '[':
			depth++
		case ')', '>', ']':
			depth--
		}
	}
	var out []string
	for _, p := range params {
		if i := strings.Index(p, "="); i >= 0 {
			if required {
				continue
			}
			p = p[:i]
		}
		var toks []string
		for _, t := range paramTokenRe.FindAllString(p, -1) {
			if !paramQualifiers[t] {
				toks = append(toks, t)
			}
		}
		if len(toks) == 0 {
			continue
		}
		if n := len(toks); n > 1 && isIdentWord(toks[n-1]) && !builtinTypeWords[toks[n-1]] && toks[n-2] != "::" {
			toks = toks[:n-1]
		}
		var b strings.Builder
		for i, t := range toks {
			if i > 0 && isIdentWord(t) && isIdentWord(toks[i-1]) {
				b.WriteByte(' ')
			}
			b.WriteString(t)
		}
		if s := b.String(); s != "void" || len(params) > 1 {
			out = append(out, s)
		}
	}
	return out, true
}

// kernelHeadRe: where a __global__ kernel's name and parameter list begin.
var kernelHeadRe = regexp.MustCompile(`\b__global__\b[^;{}()]*?\b([A-Za-z_]\w*)\s*\(`)

// kernelDefinitionKeys: each __global__ kernel the source defines (a body, not a declaration),
// as its name and parameter types — "l2_norm(float*, int, float, int)" — with how many times.
func kernelDefinitionKeys(src string) map[string]int {
	src = blockCommentRe.ReplaceAllString(src, " ")
	src = lineCommentRe.ReplaceAllString(src, " ")
	src = launchBoundsRe.ReplaceAllString(src, " ")
	out := map[string]int{}
	for _, m := range kernelHeadRe.FindAllStringSubmatchIndex(src, -1) {
		name := src[m[2]:m[3]]
		depth, end := 1, -1
		for i := m[1]; i < len(src) && end < 0; i++ {
			switch src[i] {
			case '(':
				depth++
			case ')':
				if depth--; depth == 0 {
					end = i
				}
			}
		}
		if end < 0 || !strings.HasPrefix(strings.TrimLeft(src[end+1:], " \t\r\n"), "{") {
			continue
		}
		if ps, ok := kernelParams(src[m[0]:], name, false); ok {
			out[name+"("+strings.Join(ps, ", ")+")"]++
		}
	}
	return out
}

// fileScopeVarRe: a variable defined with an initializer on one line — "static constexpr const
// char* _pkc_wl_gdn_a_log = "…";", attributes and qualifiers before its type.
var fileScopeVarRe = regexp.MustCompile(`^\s*(?:\[\[[^\]]*\]\]\s*)*(?:(?:static|inline|constexpr|const|extern|thread_local|volatile)\s+)*[A-Za-z_][\w:<>,]*(?:\s*[*&]+\s*|\s+)(?:const\s*\*?\s*)?([A-Za-z_]\w*)\s*(?:\[[^\]]*\])?\s*=[^=]`)

// fileScopeVarKeys: each variable the source defines with an initializer outside every function,
// class and block — at file or namespace scope — as its namespace path and name, with how many
// times; comments and strings aside.
func fileScopeVarKeys(src string) map[string]int {
	out := map[string]int{}
	for _, d := range fileScopeVarLines(src) {
		out[d.key]++
	}
	return out
}

// fileScopeVar: the line (from 0) a file-scope variable is defined on, and its namespace and name.
type fileScopeVar struct {
	line int
	key  string
}

// fileScopeVarLines: the file-scope variables of src, as fileScopeVarKeys reads them, each with
// its line.
func fileScopeVarLines(src string) []fileScopeVar {
	// comments out, the lines kept where they are
	src = blockCommentRe.ReplaceAllStringFunc(src, func(c string) string { return strings.Repeat("\n", strings.Count(c, "\n")) })
	src = lineCommentRe.ReplaceAllString(src, " ")
	var out []fileScopeVar
	var stack []string // "ns:<name>" for a namespace's brace, "" for any other
	for i, line := range strings.Split(src, "\n") {
		inBlock := false
		for _, k := range stack {
			if k == "" {
				inBlock = true
			}
		}
		if !inBlock {
			if m := fileScopeVarRe.FindStringSubmatch(line); m != nil && strings.HasSuffix(strings.TrimSpace(line), ";") {
				var ns []string
				for _, k := range stack {
					ns = append(ns, strings.TrimPrefix(k, "ns:"))
				}
				out = append(out, fileScopeVar{line: i, key: strings.Join(ns, "::") + "::" + m[1]})
			}
		}
		t := strings.TrimSpace(line)
		isNS := strings.HasPrefix(t, "namespace") || strings.HasPrefix(t, `extern "C"`)
		for _, c := range stripStrings(line) {
			switch c {
			case '{':
				if isNS {
					f := strings.Fields(strings.TrimSuffix(t, "{"))
					name := ""
					if len(f) > 1 {
						name = f[1]
					}
					stack = append(stack, "ns:"+name)
					isNS = false
				} else {
					stack = append(stack, "")
				}
			case '}':
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
			}
		}
	}
	return out
}

// stripStrings: line with its string and character literals blanked, so their braces do not count.
func stripStrings(line string) string {
	b := []byte(line)
	var q byte
	for i := 0; i < len(b); i++ {
		switch {
		case q == 0 && (b[i] == '"' || b[i] == '\''):
			q = b[i]
		case q != 0 && b[i] == '\\':
			b[i] = ' '
			if i+1 < len(b) {
				i++
				b[i] = ' '
			}
		case q != 0 && b[i] == q:
			q = 0
		case q != 0:
			b[i] = ' '
		}
	}
	return string(b)
}

func isIdentWord(t string) bool {
	return t != "" && (t[0] == '_' || (t[0] >= 'A' && t[0] <= 'Z') || (t[0] >= 'a' && t[0] <= 'z'))
}
