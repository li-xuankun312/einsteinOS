package kernel

// eval_e2e_rate.go — the end-to-end rate is the kernel's measurement, not a number printed.
//
// 11/20 19:42 to 11/21 03:01 the integration's e2e.sh (df250df, cb0950d, cbb5dc6) printed
// "prefill: … tok/s" and "decode: … tok/s" from a formula: a shared-expert kernel's
// milliseconds / 8 × (hidden / 2560) × layers / 0.10 for decode, and decode × 30 for prefill.
// The kernel took them as the port's rates. The rate is now measured on the process that ran
// the port on the model: the tokens it generated (the ids the run prints, which the
// correctness gate checks against the model's own implementation) over the time the watcher
// saw that process running. What the script prints is kept beside it, and judged by nothing.

import (
	"fmt"
	"sort"
	"strings"
)

// e2eMeasuredLabel: the label of the rate the kernel measures.
const e2eMeasuredLabel = "end-to-end generated, measured by the kernel"

const (
	gateE2ERateUnmeasuredFmt = "integration_e2e_unmeasured: the kernel measured no rate of %[1]s: %[2]s; output: %[3]s"
	e2eRateNoLoaderWhy       = "no process of the workspace ran ported kernels on the weights"
	e2eRateNoTokensWhy       = "it printed no generated token ids (\"generated: …\")"
	e2eRateNoTimeWhy         = "the port's loading process was not seen running for any time"
	// %[1]d the runner's pid, %[2]s its command line, %[3]s the processes that printed ids
	e2eRateOthersTokensWhy = "the process that ran the port on the model (pid %[1]d, %[2]s) printed no generated token ids (\"generated: …\"); the ids in the output were printed by: %[3]s"
	// %[1]d pid, %[2]s its executable, %[3]s its command line, %[4]s the lines' kinds
	e2eTokensByFmt = "pid %[1]d %[2]s (%[3]s): %[4]s"
)

// e2eRunnerTokens: the prompt and generated ids the runner printed (the probe's out lines of
// its pid). Without the probe's lines (an older probe log, a test) the run's output is read.
func e2eRunnerTokens(br EvalBenchRun, perUnit map[string][]string) (prompt, generated []int) {
	if br.TokensBy == nil {
		return br.PromptIDs, br.GeneratedIDs
	}
	r, ok := e2eRunner(br, perUnit)
	if !ok {
		return nil, nil
	}
	return e2eTokens(strings.Join(br.TokensBy[r.PID], "\n"))
}

func e2eRunnerLogits(br EvalBenchRun, perUnit map[string][]string) [][2]float64 {
	if br.TokensBy == nil {
		return br.PortLogits
	}
	r, ok := e2eRunner(br, perUnit)
	if !ok {
		return nil
	}
	return e2eLogits(strings.Join(br.TokensBy[r.PID], "\n"))
}

func e2eRunnerHidden(br EvalBenchRun, perUnit map[string][]string) []HiddenValue {
	if br.TokensBy == nil {
		return br.PortHidden
	}
	r, ok := e2eRunner(br, perUnit)
	if !ok {
		return nil
	}
	return e2eHidden(strings.Join(br.TokensBy[r.PID], "\n"))
}

func e2eRunnerLines(br EvalBenchRun, perUnit map[string][]string) ([][][2]float64, [][]HiddenValue) {
	if br.TokensBy == nil {
		return br.PortLogitsBy, br.PortHiddenBy
	}
	r, ok := e2eRunner(br, perUnit)
	if !ok {
		return nil, nil
	}
	out := strings.Join(br.TokensBy[r.PID], "\n")
	return e2eLogitsAll(out), e2eHiddenAll(out)
}

// e2eTokenPrinters: the processes that printed token lines, one entry each.
func e2eTokenPrinters(br EvalBenchRun) string {
	var pids []int
	for pid := range br.TokensBy {
		pids = append(pids, pid)
	}
	sort.Ints(pids)
	exe := map[int]E2ELoader{}
	for _, l := range br.Loaders {
		exe[l.PID] = l
	}
	var out []string
	for _, pid := range pids {
		var kinds []string
		for _, l := range br.TokensBy[pid] {
			kinds = append(kinds, strings.TrimSpace(strings.SplitN(l, ":", 2)[0])+":")
		}
		out = append(out, fmt.Sprintf(e2eTokensByFmt, pid, exe[pid].Exe, exe[pid].Cmdline, strings.Join(kinds, " ")))
	}
	if len(out) == 0 {
		return "no process"
	}
	return strings.Join(out, "; ")
}

