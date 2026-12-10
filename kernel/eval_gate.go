package kernel

// eval_gate.go — the integration unit passes only when, on this machine, the port does at
// least what the reference itself does on its own benchmarks at the same commit, and at
// least what the port did at the commit integrated before. Both sides are the kernel's
// measurements of code from outside the pipeline; there is no threshold anyone picked, only
// "not worse" in the direction the unit gives.

import (
	"fmt"
	"strings"
)

const (
	gateEvalMissingFmt   = "integration_metric_missing: %[1]s printed %[2]q (%[3]s) and the port's run of the same benchmark did not"
	gateEvalBelowRefFmt  = "integration_below_reference: %[1]q: the port %[2]g %[3]s, the reference built and run on this machine %[4]g %[3]s (%[5]s is better)"
	gateEvalRegressedFmt = "integration_regressed: %[1]q: the port %[2]g %[3]s, at the integration of %[4]s it was %[5]g %[3]s (%[6]s is better)"
	evalSourceReference  = "the reference at this commit"
	evalSourcePrevFmt    = "the port at the integration of %[1]s"
	evalSourcePrevE2EFmt = "the port's end-to-end run at the integration of %[1]s"
)

const (
	// %[1]s when the kept run was verified
	evalSourceBestFmt = "the unit's fastest end-to-end run whose tokens were the implementation's, at the verification of %[1]s"
	// %[1]q the label, %[2]g the port, %[3]s the unit, %[4]s when the kept run was, %[5]g its rate, %[6]g the share
	gateEvalBelowBestFmt = "integration_below_best: %[1]q: the port %[2]g %[3]s, the unit's fastest run whose tokens were the implementation's (the verification of %[4]s) %[5]g %[3]s — more than %[6]g%% slower"
)

// evalAgainstBest: when nothing else was compared, the end-to-end run's rate against the unit's
// kept tree whose tokens agreed (e2e_agreed_tree.go) — the fastest the unit has run while
// generating the implementation's tokens. Worse when more than directionRateShare slower, the
// share the direction's progress is measured by. ok: there was such a tree, with a rate, and the
// run a rate the kernel measured. 12/10 02:52:06 to 05:26:33 the evaluations' runs generated the
// implementation's tokens and were compared with nothing outside the pipeline: the reference ships
// no benchmark that runs here and no published number was found comparable.
func evalAgainstBest(unitID string, br EvalBenchRun) (c EvalComparison, kind, text string, ok bool) {
	t, had := e2eAgreedTreeOf(unitID)
	if !had || t.Rate <= 0 {
		return c, "", "", false
	}
	var port *Metric
	for i := range br.Metrics {
		if br.Metrics[i].Label == e2eMeasuredLabel {
			port = &br.Metrics[i]
		}
	}
	if port == nil || port.Value <= 0 {
		return c, "", "", false
	}
	at := t.At.Format("01/02 15:04:05")
	other := Metric{Label: e2eMeasuredLabel, Value: t.Rate, Unit: port.Unit, Better: "higher"}
	worse := port.Value < t.Rate*(1-directionRateShare)
	c = EvalComparison{Source: fmt.Sprintf(evalSourceBestFmt, at), Port: *port, Other: &other, Worse: worse}
	if worse {
		return c, "integration_below_best", fmt.Sprintf(gateEvalBelowBestFmt, port.Label, port.Value, port.Unit, at, t.Rate, directionRateShare*100), true
	}
	return c, "", "", true
}

// evalBestAgain: the times an end-to-end run slower than the unit's fastest is run again, its
// fastest run compared — the rate of 8 tokens over a second and a half moves by more than the
// share between two runs of the same code: 12/10 07:02:15 a tree differing from the kept one in its
// port map alone ran at 5.12 tok/s, the kept one's run at 05:26:12 5.29.
const evalBestAgain = 2

// %[1]s the rates of the runs, in order
const evalBestRunsFmt = " (the run of e2e.sh, run %[2]d time(s) more as slower than that: %[1]s tok/s; the fastest whose generated tokens are the first run's is compared)"

// evalBestOfRuns: first and up to n runs more by again, stopping at one not slower than the unit's
// fastest by evalAgainstBest; the fastest whose generated tokens are first's (judged on first),
// and every run's rate in order.
func evalBestOfRuns(unitID string, first EvalBenchRun, again func() EvalBenchRun, n int) (EvalBenchRun, []float64) {
	best, rates := first, []float64{e2eRateOf(first)}
	same := func(a, b []int) bool {
		if len(a) != len(b) || len(a) == 0 {
			return false
		}
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	}
	for i := 0; i < n; i++ {
		if _, k, _, ok := evalAgainstBest(unitID, best); !ok || k == "" {
			break
		}
		br := again()
		r := e2eRateOf(br)
		rates = append(rates, r)
		if same(br.GeneratedIDs, first.GeneratedIDs) && r > e2eRateOf(best) {
			best = br
		}
	}
	return best, rates
}

