package kernel

// theory_program_facts.go — what the theory's modules are as one program: which module's program
// prints the rate tokens are generated at, and which module's program reads the model from files
// another module's programs write. These are relations between modules, read by a theory
// conversation from the reference (the theory stage reads it), answered in lines the kernel reads,
// and written by the kernel into each module's section of the theory, as statements changed after
// verification are (622a6a93). The dev stage reads them there and nowhere else: e56d2ca6 gave dev
// conversations the theory as the only spec, and 11/29 13:30:16 bb7c7129 and a34d1614 had given
// the integration unit src/program/generate.cpp's lines and the .txt/.bin names of
// src/core/weights.cpp read in the dev stage out of the reference's source.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	// %[1]s/%[2]s the reference's theory, %[3]s its commit
	theoryFactsWhereFmt = "参考仓库 %[1]s 在 commit %[2]s 的理论"
	// %[1]d modules
	theoryFactsWhatFmt = "理论有 %[1]d 个模块"
	// %[1]s the bare clone, %[2]s the commit, %[3]s the modules with their files
	theoryFactsContentFmt = "[BARE REPO] %[1]s: git --git-dir=%[1]s show %[2]s:<path>\n" +
		"[MODULES] the theory's modules, each with the reference files it covers:\n%[3]s" +
		"[ANSWER] the kernel reads lines:\n" +
		"'rate: <module>' — the module whose program prints the rate it generates tokens at\n" +
		"'reads: <module> <module>' — the first module's program reads the model from files the second module's programs write\n" +
		"a line naming a module the list does not have is not read.\n"
	// %[1]s the conversation, %[2]s the fact
	theoryFactLineFmt = "PROGRAM FACT (the kernel read it from theory conversation %[1]s): %[2]s\n"
	theoryFactRate    = "this module's program prints the rate it generates tokens at"
	// %[1]s the module whose programs write the files
	theoryFactReadsFmt = "this module's program reads the model from files the programs of module %[1]s write"
	theoryFactsDir     = ".einsteinOS/theory_facts"
)

var (
	theoryFactAnswerRe = regexp.MustCompile(`(?m)^\s*(rate|reads):\s*(\S+)(?:\s+(\S+))?\s*$`)
	// the conversation as the line names it — an id, or "(no id)": 11/30 02:20:52 the facts were
	// written from theory conversation (no id), and from then on no fact line was read back, the
	// conversation's name holding a space — 12/03 11:20:48 the theory of 269288 bytes, its facts
	// written, gave 0 rate programs
	theoryFactInTextRe = regexp.MustCompile(`PROGRAM FACT \(the kernel read it from theory conversation (.+?)\): (.*)`)
	theoryFactReadsRe  = regexp.MustCompile(`^this module's program reads the model from files the programs of module (\S+) write$`)
)

// theoryModule: a module of the theory and the reference files its SOURCES line names.
type theoryModule struct {
	Name    string
	Sources []string
}

// theoryModules: the theory's modules in order, each with its SOURCES.
func theoryModules(theory string) []theoryModule {
	var out []theoryModule
	for _, part := range theoryFileRe.Split(theory, -1) {
		m := theoryModuleRe.FindStringSubmatch(part)
		if m == nil {
			continue
		}
		var srcs []string
		if s := theorySourcesRe.FindStringSubmatch(part); s != nil {
			for _, f := range strings.Split(s[1], ",") {
				if f = strings.TrimSpace(f); f != "" {
					srcs = append(srcs, f)
				}
			}
		}
		out = append(out, theoryModule{Name: m[1], Sources: srcs})
	}
	return out
}

// parseTheoryFacts: the rate and reads lines of an answer that name modules the theory has.
func parseTheoryFacts(answer string, mods []theoryModule) (rate []string, reads [][2]string) {
	has := map[string]bool{}
	for _, m := range mods {
		has[m.Name] = true
	}
	seen := map[string]bool{}
	for _, m := range theoryFactAnswerRe.FindAllStringSubmatch(answer, -1) {
		switch {
		case m[1] == "rate" && has[m[2]] && m[3] == "" && !seen["rate "+m[2]]:
			seen["rate "+m[2]] = true
			rate = append(rate, m[2])
		case m[1] == "reads" && has[m[2]] && has[m[3]] && m[2] != m[3] && !seen["reads "+m[2]+" "+m[3]]:
			seen["reads "+m[2]+" "+m[3]] = true
			reads = append(reads, [2]string{m[2], m[3]})
		}
	}
	return rate, reads
}

// insertTheoryFacts writes each fact into its module's section, after the module's SOURCES line
// (inside its doc comment), and returns the theory and the facts written.
func insertTheoryFacts(theory, conv string, rate []string, reads [][2]string) (string, int) {
	facts := map[string][]string{}
	for _, m := range rate {
		facts[m] = append(facts[m], fmt.Sprintf(theoryFactLineFmt, conv, theoryFactRate))
	}
	for _, r := range reads {
		facts[r[0]] = append(facts[r[0]], fmt.Sprintf(theoryFactLineFmt, conv, fmt.Sprintf(theoryFactReadsFmt, r[1])))
	}
	n := 0
	for m, lines := range facts {
		i := strings.Index(theory, "# MODULE: "+m+"\n")
		if i < 0 {
			continue
		}
		j := strings.Index(theory[i:], "SOURCES:")
		next := strings.Index(theory[i+1:], "# MODULE: ")
		if j < 0 || (next >= 0 && j > next+1) {
			continue
		}
		k := strings.Index(theory[i+j:], "\n")
		if k < 0 {
			continue
		}
		at := i + j + k + 1
		theory = theory[:at] + strings.Join(lines, "") + theory[at:]
		n += len(lines)
	}
	return theory, n
}

