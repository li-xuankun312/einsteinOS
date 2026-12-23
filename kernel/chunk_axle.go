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
	// one file at a time, so each is counted as accepted or not
	var lines []string
	accepted := 0
	for _, n := range names {
		kind, text := leanGate(dir, []string{n})
		if kind == "" {
			accepted++
			continue
		}
		lines = append(lines, text)
		log.Printf(chunkAxleFailLogFmt, tag, strings.ReplaceAll(text, "\n", " | "))
	}
	log.Printf(chunkAxleLogFmt, tag, len(names), accepted, leanCheckEnvironment)
	text := strings.Join(lines, "\n")
	if accepted == len(names) {
		text = fmt.Sprintf(chunkAxleAllFmt, len(names))
	}
	return fmt.Sprintf(chunkAxleSectionFmt, leanCheckEnvironment, text)
}