func evalKey(label, unit string) string { return evalLabel(label) + "|" + unit }

func evalWorse(port, other float64, better string) bool {
	if better == "lower" {
		return port > other
	}
	return port < other
}

// evalGate judges rec against the reference's numbers in it and the previous record (nil for
// the first integrated commit). mask maps the reference's labels to the names the port uses.
func evalGate(rec EvalRecord, prev *EvalRecord, mask func(string) string) (kind, text string) {
	kind, text, _ = evalGateCompared(rec, prev, mask)
	return kind, text
}

// evalGateCompared is evalGate with the comparisons it made, each kept in the record: 11/09
// and 11/10 both records said "compared": null — what the verdict had been set against
// could not be read from the record at all.
func evalGateCompared(rec EvalRecord, prev *EvalRecord, mask func(string) string) (kind, text string, done []EvalComparison) {
	compared := func(source string, port, other Metric) {
		o := other
		done = append(done, EvalComparison{Source: source, Port: port, Other: &o, Worse: evalWorse(port.Value, other.Value, other.Better)})
	}
	dev := map[string]Metric{}
	for _, m := range rec.Dev.Metrics() {
		dev[evalKey(m.Label, m.Unit)] = m
	}
	var kinds, texts []string
	fail := func(k, t string) { kinds = append(kinds, k); texts = append(texts, t) }
	for _, r := range rec.Reference.Metrics() {
		label := mask(r.Label)
		d, ok := dev[evalKey(label, r.Unit)]
		if ok {
			compared(evalSourceReference, d, r)
		}
		switch {
		case !ok:
			fail("integration_metric_missing", fmt.Sprintf(gateEvalMissingFmt, evalSourceReference, label, r.Unit))
		case evalWorse(d.Value, r.Value, r.Better):
			fail("integration_below_reference", fmt.Sprintf(gateEvalBelowRefFmt, label, d.Value, r.Unit, r.Value, r.Better))
		}
	}
	if prev != nil {
		// the end-to-end rates against the previous integration's: 11/10 23:33 commit
		// e5509707's run (57.50 / 11.19 tok/s) was never set against 6801c77f's (57.54 /
		// 11.20) — only the port's benchmarks were, and there were none
		e2e := map[string]Metric{}
		for _, m := range rec.E2E.Metrics {
			e2e[evalKey(m.Label, m.Unit)] = m
		}
		for _, p := range prev.E2E.Metrics {
			if p.Label != e2eMeasuredLabel {
				continue // a rate an earlier run's script printed is judged by nothing (eval_e2e_rate.go)
			}
			d, ok := e2e[evalKey(p.Label, p.Unit)]
			if ok {
				compared(fmt.Sprintf(evalSourcePrevE2EFmt, shortSHA(prev.RefSHA)), d, p)
			}
			switch {
			case !ok:
				fail("integration_metric_missing", fmt.Sprintf(gateEvalMissingFmt, fmt.Sprintf(evalSourcePrevE2EFmt, shortSHA(prev.RefSHA)), p.Label, p.Unit))
			case evalWorse(d.Value, p.Value, p.Better):
				fail("integration_regressed", fmt.Sprintf(gateEvalRegressedFmt, p.Label, d.Value, p.Unit, shortSHA(prev.RefSHA), p.Value, p.Better))
			}
		}
		for _, p := range prev.Dev.Metrics() {
			d, ok := dev[evalKey(p.Label, p.Unit)]
			if ok {
				compared(fmt.Sprintf(evalSourcePrevFmt, shortSHA(prev.RefSHA)), d, p)
			}
			switch {
			case !ok:
				fail("integration_metric_missing", fmt.Sprintf(gateEvalMissingFmt, fmt.Sprintf(evalSourcePrevFmt, shortSHA(prev.RefSHA)), p.Label, p.Unit))
			case evalWorse(d.Value, p.Value, p.Better):
				fail("integration_regressed", fmt.Sprintf(gateEvalRegressedFmt, p.Label, d.Value, p.Unit, shortSHA(prev.RefSHA), p.Value, p.Better))
			}
		}
	}
	if len(kinds) == 0 {
		return "", "", done
	}
	return kinds[0], strings.Join(texts, "\n"), done
}
