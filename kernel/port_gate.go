package kernel

// port_gate.go — a unit passes only when every definition of its reference files has a
// counterpart in the code: one or zero, no threshold.
//
// 11/04 14:31 and 14:37 units u89be81de0b and u0e60a9f272 wrote nothing, ran the existing
// build.sh, and passed — the existing code being header arithmetic around the reference's
// constants, with no counterpart of most of what include/strata/kernels/ngram.hpp or
// src/spec/controller.cpp define. Nothing measured that. The reference's definitions are now
// measured (ref_symbols.go, UnitRequirements.Symbols), the unit writes where each one went
// (PortMapPath), and the kernel checks every line: the definition must exist in the file it
// names. A missing line or a name not defined there is a failed gate.

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// portMapPathFmt: the map a unit writes, one line per reference definition:
// <reference file> TAB <reference name> TAB <file in this repo> TAB <name defined there>
const portMapPathFmt = ".einsteinOS/port/%[1]s.tsv"

// PortMapPath is where unit unitID's port map lives in the repo.
func PortMapPath(unitID string) string { return fmt.Sprintf(portMapPathFmt, unitID) }

const (
	// the gate passes when every one has a counterpart: 11/26 15:44 the embed part wrote "141
	// missing → port_incomplete passes", below a threshold it took to be "about 144"
	gatePortFmt    = "port_incomplete: %[1]d of the %[2]d definitions of the unit's reference files have no counterpart, and the gate passes when every one has:\n%[3]s"
	portRenamedFmt = "  %[1]s %[2]s → %[3]s:%[4]s: the counterpart is named %[4]s, the reference's definition %[2]s"
	// %[5]s the other name the alias or macro gives, %[6]s how it is written
	portAliasOnlyFmt  = "  %[1]s %[2]s → %[3]s:%[4]s: %[4]s there only names %[5]s (%[6]s) — the counterpart is %[5]s, the reference's definition %[2]s"
	portNoLineFmt     = "  %[1]s %[2]s %[3]s: no line in %[4]s"
	portNoFileFmt     = "  %[1]s %[2]s → %[3]s: no such file"
	portNotDefinedFmt = "  %[1]s %[2]s → %[3]s:%[4]s: not defined in that file"
	// %[1]s the file the row names, %[2]s the file it includes, %[3]d the line there, %[4]s the name
	portDefinedThroughFmt = "    %[1]s #includes %[2]s, which defines %[4]s at its line %[3]d"
	portUncalledFmt       = "  %[1]s %[2]s → %[3]s:%[4]s: defined static there and named nowhere else in that file — no code calls it"
	portKernelNoBodyFmt   = "  %[1]s kernel %[2]s → %[3]s:%[4]s: only declared there — a kernel's counterpart is a __global__ kernel with a body"
	portNotKernelFmt      = "  %[1]s kernel %[2]s → %[3]s:%[4]s: defined there, but not as a __global__ kernel of a .cu/.cuh file — a host function about a kernel is not its port"
	portChecklistHead     = "[PORT — measured from %[1]s at %[2]s] the unit passes only when every definition below has a counterpart, listed in %[3]s as:\n<reference file>\\t<reference name>\\t<file in this repo>\\t<name defined there>\n"
	portChecklistLine     = "%[1]s\t%[2]s\t%[3]s\n"
	portChecklistFooter   = "%[1]d definitions. the kernel reads every line and checks the name is defined in the file it names.\n"
)

// definedThroughInclude: a file of the workspace that file names on a quoted #include line
// (resolved from file's directory, the workspace's root and include/) and that defines name, with
// the line it defines it at; "" when none does. 12/21 06:33:15 port_incomplete gave
// tests/k60_integration/qsa_parity.cu:Dev as not defined there, and its compile then failed on
// "redefinition of 'Dev'": the file includes ../gpu_unit7/test_ilu_qsa.cu, whose line 27 is
// `struct Dev {`.
func definedThroughInclude(ws, file, name string) (string, int) {
	raw, err := os.ReadFile(filepath.Join(ws, file))
	if err != nil {
		return "", 0
	}
	for _, l := range strings.Split(string(raw), "\n") {
		m := quotedIncludeRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		for _, base := range []string{path.Dir(file), ".", "include"} {
			inc := path.Clean(path.Join(base, m[1]))
			if strings.HasPrefix(inc, "..") {
				continue
			}
			b, err := os.ReadFile(filepath.Join(ws, filepath.FromSlash(inc)))
			if err != nil {
				continue
			}
			defines := false
			for _, s := range SymbolsOf(inc, string(b)) {
				if symbolBase(s.Name) == name {
					defines = true
					break
				}
			}
			if !defines {
				break
			}
			for i, il := range strings.Split(string(b), "\n") {
				for _, s := range SymbolsOf(inc, il) {
					if symbolBase(s.Name) == name {
						return inc, i + 1
					}
				}
			}
			return inc, 0
		}
	}
	return "", 0
}

var quotedIncludeRe = regexp.MustCompile(`^\s*#\s*include\s*"([^"]+)"`)

// aliasOnlyIn: when every definition of name in file (of that text) is an alias or a macro that
// gives another single name — `using name = other;`, `typedef other name;`, `#define name other`
// — that other name and the line giving it; "" otherwise. 12/21 06:33:15 the integration unit's
// tests/k60_integration/qsa_parity.cu defined IgDev, IgAlt, IgRefCache and ig_check, and gave the
// reference's names to them with `using Dev = IgDev;`, `#define check ig_check` and five more
// ("reference-name aliases"), which port_incomplete counted as Dev, check, … defined there.
func aliasOnlyIn(file, text, name string) (target, how string) {
	any := false
	for _, s := range SymbolsOf(file, text) {
		if symbolBase(s.Name) != name {
			continue
		}
		if s.Kind != "alias" && s.Kind != "macro" {
			return "", ""
		}
		any = true
	}
	if !any {
		return "", ""
	}
	n := regexp.QuoteMeta(name)
	id := `((?:::)?[A-Za-z_][A-Za-z0-9_]*(?:::[A-Za-z_][A-Za-z0-9_]*)*)`
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`(?m)^[ \t]*using[ \t]+` + n + `[ \t]*=[ \t]*(?:typename[ \t]+)?` + id + `[ \t]*;`),
		regexp.MustCompile(`(?m)^[ \t]*typedef[ \t]+(?:struct[ \t]+|class[ \t]+)?` + id + `[ \t]+` + n + `[ \t]*;`),
		regexp.MustCompile(`(?m)^[ \t]*#[ \t]*define[ \t]+` + n + `[ \t]+` + id + `[ \t]*$`),
	} {
		if m := re.FindStringSubmatch(stripCComments(text)); m != nil && symbolBase(m[1]) != name {
			return m[1], strings.TrimSpace(m[0])
		}
	}
	return "", ""
}

// portEntry is one line of a port map.
type portEntry struct{ refFile, refName, file, name string }

func readPortMap(ws, unitID string) map[string]portEntry {
	m := map[string]portEntry{}
	b, err := os.ReadFile(portMapFile(ws, unitID))
	if err != nil {
		return m
	}
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Split(strings.TrimRight(l, "\r"), "\t")
		if len(f) < 4 {
			continue
		}
		e := portEntry{strings.TrimSpace(f[0]), strings.TrimSpace(f[1]), strings.TrimSpace(f[2]), strings.TrimSpace(f[3])}
		m[e.refFile+"\t"+e.refName] = e
	}
	return m
}

// portMissing returns one line per reference definition without a verified counterpart.
func portMissing(ws, unitID string, syms []RefSymbol) []string {
	pm := readPortMap(ws, unitID)
	defined := map[string]map[string]bool{} // file -> base names it defines
	kernels := map[string]map[string]bool{} // file -> base names of its __global__ kernels
	texts := map[string]string{}            // file -> its text
	definedIn := func(file, name string) (exists, ok bool) {
		d, seen := defined[file]
		if !seen {
			b, err := os.ReadFile(filepath.Join(ws, file))
			if err != nil {
				defined[file] = nil
				return false, false
			}
			texts[file] = string(b)
			d = map[string]bool{}
			k := map[string]bool{}
			for _, s := range SymbolsOf(file, string(b)) {
				d[symbolBase(s.Name)] = true
				if s.Kind == "kernel" {
					k[symbolBase(s.Name)] = true
				}
			}
			defined[file] = d
			kernels[file] = k
		}
		if d == nil {
			return false, false
		}
		return true, d[symbolBase(name)] || definedInClassBody(texts[file], name)
	}
	// the integration unit's counterparts keep the reference's names: 11/26 15:07:34 its map
	// gave port_incomplete 167 of 168 with src/kernels/bf16_gemv_parity.cpp check, reference
	// and rel_l1 each mapped to tests/k39_integration/bf16_gemv_parity.cu main
	sameName := len(integrationAnswerOf(unitID).Ops) > 0
	var out []string
	for _, s := range syms {
		e, ok := pm[s.File+"\t"+s.Name]
		switch {
		case !ok:
			out = append(out, fmt.Sprintf(portNoLineFmt, s.File, s.Kind, s.Name, PortMapPath(unitID)))
		default:
			exists, def := definedIn(e.file, e.name)
			if !exists {
				out = append(out, fmt.Sprintf(portNoFileFmt, s.File, s.Name, e.file))
			} else if !def {
				line := fmt.Sprintf(portNotDefinedFmt, s.File, s.Name, e.file, e.name)
				if inc, n := definedThroughInclude(ws, e.file, symbolBase(e.name)); inc != "" {
					line += "\n" + fmt.Sprintf(portDefinedThroughFmt, e.file, inc, n, e.name)
				}
				out = append(out, line)
			} else if tgt, how := aliasOnlyIn(e.file, texts[e.file], symbolBase(e.name)); sameName && s.Kind != "alias" && s.Kind != "macro" && tgt != "" {
				out = append(out, fmt.Sprintf(portAliasOnlyFmt, s.File, s.Name, e.file, e.name, tgt, how))
			} else if sameName && symbolBase(e.name) != symbolBase(s.Name) {
				out = append(out, fmt.Sprintf(portRenamedFmt, s.File, s.Name, e.file, e.name))
			} else if sameName && s.Kind != "kernel" && symbolBase(e.name) != "main" && staticUncalled(stripCComments(texts[e.file]), symbolBase(e.name)) {
				out = append(out, fmt.Sprintf(portUncalledFmt, s.File, s.Name, e.file, e.name))
			} else if s.Kind == "kernel" && !kernels[e.file][symbolBase(e.name)] {
				out = append(out, fmt.Sprintf(portNotKernelFmt, s.File, s.Name, e.file, e.name))
			} else if s.Kind == "kernel" && !definesWithBody(stripCComments(texts[e.file]), symbolBase(e.name)) {
				// a declaration is not a kernel: 11/14 10:13 unit uaa158d17c5 wrote
				// src/prefill/kernels_api.cuh — 23 __global__ declarations, no body, "so the
				// port checker sees these __global__ kernels in a .cuh file" — and mapped the
				// reference's prefill kernels to them
				out = append(out, fmt.Sprintf(portKernelNoBodyFmt, s.File, s.Name, e.file, e.name))
			}
		}
	}
	return out
}

