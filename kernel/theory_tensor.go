package kernel

// theory_tensor.go — a failed end-to-end run whose output names a tensor of the model is given
// what the theory says of it: the theory's modules whose sections name it, each with the lines
// that do, by module name. The theory is the dev conversations' only spec (e56d2ca6), they read
// it already, and nothing of the reference's source or of the judge's implementation is given.
//
// 12/07 09:09:08 and 11:54:34 build/gen_run12 stopped on its own check of the model's norm weights
// — model.language_model.norm.weight "centred near 1, not 0; the (1+w) fold would double the
// scale", then model.language_model.layers.33.post_attention_layernorm.weight with a mean of
// 0.514 — and no text said what the theory says of those weights, how the theory's norm uses
// them: the runner's guess stood in the theory's place, and the run generated no token.

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
)

var (
	integrationTheoryMu   sync.Mutex
	integrationTheoryText = map[string]string{}
)

// RegisterIntegrationTheory: the theory the integration unit's planner was given, as the dev
// branch holds it (integration_model_plan.go), for what the unit's runs are said against.
func RegisterIntegrationTheory(unitID, theory string) {
	integrationTheoryMu.Lock()
	defer integrationTheoryMu.Unlock()
	if theory == "" {
		delete(integrationTheoryText, unitID)
		return
	}
	integrationTheoryText[unitID] = theory
}

func registeredTheory(unitID string) string {
	integrationTheoryMu.Lock()
	defer integrationTheoryMu.Unlock()
	return integrationTheoryText[unitID]
}

const (
	theoryTensorsMax      = 3 // tensors of an output looked up at most
	theoryTensorModsMax   = 4 // modules given for one tensor at most
	theoryTensorLinesMax  = 8 // lines given for one module at most
	theoryTensorLineChars = 200
	theoryTensorWordMin   = 4 // a word of a tensor's name shorter than this is not looked for alone
	// %[1]d the theory's size, %[2]s the tensors
	theoryTensorFmt = "\n[WHAT THE THEORY SAYS OF THE TENSOR(S) THE RUN'S OUTPUT NAMES — measured from the theory on the dev branch, %[1]d bytes, by module]\n%[2]s"
	// %[1]s the tensor, %[2]s the word looked for
	theoryTensorHeadFmt = "  %[1]s — the theory's lines naming %[2]q:\n"
	// %[1]s the module, %[2]d lines naming it, %[3]s them
	theoryTensorModFmt = "    module %[1]s, %[2]d line(s):\n%[3]s"
	// %[1]s the line
	theoryTensorLineFmt = "      %[1]s\n"
	// %[1]d more modules
	theoryTensorMoreModsFmt = "    … %[1]d more module(s)\n"
	// %[1]s the tensor, %[2]s the words looked for
	theoryTensorNoneFmt = "  %[1]s — no line of the theory names any of %[2]s\n"
)

// tensorNameWords: what a tensor is looked for under in the theory, the most particular first —
// the component that names it (before .weight or .bias) whole, its words joined, then each of its
// words of theoryTensorWordMin or more, the longest first; compared with underscores dropped and
// case folded, so post_attention_layernorm finds postAttentionLayernorm.
func tensorNameWords(tensor string) []string {
	parts := strings.Split(tensor, ".")
	leaf := parts[len(parts)-1]
	if (leaf == "weight" || leaf == "bias") && len(parts) > 1 {
		leaf = parts[len(parts)-2]
	}
	seen := map[string]bool{}
	var out []string
	add := func(w string) {
		w = foldName(w)
		if w != "" && !seen[w] {
			seen[w] = true
			out = append(out, w)
		}
	}
	add(leaf)
	words := strings.Split(leaf, "_")
	sort.SliceStable(words, func(i, j int) bool { return len(words[i]) > len(words[j]) })
	for _, w := range words {
		if len(w) >= theoryTensorWordMin {
			add(w)
		}
	}
	return out
}

func foldName(s string) string {
	return strings.ToLower(strings.ReplaceAll(s, "_", ""))
}

// theoryLinesNaming: per module of the theory, its lines whose folded text holds word, the
// modules in the theory's order.
func theoryLinesNaming(theory, word string) (mods []string, lines map[string][]string) {
	lines = map[string][]string{}
	for _, part := range theoryFileRe.Split(theory, -1) {
		m := theoryModuleRe.FindStringSubmatch(part)
		if m == nil {
			continue
		}
		body := part
		if i := strings.Index(body, "\n"); i >= 0 {
			body = body[i+1:] // the rest of the "## FILE: " line, the section's file, is no line of it
		}
		for _, l := range strings.Split(body, "\n") {
			t := strings.TrimSpace(l)
			if t == "" || theoryModuleRe.MatchString(t) || theorySourcesRe.MatchString(t) {
				continue
			}
			if strings.Contains(foldName(t), word) {
				if len(lines[m[1]]) == 0 {
					mods = append(mods, m[1])
				}
				lines[m[1]] = append(lines[m[1]], t)
			}
		}
	}
	return mods, lines
}

