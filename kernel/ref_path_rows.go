package kernel

// ref_path_rows.go — a file of the port at the path of a reference file other units port from.
//
// 12/14 08:42:14 to 08:43:08 the attention part of uintegration6801c77ff6f7 wrote
// src/kernels/cuda/gqa_attn.cu, moe_expert.cu, shared_expert_k.cu and gdn_wrappers.cu, each
// headed "reference kernel", at the paths of the reference's kernel files; at 08:57:17
// kernel_unported held src/kernels/cuda/moe_expert.cu (expert_gate_up_kernel), and its text gave
// the file and the kernel alone.

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// otherRefFileRows: for each reference file the port maps of units other than unitID port from,
// their rows, "<unit> <reference name> → <file> <name>".
func otherRefFileRows(ws, unitID string) map[string][]string {
	maps, _ := filepath.Glob(filepath.Join(ws, filepath.Dir(filepath.FromSlash(PortMapPath("x"))), "*.tsv"))
	sort.Strings(maps)
	out := map[string][]string{}
	for _, m := range maps {
		u := strings.TrimSuffix(filepath.Base(m), ".tsv")
		if u == unitID {
			continue
		}
		for _, e := range readPortMap(ws, u) {
			if e.refFile == "" || strings.Contains(e.refFile, ":") {
				continue
			}
			out[e.refFile] = append(out[e.refFile], fmt.Sprintf("%s %s → %s %s", u, e.refName, e.file, e.name))
		}
	}
	for f := range out {
		sort.Strings(out[f])
	}
	return out
}

const (
	// %[1]s the file, %[2]d rows, %[3]s some of them, %[4]s the held kernels among their reference
	// names (refPathKernelsAmongFmt) or refPathKernelsNone
	refPathRowsFmt = "\n%[1]s is at the path of a reference file: %[2]d row(s) of other units' port maps port from it (%[3]s); of the kernels held in the port's file there, %[4]s"
	// %[1]s the kernels
	refPathKernelsAmongFmt = "%[1]s are reference kernels those rows name"
	refPathKernelsNone     = "none is a reference kernel those rows name"
	refPathRowsShown       = 4
	// %[1]s whose the port's file is in the unit's mirror
	refPathWhoseFmt = "; the port's file there is %[1]s"
)

// mirrorWhoseOf: whose f is in unitID's mirror ("" when the unit has no mirror). 12/14 08:42:30
// src/kernels/cuda/moe_expert.cu was written by the attention part, conversation d5b06566.
func mirrorWhoseOf(unitID, f string) string {
	mirrorUnitsMu.Lock()
	u := mirrorUnits[unitID]
	mirrorUnitsMu.Unlock()
	if u == nil {
		return ""
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.whose(f)
}

// refPathRowsText: for each held file at the path of a reference file other units port from, how
// many rows port from it, a few of them, and which of its held kernels are reference names they give.
func refPathRowsText(unitID string, rows map[string][]string, held map[string][]string, files []string) string {
	var b strings.Builder
	for _, f := range files {
		rs := rows[f]
		if len(rs) == 0 {
			continue
		}
		names := map[string]bool{}
		for _, r := range rs {
			if p := strings.Fields(r); len(p) > 1 {
				names[symbolBase(p[1])] = true
			}
		}
		var among []string
		for _, k := range held[f] {
			if names[symbolBase(k)] {
				among = append(among, k)
			}
		}
		shown := rs
		if len(shown) > refPathRowsShown {
			shown = append(append([]string(nil), shown[:refPathRowsShown]...), fmt.Sprintf("+%d more", len(rs)-refPathRowsShown))
		}
		k := refPathKernelsNone
		if len(among) > 0 {
			k = fmt.Sprintf(refPathKernelsAmongFmt, strings.Join(among, " "))
		}
		fmt.Fprintf(&b, refPathRowsFmt, f, len(rs), strings.Join(shown, "; "), k)
		if w := mirrorWhoseOf(unitID, f); w != "" {
			fmt.Fprintf(&b, refPathWhoseFmt, w)
		}
	}
	return b.String()
}