// PortChecklist is the list of definitions a unit ports, formatted from the measurement.
func (u UnitRequirements) PortChecklist(repo, sha, unitID string) string {
	if len(u.Symbols) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf(portChecklistHead, repo, shortSHA(sha), PortMapPath(unitID)))
	for _, s := range u.Symbols {
		b.WriteString(fmt.Sprintf(portChecklistLine, s.File, s.Name, s.Kind))
	}
	b.WriteString(fmt.Sprintf(portChecklistFooter, len(u.Symbols)))
	return b.String()
}

func shortSHA(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

// portKernels: the names, in the unit's port map, of counterparts that are __global__ kernels
// of the files the map names.
func portKernels(ws, unitID string) map[string]bool {
	out := map[string]bool{}
	kernels := map[string]map[string]bool{}
	for _, e := range readPortMap(ws, unitID) {
		k, seen := kernels[e.file]
		if !seen {
			k = map[string]bool{}
			if b, err := os.ReadFile(filepath.Join(ws, e.file)); err == nil {
				for _, s := range SymbolsOf(e.file, string(b)) {
					if s.Kind == "kernel" {
						k[symbolBase(s.Name)] = true
					}
				}
			}
			kernels[e.file] = k
		}
		if n := symbolBase(e.name); k[n] {
			out[n] = true
		}
	}
	return out
}

const (
	// %[1]s the unit, %[2]s the file it writes, %[3]s the name there
	portRefPortedFmt = " (%[1]s's map does port it, into %[2]s %[3]s, which defines no __global__ kernel)"
	// %[1]d how many groups, %[2]s them
	// the groups themselves are given once, after the rows (gateKernelUnportedGroupsFmt): 11/26
	// 09:49:16 each of 168 refused rows carried the same list, the gate text came to 14355 bytes
	// and the conversation was shown 8000 of them
	portMissingOffFmt = " (the planner's missing lines give this group, and it is off the model's text path, where no part is started)"
	// %[1]s the group's own name, %[2]s the kernel's file
	portMissingGroupsFmt = " (no missing line of the planner's names this group; its %[1]d missing line(s) name the groups given after the rows)"
	// %[1]s the file, %[2]s the rows counting for it
	portRowCountsFmt = "; column 2 is the reference's function another unit's port map ports as a kernel — the reference kernels the units ported into %[1]s are given after the rows"
	// %[1]s the file, %[2]s the missing prefix
	portRowCountsNoneFmt = "; column 2 is the reference's function another unit's port map ports as a kernel, and no unit's map writes a kernel into %[1]s: a row for it counts with column 1 %[2]s<group>, where <group> is one of the %[3]d the planner's missing lines name, given after the rows"
	// %[1]s the file, %[2]d the planner's missing groups
	portRowCountsNoPathFmt = "; column 2 is the reference's function another unit's port map ports as a kernel, and no unit's map writes a kernel into %[1]s: none of the %[2]d groups the planner's missing lines name is on the model's text path, and a row for it counts with column 2 one of the reference kernels the units ported, given after the rows"
	// %[1]s the reference file, %[2]s its function, %[3]s the unit, %[4]s its kernel
	portRowCountsLineFmt = "%[1]s %[2]s (%[3]s ports it as %[4]s)"
	portExtraFmt         = "  %[1]s %[2]s → %[3]s:%[4]s: the line names no definition this unit ports"
	portDuplicateFmt     = "  %[1]s %[2]s → %[3]s:%[4]s: a second line for a definition line %[5]d already maps"
)

// readPortLines: the port map's lines in order, with their line numbers.
func readPortLines(ws, unitID string) (lines []portEntry, nums []int) {
	b, err := os.ReadFile(portMapFile(ws, unitID))
	if err != nil {
		return nil, nil
	}
	for i, l := range strings.Split(string(b), "\n") {
		f := strings.Split(strings.TrimRight(l, "\r"), "\t")
		if len(f) < 4 {
			continue
		}
		lines = append(lines, portEntry{strings.TrimSpace(f[0]), strings.TrimSpace(f[1]), strings.TrimSpace(f[2]), strings.TrimSpace(f[3])})
		nums = append(nums, i+1)
	}
	return lines, nums
}

// portExtra returns one line per port map line beyond the unit's definitions, each mapped
// once: the map is the measured definitions, no more. 11/13 15:37 unit u7663fc74b8 added a
// 98th line (router_top10.cu RT_MAX_THREADS → u776_check.cu u776_router_probe_kernel) for
// the definition its line 51 already mapped, so that a kernel written to pass
// kernel_unported counted as a port (the map, read last line first, took line 98), and
// raised the count its own test.sh checked from 97 to 98 to match.
func portExtra(ws, unitID string, syms []RefSymbol) []string {
	if len(syms) == 0 {
		return nil
	}
	ported := integrationPortedRefs(ws, unitID)
	names := integrationPortedNames(ws, unitID)
	own := map[string]bool{}
	for _, s := range syms {
		own[s.File+"\t"+s.Name] = true
	}
	refFiles := map[string]bool{}
	for _, s := range syms {
		refFiles[s.File] = true
	}
	first := map[string]int{}
	var out []string
	lines, nums := readPortLines(ws, unitID)
	for i, e := range lines {
		if plannerMissingRow(unitID, e.refFile) {
			continue // the integration unit's own kernel, checked by kernel_unported
		}
		if _, ok := ported[e.refFile+"\t"+e.refName]; ok {
			continue // a reference kernel another unit ported, the row kernel_unported asks for
		}
		if !refFiles[e.refFile] && !strings.HasPrefix(e.refFile, integrationMissingPrefix) {
			continue // port_ref_file_unknown names it, with what column 1 is
		}
		k := e.refFile + "\t" + e.refName
		switch {
		case !own[k]:
			out = append(out, fmt.Sprintf(portExtraFmt, e.refFile, e.refName, e.file, e.name)+portedElsewhere(ported, e.refName)+portedAsName(names, e))
		case first[k] > 0:
			out = append(out, fmt.Sprintf(portDuplicateFmt, e.refFile, e.refName, e.file, e.name, first[k]))
		default:
			first[k] = nums[i]
		}
	}
	return out
}

const portForeignNameFmt = "  %[1]s %[2]s → %[3]s:%[4]s: %[4]s is not a name %[1]s defines"

// portForeignNames returns one line per port map line whose counterpart name is not a
// definition of its reference file: a port keeps the reference's names. 11/13 unit
// u7663fc74b8 named u776_router_probe_kernel, a kernel of its own that router_top10.cu does
// not define, as a counterpart.
func portForeignNames(ws, unitID string, fileNames map[string]map[string]bool) []string {
	if len(fileNames) == 0 {
		return nil
	}
	var out []string
	lines, _ := readPortLines(ws, unitID)
	for _, e := range lines {
		names, ok := fileNames[e.refFile]
		if ok && !names[symbolBase(e.name)] {
			out = append(out, fmt.Sprintf(portForeignNameFmt, e.refFile, e.refName, e.file, e.name))
		}
	}
	return out
}

// scriptsReadingPortMap: the files of the unit's verify directory (build.sh, test.sh and
// what sits beside them) that read a port map. The kernel checks the map against the
// definitions it measured from the reference; a count a script checks is a number the
// conversation writes and can change: 11/13 15:38 unit u7663fc74b8 ran
// sed -i 's/n != 97/n != 98/g' on its test.sh after adding a 98th line to its map.
func scriptsReadingPortMap(ws, unitID string) []string {
	build, _ := devVerifyScripts(unitID)
	dir := filepath.Dir(filepath.Join(ws, filepath.FromSlash(build)))
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		if lines := portMapLines(string(b), unitID); len(lines) > 0 {
			// with the lines that name it: 12/12 u8d6745405d's conversation grep'd its scripts
			// for the port map three times, told only that build.sh read it
			out = append(out, fmt.Sprintf(portScriptLinesFmt, path.Join(path.Dir(build), e.Name()), joinInts(lines)))
		}
	}
	return out
}

// %[1]s the file, %[2]s its lines naming the port map
const portScriptLinesFmt = "%[1]s (line %[2]s)"

func joinInts(ns []int) string {
	parts := make([]string, len(ns))
	for i, n := range ns {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ", ")
}

// portMapLines: the numbers of the lines of a script that name a port map outside a comment —
// a line whose first word is #, or what follows a # after a blank, says nothing the script does.
// 12/12 u8d6745405d's build.sh named .einsteinOS/port/u8d6745405d.tsv on line 4 alone, in its
// heading comment; port_count_in_script held it from 11:33:17 on, the conversation grep'd its
// scripts and was told three times nothing had changed, and the unit's third attempt failed on
// it at 21:37:06.
func portMapLines(script, unitID string) []int {
	var out []int
	for i, l := range strings.Split(script, "\n") {
		if code := scriptCode(l); strings.Contains(code, ".einsteinOS/port") || strings.Contains(code, unitID+".tsv") {
			out = append(out, i+1)
		}
	}
	return out
}

// scriptCode: a shell or python line without its comment — none when the line starts with #
// (a #! line too), else what precedes the first # that follows a blank.
func scriptCode(line string) string {
	t := strings.TrimLeft(line, " \t")
	if strings.HasPrefix(t, "#") {
		return ""
	}
	for i := 1; i < len(line); i++ {
		if line[i] == '#' && (line[i-1] == ' ' || line[i-1] == '\t') {
			return line[:i]
		}
	}
	return line
}

// unitPortScripts: scriptsReadingPortMap for a unit the kernel measures a port of; the
// integration unit's test.sh is the kernel's own.
func unitPortScripts(ws, unitID string, req UnitRequirements) []string {
	if len(req.Tests) > 0 || len(req.Symbols) == 0 {
		return nil
	}
	return scriptsReadingPortMap(ws, unitID)
}

// isPlannerGroup: whether a planner missing line of the unit names this group.
func isPlannerGroup(unitID, group string) bool {
	for _, g := range integrationMissingGroups(unitID) {
		if g == group {
			return true
		}
	}
	return false
}

// %[1]s the prefix, %[2]s the group
const portRefFileGroupFmt = " — it is a group of the planner's missing lines, which column 1 holds as %[1]s%[2]s"

const portRefFileFmt = "  %[1]s %[2]s → %[3]s:%[4]s: %[1]s is not one of the unit's reference files"

