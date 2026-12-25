package kernel

// eval_gate.go — the integration unit passes only when, on this machine, the port does at
// least what the reference itself does on its own benchmarks at the same commit, and at
// least what the port did at the commit integrated before. Both sides are the kernel's
// measurements of code from outside the pipeline; there is no threshold anyone picked, only
// "not worse" in the direction the unit gives.

import (
	"fmt"
	"log"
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
	// %[1]s each run's rate of the build
	gateEvalBelowBestRunsFmt = " (the build's runs in this verification: %[1]s tok/s, the fastest compared%[2]s)"
	// %[1].1f how far apart the same build's runs are (%)
	gateEvalBelowBestSpreadFmt = ", %.1[1]f%% apart"
	gateEvalBelowBestFmt       = "integration_below_best: %[1]q: the port %[2]g %[3]s, the unit's fastest run whose tokens were the implementation's (the verification of %[4]s) %[5]g %[3]s — more than %[6]g%% slower"
)

// evalAgainstBest: when nothing else was compared, the end-to-end run's rate against the unit's
// kept tree whose tokens agreed (e2e_agreed_tree.go) — the fastest the unit has run while
// generating the implementation's tokens. Worse when more than directionRateShare slower, the
// share the direction's progress is measured by. ok: there was such a tree, with a rate, and the
// run a rate the kernel measured. 12/10 02:52:06 to 05:26:33 the evaluations' runs generated the
// implementation's tokens and were compared with nothing outside the pipeline: the reference ships
// no benchmark that runs here and no published number was found comparable.
//
// also: the rates of other runs of the same build in this verification (e2ePreviewRateOf), the
// fastest of them and br's compared — 12/11 06:47:20 and 06:49:16 the integration unit's build of
// 06:46:01 ran at 5.559 and then 5.426 tok/s, 8 tokens in 1.26 and 1.29 s, and the second alone was
// compared with the kept 5.554: integration_below_best, by 0.3% past the 2%.
func evalAgainstBest(unitID string, br EvalBenchRun, also ...float64) (c EvalComparison, kind, text string, ok bool) {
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
	if len(also) > 0 {
		runs := []string{fmt.Sprintf("%g", port.Value)}
		p := *port
		lo := port.Value
		for _, v := range also {
			runs = append(runs, fmt.Sprintf("%g", v))
			if v > p.Value {
				p.Value = v
			}
			if v < lo {
				lo = v
			}
		}
		port = &p
		// how far apart the same build's runs are: 12/14 18:00:09 and 18:00:42 one build ran at
		// 2.857 and 3.019 tok/s, 5.4% apart, and the text gave the two numbers alone
		spread := ""
		if p.Value > 0 && lo < p.Value {
			spread = fmt.Sprintf(gateEvalBelowBestSpreadFmt, (p.Value-lo)/p.Value*100)
		}
		defer func() {
			if text != "" {
				text += fmt.Sprintf(gateEvalBelowBestRunsFmt, strings.Join(runs, ", "), spread)
			}
		}()
	}
	at := t.At.Format("01/02 15:04:05")
	other := Metric{Label: e2eMeasuredLabel, Value: t.Rate, Unit: port.Unit, Better: "higher"}
	// a rate over the runner's life: the share its runs whose tokens agreed spread over, when wider
	share, lifeText := directionRateShare, ""
	if br.RateLife > 0 {
		share, lifeText = lifeRateShare(t, br.RateLife)
	}
	worse := port.Value < t.Rate*(1-share)
	c = EvalComparison{Source: fmt.Sprintf(evalSourceBestFmt, at), Port: *port, Other: &other, Worse: worse}
	if lifeText != "" {
		log.Printf(evalLifeShareLogFmt, unitID, port.Value, t.Rate, share*100, worse)
	}
	if worse {
		return c, "integration_below_best", fmt.Sprintf(gateEvalBelowBestFmt, port.Label, port.Value, port.Unit, at, t.Rate, share*100) + lifeText, true
	}
	return c, "", "", true
}

const (
	// %[1].1f this run's seconds, %[2]s the kept run's (lifeKeptFmt) or lifeKeptUnknown, %[3]d runs,
	// %[4].2f the slowest, %[5].2f the fastest, %[6].1f how far apart (%)
	lifeRateFmt = "\nthis run's rate was measured over the %.1[1]f s its runner's process was seen running, the loading of the model among them — it wrote no kind of token line twice with a time, so no time between its tokens was measured; the kept run's %[2]s; the %[3]d run(s) of one tree whose tokens agreed, measured over their runner's life, ran %.2[4]f to %.2[5]f tok/s, %.1[6]f%% apart — the widest of the unit's trees, the share taken as the bound when wider than the direction's"
	// %[1].1f the kept run's seconds
	lifeKeptFmt     = "over its runner's %.1[1]f s"
	lifeKeptUnknown = "measured as no record of it says"
	lifeKeptBetween = "between its runner's token lines"
	// %[1]s the unit, %[2]g this rate, %[3]g the kept, %[4].1f the share (%), %[5]v worse
	evalLifeShareLogFmt = "eval: unit %[1]s: a rate over its runner's life, %[2]g tok/s against the kept %[3]g, the bound %.1[4]f%% — worse: %[5]v"
)

// lifeRateShare: for a run whose rate was measured over its runner's life (secs), the share below the
// kept rate a run may be: the widest spread, (fastest − slowest) / fastest, of the unit's runs of one
// tree whose tokens agreed measured over their runner's life, two or more of a tree, when wider than
// directionRateShare; and the text saying so. 12/14 from 15:40 to 18:00 the integration unit's
// runs whose tokens agreed measured 2.84 to 3.31 tok/s over their runner's 20 to 23 s, 15 s of
// the model's loading among them, the same build 3.02 and 2.86 within one verification, and each
// was below the kept 3.31 by more than 2%: integration_below_best seven times.
func lifeRateShare(t e2eAgreedTree, secs float64) (float64, string) {
	// the runs of one tree, by tree: what apart them is the measure's alone. 12/14 19:37:18 the
	// spread of all the unit's runs, 2.86 to 4.92 tok/s over builds of their own, was taken as the
	// bound, 41.6%
	byTree := map[string][]float64{}
	for _, r := range t.Runs {
		if r.Life <= 0 || r.Rate <= 0 || r.Tree == "" {
			continue
		}
		byTree[r.Tree] = append(byTree[r.Tree], r.Rate)
	}
	var lo, hi, spread float64
	n := 0
	for _, rates := range byTree {
		if len(rates) < 2 {
			continue
		}
		l, h := rates[0], rates[0]
		for _, v := range rates[1:] {
			l, h = min(l, v), max(h, v)
		}
		if s := (h - l) / h; h > 0 && s >= spread {
			lo, hi, spread, n = l, h, s, len(rates)
		}
	}
	kept := lifeKeptUnknown
	switch {
	case t.RateLife > 0:
		kept = fmt.Sprintf(lifeKeptFmt, t.RateLife)
	default:
		for _, r := range t.Runs {
			if r.At.Equal(t.At) {
				kept = lifeKeptBetween // its run is kept, measured over no life
			}
		}
	}
	share := directionRateShare
	if spread > share {
		share = spread
	}
	return share, fmt.Sprintf(lifeRateFmt, secs, kept, n, lo, hi, spread*100)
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
