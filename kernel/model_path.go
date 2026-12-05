package kernel

// model_path.go — which of the model's tensor groups the text it generates is computed through,
// measured from the model's own files.
//
// 11/23 the planner's parts for the integration included visual (the vision encoder: patch_embed,
// 27 blocks, the merger) and mtp (the multi-token-prediction drafter); both were started, at
// 16:58:59 and 17:12:02, beside the parts the generated tokens need, taking the proxy's requests
// and the account's places. The model says which layers its text goes through: its config's
// num_hidden_layers is the count of one layered prefix of its tensors (model.language_model's
// 40 layers), and a tensor under another layered root (model.visual's 27 blocks, mtp's 1 layer)
// is off that path.

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// configInts: every integer value of key anywhere in the config (its nested configs too).
func configInts(c any, key string) []int {
	var out []int
	switch v := c.(type) {
	case map[string]any:
		for k, x := range v {
			if k == key {
				if f, ok := x.(float64); ok {
					out = append(out, int(f))
				}
			}
			out = append(out, configInts(x, key)...)
		}
	case []any:
		for _, x := range v {
			out = append(out, configInts(x, key)...)
		}
	}
	return out
}

// layeredRoots: each tensor prefix that is indexed ("model.language_model.layers.{i}") by its root
// ("model.language_model") and the count of its distinct first indices.
func layeredRoots(ms ModelShape) map[string]int {
	seen := map[string]map[string]bool{}
	for _, g := range ms.TensorGroups() {
		segs := strings.Split(g.Pattern, ".")
		for i, s := range segs {
			if s != "{i}" || i < 1 {
				continue
			}
			root := strings.Join(segs[:i-1], ".")
			if seen[root] == nil {
				seen[root] = map[string]bool{}
			}
			for _, ix := range g.Indices {
				first, _, _ := strings.Cut(ix, ",")
				seen[root][first] = true
			}
			break
		}
	}
	out := map[string]int{}
	for r, ix := range seen {
		out[r] = len(ix)
	}
	return out
}

// ModelPath: the text path's root and the roots off it.
type ModelPath struct {
	TextRoot string   // the layered root whose layers num_hidden_layers counts
	OffRoots []string // the other layered roots, not under the text root nor above it
}

// measureModelPath reads the path from the config and the tensors; empty when no layered root
// matches a num_hidden_layers of the config.
func measureModelPath(ms ModelShape) ModelPath {
	roots := layeredRoots(ms)
	counts := configInts(ms.Config, "num_hidden_layers")
	var p ModelPath
	best := -1
	for r, n := range roots {
		for _, c := range counts {
			if n == c && n > best {
				p.TextRoot, best = r, n
			}
		}
	}
	if p.TextRoot == "" {
		return ModelPath{}
	}
	for r := range roots {
		if r == p.TextRoot || strings.HasPrefix(r, p.TextRoot+".") || strings.HasPrefix(p.TextRoot, r+".") || r == "" {
			continue
		}
		p.OffRoots = append(p.OffRoots, r)
	}
	sort.Strings(p.OffRoots)
	return p
}

// Off: whether a tensor group is off the text path.
func (p ModelPath) Off(pattern string) bool {
	if p.TextRoot != "" && strings.HasPrefix(pattern, p.TextRoot+".") {
		return false
	}
	for _, r := range p.OffRoots {
		if strings.HasPrefix(pattern, r+".") {
			return true
		}
	}
	return false
}

// groupTokens: the names a group is written with (its segments but the index, weight and bias).
func groupTokens(pattern string) []string {
	var out []string
	for _, s := range strings.Split(pattern, ".") {
		switch s {
		case "{i}", "weight", "bias", "model", "":
			continue
		}
		if _, err := strconv.Atoi(s); err == nil {
			continue
		}
		out = append(out, s)
	}
	return out
}