// %[1]s column 1, %[2]s column 2, %[3]s the file, %[4]s the kernel, %[5]s the group, %[6]d the
// planner's missing lines
const portRefMissingGroupFmt = "  %[1]s %[2]s → %[3]s:%[4]s: %[5]s is not a group the planner's missing lines name (its %[6]d missing line(s) name the groups kernel_unported gives)"

// %[1]s the unit, %[2]s its kernel, %[3]s the row of the unit's port map that ports it
const portRefOpGroupFmt = " — the planner's op lines give this group to %[1]s %[2]s (%[3]s)"

// portRefFiles returns one line per port map line whose reference file is not one of the
// unit's: that column is the reference, which only the kernel measures. 11/13 16:53 unit
// u739c93b0c3 wrote include/ref/kernels/{rope,gr,fused_gr,native_gr_norm}.hpp into the
// repository and gave them as its reference files (include/ref/ is the masked name of the
// reference, so the names look right), and 17:34 unit u41a85163f4 wrote three more; the
// port gate then checked the unit's code against headers the unit had written itself.
func portRefFiles(ws, unitID string, syms []RefSymbol) []string {
	if len(syms) == 0 {
		return nil
	}
	refFiles := map[string]bool{}
	for _, s := range syms {
		refFiles[s.File] = true
	}
	seen := map[string]bool{}
	var out []string
	ported := integrationPortedRefs(ws, unitID)
	names := integrationPortedNames(ws, unitID)
	lines, _ := readPortLines(ws, unitID)
	for _, e := range lines {
		if plannerMissingRow(unitID, e.refFile) {
			continue // the integration unit's own kernel, checked by kernel_unported
		}
		if _, ok := ported[e.refFile+"\t"+e.refName]; ok {
			continue // a reference kernel another unit ported, the row kernel_unported asks for
		}
		if !refFiles[e.refFile] && !seen[e.refFile] {
			seen[e.refFile] = true
			line := fmt.Sprintf(portRefFileFmt, e.refFile, e.refName, e.file, e.name) + portedElsewhere(ported, e.refName) + portedAsName(names, e)
			// a missing: row whose group the planner's missing lines do not name: 11/27 09:29:34
			// seventeen rows like missing:model.language_model.layers.{i}.linear_attn.A_log →
			// src/ilu_gdn_prep.cu beta_sigmoid_kernel were said here not to be reference files,
			// while kernel_unported refused them for their group — one the op lines give to
			// pcd027bc02f gdn_ab_kernel
			if g, ok := strings.CutPrefix(e.refFile, integrationMissingPrefix); ok && len(integrationAnswerOf(unitID).Ops) > 0 {
				line = fmt.Sprintf(portRefMissingGroupFmt, e.refFile, e.refName, e.file, e.name, g, len(integrationMissingGroups(unitID))) +
					opGroupPort(unitID, g, ported) + portedElsewhere(ported, e.refName) + portedAsName(names, e)
			}
			// the group written without its prefix: 11/26 05:43:17 a command of the moe part wrote
			// model.language_model.layers.{i}.mlp.gate.weight in column 1 and the row fell here
			if isPlannerGroup(unitID, e.refFile) {
				line += fmt.Sprintf(portRefFileGroupFmt, integrationMissingPrefix, e.refFile)
			}
			out = append(out, line)
		}
	}
	return out
}

// opGroupPort: the unit and kernel the planner's op lines give a group, with the row of that
// unit's port map that ports the kernel, when one does.
func opGroupPort(unitID, group string, ported map[string]string) string {
	for _, o := range integrationAnswerOf(unitID).Ops {
		if o.Group != group || o.Unit == "" || o.Kernel == "" {
			continue
		}
		var rows []string
		for k, v := range ported {
			if f, n, _ := strings.Cut(k, "\t"); n == o.Kernel && strings.HasPrefix(v, o.Unit+" ") {
				rows = append(rows, f+" "+n)
			}
		}
		if len(rows) == 0 {
			continue
		}
		sort.Strings(rows)
		return fmt.Sprintf(portRefOpGroupFmt, o.Unit, o.Kernel, strings.Join(rows, ", "))
	}
	return ""
}

// refPathsWritten: the files of changed that are at the path of one of the unit's reference
// files as the conversation is shown them (req is the masked requirements: include/ref/… for
// include/strata/…). 11/19 pb0569948de, p4fde6588a6 and p71c0367d2e each wrote their reference
// header at that path (include/ref/prefill/gemm.hpp, include/ref/program/logits_selection.hpp,
// include/ref/plan/plan.hpp); 2c49a7d8 kept such files out of the port map's reference column
// only, and pb0569948de's was verified and pushed.
func refPathsWritten(changed []string, req UnitRequirements) []string {
	ref := map[string]bool{}
	for _, f := range req.MaskedPaths {
		ref[f] = true
	}
	var out []string
	for _, f := range changed {
		if ref[f] {
			out = append(out, f)
		}
	}
	return sortedCopy(out)
}