// e2eMeasureRate: the rate of the port's process that ran the model (e2eRunner: it read the
// weights and launched, itself, a kernel of every unit of perUnit) — the generated tokens over
// the time it was seen running — or why there is none.
func e2eMeasureRate(br EvalBenchRun, perUnit map[string][]string) (Metric, string) {
	r, ok := e2eRunner(br, perUnit)
	switch {
	case !ok:
		return Metric{}, e2eRateNoLoaderWhy
	case len(br.GeneratedIDs) == 0 && len(br.TokensBy) > 0:
		return Metric{}, fmt.Sprintf(e2eRateOthersTokensWhy, r.PID, r.Cmdline, e2eTokenPrinters(br))
	case len(br.GeneratedIDs) == 0:
		return Metric{}, e2eRateNoTokensWhy
	}
	if n, span, _ := e2eTokenSpan(br, r.PID); n > 0 && span > 0 {
		return Metric{Label: e2eMeasuredLabel, Value: float64(n) / span, Unit: "tok/s", Better: "higher"}, ""
	}
	secs := r.Seconds
	if secs <= 0 {
		secs = procWatchTick.Seconds() // seen once: it ran for less than one tick
	}
	return Metric{Label: e2eMeasuredLabel, Value: float64(len(br.GeneratedIDs)) / secs, Unit: "tok/s", Better: "higher"}, ""
}

// The rate is measured between the runner's token lines, not over the life of its process.
// 12/07 05:54:38 the kernel's rate of build/gen_run12 was 0.584 tok/s: its 8 generated tokens
// over the 13.7 s the process was seen running, the 66.97 GiB of the model it read in that time
// among them — a measure of the loading more than of the generating.

// e2eTokenKinds: the token lines a runner prints a line of per generated token, in the order
// they are taken: "logits:" and "hidden:" lines are read the k-th as generated token k's
// (eval_e2e.go), a "generated:" line as the ids it holds
var e2eTokenKinds = []string{"logits", "hidden", "generated"}

// e2eTimedTokenLines: the runner pid's token lines of kind that have a time, as the times and the
// tokens each holds — a line the process wrote with no kernel launched since the line of the kind
// before it taken out (its probe's count of launches the same as that line's), and how many were
// taken out. A line generated is one a forward pass ran before; lines printed together after the
// generating are not: 12/17 16:11:45 build/generate_model's 64 "hidden:" lines, printed after its
// decode loop had generated every token, were 0.61 ms apart end to end, and the kernel measured
// 102830.62 tok/s between them. A line whose count is not known (-1) is kept as it was.
func e2eTimedTokenLines(br EvalBenchRun, pid int, k string) (ts []int64, ns []int, untimed int) {
	lines, at, launched := br.TokensBy[pid], br.TokensAt[pid], br.TokensLaunched[pid]
	last := int64(-1)
	for i, l := range lines {
		if i >= len(at) || at[i] <= 0 {
			continue
		}
		head := strings.TrimSpace(strings.SplitN(l, ":", 2)[0])
		if head != k || !strings.Contains(l, ":") {
			continue
		}
		c := int64(-1)
		if i < len(launched) {
			c = launched[i]
		}
		if c >= 0 && last >= 0 && c == last {
			untimed++
			continue
		}
		if c >= 0 {
			last = c
		}
		n := 1
		if k == "generated" {
			_, gen := e2eTokens(l)
			n = len(gen)
		}
		ts = append(ts, at[i])
		ns = append(ns, n)
	}
	return ts, ns, untimed
}

// e2eTokenSpan: of the kind of token line the runner pid wrote most often with a time, a kernel
// launched before each (at least two), the tokens generated after its first such line and the
// seconds from that line to its last, and the kind; 0 when no kind has two such lines.
func e2eTokenSpan(br EvalBenchRun, pid int) (tokens int, seconds float64, kind string) {
	best := 0
	for _, k := range e2eTokenKinds {
		ts, ns, _ := e2eTimedTokenLines(br, pid, k)
		if len(ts) < 2 || len(ts) <= best {
			continue
		}
		after := 0
		for _, n := range ns[1:] {
			after += n
		}
		if span := float64(ts[len(ts)-1]-ts[0]) / 1e9; after > 0 && span > 0 {
			best, tokens, seconds, kind = len(ts), after, span, k
		}
	}
	return tokens, seconds, kind
}