// offPathParts: the parts whose text names tensors off the text path and none on it — a name
// written only in groups off the path, and no name written only in groups on it — each with the
// off-path names it uses.
func offPathParts(ms ModelShape, parts []string) (keep []string, off []string) {
	p := measureModelPath(ms)
	if len(p.OffRoots) == 0 {
		return parts, nil
	}
	on, offs := map[string]bool{}, map[string]bool{}
	for _, g := range ms.TensorGroups() {
		for _, t := range groupTokens(g.Pattern) {
			if p.Off(g.Pattern) {
				offs[t] = true
			} else {
				on[t] = true
			}
		}
	}
	// a piece of a name on the path (attn of self_attn and linear_attn) written alone may be the
	// path's: 11/30 14:04:39 the part prefill_kernels, which named attn, was not started, attn
	// being a whole name only in model.visual's blocks and mtp
	pieces := map[string]bool{}
	for t := range on {
		for _, s := range strings.Split(t, "_") {
			pieces[s] = true
		}
	}
	// a plain word off the path (blocks, attn, proj — no "_", no digit) is a word a part on the
	// path writes too: it names the off path only as a root (visual, mtp). 11/30 21:21:13 the part
	// prefill_chunk was not started, its text naming blocks, a whole name only in model.visual's
	// blocks and mtp
	roots := map[string]bool{}
	for _, r := range p.OffRoots {
		roots[r[strings.LastIndex(r, ".")+1:]] = true
	}
	for t := range offs {
		if !roots[t] && !strings.ContainsAny(t, "_0123456789") {
			pieces[t] = true
		}
	}
	names := func(text string, set, not, skip map[string]bool) []string {
		var out []string
		for t := range set {
			if not[t] || skip[t] {
				continue
			}
			// in any case: 12/01 03:43:26 the part mtp_drafter was started, its text writing
			// "MTP draft layer" and no other name of the model
			if regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_])` + regexp.QuoteMeta(t) + `([^A-Za-z0-9_]|$)`).MatchString(text) {
				out = append(out, t)
			}
		}
		sort.Strings(out)
		return out
	}
	for _, part := range parts {
		offN, onN := names(part, offs, on, pieces), names(part, on, offs, nil)
		// a root's own name (mtp, visual) names the off path where it is a piece of the part's
		// name: 12/01 06:04:37 spec_controller, whose text writes MTP(k) beside none(k) and
		// lookup(k) — the controller choosing among drafts — was not started
		pname, _, _ := strings.Cut(part, ":")
		own := map[string]bool{}
		for _, s := range strings.FieldsFunc(strings.ToLower(pname), func(r rune) bool { return r == '_' || r == '-' || r == ' ' }) {
			own[s] = true
		}
		// a piece of the part's name sharing the root's first three letters is the root's too
		// (vision of vision_encoder, visual): the planner's part vision_encoder, "encodes image
		// and video patches to visual tokens via 27 ViT blocks", is not started
		ownRoot := func(r string) bool {
			if own[r] {
				return true
			}
			if len(r) < 4 {
				return false
			}
			for s := range own {
				if len(s) >= 3 && s[:3] == r[:3] {
					return true
				}
			}
			return false
		}
		var named []string
		for _, t := range offN {
			if !roots[t] || ownRoot(t) {
				named = append(named, t)
			}
		}
		// and the part's name naming the root is the part naming it, its text writing it or
		// not: a stored answer's part "mtp_drafter: multi-token-prediction draft layer — …"
		// named no name of the model in its text
		for r := range roots {
			if ownRoot(r) && !strings.Contains(" "+strings.Join(named, " ")+" ", " "+r+" ") {
				named = append(named, r)
			}
		}
		sort.Strings(named)
		offN = named
		if len(offN) > 0 && len(onN) == 0 {
			name, _, _ := strings.Cut(part, ":")
			off = append(off, fmt.Sprintf("%s (names %s, only in tensors under %s)", strings.TrimSpace(name), strings.Join(offN, " "), strings.Join(p.OffRoots, ", ")))
			continue
		}
		keep = append(keep, part)
	}
	return keep, off
}

// partGlobRe: a name a part's text writes with a trailing *, the name before it.
var partGlobRe = regexp.MustCompile(`(?:^|[^A-Za-z0-9_.])([A-Za-z0-9_]+)\*`)

// unclaimedPathGroups: the tensor groups on the model's text path that no part's text names —
// a group is named when a part writes one of its names (groupTokens) that fewer than half the
// path's groups have ("language_model" and "layers" are every layer's). 11/25 06:01 and 07:47
// the planner's six parts were loader, embed, layer_norm, gdn, qsa and moe, each one sub-layer's
// kernels; none wrote lm_head, and no program of the port went from the last layer to a token.
func unclaimedPathGroups(ms ModelShape, parts []string) []string {
	p := measureModelPath(ms)
	var on []string
	freq := map[string]int{}
	for _, g := range ms.TensorGroups() {
		if p.Off(g.Pattern) {
			continue
		}
		on = append(on, g.Pattern)
		seen := map[string]bool{}
		for _, t := range groupTokens(g.Pattern) {
			if !seen[t] {
				seen[t] = true
				freq[t]++
			}
		}
	}
	// a name written with a trailing * names every name it begins: "in_proj_*" (11/25 the gdn part)
	var globs []string
	for _, part := range parts {
		for _, m := range partGlobRe.FindAllStringSubmatch(part, -1) {
			globs = append(globs, m[1])
		}
	}
	named := map[string]bool{}
	for t := range freq {
		re := regexp.MustCompile(`(^|[^A-Za-z0-9_])` + regexp.QuoteMeta(t) + `([^A-Za-z0-9_]|$)`)
		for _, part := range parts {
			if re.MatchString(part) {
				named[t] = true
				break
			}
		}
		for _, g := range globs {
			if strings.HasPrefix(t, g) {
				named[t] = true
			}
		}
	}
	var out []string
	for _, g := range on {
		var own []string
		for _, t := range groupTokens(g) {
			if freq[t]*2 < len(on) {
				own = append(own, t)
			}
		}
		if len(own) == 0 {
			continue // only names most groups have: what names it cannot be told
		}
		hit := false
		for _, t := range own {
			if named[t] {
				hit = true
				break
			}
		}
		if !hit {
			out = append(out, g)
		}
	}
	sort.Strings(out)
	return out
}
