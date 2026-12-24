package kernel

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// A theory chunk's files were stored with their sorry counted and nothing more: no Axle answer
// on them was asked for. 12/23 theorize_chunk_4 (51536d04) could not reach Axle from its
// sandbox, compiled its 10 files with a Lean 4.22.0 it downloaded there — Axle's environment
// being lean-4.35.0 — and its 287 theorems were stored with "chunk_sorry: no sorry in its files"
// and no check of this machine's; dev_proof_preflight reads only the theory's axle_verify
// marker pairs, which the .lean files of a chunk do not hold.

const (
	// %[1]s the chunk, %[2]d files checked, %[3]d accepted
	chunkAxleLogFmt = "chunk_axle: %[1]s: the kernel had Axle (%[4]s) check its %[2]d .lean file(s): %[3]d accepted"
	// %[1]s the chunk, %[2]s the gate's lines
	chunkAxleFailLogFmt = "chunk_axle: %[1]s: %[2]s"
	// the section stored with the chunk's theory: %[1]s the environment, %[2]s the gate's lines
	chunkAxleSectionFmt = "\n\n[THE KERNEL'S AXLE CHECK OF THIS CHUNK'S FILES (%[1]s) — measured]\n%[2]s\n"
	chunkAxleAllFmt     = "all %[1]d file(s) accepted"
)

// chunkAxleCheck has Axle check each of the chunk's .lean files as the verification of a unit's
// Lean does (leanGate), and returns the section stored with the chunk's theory ("" when there is
// no .lean file).
func chunkAxleCheck(tag string, files []chunkFile) string {
	dir, err := os.MkdirTemp("", "einsteinos_chunk_axle_")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(dir)
	var names []string
	for _, f := range files {
		if !strings.HasSuffix(f.Name, ".lean") {
			continue
		}
		name := filepath.Base(f.Name)
		if os.WriteFile(filepath.Join(dir, name), f.Content, 0o644) == nil {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	v := chunkAxleVerdicts(tag, dir, names)
	var lines []string
	for _, n := range names {
		if t, bad := v.fails[n]; bad {
			lines = append(lines, t)
			log.Printf(chunkAxleFailLogFmt, tag, strings.ReplaceAll(t, "\n", " | "))
		}
	}
	accepted := len(names) - len(v.fails)
	log.Printf(chunkAxleLogFmt, tag, len(names), accepted, leanCheckEnvironment)
	text := strings.Join(lines, "\n")
	if accepted == len(names) {
		text = fmt.Sprintf(chunkAxleAllFmt, len(names))
	}
	return fmt.Sprintf(chunkAxleSectionFmt, leanCheckEnvironment, text)
}

// 12/24 00:06 to 00:28 Axle answered none of six attempts on a file of theorize_chunk_9, each
// file after it was tried six times again — 3m20s a file — and five were left unchecked after
// 23 minutes; at 00:14 and 00:22 it answered between them.

const (
	// %[1]s the chunk, %[2]s the file Axle gave no answer on, %[3]d files after it
	chunkAxleDownLogFmt = "chunk_axle: %[1]s: Axle gave no answer on %[2]s — it and the %[3]d file(s) after it are checked once the rest are"
)

// chunkAxleResult: the files Axle did not accept (unproved or unchecked), each with the gate's text.
type chunkAxleResult struct{ fails map[string]string }

// chunkAxleVerdicts checks each file in names one at a time; once Axle gives no answer on one,
// that file and the rest wait, and are checked again after the others, once.
func chunkAxleVerdicts(tag, dir string, names []string) chunkAxleResult {
	r := chunkAxleResult{fails: map[string]string{}}
	var later []string
	for i, n := range names {
		if len(later) > 0 {
			later = append(later, n)
			continue
		}
		kind, text := leanGate(dir, []string{n})
		switch kind {
		case "":
		case GateLeanUnchecked:
			log.Printf(chunkAxleDownLogFmt, tag, n, len(names)-i-1)
			later = append(later, n)
		default:
			r.fails[n] = text
		}
	}
	for _, n := range later {
		if kind, text := leanGate(dir, []string{n}); kind != "" {
			r.fails[n] = text
		}
	}
	return r
}