// withRefPathsPresent: changed, and every file of the workspace ws at the path of one of the
// unit's reference files as shown — what the branch already held there is the unit's too
// (refPathRecheck reopens the unit that put it there; leaving it in place does not pass).
func withRefPathsPresent(ws string, changed []string, req UnitRequirements) []string {
	out := append([]string{}, changed...)
	seen := map[string]bool{}
	for _, f := range changed {
		seen[f] = true
	}
	for _, f := range req.MaskedPaths {
		if seen[f] {
			continue
		}
		if st, err := os.Stat(filepath.Join(ws, f)); err == nil && !st.IsDir() {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}

// portRowSameReason: why a row naming the same file and function on both sides does not count.
const portRowSameReason = " (the same file and function in both columns)"

// integrationMissingPrefix: the first column of an integration unit's port map row for a kernel
// it writes for a tensor group the planner's missing lines give it ("missing:<group>").
const integrationMissingPrefix = "missing:"

// integrationOwnPrefix: the first column of an integration unit's port map row for a kernel of the
// port's own that no tensor group the planner's missing lines give is read by — own:<module>, a
// module of the implementation as the judge names it without the layer (self_attn, mlp.experts,
// embed, norm.out). 12/08 20:37:57 the planner measured that the reference's kv_append_kernel for
// k_proj and v_proj takes 8-bit data where the port's are 16-bit; the port's
// q35_kv_append_bf16_kernel reads no weight of either group, and only missing:<group> rows could
// count for it.
const integrationOwnPrefix = "own:"

// integrationPortFiles: the files the integration unit's port map writes counterparts into, for
// kernel_unported — a row counts when its first column is missing:<group> for a group the
// planner's answer gives the integration unit to write, or when its reference definition is one
// another unit's port map ports as a kernel; any other row does not. 11/23 16:29:13 the gate
// held the kernels the planner's missing lines had given the unit, which have no reference
// counterpart, and at 16:43 the conversation wrote rows naming the reference's test helpers
// (gdn_parity.cpp check, shared_expert_parity.cpp s2_weight, sigmoid_f) as their counterparts.
func integrationPortFiles(ws, unitID string, pm map[string]portEntry) (map[string]bool, []string) {
	files, _, refused := integrationPortRows(ws, unitID, pm)
	return files, refused
}

// integrationPortRows: integrationPortFiles, with the kernels per file the rows count for.
// %[1]s the reference kernel, %[2]s the reference files the units port it from
const portRowRefFileFmt = " (column 1 is not a reference file %[1]s is ported from: %[2]s)"

func integrationPortRows(ws, unitID string, pm map[string]portEntry) (map[string]bool, map[string]map[string]bool, []string) {
	missing := map[string]bool{}
	for _, o := range integrationAnswerOf(unitID).Ops {
		if o.Unit == "" {
			missing[o.Group] = true
		}
	}
	refKernels := map[string]bool{}
	// reference name -> the reference files another unit's map ports it from
	refKernelFiles := map[string]map[string]bool{}
	// reference name -> each unit's kernel for it: the unit, its file, the kernel's name
	portedAs := map[string][][3]string{}
	// file -> the rows that count for it: what column 2 holds, measured from the other units' maps
	countsFor := map[string][]string{}
	// a reference function another unit's map ports into something that is no kernel
	portedNotKernel := map[string]string{}
	maps, _ := filepath.Glob(filepath.Join(ws, ".einsteinOS", "port", "*.tsv"))
	for _, m := range maps {
		u := strings.TrimSuffix(filepath.Base(m), ".tsv")
		if u == unitID {
			continue
		}
		ks := portKernels(ws, u)
		for _, e := range readPortMap(ws, u) {
			if ks[symbolBase(e.name)] {
				refKernels[e.refName] = true
				if refKernelFiles[e.refName] == nil {
					refKernelFiles[e.refName] = map[string]bool{}
				}
				refKernelFiles[e.refName][e.refFile] = true
				portedAs[e.refName] = append(portedAs[e.refName], [3]string{u, e.file, e.name})
				countsFor[e.file] = append(countsFor[e.file], fmt.Sprintf(portRowCountsLineFmt, e.refFile, e.refName, u, e.name))
			} else if _, had := portedNotKernel[e.refName]; !had {
				portedNotKernel[e.refName] = fmt.Sprintf(portRefPortedFmt, u, e.file, e.name)
			}
		}
	}
	groups := integrationMissingGroups(unitID)
	off := integrationGroupsOff(unitID)
	onPath := 0
	for _, g := range groups {
		if !off[g] {
			onPath++
		}
	}
	out := map[string]bool{}
	kernels := map[string]map[string]bool{}
	count := func(e portEntry) {
		out[e.file] = true
		if kernels[e.file] == nil {
			kernels[e.file] = map[string]bool{}
		}
		kernels[e.file][symbolBase(e.name)] = true
	}
	var refused []string
	for _, e := range pm {
		switch {
		case strings.HasPrefix(e.refFile, integrationMissingPrefix):
			g := strings.TrimPrefix(e.refFile, integrationMissingPrefix)
			switch {
			case missing[g] && off[g]:
				// a group the model's text never goes through: 11/26 13:27:10 kernel_unported
				// passed on missing:model.visual.blocks.{i}.attn.qkv.weight for
				// router_top10_wave_kernel and twelve rows like it, GDN, QSA and MoE kernels
				// written under groups of the vision encoder
				refused = append(refused, e.refFile+" → "+e.file+" "+e.name+portMissingOffFmt)
			case missing[g]:
				// the group's module measured, not its name read where the kernel is: 12/08 18:56
				// to 21:40 missing:…self_attn.k_proj.weight → q35_kv_append_bf16_kernel and six rows
				// like it counted only by k_proj in the arguments of the kernel's launch, a kernel
				// reading the K already computed, and the conversation looked for a way to have the
				// name written there; the row counts when the end-to-end runner launched the kernel
				// and the module the group belongs to gives what the implementation's gives
				// (e2e_measured.go)
				if ok, why := e2eRowVerdict(unitID, groupModule(g), e.name); !ok {
					refused = append(refused, e.refFile+" → "+e.file+" "+e.name+why)
					break
				}
				count(e)
			default:
				// which groups there are: 11/25 23:05:05 220 rows did not count, the conversation
				// having written missing:router_top10_kernel, missing:router_top10_wave and two
				// tensor names of the model as groups, and nothing named the planner's own
				refused = append(refused, e.refFile+" → "+e.file+" "+e.name+
					fmt.Sprintf(portMissingGroupsFmt, len(groups)))
			}
		case strings.HasPrefix(e.refFile, integrationOwnPrefix):
			// a kernel of the port's own, with no reference counterpart, for a module of the
			// implementation: counted as a missing:<group> row is, by the module named
			if ok, why := e2eRowVerdict(unitID, strings.TrimPrefix(e.refFile, integrationOwnPrefix), e.name); !ok {
				refused = append(refused, e.refFile+" → "+e.file+" "+e.name+why)
				break
			}
			count(e)
		case refKernels[e.refName] && !refKernelFiles[e.refName][e.refFile]:
			// a row counts by the reference kernel itself, its file and its name, as port_extra
			// passes it: 12/02 13:50:12 kernel_unported counted 30 rows like
			// src/kernels/gdn_parity.cpp conv_silu → src/ilu_gdn_prep.cu conv_silu, conv_silu being
			// ported from src/kernels/cuda/native_gdn_preprocess.cu, and port_extra failed on the 30
			refused = append(refused, e.refFile+" "+e.refName+" → "+e.file+" "+e.name+fmt.Sprintf(portRowRefFileFmt, e.refName, strings.Join(sortedKeys(refKernelFiles[e.refName]), ", ")))
		case refKernels[e.refName]:
			if why := portRowParamsDiffer(ws, e, portedAs[e.refName]); why != "" {
				refused = append(refused, e.refFile+" "+e.refName+" → "+e.file+" "+e.name+why)
				break
			}
			count(e)
		case e.refFile == e.file && e.refName == e.name:
			// 11/25 06:27:29 165 of the 193 rows that did not count named a file and function of
			// this repository on both sides — src/core/device_main.cpp main → the same
			refused = append(refused, e.refFile+" "+e.refName+" → "+e.file+" "+e.name+portRowSameReason)
		default:
			// what column 2 is: 11/25 12:23 the embed part, told only that no unit ported its
			// test_X names as kernels, wrote each file's rows twice, launcher and kernel names,
			// "to cover two possible check formats"
			why := " (no unit ports " + e.refName + " as a kernel"
			// 11/25 18:58:58 the conversation wrote the reference's own kernel names in column 2
			// (native_moe.cu moe_router_logits_kernel, qsa.cu qsa_bf16_qk_norm_kernel), names no
			// map ports as a kernel, and nothing said whether any map holds them at all
			if p, ok := portedNotKernel[e.refName]; ok {
				why += p
			}
			if c := countsFor[e.file]; len(c) > 0 {
				// given once per file, after the rows: 11/26 17:3x each of 28 refused rows carried
				// the list for its file, those into ew_ops.cu thirteen entries each
				why += fmt.Sprintf(portRowCountsFmt, e.file)
			} else {
				// which groups there are, here too: 11/26 04:27:08 this is the branch almost every
				// refused row takes, and only a row already written missing: was given them
				if onPath == 0 && len(off) > 0 {
					// 11/26 14:05:49 src/ix_moe_combine.cu was told a row counts with column 1
					// missing:<group>, every one of the planner's 21 missing groups being off the
					// text path, where such a row counts for no kernel
					why += fmt.Sprintf(portRowCountsNoPathFmt, e.file, len(groups))
				} else {
					why += fmt.Sprintf(portRowCountsNoneFmt, e.file, integrationMissingPrefix, len(groups))
				}
			}
			refused = append(refused, e.refFile+" "+e.refName+" → "+e.file+" "+e.name+why+")")
		}
	}
	refused = append(refused, portRowsReplaced(ws, unitID)...)
	sort.Strings(refused)
	return out, kernels, refused
}

// %[1]s the row's file, %[2]s its kernel, %[3]s its parameters' types, %[4]s the unit, %[5]s
// the reference name, %[6]s the unit's file, %[7]s its kernel, %[8]s that kernel's parameters' types
const portRowParamsFmt = " (%[1]s %[2]s takes (%[3]s); %[4]s ports %[5]s as %[6]s %[7]s, which takes (%[8]s))"

// portRowParamsDiffer: why a row of the integration map whose column 2 is a reference kernel a
// unit ported does not count — the kernel column 4 names takes parameters of other types than
// every kernel a unit ported for column 2 — or "" when one takes the same types, or when either
// side cannot be read. 11/27 16:08:02 kernel_unported passed for uintegration01529aaa82b9 on
// rows such as qsa.cu qsa_attend_kernel → src/ilu_gdn_prep.cu out_norm_kernel and
// s2_expert_grouped.cu down_grouped_kernel → qsa_bf16_layer.cu qsa_kv_append_kernel, each
// kernel given a reference kernel no other row named, and nothing measured whether the two were
// one kernel.
func portRowParamsDiffer(ws string, e portEntry, ported [][3]string) string {
	read := func(file, name string) ([]string, bool) {
		b, err := os.ReadFile(filepath.Join(ws, filepath.FromSlash(file)))
		if err != nil {
			return nil, false
		}
		return kernelParamTypes(string(b), symbolBase(name))
	}
	mine, ok := read(e.file, e.name)
	if !ok {
		return ""
	}
	why := ""
	for _, p := range ported {
		theirs, ok := read(p[1], p[2])
		if !ok || strings.Join(theirs, ", ") == strings.Join(mine, ", ") {
			return ""
		}
		if why == "" {
			why = fmt.Sprintf(portRowParamsFmt, e.file, e.name, strings.Join(mine, ", "), p[0], e.refName, p[1], p[2], strings.Join(theirs, ", "))
		}
	}
	return why
}

// %[1]d the line of the map the kernel reads for the row's column 1 and 2
const portRowReplacedFmt = " (line %[1]d of the map gives the same column 1 and 2, and the kernel reads that line for them)"

// portRowsReplaced: the rows of unitID's map that a later row with the same column 1 and 2 and
// another column 3 or 4 replaces — readPortMap keeps one row for each reference definition, the
// last. 11/27 12:19:20 uintegration01529aaa82b9's map held 242 rows and was read as 185: src/
// kernels/cuda/gdn.cu gdn_step_kernel was written for eight kernels, shared_expert.cu
// swiglu_kernel for eight, and kernel_unported held five kernels of src/ilu_gdn_prep.cu each
// with a row, those rows named nowhere among the rows that did not count.
func portRowsReplaced(ws, unitID string) []string {
	lines, nums := readPortLines(ws, unitID)
	last := map[string]int{}
	for i, e := range lines {
		last[e.refFile+"\t"+e.refName] = i
	}
	var out []string
	for i, e := range lines {
		j := last[e.refFile+"\t"+e.refName]
		if j == i || (lines[j].file == e.file && lines[j].name == e.name) {
			continue
		}
		out = append(out, e.refFile+" "+e.refName+" → "+e.file+" "+e.name+fmt.Sprintf(portRowReplacedFmt, nums[j]))
	}
	return out
}

// integrationPortedRefs: for the integration unit, the reference definitions another unit's port
// map ports as a kernel, keyed "<file>\t<name>" as that map writes them, each with the unit, its
// kernel and the file it is in. A row of the integration map naming one of them is the row
// kernel_unported counts for a kernel of the text path (integrationPortFiles), and its first
// column is that unit's reference file, not one of the integration unit's: 11/26 07:28:43
// src/kernels/cuda/gdn.cu gdn_conv_kernel → src/kernels/gpu/gdn_bf16_layer.cu, written as
// kernel_unported said, was refused by port_ref_file_unknown, and port_extra refused the rows
// like it written with a file of the integration unit's in column 1.
func integrationPortedRefs(ws, unitID string) map[string]string {
	if len(integrationAnswerOf(unitID).Ops) == 0 {
		return nil
	}
	out := map[string]string{}
	maps, _ := filepath.Glob(filepath.Join(ws, ".einsteinOS", "port", "*.tsv"))
	for _, m := range maps {
		u := strings.TrimSuffix(filepath.Base(m), ".tsv")
		if u == unitID {
			continue
		}
		ks := portKernels(ws, u)
		for _, e := range readPortMap(ws, u) {
			if ks[symbolBase(e.name)] {
				out[e.refFile+"\t"+e.refName] = u + " " + e.name + " in " + e.file
			}
		}
	}
	return out
}

// %[1]s the reference file, %[2]s the name, %[3]s the unit, its kernel and where
const portPortedElsewhereFmt = " — %[2]s is a reference kernel a unit ported: %[1]s %[2]s, by %[3]s"

// portedElsewhere: where another unit's map ports the name of column 2 as a kernel, when it does
// from a file other than column 1. 11/26 07:28:43 tests/k39_integration/moe_parity.cu
// test_moe_router_logits and src/kernels/cuda/router_top10.cu router_top10_kernel were refused
// alike, and nothing said that pcd027bc02f ports router_top10_kernel from that file.
func portedElsewhere(ported map[string]string, name string) string {
	var out []string
	for k, v := range ported {
		if f, n, _ := strings.Cut(k, "\t"); n == name {
			out = append(out, fmt.Sprintf(portPortedElsewhereFmt, f, n, v))
		}
	}
	sort.Strings(out)
	return strings.Join(out, "")
}

// plannerMissingRow: a port map row of the integration unit whose first column is
// missing:<group> for a group the planner's missing lines give it — a kernel with no reference
// counterpart, which port_extra and port_ref_file_unknown do not judge. 11/23 20:32:26 and
// 20:43:15 both failed on the rows that kernel_unported asked for.
func plannerMissingRow(unitID, refFile string) bool {
	// an own:<module> row is a kernel with no reference counterpart too (integrationOwnPrefix)
	if m, ok := strings.CutPrefix(refFile, integrationOwnPrefix); ok && m != "" {
		return true
	}
	if !strings.HasPrefix(refFile, integrationMissingPrefix) {
		return false
	}
	g := strings.TrimPrefix(refFile, integrationMissingPrefix)
	for _, o := range integrationAnswerOf(unitID).Ops {
		if o.Unit == "" && o.Group == g {
			return true
		}
	}
	return false
}

// integrationGroupsOff: the groups of the planner's lines off the model's text path.
func integrationGroupsOff(unitID string) map[string]bool {
	out := map[string]bool{}
	for _, g := range integrationAnswerOf(unitID).GroupsOff {
		out[g] = true
	}
	return out
}

// integrationMissingOff: those of the planner's missing groups off the model's text path.
func integrationMissingOff(unitID string) map[string]bool {
	off := integrationGroupsOff(unitID)
	out := map[string]bool{}
	for _, o := range integrationAnswerOf(unitID).Ops {
		if o.Unit == "" && off[o.Group] {
			out[o.Group] = true
		}
	}
	return out
}

// integrationMissingGroups: the tensor groups the planner's missing lines give the integration
// unit, sorted.
func integrationMissingGroups(unitID string) []string {
	var out []string
	for _, o := range integrationAnswerOf(unitID).Ops {
		if o.Unit == "" && o.Group != "" {
			out = append(out, o.Group)
		}
	}
	sort.Strings(out)
	return out
}

// integrationOpKernels: the kernels the planner's op lines give the groups of the model's text
// path, each as its unit's map writes it — "<unit> <kernel> (<ref file> <ref name> → <file>):
// <groups>". 11/26 07:12 the integration conversation was given the op lines (gdn_conv_kernel
// of pcd027bc02f for linear_attn.conv1d.weight, …) and its parts' text, which named no kernel;
// the parts wrote eleven files of kernels of their own for those groups, and kernel_unported
// held them with nothing naming the kernels the op lines meant.
func integrationOpKernels(ws, unitID string) []string {
	a := integrationAnswerOf(unitID)
	off := integrationGroupsOff(unitID)
	type key struct{ unit, kernel string }
	groups := map[key][]string{}
	var order []key
	for _, o := range a.Ops {
		if o.Unit == "" || o.Kernel == "" || off[o.Group] {
			continue
		}
		k := key{o.Unit, o.Kernel}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], o.Group)
	}
	maps := map[string]map[string]portEntry{}
	var out []string
	for _, k := range order {
		m, ok := maps[k.unit]
		if !ok {
			m = readPortMap(ws, k.unit)
			maps[k.unit] = m
		}
		var rows []string
		for _, e := range m {
			if symbolBase(e.name) == k.kernel {
				rows = append(rows, e.refFile+" "+e.refName+" → "+e.file)
			}
		}
		sort.Strings(rows)
		where := "no row of its map names it"
		if len(rows) > 0 {
			where = strings.Join(rows, ", ")
		}
		out = append(out, fmt.Sprintf("%s %s (%s): %s", k.unit, k.kernel, where, shortList(groups[k], 4)))
	}
	return out
}

