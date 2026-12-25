package kernel

// integration_other.go — what the integration units of the dev repository's other reference
// commits measured, given to this reference commit's integration unit.
//
// The tree whose tokens agreed is kept for its unit (e2e_agreed_tree.go, devBestBranch), and a
// direction book for its unit (eval_direction.go). 12/11 08:33:58 and 08:55:17 the integration
// unit of reference commit 01529aaa82b9 ran build/generate_cli on the whole model, 7 generated
// tokens agreeing, at 5.49 and 5.57 tok/s, and the unit merged; 12/13 the integration unit of
// 6801c77ff6f7 started with nothing of that run, its planner and conversation took
// src/driver/generate_cli.cpp for a synthetic backend, and its e2e ran a new build/generate_model
// at 0.33 and 0.23 tok/s, no token agreeing.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// otherAgreed: another integration unit's direction whose generated tokens agreed with the model's
// own implementation — the most tokens, the fastest at them.
type otherAgreed struct {
	Unit, Ref, Key      string
	TookPermille, Units int
	Tokens              int
	Rate                float64
	RateCounted         bool
	LastAt              time.Time
}

// otherAgreedDirections reads the direction books kept on the state branch (stateDir) of every
// integration unit but unitID, and gives each one's direction whose tokens agreed, by unit.
func otherAgreedDirections(stateDir, unitID string) []otherAgreed {
	if stateDir == "" {
		return nil
	}
	prefix := fmt.Sprintf(integrationIDFm, "")
	books, _ := filepath.Glob(filepath.Join(stateDir, filepath.Dir(directionBookPath("x")), prefix+"*.json"))
	sort.Strings(books)
	var out []otherAgreed
	for _, p := range books {
		id := strings.TrimSuffix(filepath.Base(p), ".json")
		if id == unitID {
			continue
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var b DirectionBook
		if json.Unmarshal(raw, &b) != nil {
			continue
		}
		var best *DirectionStat
		for _, d := range b.Dirs {
			if d == nil || d.BestTokens <= 0 {
				continue
			}
			if best == nil || d.BestTokens > best.BestTokens || (d.BestTokens == best.BestTokens && d.BestRate > best.BestRate) {
				best = d
			}
		}
		if best == nil {
			continue
		}
		out = append(out, otherAgreed{
			Unit: id, Ref: strings.TrimPrefix(id, prefix), Key: best.Key,
			TookPermille: best.BestTookPermille, Units: best.BestUnits,
			Tokens: best.BestTokens, Rate: best.BestRate, RateCounted: best.BestRateCounted, LastAt: best.LastAt,
		})
	}
	return out
}

const (
	otherAgreedHead = "\n[THE INTEGRATION UNITS OF OTHER REFERENCE COMMITS WHOSE END-TO-END RUNS GENERATED THE IMPLEMENTATION'S TOKENS — measured, the directions kept on the state branch]\n"
	// %[1]s the unit, %[2]s its reference commit, %[3]s the direction, %[4]d the model's share (%),
	// %[5]d units whose kernels its runner launched, %[6]d tokens agreeing, %[7].2f tok/s, %[8]s when
	otherAgreedLineFmt = "  %[1]s (reference commit %[2]s): %[3]s — its runner took in %[4]d%% of the model and launched kernels of %[5]d unit(s); %[6]d generated token(s) agreed, at %.2[7]f tok/s [last run %[8]s]\n"
	// a direction whose rate was measured before the probe counted the launches at its runner's
	// token lines: %[1]s to %[6]d as otherAgreedLineFmt, %[7]s when
	otherAgreedUncountedFmt = "  %[1]s (reference commit %[2]s): %[3]s — its runner took in %[4]d%% of the model and launched kernels of %[5]d unit(s); %[6]d generated token(s) agreed; its rate was measured without the kernel launches at its token lines counted, and is not given [last run %[7]s]\n"
	// %[1]s this unit, %[2]d the units, %[3]s their lines
	otherAgreedLogFmt = "dev_from_theorems: integration unit %[1]s: %[2]d other reference commit(s)' integration unit(s) whose tokens agreed, given: %[3]s"
)

// otherAgreedBlock: the lines of otherAgreedDirections ("" when none).
func otherAgreedBlock(others []otherAgreed, tree string) string {
	if len(others) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(otherAgreedHead)
	for _, o := range others {
		b.WriteString(otherAgreedLine(o))
		b.WriteString(otherProgramsIn(tree, o.Key))
		b.WriteString(otherTreeIn(tree, o.Unit))
	}
	return b.String()
}

func otherAgreedLine(o otherAgreed) string {
	at := "not measured"
	if !o.LastAt.IsZero() {
		at = o.LastAt.UTC().Format("01/02 15:04:05")
	}
	// 12/20 05:26:28 uintegration07b4a6263ab9 was given uintegratione5509707730d's
	// build/generate_model at 102830.62 tok/s beside generate_cli's 5.57 and 5.49: a rate timed
	// over 64 lines printed in 0.61 ms after the generating
	if !o.RateCounted {
		return fmt.Sprintf(otherAgreedUncountedFmt, o.Unit, o.Ref, o.Key, o.TookPermille/10, o.Units, o.Tokens, at)
	}
	return fmt.Sprintf(otherAgreedLineFmt, o.Unit, o.Ref, o.Key, o.TookPermille/10, o.Units, o.Tokens, o.Rate, at)
}

// otherAgreedLog: the units given, for the run's log.
func otherAgreedLog(others []otherAgreed) string {
	var s []string
	for _, o := range others {
		s = append(s, strings.TrimSpace(otherAgreedLine(o)))
	}
	return strings.Join(s, "; ")
}

const (
	// %[1]s the program, %[2]s the build.sh files naming it or otherProgramNotBuilt, %[3]s the e2e.sh files or otherProgramNotRun
	otherProgramFmt      = "    %[1]s in this unit's tree: built by %[2]s; run by %[3]s\n"
	otherProgramNotBuilt = "no build.sh under .einsteinOS/verify"
	otherProgramNotRun   = "no e2e.sh under .einsteinOS/verify"
)

// otherProgramsIn: for each program the direction's key names, which build.sh and e2e.sh under
// tree's .einsteinOS/verify name its executable outside a comment. 12/13 19:41:54
// uintegration6801c77ff6f7's e2e.sh said "no real-model backend in this tree" and ran
// build/generate_model, generate_cli having agreed in the integration unit of 01529aaa82b9.
func otherProgramsIn(tree, key string) string {
	if tree == "" {
		return ""
	}
	var b strings.Builder
	for _, prog := range directionProgramPaths(key) {
		exe := filepath.Base(prog)
		// a direction named by its runner's source (runnerSource): the executable is the
		// source's name without its extension, which an e2e.sh runs — 12/14 03:26:11
		// uintegration01529aaa82b9's direction was src/driver/generate_cli.cpp [port], and
		// e2e.sh runs build/generate_cli
		names := []string{exe}
		if ext := filepath.Ext(exe); ext != "" && sourceExt[ext] {
			names = append(names, strings.TrimSuffix(exe, ext))
		}
		built := verifyScriptsNaming(tree, "build.sh", names...)
		ran := verifyScriptsNaming(tree, "e2e.sh", names...)
		bs, rs := otherProgramNotBuilt, otherProgramNotRun
		if len(built) > 0 {
			// the build.sh files whose lines define a macro, each; those defining none counted:
			// 12/14 06:54:18 41 build.sh were given, 40 of them the parts' and defining no macro
			var each []string
			plain := 0
			for _, f := range built {
				d := scriptDefinesNaming(tree, f, names...)
				if strings.HasSuffix(d, otherDefinesNone+")") {
					plain++
					continue
				}
				each = append(each, f+d)
			}
			if plain > 0 {
				each = append(each, fmt.Sprintf(otherDefinesPlainFmt, plain))
			}
			bs = strings.Join(each, ", ")
		}
		if len(ran) > 0 {
			rs = strings.Join(ran, ", ")
		}
		fmt.Fprintf(&b, otherProgramFmt, prog, bs, rs)
	}
	return b.String()
}

// sourceExt: the extensions of a source a program is compiled from.
var sourceExt = map[string]bool{".cpp": true, ".cc": true, ".cxx": true, ".c": true, ".cu": true}

// verifyScriptsNaming: the tree's .einsteinOS/verify/*/<name> whose lines, a line starting with #
// aside, name exe as a word.
func verifyScriptsNaming(tree, name string, exes ...string) []string {
	files, _ := filepath.Glob(filepath.Join(tree, ".einsteinOS", "verify", "*", name))
	sort.Strings(files)
	var out []string
	for _, f := range files {
		body, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, l := range strings.Split(string(body), "\n") {
			if strings.HasPrefix(strings.TrimSpace(l), "#") {
				continue
			}
			hit := false
			for _, exe := range exes {
				hit = hit || namesWord(l, exe)
			}
			if hit {
				rel, _ := filepath.Rel(tree, f)
				out = append(out, filepath.ToSlash(rel))
				break
			}
		}
	}
	return out
}

// namesWord: whether w stands in l with no letter, digit, _ or - beside it.
func namesWord(l, w string) bool {
	word := func(c byte) bool {
		return c == '_' || c == '-' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
	}
	for i := 0; ; {
		j := strings.Index(l[i:], w)
		if j < 0 {
			return false
		}
		s, e := i+j, i+j+len(w)
		if (s == 0 || !word(l[s-1])) && (e == len(l) || !word(l[e])) {
			return true
		}
		i = s + 1
	}
}

const (
	// %[1]d the files of the other unit's tree whose tokens agreed, %[2]d differing in this tree,
	// %[3]d absent from it, %[4]s when it was kept, %[5]s where it was pushed (otherTreePushedFmt) or "",
	// %[6]s the files (otherTreeFilesFmt) or ""
	otherTreeFmt = "    its tree whose tokens agreed (kept %[4]s%[5]s): %[2]d of its %[1]d file(s) differ in this unit's tree, %[3]d are not in it%[6]s\n"
	// %[1]s the branch, %[2]s the commit
	otherTreePushedFmt = ", pushed to %[1]s as %[2]s"
	// %[1]s the files
	otherTreeFilesFmt = ":\n%[1]s"
	otherTreeDiffers  = "      %[1]s: differs"
	otherTreeAbsent   = "      %[1]s: not in this unit's tree"
)

// otherTreeIn: how this unit's tree (tree) stands to the other unit's tree whose tokens agreed, as
// e2e_agreed_tree.go kept it ("" when it kept none for that unit, or the tree is not read). The
// files differing are given before those absent, at most e2eAgreedShownMax. 12/11 08:21:45 the
// tree of uintegration01529aaa82b9 whose tokens agreed held src/driver/generate_cli.cpp as its
// conversation wrote it at 07:38:49; 12/13 22:11:33 the driver part of uintegration6801c77ff6f7
// was started to load the model "through the model backend instead of the synthetic backend".
func otherTreeIn(tree, unitID string) string {
	t, ok := e2eAgreedTreeOf(unitID)
	if !ok || tree == "" {
		return ""
	}
	now, err := snapshotTree(tree)
	if err != nil {
		return ""
	}
	var differs, absent []string
	for f, d := range t.Files {
		c, has := now[f]
		switch {
		case !has:
			absent = append(absent, f)
		case c != d:
			differs = append(differs, f)
		}
	}
	sort.Strings(differs)
	sort.Strings(absent)
	var shown []string
	for _, f := range differs {
		shown = append(shown, fmt.Sprintf(otherTreeDiffers, f))
	}
	for _, f := range absent {
		shown = append(shown, fmt.Sprintf(otherTreeAbsent, f))
	}
	if n := len(shown); n > e2eAgreedShownMax {
		shown = append(shown[:e2eAgreedShownMax], fmt.Sprintf("      (+%d more)", n-e2eAgreedShownMax))
	}
	files := ""
	if len(shown) > 0 {
		files = fmt.Sprintf(otherTreeFilesFmt, strings.Join(shown, "\n"))
	}
	pushed := ""
	if p, ok := e2eAgreedParkOf(unitID); ok && p.SHA != "" {
		pushed = fmt.Sprintf(otherTreePushedFmt, p.Branch, shortSHA(p.SHA))
	}
	return fmt.Sprintf(otherTreeFmt, len(t.Files), len(differs), len(absent), t.At.UTC().Format("01/02 15:04:05"), pushed, files)
}

// otherAgreedFor: the block the unit's planner was last given (otherAgreedBlock), which the part
// conversations the planner's answer starts are given as they start. 12/13 22:11:33 the driver
// part 49e5d5c1 of uintegration6801c77ff6f7 started with its scope alone and went on to write
// src/model/generate_model.cu, build/generate_cli having agreed in uintegration01529aaa82b9.
var (
	otherAgreedMu  sync.Mutex
	otherAgreedFor = map[string]string{}
)

func registerOtherAgreed(unitID, block string) {
	otherAgreedMu.Lock()
	defer otherAgreedMu.Unlock()
	if block == "" {
		delete(otherAgreedFor, unitID)
		return
	}
	otherAgreedFor[unitID] = block
}

func otherAgreedOf(unitID string) string {
	otherAgreedMu.Lock()
	defer otherAgreedMu.Unlock()
	return otherAgreedFor[unitID]
}

const (
	otherBesideHead = "\n[THIS RUN BESIDE THE INTEGRATION UNITS OF OTHER REFERENCE COMMITS WHOSE END-TO-END RUNS GENERATED THE IMPLEMENTATION'S TOKENS — measured]\n"
	// %[1]s this run's direction, %[2]d its tokens agreeing, %[3].2f its rate
	otherBesideRunFmt = "  this run: %[1]s — %[2]d generated token(s) agreed, at %.2[3]f tok/s\n"
	// %[1]s the repo, %[2]s the commit, %[3]s the unit, %[4]s this run's line, %[5]s the others'
	otherBesideLogFmt = "eval: %[1]s %[2]s: unit %[3]s: %[4]s; beside %[5]s"
)

// otherAgreedBeside: an evaluated run's direction, tokens agreeing and rate, with the other units'
// directions whose tokens agreed and how their programs stand in the run's tree ws ("" when none).
// 12/13 20:17:55 and 20:32:53 uintegration6801c77ff6f7's build/generate_model took in the whole
// model, no token agreeing, at 0.33 and 0.23 tok/s, and the gate's text sent back gave this unit's
// directions alone.
func otherAgreedBeside(ws, key string, tokens int, rate float64, others []otherAgreed) string {
	if len(others) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(otherBesideHead)
	fmt.Fprintf(&b, otherBesideRunFmt, key, tokens, rate)
	for _, o := range others {
		b.WriteString(otherAgreedLine(o))
		b.WriteString(otherProgramsIn(ws, o.Key))
	}
	return b.String()
}

const (
	// %[1]s the lines, %[2]s the macros they define, or otherDefinesNone
	otherDefinesFmt  = " (line %[1]s, defining %[2]s)"
	otherDefinesNone = "no macro"
	// %[1]d the build.sh files naming the program whose lines define no macro
	otherDefinesPlainFmt = "%[1]d build.sh more whose lines naming it define no macro"
)

// scriptDefinesNaming: the lines of the script f under tree that name one of exes outside a comment,
// and the macros those lines define (-DX). 12/14 05:24:37 uintegration6801c77ff6f7's build/generate_cli
// ran without -DBALOON_REAL_MODEL and exited 3; the build.sh of uintegration01529aaa82b9, whose
// generate_cli generated 8 tokens agreeing on 12/11, is in its tree, the dev branch having started
// from einsteinOS/dev-c880662efd.
func scriptDefinesNaming(tree, f string, exes ...string) string {
	body, err := os.ReadFile(filepath.Join(tree, filepath.FromSlash(f)))
	if err != nil {
		return ""
	}
	var nos, defs []string
	seen := map[string]bool{}
	for i, l := range strings.Split(string(body), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue
		}
		hit := false
		for _, exe := range exes {
			hit = hit || namesWord(l, exe)
		}
		if !hit {
			continue
		}
		nos = append(nos, fmt.Sprint(i+1))
		for _, m := range cmdDefineRe.FindAllStringSubmatch(l, -1) {
			if !seen[m[1]] {
				seen[m[1]] = true
				defs = append(defs, m[1])
			}
		}
	}
	if len(nos) == 0 {
		return ""
	}
	if len(nos) > 6 {
		nos = append(nos[:6], "…")
	}
	d := otherDefinesNone
	if len(defs) > 0 {
		d = strings.Join(defs, ", ")
	}
	return fmt.Sprintf(otherDefinesFmt, strings.Join(nos, ", "), d)
}

// otherAgreedListFor: the other units the unit's planner was last given, for the end-to-end runs
// measured while a gate fails (e2e_preview.go), given with their programs as the run's workspace
// holds them. 12/14 05:24:37 and 05:57:07 uintegration6801c77ff6f7's build/generate_cli exited 3 and
// the text sent back held nothing of the run whose tokens agreed in uintegration01529aaa82b9.
var otherAgreedListFor = map[string][]otherAgreed{}

func registerOtherAgreedList(unitID string, others []otherAgreed) {
	otherAgreedMu.Lock()
	defer otherAgreedMu.Unlock()
	if len(others) == 0 {
		delete(otherAgreedListFor, unitID)
		return
	}
	otherAgreedListFor[unitID] = others
}

func otherAgreedListOf(unitID string) []otherAgreed {
	otherAgreedMu.Lock()
	defer otherAgreedMu.Unlock()
	return otherAgreedListFor[unitID]
}