// theoryTensorText: for the tensors of the model the output names, what the theory says of each
// — the first of its words some line of the theory names, and the modules whose lines do, the
// ones with the most such lines first; "" when the output names no tensor or no theory is known.
func theoryTensorText(theory, out string, tensors []string) string {
	if theory == "" {
		return ""
	}
	named := outputTensors(out, tensors)
	if len(named) == 0 {
		return ""
	}
	var b strings.Builder
	for _, t := range named {
		words := tensorNameWords(t)
		found := false
		for _, w := range words {
			mods, lines := theoryLinesNaming(theory, w)
			if len(mods) == 0 {
				continue
			}
			found = true
			sort.SliceStable(mods, func(i, j int) bool { return len(lines[mods[i]]) > len(lines[mods[j]]) })
			b.WriteString(fmt.Sprintf(theoryTensorHeadFmt, t, w))
			for i, m := range mods {
				if i == theoryTensorModsMax {
					b.WriteString(fmt.Sprintf(theoryTensorMoreModsFmt, len(mods)-i))
					break
				}
				var ls strings.Builder
				for j, l := range lines[m] {
					if j == theoryTensorLinesMax {
						ls.WriteString(fmt.Sprintf(theoryTensorLineFmt, fmt.Sprintf("… %d more", len(lines[m])-j)))
						break
					}
					ls.WriteString(fmt.Sprintf(theoryTensorLineFmt, truncStr(l, theoryTensorLineChars)))
				}
				b.WriteString(fmt.Sprintf(theoryTensorModFmt, m, len(lines[m]), ls.String()))
			}
			break
		}
		if !found {
			var q []string
			for _, w := range words {
				q = append(q, fmt.Sprintf("%q", w))
			}
			b.WriteString(fmt.Sprintf(theoryTensorNoneFmt, t, strings.Join(q, ", ")))
		}
	}
	return fmt.Sprintf(theoryTensorFmt, len(theory), b.String())
}

// integrationTheoryTensorText: theoryTensorText for an integration unit's run, against the theory
// its planner was given and the tensors of the model at modelDir.
func integrationTheoryTensorText(unitID, out, modelDir string) string {
	theory := registeredTheory(unitID)
	if theory == "" || modelDir == "" {
		return ""
	}
	ms, err := modelShapeOf(modelDir)
	if err != nil {
		return ""
	}
	names := make([]string, 0, len(ms.Tensors))
	for _, t := range ms.Tensors {
		names = append(names, t.Name)
	}
	return theoryTensorText(theory, out, names)
}

var tensorNameCharRe = regexp.MustCompile(`[A-Za-z0-9_]`)

// outputTensors: the tensors of names the output names as whole names, in the order the output
// first names them, at most theoryTensorsMax.
func outputTensors(out string, names []string) []string {
	type at struct {
		name string
		pos  int
	}
	nameChar := func(i int) bool { return i >= 0 && i < len(out) && tensorNameCharRe.MatchString(out[i:i+1]) }
	var found []at
	for _, n := range names {
		for from := 0; ; {
			i := strings.Index(out[from:], n)
			if i < 0 {
				break
			}
			i += from
			end := i + len(n)
			before := i == 0 || !(nameChar(i-1) || out[i-1] == '.')
			after := !nameChar(end) && !(end < len(out) && out[end] == '.' && nameChar(end+1))
			if before && after {
				found = append(found, at{n, i})
				break
			}
			from = i + 1
		}
	}
	sort.SliceStable(found, func(a, b int) bool { return found[a].pos < found[b].pos })
	var res []string
	for _, f := range found {
		if len(res) == theoryTensorsMax {
			break
		}
		res = append(res, f.name)
	}
	return res
}

// e2eGateTheory: e2eGate, a failed run's text followed by what the theory says of the tensors its
// output names.
func e2eGateTheory(unitID string, br EvalBenchRun) (string, string) {
	k, t := e2eGate(br)
	if k == "integration_e2e_failed" {
		t += integrationTheoryTensorText(unitID, br.Tail, evalModel())
	}
	return k, t
}