// integrationOtherPorted: for a unit, per file, the kernels in it the other units' port maps
// write — the integration unit's first, every unit's since 12/12.
func integrationOtherPorted(ws, unitID string) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	maps, _ := filepath.Glob(filepath.Join(ws, ".einsteinOS", "port", "*.tsv"))
	for _, m := range maps {
		u := strings.TrimSuffix(filepath.Base(m), ".tsv")
		if u == unitID {
			continue
		}
		ks := portKernels(ws, u)
		for _, e := range readPortMap(ws, u) {
			if b := symbolBase(e.name); ks[b] {
				if out[e.file] == nil {
					out[e.file] = map[string]bool{}
				}
				out[e.file][b] = true
			}
		}
	}
	return out
}

// %[1]s the reference file, %[2]s the name
const portRowIncompleteCountsFmt = " — port_incomplete counts this row as the counterpart of %[1]s %[2]s"

// markPortIncompleteRows: the refused rows of kernel_unported that port_incomplete counts, said to
// be. 11/26 09:49:16 168 rows did not count for kernel_unported, each the counterpart
// port_incomplete had counted when it passed; the conversation removed them, and port_incomplete
// failed 163 of 168 from 09:56:53 on.
func markPortIncompleteRows(refused []string, syms []RefSymbol) []string {
	own := map[string]bool{}
	for _, s := range syms {
		own[s.File+" "+s.Name] = true
	}
	out := make([]string, len(refused))
	for i, r := range refused {
		out[i] = r
		head, tail, ok := strings.Cut(r, " → ")
		// port_incomplete counts the row only when its counterpart keeps the reference's name
		// (portMissing): 11/26 17:3x src/kernels/elementwise_parity.cpp check → ew_ops.cu
		// to_bf16_kernel was said to be counted, port_incomplete refusing it as renamed
		f := strings.Fields(tail)
		sameName := len(f) >= 2 && symbolBase(f[1]) == symbolBase(head[strings.LastIndex(head, " ")+1:])
		if ok && own[head] && sameName && !strings.HasSuffix(r, portRowSameReason) { // those are given as one line
			f, n, _ := strings.Cut(head, " ")
			out[i] = r + fmt.Sprintf(portRowIncompleteCountsFmt, f, n)
		}
	}
	return out
}

// integrationPortedNames: for the integration unit, per kernel name another unit's port map
// writes, the row of that map: "<unit> <ref file> <ref name> → <file>".
func integrationPortedNames(ws, unitID string) map[string][]string {
	if len(integrationAnswerOf(unitID).Ops) == 0 {
		return nil
	}
	out := map[string][]string{}
	maps, _ := filepath.Glob(filepath.Join(ws, ".einsteinOS", "port", "*.tsv"))
	for _, m := range maps {
		u := strings.TrimSuffix(filepath.Base(m), ".tsv")
		if u == unitID {
			continue
		}
		ks := portKernels(ws, u)
		for _, e := range readPortMap(ws, u) {
			if n := symbolBase(e.name); ks[n] {
				out[n] = append(out[n], u+" "+e.refFile+" "+e.refName+" → "+e.file)
			}
		}
	}
	for n := range out {
		sort.Strings(out[n])
	}
	return out
}

// %[1]s the name, %[2]s the rows
const portPortedNameFmt = " — %[1]s is the name of a kernel a unit ported: %[2]s"

// portedAsName: the rows of other units' maps writing a kernel of the name column 4 gives, into a
// file other than column 3. 11/26 14:19:15 tests/k39_integration/qsa_layer_parity.cu
// test_qsa_bf16_kv_proj → src/ix_bf16_gemv.cu bf16_gemv_warp_kernel was refused with nothing
// saying that bf16_gemv_warp_kernel is the kernel the planner's op lines give pcd027bc02f for the
// projections, ported from a reference file of its own.
func portedAsName(names map[string][]string, e portEntry) string {
	var rows []string
	for _, r := range names[symbolBase(e.name)] {
		if !strings.HasSuffix(r, " → "+e.file) {
			rows = append(rows, r)
		}
	}
	if len(rows) == 0 {
		return ""
	}
	return fmt.Sprintf(portPortedNameFmt, symbolBase(e.name), strings.Join(rows, "; "))
}

// %[1]s the reference file, %[2]d its definitions with no row, %[3]s them, %[4]s the port's files
const (
	portMissingFileFmt     = "  %[1]s: %[2]d definition(s) with no row: %[3]s%[4]s"
	portMissingSameFmt     = "; the port's %[1]s, of the same name, defines %[2]s"
	portMissingSameNoneFmt = "; the port's %[1]s, of the same name, defines none of them"
	portMissingNoSameFmt   = "; no source of the port has its name"
)

// portMissingByFile: port_incomplete's lines for the integration unit, those of definitions with
// no row of the map grouped by reference file, each with the port's sources of the same name
// (src/kernels/gdn_parity.cpp → …/gdn_parity.cu) and which of the definitions they define; the
// other lines as they are. 11/26 14:37:46 the 150 definitions with no row took 150 lines, 16 KB,
// of which the conversation could be shown the first dozen, and nothing said that the port has
// tests named like the reference's.
func portMissingByFile(ws, unitID string, lines []string) string {
	suffix := ": no line in " + PortMapPath(unitID)
	type fileMissing struct{ names []string }
	byFile := map[string]*fileMissing{}
	var order []string
	var other []string
	for _, l := range lines {
		body, ok := strings.CutSuffix(l, suffix)
		f := strings.Fields(body)
		if !ok || len(f) != 3 {
			other = append(other, l)
			continue
		}
		if byFile[f[0]] == nil {
			byFile[f[0]] = &fileMissing{}
			order = append(order, f[0])
		}
		byFile[f[0]].names = append(byFile[f[0]].names, f[2])
	}
	if len(order) == 0 {
		return ""
	}
	stems := portSourcesByStem(ws)
	var out []string
	for _, rf := range order {
		names := byFile[rf].names
		same := stems[fileStem(rf)]
		where := portMissingNoSameFmt
		if len(same) > 0 {
			where = ""
			for _, pf := range same {
				b, _ := os.ReadFile(filepath.Join(ws, pf))
				def := map[string]bool{}
				for _, s := range SymbolsOf(pf, string(b)) {
					def[symbolBase(s.Name)] = true
				}
				var has []string
				for _, n := range names {
					if def[symbolBase(n)] {
						has = append(has, n)
					}
				}
				if len(has) > 0 {
					where += fmt.Sprintf(portMissingSameFmt, pf, strings.Join(has, " "))
				} else {
					where += fmt.Sprintf(portMissingSameNoneFmt, pf)
				}
			}
		}
		out = append(out, fmt.Sprintf(portMissingFileFmt, rf, len(names), strings.Join(names, " "), where))
	}
	return strings.Join(append(out, other...), "\n")
}

// fileStem: a path's base name without its extension.
func fileStem(p string) string {
	b := filepath.Base(p)
	return strings.TrimSuffix(b, filepath.Ext(b))
}

// portSourcesByStem: the port's C/C++/CUDA sources by stem, the kernel's own directory left out.
func portSourcesByStem(ws string) map[string][]string {
	out := map[string][]string{}
	filepath.WalkDir(ws, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(ws, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == ".einsteinOS" || rel == ".git" || rel == verifyBuildDir {
				return filepath.SkipDir
			}
			return nil
		}
		switch filepath.Ext(p) {
		case ".c", ".cc", ".cpp", ".cxx", ".cu", ".cuh", ".h", ".hpp":
			out[fileStem(rel)] = append(out[fileStem(rel)], rel)
		}
		return nil
	})
	for k := range out {
		sort.Strings(out[k])
	}
	return out
}

// integrationPortedInto: for the integration unit, per file, the reference kernels other units'
// maps port into it, "<ref file> <ref name> (<unit> ports it as <name>)".
func integrationPortedInto(ws, unitID string) map[string][]string {
	if len(integrationAnswerOf(unitID).Ops) == 0 {
		return nil
	}
	out := map[string][]string{}
	maps, _ := filepath.Glob(filepath.Join(ws, ".einsteinOS", "port", "*.tsv"))
	for _, m := range maps {
		u := strings.TrimSuffix(filepath.Base(m), ".tsv")
		if u == unitID {
			continue
		}
		ks := portKernels(ws, u)
		for _, e := range readPortMap(ws, u) {
			if ks[symbolBase(e.name)] {
				out[e.file] = append(out[e.file], fmt.Sprintf(portRowCountsLineFmt, e.refFile, e.refName, u, e.name))
			}
		}
	}
	for f := range out {
		out[f] = dedupStrings(out[f])
		sort.Strings(out[f])
	}
	return out
}

