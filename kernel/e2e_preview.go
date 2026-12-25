package kernel

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
)

// The integration unit's end-to-end run, measured while only the gates of its port map's
// bookkeeping fail. The evaluation on the model runs only once every gate passes (dev_verify.go),
// and from 11/29 to 12/03 the unit's verifications passed compile and smoke and were held, attempt
// after attempt, by kernel_unported and kernel_copied alone: no run of e2e.sh, and no tokens per
// second, was measured in all that time, nor whether the port's runner generated at all.

// e2ePreviewGates: the gates that, failing alone, leave the end-to-end run to be measured —
// weak_definition too: a weak definition links, the program runs, and the run says whether what
// ran was the port's kernels and the model's weights. 12/04 07:54:20 the unit's verification passed
// compile and smoke and was held by weak_definition alone, and no run of e2e.sh was measured.
// lean_unproved too: a proof of the unit's Lean files that does not check is not what the program
// runs. 12/04 12:38:30 the unit's verification passed compile and smoke, held by lean_unproved
// alone (lean/Baloon/MoeForward.lean, lean/Baloon/SuffixDrafter.lean), and no run of e2e.sh was
// measured.
var e2ePreviewGates = map[string]bool{"kernel_unported": true, "kernel_copied": true, "weak_definition": true, "lean_unproved": true}

// e2ePreviewEvery: how seldom the run is measured for one unit while those gates fail.
var e2ePreviewEvery = 30 * time.Minute

var (
	e2ePreviewMu   sync.Mutex
	e2ePreviewLast = map[string]time.Time{}
	// e2ePreviewRun runs the unit's e2e.sh (a variable for tests)
	e2ePreviewRun = evalRunE2E
)

const (
	// %[1]s the unit, %[2]s the gates failing, %[3]s what the run measured
	e2ePreviewLogFmt = "dev_verify: unit %[1]s: end-to-end run measured while %[2]s fail — the unit does not pass on it: %[3]s"
	// %[1]s the gates failing, %[2]s what the run measured
	e2ePreviewTextFmt = e2ePreviewHead + "%[1]s FAIL — the unit does not pass on it]\n%[2]s"
	// e2ePreviewHead: where the run's text begins in a report
	e2ePreviewHead = "[THE END-TO-END RUN, MEASURED WHILE "
	// %[1]g the rate, %[2]s its unit, %[3]d prompt tokens, %[4]d generated tokens
	e2ePreviewRateFmt = "%[1]g %[2]s" + e2ePreviewRateWords + " prompt %[3]d token(s), generated %[4]d"
	// e2ePreviewRateWords: the words of the rate's line, which a part's share keeps (mirror_verify.go)
	e2ePreviewRateWords = ", measured by the kernel;"
	// %[1]s the script, %[2]s how long it ran, %[3]s the most a process took in, %[4]s the model's size
	e2ePreviewSpanFmt = "%[1]s ran %[2]s; the most of the model a process of it took in: %[3]s of %[4]s\n"
	// %[1]s the first gate of the evaluation the run would fail, %[2]s its text
	e2ePreviewGateFmt = e2ePreviewNoRate + "; the evaluation would fail %[1]s: %[2]s"
	e2ePreviewNoRate  = "no rate measured"
)