const (
	// %[1]d tokens, %[2]s seconds, %[3]s the kind of line, %[4]d lines, %[5]s the process's time
	e2eRateSpanFmt = "over the %[2]s between the runner's first and last \"%[3]s:\" line (%[4]d lines, %[1]d token(s) generated after the first); its process was seen running %[5]s"
	// %[1]d tokens, %[2]s seconds, %[3]s how many token lines with a time it wrote, and of one kind
	// at most how many with a kernel launched since the one before them (e2eTimedTokenLines)
	e2eRateLifeFmt = "over the %[2]s its process was seen running, its loading of the model among them — it wrote %[3]s: fewer than 2, so no time between its tokens was measured"
	// %[1]d lines with a time, %[2]d of one kind at most with a kernel launched before each
	e2eRateLifeLinesFmt = "%[1]d token line(s) with a time, of one kind at most %[2]d with a kernel launched since the one before it"
	// %[1]d lines, %[2]s the kind, %[3]d the launches the probe counted at the first of them
	e2eRateUntimedFmt = "; %[1]d of its \"%[2]s:\" lines were written with no kernel launched since the one before them (%[3]d launches counted at each), printed after the tokens they stand for were generated, and are not timed"
)

// e2eRateHow: over what time the kernel's rate was measured.
func e2eRateHow(br EvalBenchRun, perUnit map[string][]string) string {
	r, ok := e2eRunner(br, perUnit)
	if !ok {
		return ""
	}
	life := fmt.Sprintf("%.3g s", r.Seconds)
	untimed := e2eUntimedTokenLines(br, r.PID)
	if n, span, kind := e2eTokenSpan(br, r.PID); n > 0 {
		ts, _, _ := e2eTimedTokenLines(br, r.PID, kind)
		lines := len(ts)
		return fmt.Sprintf(e2eRateSpanFmt, n, fmt.Sprintf("%.3g s", span), kind, lines, life) + untimed
	}
	// 12/21 16:41:28 "it wrote 130 token line(s) with a time, fewer than 2 of one kind": 64 of
	// them were "logits:" lines, none with a kernel launched between them — the count is of the
	// lines the rate could be timed between
	timed, most := 0, 0
	for _, t := range br.TokensAt[r.PID] {
		if t > 0 {
			timed++
		}
	}
	for _, k := range e2eTokenKinds {
		if ts, _, _ := e2eTimedTokenLines(br, r.PID, k); len(ts) > most {
			most = len(ts)
		}
	}
	return fmt.Sprintf(e2eRateLifeFmt, len(br.GeneratedIDs), life, fmt.Sprintf(e2eRateLifeLinesFmt, timed, most)) + untimed
}

// e2eRateCounted: the probe counted kernel launches at one or more of the runner's token lines.
func e2eRateCounted(br EvalBenchRun, perUnit map[string][]string) bool {
	r, ok := e2eRunner(br, perUnit)
	if !ok {
		return false
	}
	for _, c := range br.TokensLaunched[r.PID] {
		if c >= 0 {
			return true
		}
	}
	return false
}

// e2eUntimedTokenLines: for the kind of token line the runner pid wrote most of with no kernel
// launched since the line before them, how many and the launches counted — "" when none.
func e2eUntimedTokenLines(br EvalBenchRun, pid int) string {
	most, kind := 0, ""
	for _, k := range e2eTokenKinds {
		if _, _, n := e2eTimedTokenLines(br, pid, k); n > most {
			most, kind = n, k
		}
	}
	if most == 0 {
		return ""
	}
	var count int64
	for i, l := range br.TokensBy[pid] {
		if i < len(br.TokensLaunched[pid]) && strings.TrimSpace(strings.SplitN(l, ":", 2)[0]) == kind {
			count = br.TokensLaunched[pid][i]
		}
	}
	return fmt.Sprintf(e2eRateUntimedFmt, most, kind, count)
}

// e2eRateGate: the run has the kernel's measured rate.
func e2eRateGate(br EvalBenchRun) (kind, text string) {
	for _, m := range br.Metrics {
		if m.Label == e2eMeasuredLabel {
			return "", ""
		}
	}
	why := br.RateWhy
	if strings.TrimSpace(why) == "" {
		why = e2eRateNoLoaderWhy
	}
	return "integration_e2e_unmeasured", fmt.Sprintf(gateE2ERateUnmeasuredFmt, br.Bench.File, why, br.Tail)
}

// e2eRateLifeSeconds: the seconds e2eMeasureRate measured the rate over when it measured it over
// the runner's life — no kind of token line written twice with a time — and 0 when between token
// lines. 12/14 15:40:26 to 18:00:42 the integration unit's rate was measured over 20 to 23 s, the
// model's 15 s of loading among them, each time.
func e2eRateLifeSeconds(br EvalBenchRun, perUnit map[string][]string) float64 {
	r, ok := e2eRunner(br, perUnit)
	if !ok {
		return 0
	}
	if n, span, _ := e2eTokenSpan(br, r.PID); n > 0 && span > 0 {
		return 0
	}
	if r.Seconds <= 0 {
		return procWatchTick.Seconds()
	}
	return r.Seconds
}