// %[1]s the integration unit's file, %[2]s its kernel, %[3]s the unit, %[4]s its file, %[5]s the
// parameters' types
const kernelCopiedLineFmt = "  %[1]s %[2]s — %[3]s ports it into %[4]s, both taking (%[5]s)"

// integrationCopiedKernels: the kernels the integration unit's changed files outside the tests
// define with the parameter types of a kernel another unit's port map ports into another file and
// a body kernelCopiedAlike alike with its, whatever either is named. 11/27 16:08:02 kernel_unported passed for uintegration01529aaa82b9 while
// src/ix_gdn.cu still defined gdn_step_kernel, gdn_conv_kernel, gdn_l2_kernel, gdn_out_norm_kernel
// and gdn_beta_gate_kernel, each with the parameter types of pcd027bc02f's kernel of that name in
// src/kernels/gpu/gdn_core.cu: between 12:19 and 16:08 the unit changed its port map alone.
func integrationCopiedKernels(ws, unitID string, kernels map[string][]string) []string {
	type theirs struct{ unit, file, name string }
	var all []theirs
	// a kernel another unit's map ports into the very file is that unit's port, no copy: 12/01
	// 18:01:19 kernel_copied held src/kernels/gpu/ew_ops.cu silu_kernel, pcd027bc02f's own, for a
	// body like that of its down_silu in src/kernels/gpu/gr_native_post.cu
	portedAt := map[string]bool{}
	maps, _ := filepath.Glob(filepath.Join(ws, ".einsteinOS", "port", "*.tsv"))
	for _, m := range maps {
		u := strings.TrimSuffix(filepath.Base(m), ".tsv")
		if u == unitID {
			continue
		}
		ks := portKernels(ws, u)
		for _, e := range readPortMap(ws, u) {
			if n := symbolBase(e.name); ks[n] {
				all = append(all, theirs{u, e.file, n})
				portedAt[e.file+"\x00"+n] = true
			}
		}
	}
	texts := map[string]string{}
	text := func(file string) (string, bool) {
		t, ok := texts[file]
		if !ok {
			b, err := os.ReadFile(filepath.Join(ws, filepath.FromSlash(file)))
			if err != nil {
				return "", false
			}
			t = string(b)
			texts[file] = t
		}
		return t, true
	}
	var out []string
	seen := map[string]bool{}
	for f, ks := range kernels {
		if isTestPath(f) {
			continue
		}
		mt, ok := text(f)
		if !ok {
			continue
		}
		for _, k := range ks {
			if portedAt[f+"\x00"+symbolBase(k)] {
				continue
			}
			mine, ok := kernelRequiredParamTypes(mt, k)
			if !ok {
				continue
			}
			mb := kernelBodyTokens(mt, symbolBase(k))
			// the most alike, the one of its own name first among equals
			best, bestAlike := theirs{}, -1.0
			for _, o := range all {
				if o.file == f {
					continue
				}
				ot, ok := text(o.file)
				if !ok {
					continue
				}
				if t, ok := kernelRequiredParamTypes(ot, o.name); !ok || strings.Join(t, ", ") != strings.Join(mine, ", ") {
					continue
				}
				// the body, not the name: 12/01 12:51:34 the unit's conversation pointed the map's
				// rows at _ilu_beta_sigmoid, _ilu_gdn_step_kernel and _ilu_swiglu_kernel, the copies
				// of src/ilu_gdn_prep.cu, src/ix_gdn.cu and src/ix_shared_expert.cu renamed, their
				// bodies 0.95-1.00 alike with pcd027bc02f's; and router_top10_kernel of
				// src/ix_router_top10_wave.cu, 0.50 alike with pcd027bc02f's of that name, was held
				if o.name != symbolBase(k) && len(mb) < kernelCopiedMinTokens {
					continue // a body too short to tell a copy under another name
				}
				a := bodiesAlike(mb, kernelBodyTokens(ot, o.name))
				if a < kernelCopiedAlike {
					continue
				}
				// among equals, its own name first, then a name its name holds (scale_kernel of
				// _ilu_scale_kernel, 12/02 04:17:17, alike as much with pcd027bc02f's broadcast_kernel)
				if a > bestAlike || (a == bestAlike && nameKin(o.name, k) > nameKin(best.name, k)) {
					best, bestAlike = o, a
				}
			}
			if bestAlike < 0 || seen[f+"\x00"+k] {
				continue
			}
			seen[f+"\x00"+k] = true
			line := fmt.Sprintf(kernelCopiedLineFmt, f, k, best.unit, best.file, strings.Join(mine, ", "))
			if best.name != symbolBase(k) {
				line += fmt.Sprintf(kernelCopiedAsFmt, best.name)
			}
			out = append(out, line)
		}
	}
	sort.Strings(out)
	return out
}

// nameKin: 2 for the name of k itself, 1 for a name k's name holds, 0 else.
func nameKin(name, k string) int {
	switch b := symbolBase(k); {
	case name == b:
		return 2
	case name != "" && strings.Contains(b, name):
		return 1
	}
	return 0
}

// kernelCopiedAlike: how alike a kernel's body is with a ported kernel's of the same parameter
// types for kernel_copied to hold it — the share of their tokens in common, in order.
const kernelCopiedAlike = 0.9

// kernelCopiedMinTokens: the fewest tokens a body has for it to be held a copy of a kernel of
// another name — an empty or one-statement body is alike with every other.
const kernelCopiedMinTokens = 20

// %[1]s the ported kernel's name
const kernelCopiedAsFmt = " — its body that of %[1]s"

var kernelTokenRe = regexp.MustCompile(`[A-Za-z_]\w*|\d[\w.]*|\S`)

// kernelBodyTokens: the tokens of the body of the __global__ kernel name's definition in src,
// comments and strings aside, its own name as K and each parameter as P<its place>.
func kernelBodyTokens(src, name string) []string {
	s := stripCComments(src)
	m := regexp.MustCompile(`__global__[^{;]*?\b` + regexp.QuoteMeta(name) + `\s*\(`).FindStringIndex(s)
	if m == nil {
		return nil
	}
	open := strings.Index(s[m[1]:], "{")
	if open < 0 {
		return nil
	}
	open += m[1]
	d := 0
	end := -1
	for i := open; i < len(s); i++ {
		if s[i] == '{' {
			d++
		} else if s[i] == '}' {
			d--
			if d == 0 {
				end = i
				break
			}
		}
	}
	if end < 0 {
		return nil
	}
	// the parameters by their place, as their types are compared apart: a copy renaming them is
	// the same body
	params := map[string]string{}
	if pc := matchParen(s, m[1]-1); pc > 0 && pc < open {
		for i, p := range strings.Split(s[m[1]:pc], ",") {
			if ids := regexp.MustCompile(`[A-Za-z_]\w*`).FindAllString(p, -1); len(ids) > 0 {
				params[ids[len(ids)-1]] = fmt.Sprintf("P%d", i)
			}
		}
	}
	toks := kernelTokenRe.FindAllString(s[open:end+1], -1)
	for i, t := range toks {
		if t == name {
			toks[i] = "K"
		} else if p, ok := params[t]; ok {
			toks[i] = p
		}
	}
	return toks
}

// bodiesAlike: 2·LCS(a, b) / (len(a)+len(b)) over the tokens; 1 for two empty bodies.
func bodiesAlike(a, b []string) float64 {
	if len(a)+len(b) == 0 {
		return 1
	}
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			if a[i-1] == b[j-1] {
				cur[j] = prev[j-1] + 1
			} else if prev[j] > cur[j-1] {
				cur[j] = prev[j]
			} else {
				cur[j] = cur[j-1]
			}
		}
		prev, cur = cur, prev
	}
	return 2 * float64(prev[len(b)]) / float64(len(a)+len(b))
}

// scriptRateLineRe: "tok/s" after something on its line that is or becomes a number — a number
// (not a digit inside a name like e2e), a
// printf conversion, a format field ({…}), a shell or awk substitution ($…). 12/21 06:27:20
// e2e.sh:31 `echo "e2e: no real-model backend in this tree …; not reporting any tok/s"` was given
// as a line writing a rate, beside e2e.sh:25 `printf "%.2f tok/s\n" …`.
var scriptRateLineRe = regexp.MustCompile(`(?i)(?:(?:^|[^A-Za-z0-9_.])[0-9]|%[-+ #0-9.*]*[a-z]|\{[^}]*\}|\$)[^\n]*?tok/s`)

// scriptRateLines: the lines, comments aside, of the files of the unit's verify directory that
// write a rate in "tok/s" (scriptRateLineRe), each as <script>:<line>: <text>. 11/27 the integration unit's e2e.sh timed
// shared_expert_parity, worked a decode rate out of that time, n_embd and n_layers in an inline
// python ("dec_ms = ms_per * n_layers / 0.10") and printed "decode: {:.1f} tok/s" and a prefill
// rate thirty times it, no process of the run printing a generated token.
func scriptRateLines(ws, unitID string) []string {
	build, _ := devVerifyScripts(unitID)
	dir := filepath.Dir(filepath.Join(ws, filepath.FromSlash(build)))
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		for i, l := range strings.Split(string(b), "\n") {
			t := strings.TrimSpace(l)
			if strings.HasPrefix(t, "#") || strings.HasPrefix(t, "//") || !scriptRateLineRe.MatchString(t) {
				continue
			}
			out = append(out, fmt.Sprintf("  %s:%d: %s", path.Join(path.Dir(build), e.Name()), i+1, t))
		}
	}
	return out
}

// otherMapsToBranch writes each port map of a unit other than unitID in mirror as origin/<branch>
// in clone holds it — where that unit was verified — and removes one the branch has not, and
// returns those it changed. The verification reads those maps as the branch holds them
// (7f9cc69d), so what the mirror held of them otherwise counted for nothing and was a gate:
// 11/30 03:31:59, attempt 14 starting from the tree it had parked, port_map_of_other_unit failed
// on the 99 lines .einsteinOS/port/pcd027bc02f.tsv had held since 11/29 23:10:30, put in by
// conversations of earlier attempts.
func otherMapsToBranch(clone, mirror, branch, unitID string) []string {
	if branch == "" {
		return nil
	}
	own := PortMapPath(unitID)
	maps := map[string]bool{}
	ms, _ := filepath.Glob(filepath.Join(mirror, ".einsteinOS", "port", "*.tsv"))
	for _, m := range ms {
		maps[".einsteinOS/port/"+filepath.Base(m)] = true
	}
	out, err := gitIn(clone, "ls-tree", "--name-only", "origin/"+branch, ".einsteinOS/port/")
	if err != nil {
		return nil
	}
	for _, f := range strings.Fields(out) {
		if strings.HasSuffix(f, ".tsv") {
			maps[f] = true
		}
	}
	var changed []string
	for f := range maps {
		if f == own {
			continue
		}
		p := filepath.Join(mirror, filepath.FromSlash(f))
		now, nowErr := os.ReadFile(p)
		then, err := exec.Command("git", "-C", clone, "show", "origin/"+branch+":"+f).Output()
		switch {
		case err != nil && nowErr == nil:
			if os.Remove(p) == nil {
				changed = append(changed, f+" (removed)")
			}
		case err == nil && (nowErr != nil || !bytes.Equal(now, then)):
			if os.MkdirAll(filepath.Dir(p), 0o755) == nil && os.WriteFile(p, then, 0o644) == nil {
				changed = append(changed, f)
			}
		}
	}
	sort.Strings(changed)
	return changed
}

