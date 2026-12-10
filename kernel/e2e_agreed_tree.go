package kernel

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// The integration unit's last verification whose end-to-end run generated the tokens the model's
// implementation generates, and what the unit's files hold now that it did not. 12/09 15:25:16 and
// 15:57:48 generate_cli's 8 tokens were Qwen3_5MoeForCausalLM's at 5.32 and 5.28 tok/s, both held
// by kernel_unported; the attn and moe parts then rewrote src/driver/q35_attn.cu and
// src/kernels/gpu/moe_bf16_layer.cu for the port map's rows and a selftest, and the seven
// verifications of 16:15 to 17:16 all failed to compile, with nothing saying a tree whose tokens
// agreed had come before them.

// e2eAgreedTree: the files of the verification whose tokens agreed, and when it was.
type e2eAgreedTree struct {
	At    time.Time
	Files map[string]string // path → contents, as the mirror held them
}

var (
	e2eAgreedMu sync.Mutex
	e2eAgreedBy = map[string]e2eAgreedTree{}
)

// noteE2EAgreedTree keeps the unit's files as a verification whose tokens agreed saw them.
func noteE2EAgreedTree(unitID string, files map[string]string, at time.Time) {
	kept := make(map[string]string, len(files))
	for f, c := range files {
		kept[f] = c
	}
	e2eAgreedMu.Lock()
	e2eAgreedBy[unitID] = e2eAgreedTree{At: at, Files: kept}
	e2eAgreedMu.Unlock()
}

func e2eAgreedTreeOf(unitID string) (e2eAgreedTree, bool) {
	e2eAgreedMu.Lock()
	defer e2eAgreedMu.Unlock()
	t, ok := e2eAgreedBy[unitID]
	return t, ok
}

const (
	// %[1]s when that verification was, %[2]d the files apart, %[3]s them
	e2eAgreedSinceFmt = "\n[THE UNIT'S LAST TREE WHOSE TOKENS WERE THE IMPLEMENTATION'S, AND WHAT DIFFERS FROM IT NOW — measured from the mirror]\nthe end-to-end run of the verification at %[1]s generated the tokens Qwen3_5MoeForCausalLM generates; %[2]d file(s) of the unit differ from the tree it ran on:\n%[3]s\n"
	// %[1]s the file, %[2]d lines in, %[3]d lines out
	e2eAgreedFileFmt = "  %[1]s: %[2]d line(s) put in, %[3]d taken out since"
	// %[1]s the file
	e2eAgreedAddedFmt   = "  %[1]s: written since, the tree whose tokens agreed had no such file"
	e2eAgreedRemovedFmt = "  %[1]s: taken out since, the tree whose tokens agreed held it"
	e2eAgreedShownMax   = 12
)

// e2eAgreedSince: what the unit's files hold now that the last tree whose tokens agreed did not
// ("" when no such tree, or the files are its own). The lines are counted, not shown: the files
// are the unit's own and the conversation can read them.
func e2eAgreedSince(unitID string, now map[string]string) string {
	t, ok := e2eAgreedTreeOf(unitID)
	if !ok {
		return ""
	}
	var apart []string
	for f, c := range now {
		was, had := t.Files[f]
		switch {
		case !had:
			apart = append(apart, fmt.Sprintf(e2eAgreedAddedFmt, f))
		case was != c:
			in, out := lineDelta(was, c)
			apart = append(apart, fmt.Sprintf(e2eAgreedFileFmt, f, in, out))
		}
	}
	for f := range t.Files {
		if _, has := now[f]; !has {
			apart = append(apart, fmt.Sprintf(e2eAgreedRemovedFmt, f))
		}
	}
	if len(apart) == 0 {
		return ""
	}
	sort.Strings(apart)
	shown := apart
	if len(shown) > e2eAgreedShownMax {
		shown = append(append([]string(nil), shown[:e2eAgreedShownMax]...), fmt.Sprintf("  (+%d more)", len(apart)-e2eAgreedShownMax))
	}
	return fmt.Sprintf(e2eAgreedSinceFmt, t.At.Format("15:04:05"), len(apart), strings.Join(shown, "\n"))
}