// theoryRateModules and theoryModuleReads: the program facts the theory holds, as the dev stage
// reads them.
func theoryProgramFactsIn(theory string) (rate []string, reads [][2]string) {
	for _, part := range theoryFileRe.Split(theory, -1) {
		m := theoryModuleRe.FindStringSubmatch(part)
		if m == nil {
			continue
		}
		for _, f := range theoryFactInTextRe.FindAllStringSubmatch(part, -1) {
			switch fact := strings.TrimSpace(f[2]); {
			case fact == theoryFactRate:
				rate = append(rate, m[1])
			default:
				if r := theoryFactReadsRe.FindStringSubmatch(fact); r != nil {
					reads = append(reads, [2]string{m[1], r[1]})
				}
			}
		}
	}
	return rate, reads
}

// theoryFactsRunner asks a theory conversation; a variable for tests. It returns the answer and
// the conversation's id, "" when no conversation could be forked.
var theoryFactsRunner = func(pid int64, repo, prompt string) (string, string) {
	child, err := ForkWithRole(prompt, ".", "theory_planner")
	if err != nil {
		return "", ""
	}
	Wait(child)
	// the conversation's id is known once it ran: 11/29 14:51:09 read before, it was "(no id)" for
	// fa9e36de
	conv := "(no id)"
	if m := getMeta(child); m != nil && m.ConvID != "" {
		conv = m.ConvID
		RegisterConv(pid, conv, repo, "theory_planner", 0)
		ConvDone(conv, "done")
	}
	return GetResult(child), conv
}

// theoryFactsKey: the cache file of sha's facts for these modules.
func theoryFactsKey(sha string, mods []theoryModule) string {
	var names []string
	for _, m := range mods {
		names = append(names, m.Name)
	}
	sort.Strings(names)
	sum := sha256.Sum256([]byte(strings.Join(names, "\n")))
	return filepath.Join(theoryFactsDir, shortSHA12(sha)+"-"+hex.EncodeToString(sum[:4])+".txt")
}

// withTheoryProgramFacts returns the theory with the program facts written into its modules: read
// from the state branch where an earlier run stored the answer for these modules, else asked of a
// theory conversation and stored there.
func withTheoryProgramFacts(pid int64, repo, sha, theory, devRepo string) string {
	mods := theoryModules(theory)
	if len(mods) == 0 {
		return theory
	}
	if r, _ := theoryProgramFactsIn(theory); len(r) > 0 {
		return theory // written already
	}
	key := theoryFactsKey(sha, mods)
	dir, derr := evalStateDir(devRepo)
	answer, conv, stored := "", "", false
	if derr == nil {
		if b, err := os.ReadFile(filepath.Join(dir, key)); err == nil {
			conv, answer, _ = strings.Cut(string(b), "\n")
			stored = true // asked once for these modules, even when the answer held no fact
		}
	}
	if !stored {
		var list strings.Builder
		for _, m := range mods {
			fmt.Fprintf(&list, "  %s: %s\n", m.Name, strings.Join(m.Sources, " "))
		}
		prompt := Plain(fmt.Sprintf(theoryFactsWhereFmt, repo, short_sha(sha)), fmt.Sprintf(theoryFactsWhatFmt, len(mods)),
			fmt.Sprintf(theoryFactsContentFmt, refBareDir(repo), short_sha(sha), list.String())+DoneInstruction())
		answer, conv = theoryFactsRunner(pid, repo, prompt)
		ran := conv != "" // a fork that never became a conversation is asked again next run
		if !ran {
			conv = "unknown"
		}
		rate, reads := parseTheoryFacts(answer, mods)
		var keep []string
		for _, m := range rate {
			keep = append(keep, "rate: "+m)
		}
		for _, r := range reads {
			keep = append(keep, "reads: "+r[0]+" "+r[1])
		}
		answer = strings.Join(keep, "\n")
		if derr == nil && ran {
			p := filepath.Join(dir, key)
			if os.MkdirAll(filepath.Dir(p), 0o755) == nil && os.WriteFile(p, []byte(conv+"\n"+answer), 0o644) == nil {
				GitCommit(dir, fmt.Sprintf("theory: program facts of %s", shortSHA12(sha)))
				if err := devGitPush(dir, devRepo, devStateBranch, 20); err != nil {
					log.Printf("theory_facts: %s %s: not stored: %v", repo, shortSHA12(sha), err)
				}
			}
		}
	}
	rate, reads := parseTheoryFacts(answer, mods)
	out, n := insertTheoryFacts(theory, conv, rate, reads)
	log.Printf("theory_facts: %s %s: %d program fact(s) written into the theory from theory conversation %s (rate: %s; reads: %d)", repo, shortSHA12(sha), n, conv, strings.Join(rate, " "), len(reads))
	return out
}

// withoutProgramFacts: a module's text less the program-fact lines the kernel wrote into it. 11/29
// 14:51:30 the facts written into generate_driver's section changed its hash, and units
// ub25e8eba7f and u3a5d6ac51e, passed on it, were run again (14:52:50-15:11:24).
func withoutProgramFacts(text string) string {
	if !strings.Contains(text, "PROGRAM FACT (") {
		return text
	}
	return theoryFactLineRe.ReplaceAllString(text, "")
}

var theoryFactLineRe = regexp.MustCompile(`(?m)^PROGRAM FACT \(the kernel read it from theory conversation \S+\): [^\n]*\n`)