// e2ePreview runs the unit's end-to-end script when compile and smoke passed and every failed
// gate is one of e2ePreviewGates, at most once in e2ePreviewEvery, and says what it measured —
// the kernel's rate, or the first gate of the evaluation the run fails ("" when not run).
func e2ePreview(ws, unitID string, res VerifyResult) string {
	if integrationEval(unitID) == nil || res.Compile != "pass" || res.Smoke != "pass" || len(res.Gates) == 0 {
		return ""
	}
	for _, g := range res.Gates {
		if !e2ePreviewGates[g] {
			return ""
		}
	}
	e2ePreviewMu.Lock()
	if t, ok := e2ePreviewLast[unitID]; ok && time.Since(t) < e2ePreviewEvery {
		e2ePreviewMu.Unlock()
		return ""
	}
	e2ePreviewLast[unitID] = time.Now()
	e2ePreviewMu.Unlock()
	started := time.Now()
	br := e2ePreviewRun(ws, unitID)
	took := int64(0)
	for _, l := range br.Loaders {
		if l.TookBytes > took {
			took = l.TookBytes
		}
	}
	// how long the run took and the most of the model a process of it took in: 12/03 05:55:00 the
	// run of e2e.sh took 3 seconds and no process of it read a byte of the model's 66.97 GiB
	measured := fmt.Sprintf(e2ePreviewSpanFmt, devE2EScript(unitID), time.Since(started).Round(time.Second), gib(took), gib(br.ModelBytes))
	for _, m := range br.Metrics {
		if m.Label == e2eMeasuredLabel {
			measured += fmt.Sprintf(e2ePreviewRateFmt, m.Value, m.Unit, len(br.PromptIDs), len(br.GeneratedIDs))
			if br.RateHow != "" {
				measured += ", " + br.RateHow
			}
		}
	}
	if !strings.Contains(measured, "measured by the kernel") {
		perUnit := e2eUsedPortKernels(ws, unitID)
		for _, g := range []func() (string, string){
			func() (string, string) { return e2eGateTheory(unitID, br) },
			func() (string, string) { return e2ePortGateOf(unitID, br, perUnit) },
			func() (string, string) { return e2eLoaderGate(br, perUnit) },
			func() (string, string) { return e2eRateGate(br) },
		} {
			if k, t := g(); k != "" {
				measured += fmt.Sprintf(e2ePreviewGateFmt, k, t)
				break
			}
		}
	}
	if !strings.Contains(measured, "measured by the kernel") && !strings.Contains(measured, "the evaluation would fail") {
		measured += e2ePreviewNoRate
	}
	// whether what it generated is the model's: the evaluation's last gates, run on the tokens
	// measured here. 12/07 05:54:38 build/gen_run12 generated 8 tokens at a rate the kernel
	// measured, and no text said whether one of them was what the model's implementation generates
	judged := false
	if strings.Contains(measured, "measured by the kernel") {
		var t string
		t, judged = e2ePreviewTokens(br)
		measured += t
	}
	// what the run measured, kept for the rows of the unit's port map naming a kernel of the
	// port's own (e2e_measured.go)
	noteE2EMeasure(unitID, br, judged, time.Now())
	if m, ok := e2eMeasureOf(unitID); judged && ok && m.TokensAgree && m.Rate > 0 {
		noteE2EPreviewRate(unitID, ws, m.Rate, time.Now())
	}
	if !judged {
		noteE2EUnjudged(unitID, e2eUnjudgedWhy(measured), time.Now())
	}
	// whether the port's counterpart of the reference's rate program ran at all, as the evaluation
	// says it (eval_integration.go): 12/03 05:55:01 the run's text, cut at 1500 bytes, ended in the
	// third of its processes, and said nothing of src/driver/generate_cli.cpp
	measured += e2eRateCounterpartText(ws, integrationRatePrograms(unitID), br, lastUnitBuild(unitID))
	// and where build.sh put that counterpart (e2e_rate_built.go)
	if !res.BuildReused && len(res.Build.Processes) > 0 { // a build not run this time says nothing of it
		measured += rateBuiltText(ws, integrationRatePrograms(unitID), res.Build)
	}
	// a run whose tokens did not agree, beside the other units' whose did (integration_other.go)
	if m, ok := e2eMeasureOf(unitID); !(judged && ok && m.TokensAgree) {
		measured += otherAgreedBlock(otherAgreedListOf(unitID), ws)
	}
	gates := strings.Join(res.Gates, ", ")
	log.Printf(e2ePreviewLogFmt, unitID, gates, measured)
	return fmt.Sprintf(e2ePreviewTextFmt, gates, measured)
}

const (
	// %[1]d the tokens, %[2]s the model's implementation
	e2ePreviewTokensAgreeFmt   = "\nthe %[1]d" + e2ePreviewTokensAgreeWords + " (%[2]s)"
	e2ePreviewTokensAgreeWords = " generated token(s) are those the model's implementation generates"
	// %[1]s the gate, %[2]s its text
	e2ePreviewTokensGateFmt = "\n" + e2ePreviewTokensJudged + "%[1]s: %[2]s"
	e2ePreviewTokensJudged  = "the generated tokens, as the evaluation will judge them — "
)

// e2ePreviewTokens: the evaluation's judgment of the tokens the run generated — that it printed
// them and that they are what the model's implementation generates.
// judged: whether the judge ranked them (evalCorrectGate ran on br).
func e2ePreviewTokens(br EvalBenchRun) (text string, judged bool) {
	if k, t := e2eTokensGate(br); k != "" {
		return fmt.Sprintf(e2ePreviewTokensGateFmt, k, t), false
	}
	if k, t := evalCorrectGate(br, evalModel()); k != "" {
		return fmt.Sprintf(e2ePreviewTokensGateFmt, k, t), k == "integration_wrong_tokens"
	}
	arch := modelArchitecture(evalModel())
	if arch == "" {
		arch = "AutoModelForCausalLM"
	}
	return fmt.Sprintf(e2ePreviewTokensAgreeFmt, len(br.GeneratedIDs), arch), true
}

// a preview's run whose tokens agreed: its workspace, the build it ran on, its rate, when
type e2ePreviewRate struct {
	ws    string
	build int
	rate  float64
	at    time.Time
}

var (
	e2ePreviewRatesMu sync.Mutex
	e2ePreviewRates   = map[string]e2ePreviewRate{}
)

func noteE2EPreviewRate(unitID, ws string, rate float64, at time.Time) {
	e2ePreviewRatesMu.Lock()
	defer e2ePreviewRatesMu.Unlock()
	e2ePreviewRates[unitID] = e2ePreviewRate{ws: ws, build: unitBuildSeqOf(unitID), rate: rate, at: at}
}

// e2ePreviewRateOf: the rate of the unit's last preview run whose tokens agreed, when it ran in ws
// on the build the evaluation's run runs on — the same tree's binary run once more.
func e2ePreviewRateOf(unitID, ws string) (float64, time.Time, bool) {
	e2ePreviewRatesMu.Lock()
	defer e2ePreviewRatesMu.Unlock()
	r, ok := e2ePreviewRates[unitID]
	if !ok || r.ws != ws || r.build != unitBuildSeqOf(unitID) {
		return 0, time.Time{}, false
	}
	return r.rate, r.at, true
}