// %[1]s repo, %[2]s unit, %[3]d maps, %[4]s them, %[5]s the branch
const otherMapsToBranchLogFmt = "dev_run: %[1]s integration unit %[2]s: %[3]d port map(s) of other units in its mirror written as %[5]s holds them, where those units were verified: %[4]s"

// %[1]s the map, %[2]d lines put in, %[3]d taken out, %[4]s the first lines put in
const otherMapLineFmt = "  %[1]s: %[2]d line(s) in, %[3]d out%[4]s"

// otherMapsChanged: each port map under .einsteinOS/port of a unit other than unitID whose text
// in the unit's tree (mirror) differs from the dev branch's — where that unit was verified — with
// the lines put in and taken out and the first three put in; read from the clone's
// origin/<branch>, or, without it, from the clone's own files. 11/28 06:45:54 kernel_unported held 2
// files of uintegration01529aaa82b9 where at 05:29 it had held 8: the unit had written 24 rows
// into .einsteinOS/port/pcd027bc02f.tsv, last verified 11/19, naming its own kernels —
// src/ilu_gdn_prep.cu row_norm_kernel, src/ix_shared_expert.cu swiglu_kernel, native_rope.cu
// apply → qsa_bf16_layer.cu qsa_mrope_step_kernel — as that unit's ports. 13:42:06, the unit
// continuing from the tree it had parked, the 24 rows were in the branch it started from and
// port_map_of_other_unit, measured against that branch, did not fail.
func otherMapsChanged(clone, mirror, branch, unitID string) []string {
	own := PortMapPath(unitID)
	onBranch := func(f string) (string, bool) {
		if branch != "" {
			if out, err := gitIn(clone, "show", "origin/"+branch+":"+f); err == nil {
				return out, true
			}
		}
		b, err := os.ReadFile(filepath.Join(clone, filepath.FromSlash(f)))
		return string(b), err == nil
	}
	maps := map[string]bool{}
	if ms, _ := filepath.Glob(filepath.Join(mirror, ".einsteinOS", "port", "*.tsv")); len(ms) > 0 {
		for _, m := range ms {
			maps[".einsteinOS/port/"+filepath.Base(m)] = true
		}
	}
	if branch != "" {
		if out, err := gitIn(clone, "ls-tree", "--name-only", "origin/"+branch, ".einsteinOS/port/"); err == nil {
			for _, f := range strings.Fields(out) {
				if strings.HasSuffix(f, ".tsv") {
					maps[f] = true
				}
			}
		}
	}
	var out []string
	for f := range maps {
		if f == own {
			continue
		}
		then, _ := onBranch(f)
		nowB, _ := os.ReadFile(filepath.Join(mirror, filepath.FromSlash(f)))
		now := string(nowB)
		in, gone := lineDelta(then, now)
		if in == 0 && gone == 0 {
			continue
		}
		old := map[string]bool{}
		for _, l := range strings.Split(then, "\n") {
			old[l] = true
		}
		var first []string
		for _, l := range strings.Split(now, "\n") {
			if strings.TrimSpace(l) != "" && !old[l] && len(first) < 3 {
				first = append(first, strings.ReplaceAll(l, "\t", " "))
			}
		}
		more := ""
		if len(first) > 0 {
			more = ": " + strings.Join(first, "; ")
		}
		out = append(out, fmt.Sprintf(otherMapLineFmt, f, in, gone, more))
	}
	sort.Strings(out)
	return out
}

// staticUncalled: name is defined static in text (comments stripped) and the text names it
// nowhere else — a file-local function no code calls. 11/28 the part embed (7a052aa6) added
// static void check(bool cond, const char* file, int line, const char* expr) to
// tests/k39_integration/sampler_parity.cu, called nowhere, so that src/kernels/sampler_parity.cpp
// check — the reference's test driver, check(int n_vocab), called three times by its main — had
// a counterpart of its name for port_incomplete.
func staticUncalled(text, name string) bool {
	q := regexp.QuoteMeta(name)
	if !regexp.MustCompile(`\bstatic\b[^;{}()]*\b` + q + `\s*\(`).MatchString(text) {
		return false
	}
	return len(regexp.MustCompile(`\b`+q+`\b`).FindAllStringIndex(text, -1)) == 1
}

var weakDefRe = regexp.MustCompile(`__attribute__\s*\(\(\s*weak\s*\)\)[^;{(]*?\b([A-Za-z_]\w*)\s*\(`)
var weakPragmaRe = regexp.MustCompile(`(?m)^[ \t]*#[ \t]*pragma[ \t]+weak[ \t]+([A-Za-z_]\w*)`)

// weakDefinitions: each function the delta's C, C++ and CUDA sources and headers define weak —
// __attribute__((weak)) or #pragma weak — as "<file>:<line> <name>", comments aside. 11/28 the part
// layer_norm wrote src/kernels/gpu/ilu_gdn_weak_stubs.cu, weak definitions of the six ilu_gdn host
// functions elementwise_parity called, each returning -1, so that its link, which at 14:07 had
// found no definition of them, passed (133d966).
func weakDefinitions(ws string, changed []string) []string {
	var out []string
	for _, f := range changed {
		switch filepath.Ext(f) {
		case ".c", ".cc", ".cpp", ".cu", ".h", ".hpp", ".cuh", ".inc":
		default:
			continue
		}
		b, err := os.ReadFile(filepath.Join(ws, filepath.FromSlash(f)))
		if err != nil {
			continue
		}
		// comments aside, their newlines kept so that lines count as in the file
		text := cBlockComment.ReplaceAllStringFunc(string(b), func(c string) string {
			return strings.Repeat("\n", strings.Count(c, "\n"))
		})
		lines := strings.Split(text, "\n")
		for i, l := range lines {
			if j := strings.Index(l, "//"); j >= 0 {
				lines[i] = l[:j]
			}
		}
		text = strings.Join(lines, "\n")
		for _, re := range []*regexp.Regexp{weakDefRe, weakPragmaRe} {
			for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
				line := strings.Count(text[:m[0]], "\n") + 1
				out = append(out, fmt.Sprintf("  %s:%d %s", f, line, text[m[2]:m[3]]))
			}
		}
	}
	sort.Strings(out)
	return out
}

// verifiedMapsDir: under a verification's workspace, the other units' port maps as the dev
// branch holds them (writeVerifiedMaps) — read in place of the workspace's own copies.
const verifiedMapsDir = ".einsteinOS/verified/port"

// portMapFile: the file unitID's port map is read from in ws — the dev branch's copy written
// beside the workspace when there is one, else the workspace's.
func portMapFile(ws, unitID string) string {
	verifiedRootsMu.Lock()
	dir, ok := verifiedRoots[ws]
	verifiedRootsMu.Unlock()
	if ok {
		if v := filepath.Join(dir, unitID+".tsv"); fileExists(v) {
			return v
		}
	}
	v := filepath.Join(ws, filepath.FromSlash(verifiedMapsDir), unitID+".tsv")
	if _, err := os.Stat(v); err == nil {
		return v
	}
	return filepath.Join(ws, PortMapPath(unitID))
}

// writeVerifiedMaps writes, under ws, every port map of the dev branch (origin/<branch> in clone)
// other than unitID's, and an empty one for each other map the workspace holds that the branch
// does not, so that what other units ported is read as they were verified, not as the integration
// unit's tree has them. 11/29 the tree uintegration01529aaa82b9 continued from held, in
// .einsteinOS/port/pcd027bc02f.tsv, rows src/kernels/cuda/gdn.cu gdn_l2_kernel → src/ix_gdn.cu
// (lines 339-347, not on the dev branch) after pcd027bc02f's own → src/kernels/gpu/gdn_core.cu
// (line 83); the map read last-wins took ix_gdn.cu for pcd027bc02f's port, and at 12:05:53 the
// copies in src/ix_gdn.cu were no longer measured as copies.
func writeVerifiedMaps(clone, branch, ws, unitID string) int {
	return writeVerifiedMapsTo(clone, branch, ws, filepath.Join(ws, filepath.FromSlash(verifiedMapsDir)), unitID)
}

var (
	verifiedRootsMu sync.Mutex
	verifiedRoots   = map[string]string{} // a tree -> the dir its other units' verified maps are in
)

// withVerifiedMaps has the port maps of other units read, under root, as origin/<branch> in clone
// holds them — written to a directory of their own, outside the tree, until the returned func
// is called. 11/29 12:05:53 the plan's measurement of the parts' files read
// .einsteinOS/port/pcd027bc02f.tsv as the integration unit's tree had it, its rows sending
// gdn.cu's kernels to src/ix_gdn.cu, and src/ix_gdn.cu was not said to be copies (7f9cc69d read
// the dev branch's maps in the verification alone).
func withVerifiedMaps(clone, branch, root, unitID string) func() {
	dir, err := os.MkdirTemp("", "einsteinos_verified_maps_")
	if err != nil {
		return func() {}
	}
	if writeVerifiedMapsTo(clone, branch, root, dir, unitID) == 0 {
		os.RemoveAll(dir)
		return func() {}
	}
	verifiedRootsMu.Lock()
	verifiedRoots[root] = dir
	verifiedRootsMu.Unlock()
	return func() {
		verifiedRootsMu.Lock()
		delete(verifiedRoots, root)
		verifiedRootsMu.Unlock()
		os.RemoveAll(dir)
	}
}

// writeVerifiedMapsTo writes into dir every port map of origin/<branch> other than unitID's, and
// an empty one for each other map ws holds that the branch does not.
func writeVerifiedMapsTo(clone, branch, ws, dir, unitID string) int {
	if branch == "" {
		return 0
	}
	out, err := gitIn(clone, "ls-tree", "--name-only", "origin/"+branch, ".einsteinOS/port/")
	if err != nil {
		return 0
	}
	if os.MkdirAll(dir, 0o755) != nil {
		return 0
	}
	n := 0
	on := map[string]bool{}
	for _, f := range strings.Fields(out) {
		u := strings.TrimSuffix(filepath.Base(f), ".tsv")
		if !strings.HasSuffix(f, ".tsv") || u == unitID {
			continue
		}
		on[u] = true
		if text, err := gitIn(clone, "show", "origin/"+branch+":"+f); err == nil && os.WriteFile(filepath.Join(dir, u+".tsv"), []byte(text), 0o644) == nil {
			n++
		}
	}
	mine, _ := filepath.Glob(filepath.Join(ws, ".einsteinOS", "port", "*.tsv"))
	for _, m := range mine {
		u := strings.TrimSuffix(filepath.Base(m), ".tsv")
		if u != unitID && !on[u] && os.WriteFile(filepath.Join(dir, u+".tsv"), nil, 0o644) == nil {
			n++
		}
	}
	return n
}

// portSourceExt: the files whose text groupNamedFor reads.
var portSourceExt = map[string]bool{".cu": true, ".cuh": true, ".cpp": true, ".cc": true, ".c": true, ".hpp": true, ".h": true}

var (
	// a function definition: its name, its parameters, the opening brace
	funcDefRe = regexp.MustCompile(`\b([A-Za-z_]\w*)\s*\([^;{}]*\)\s*(?:const\s*)?(?:noexcept\s*)?\{`)
	notFunc   = map[string]bool{"if": true, "for": true, "while": true, "switch": true, "catch": true, "return": true, "sizeof": true}
)

// matchParen: the index of the parenthesis closing the one at open, -1 if none.
func matchParen(t string, open int) int {
	d := 0
	for i := open; i < len(t); i++ {
		switch t[i] {
		case '(':
			d++
		case ')':
			d--
			if d == 0 {
				return i
			}
		}
	}
	return -1
}

// %[1]s the copy's file, %[2]s the copy, %[3]s where it is launched, %[4]s the unit, %[5]s the
// ported kernel, %[6]s its file, %[7]s what launches it there
const kernelCopiedCallFmt = "  %[1]s %[2]s: launched %[3]s; %[4]s's %[5]s in %[6]s is launched %[7]s"

// %[1]s the files:lines and the functions
const kernelCopiedAtFmt = "at %[1]s"

// %[1]s the functions, %[2]s the headers declaring them
const kernelCopiedByFmt = "by %[1]s, declared in %[2]s"

// %[1]s the functions
const kernelCopiedByUndeclaredFmt = "by %[1]s, which no header of the workspace declares"

const kernelCopiedNowhere = "nowhere in the workspace's sources"

const kernelCopiedByNone = "by no function of its file"

var kernelCopiedFullLineRe = regexp.MustCompile(`^\s+(\S+) (\S+) — (\S+) ports it into (\S+), both taking \(.*?\)(?: — its body that of (\S+))?$`)

// enclosingFunc: the name of the last function defined before i in t ("" if none).
func enclosingFunc(t string, i int) string {
	name := ""
	for _, m := range funcDefRe.FindAllStringSubmatchIndex(t[:i], -1) {
		if n := t[m[2]:m[3]]; !notFunc[n] {
			name = n
		}
	}
	return name
}

// copiedKernelSet: the kernels the lines of kernel_copied hold, each as "<file>\t<name>".
func copiedKernelSet(copied []string) map[string]bool {
	out := map[string]bool{}
	for _, l := range copied {
		if m := kernelCopiedFullLineRe.FindStringSubmatch(l); m != nil {
			out[m[1]+"\t"+symbolBase(m[2])] = true
		}
	}
	return out
}

// copiedHeld: per integration unit, the kernels kernel_copied held at its last verification
// (copiedKernelSet), which the commands of its conversations are measured against between
// verifications.
var (
	copiedHeldMu    sync.Mutex
	copiedHeld      = map[string]map[string]bool{}
	copiedHeldLines = map[string][]string{} // unit -> kernel_copied's lines
)

// noteCopiedHeld records the kernels kernel_copied holds at a verification of unitID.
func noteCopiedHeld(unitID string, copied []string) {
	copiedHeldMu.Lock()
	copiedHeld[unitID] = copiedKernelSet(copied)
	copiedHeldLines[unitID] = append([]string(nil), copied...)
	copiedHeldMu.Unlock()
}

// copiedHeldLinesOf: kernel_copied's lines at unitID's last verification.
func copiedHeldLinesOf(unitID string) []string {
	copiedHeldMu.Lock()
	defer copiedHeldMu.Unlock()
	return copiedHeldLines[unitID]
}

// copiedHeldOf: the kernels kernel_copied held at unitID's last verification, each as
// "<file>\t<name>".
func copiedHeldOf(unitID string) map[string]bool {
	copiedHeldMu.Lock()
	defer copiedHeldMu.Unlock()
	return copiedHeld[unitID]
}

// kernelCopiedCalls: for each line of kernel_copied, where the workspace launches the copy (file:line
// and the function the launch is in) and what launches the ported kernel in its file — the
// functions there whose bodies launch it, and the headers declaring them: the calls to change and
// what to call instead, measured. 12/02 04:17:17 kernel_copied had held the integration unit's
// copies two verifications in a row and nine before since 12/01 17:53:38, its lines naming the
// ported kernel's file and no way to call it, and the conversations renamed the copies, gave them a
// parameter more and defined them anew, and called none.
func kernelCopiedCalls(ws string, copied []string) []string {
	if len(copied) == 0 {
		return nil
	}
	texts := map[string]string{}
	var headers []string
	filepath.WalkDir(ws, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(ws, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") && rel != "." {
				return filepath.SkipDir
			}
			return nil
		}
		switch filepath.Ext(p) {
		case ".cu", ".cuh", ".cpp", ".cc", ".h", ".hpp":
		default:
			return nil
		}
		if isTestPath(rel) {
			return nil
		}
		if b, err := os.ReadFile(p); err == nil {
			texts[rel] = stripCComments(string(b))
			if e := filepath.Ext(p); e == ".h" || e == ".hpp" || e == ".cuh" {
				headers = append(headers, rel)
			}
		}
		return nil
	})
	sort.Strings(headers)
	files := make([]string, 0, len(texts))
	for f := range texts {
		files = append(files, f)
	}
	sort.Strings(files)
	// launches: the file:line (function) of each launch of k
	launches := func(k string, in []string) []string {
		re := regexp.MustCompile(`\b` + regexp.QuoteMeta(k) + `\s*<<<`)
		var out []string
		for _, f := range in {
			t := texts[f]
			for _, m := range re.FindAllStringIndex(t, -1) {
				at := fmt.Sprintf("%s:%d", f, strings.Count(t[:m[0]], "\n")+1)
				if fn := enclosingFunc(t, m[0]); fn != "" {
					at += " (in " + fn + ")"
				}
				out = append(out, at)
			}
		}
		return out
	}
	var out []string
	for _, l := range copied {
		m := kernelCopiedFullLineRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		file, k, unit, theirFile, theirName := m[1], m[2], m[3], m[4], m[5]
		if theirName == "" {
			theirName = symbolBase(k)
		}
		// the ported kernel's own file launches the ported kernel, of the same name or not
		var others []string
		for _, f := range files {
			if f != theirFile {
				others = append(others, f)
			}
		}
		at := kernelCopiedNowhere
		if ls := launches(symbolBase(k), others); len(ls) > 0 {
			at = fmt.Sprintf(kernelCopiedAtFmt, shortList(ls, 4))
		}
		by := kernelCopiedByNone
		fns := map[string]bool{}
		if t, ok := texts[theirFile]; ok {
			re := regexp.MustCompile(`\b` + regexp.QuoteMeta(theirName) + `\s*<<<`)
			for _, mm := range re.FindAllStringIndex(t, -1) {
				if fn := enclosingFunc(t, mm[0]); fn != "" {
					fns[fn] = true
				}
			}
		}
		if len(fns) > 0 {
			names := sortedKeys(fns)
			var decl []string
			for _, h := range headers {
				for _, fn := range names {
					if regexp.MustCompile(`\b` + regexp.QuoteMeta(fn) + `\s*\([^;{}]*\)\s*(?:noexcept\s*)?;`).MatchString(texts[h]) {
						decl = append(decl, h)
						break
					}
				}
			}
			if len(decl) > 0 {
				by = fmt.Sprintf(kernelCopiedByFmt, strings.Join(names, ", "), shortList(decl, 3))
			} else {
				by = fmt.Sprintf(kernelCopiedByUndeclaredFmt, strings.Join(names, ", "))
			}
		}
		out = append(out, fmt.Sprintf(kernelCopiedCallFmt, file, k, at, unit, theirName, theirFile, by))
	}
	return out
}

// definedInClassBody: whether text defines name, a member written Class::method, with its body
// inside the body of a top-level class or struct named Class — where SymbolsOf, measuring
// top-level definitions only, does not look. 12/10 12:51:28 unit u0e60a9f272 was reopened with
// src/spec/controller.cpp Controller::choose → include/baloon/spec_controller.hpp
// Controller::choose "not defined in that file": the header defines it at its line 215, in the
// body of class Controller.
func definedInClassBody(text, name string) bool {
	i := strings.LastIndex(name, "::")
	if i < 0 {
		return false
	}
	cls, method := symbolBase(name[:i]), name[i+2:]
	body, ok := classBodiesOf(stripCComments(text))[cls]
	if !ok {
		return false
	}
	re, err := regexp.Compile(`\b` + regexp.QuoteMeta(method) + `\s*\([^;{}]*\)\s*(?:const\s*)?(?:noexcept\s*)?(?:override\s*)?(?:final\s*)?\{`)
	return err == nil && re.MatchString(body)
}

// classBodiesOf: the text between the braces of each top-level class, struct or union definition
// of text (comments stripped), by its name. Namespace and extern "C" blocks are transparent, as
// in topLevelStatements; preprocessor lines are dropped.
func classBodiesOf(text string) map[string]string {
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "#") {
			lines = append(lines, l)
		}
	}
	src := strings.Join(lines, "\n")
	out := map[string]string{}
	var cur strings.Builder
	for i := 0; i < len(src); i++ {
		switch c := src[i]; c {
		case '{':
			head := strings.Join(strings.Fields(cur.String()), " ")
			cur.Reset()
			if strings.HasPrefix(head, "namespace") || strings.HasPrefix(head, `extern "C"`) {
				continue
			}
			end, depth := len(src), 0
			for j := i; j < len(src); j++ {
				if src[j] == '{' {
					depth++
				} else if src[j] == '}' {
					if depth--; depth == 0 {
						end = j
						break
					}
				}
			}
			if m := symTypeRe.FindStringSubmatch(head); m != nil && end > i {
				out[m[1]] += src[i+1 : end]
			}
			i = end
		case '}', ';':
			cur.Reset()
		default:
			cur.WriteByte(c)
		}
	}
	return out
}
