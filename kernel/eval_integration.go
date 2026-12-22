package kernel

// eval_integration.go — the integration unit's evaluation, run by the kernel inside its
// verification: the reference built and benchmarked here at the commit, the searched
// repositories built and benchmarked here, the port's counterparts run in the unit's
// workspace, the record stored and compared with the integration before (eval_gate.go).
//
// Verification sees the masked requirements; the reference itself is run unmasked by the
// kernel (it is never shown to a conversation), so dev_run registers the evaluation per unit.

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	integrationEvalMu    sync.Mutex
	integrationEvalHooks = map[string]func(ws string, shownBenches []EvalBench) (kind, text string){}

	// the reference's and the searched repositories' runs do not depend on the port: they
	// are measured once per reference commit and reused by every verification of it
	evalBaseMu    sync.Mutex
	evalBaseCache = map[string]evalBase{}
	// evalBaseInFlight: the measurements running now, closed when stored
	evalBaseInFlight = map[string]chan struct{}{}
)

type evalBase struct {
	reference EvalRun
	external  []EvalRun
	clues     []EvalClue
	docs      map[string]string // "<repo> <file>" → text, the documents the clues are in
	discover  EvalDiscoverTrace
}

// RegisterIntegrationEval makes fn the evaluation of unitID's verification.
func RegisterIntegrationEval(unitID string, fn func(ws string, shownBenches []EvalBench) (string, string)) {
	integrationEvalMu.Lock()
	integrationEvalHooks[unitID] = fn
	integrationEvalMu.Unlock()
}

// UnregisterIntegrationEval removes unitID's evaluation.
func UnregisterIntegrationEval(unitID string) {
	integrationEvalMu.Lock()
	delete(integrationEvalHooks, unitID)
	integrationEvalMu.Unlock()
}

func integrationEval(unitID string) func(string, []EvalBench) (string, string) {
	integrationEvalMu.Lock()
	defer integrationEvalMu.Unlock()
	return integrationEvalHooks[unitID]
}

// %[1]s repo, %[2]s commit, %[3]d how many groups, %[4]s which
const evalLeftoversKilledFmt = "eval: %[1]s %[2]s: before the end-to-end run, %[3]d process group(s) commands left running here were killed: %[4]s"

// %[1]s repo, %[2]s commit, %[3]d build exit, %[4]d metrics
const evalReferenceReusedFmt = "eval: %[1]s %[2]s: the reference was built and run here by an earlier run (build exit %[3]d, %[4]d metric(s)) — read from the state branch, not built again"

// evalBaseFor measures the reference at sha and the searched repositories, once per sha.
//
// Verifications that ask at the same time wait for the one measuring: 11/10 between 16:46 and
// 22:45 the integration unit's verifications, running side by side, each found the cache
// empty and ran the search again — six searches of the same commit.
func evalBaseFor(repo, sha string, benches []EvalBench, stored *EvalRun) evalBase {
	key := repo + "@" + sha
	for {
		evalBaseMu.Lock()
		b, ok := evalBaseCache[key]
		wait, measuring := evalBaseInFlight[key]
		if !ok && !measuring {
			evalBaseInFlight[key] = make(chan struct{})
		}
		evalBaseMu.Unlock()
		if ok {
			log.Printf("eval: %s %s: the reference and the search were measured before — reused", repo, shortSHA(sha))
			return b
		}
		if !measuring {
			break
		}
		<-wait
	}
	var b evalBase
	defer func() {
		evalBaseMu.Lock()
		close(evalBaseInFlight[key])
		delete(evalBaseInFlight, key)
		evalBaseMu.Unlock()
	}()
	start := time.Now()
	if stored != nil {
		b.reference = *stored
		log.Printf(evalReferenceReusedFmt, repo, shortSHA(sha), b.reference.BuildExit, len(b.reference.Metrics()))
	} else {
		log.Printf("eval: %s %s: building the reference and running its %d benchmark(s) here", repo, shortSHA(sha), len(benches))
		b.reference = evalRunRepo(repo, refBareDir(repo), sha, benches)
		log.Printf("eval: %s %s: the reference built and run in %s (build exit %d, %d metric(s))", repo, shortSHA(sha), time.Since(start).Round(time.Second), b.reference.BuildExit, len(b.reference.Metrics()))
		if len(benches) == 0 && b.reference.Err == "" {
			b.reference.Err = evalNoBenchReason(refBareDir(repo), sha)
		}
	}
	b.clues = evalClues(repo, refBareDir(repo), sha)
	if s := evalStoredSearchOf(key); s != nil {
		// an earlier run's search of this commit, from its record on the state branch
		log.Printf(evalSearchReusedFmt, repo, shortSHA(sha), s.when.UTC().Format("01/02 15:04"), len(s.discover.Named), len(s.external))
		b.discover, b.external = s.discover, s.external
		for _, e := range s.external {
			if bare := evalBareDir(e.Repo); e.SHA != "" {
				if _, err := os.Stat(bare); err == nil {
					b.clues = append(b.clues, evalClues(e.Repo, bare, e.SHA)...)
				}
			}
		}
		b.docs = evalClueDocs(b.clues)
		evalBaseMu.Lock()
		evalBaseCache[key] = b
		evalBaseMu.Unlock()
		return b
	}
	start = time.Now()
	log.Printf("eval: %s %s: searching for repositories to compare with", repo, shortSHA(sha))
	taken, trace := evalDiscover(evalSearchFacts(measureEvalConditions(repo, sha)), []string{repo}, evalAcceptRepo)
	log.Printf("eval: %s %s: the search ended in %s, %d repositor(ies) taken", repo, shortSHA(sha), time.Since(start).Round(time.Second), len(taken))
	b.discover = trace
	for _, r := range taken {
		name := r.Owner + "/" + r.Name
		bare := evalBareDir(name)
		head, err := refGitFn(bare, "rev-parse", "HEAD")
		if err != nil {
			continue
		}
		head = strings.TrimSpace(head)
		eb, _ := evalBenchmarks(bare, head)
		b.external = append(b.external, evalRunRepo(name, bare, head, eb))
		b.clues = append(b.clues, evalClues(name, bare, head)...)
	}
	b.docs = evalClueDocs(b.clues)
	evalBaseMu.Lock()
	evalBaseCache[key] = b
	evalBaseMu.Unlock()
	return b
}

// %[1]s the repo, %[2]s the commit, %[3]g the rate, %[4]s when
const evalSameBuildRunFmt = "eval: %[1]s %[2]s: the same build ran at %[3]g tok/s at %[4]s in this verification, its tokens the implementation's — the faster of the runs is compared with the unit's fastest"

// what an earlier run's search of a commit left on the state branch, by "<repo>@<sha>", for
// evalBaseFor to take instead of searching again
var evalStoredSearches = map[string]*evalStoredSearch{}

func noteEvalStoredSearch(key string, s *evalStoredSearch) {
	evalBaseMu.Lock()
	defer evalBaseMu.Unlock()
	if s == nil {
		delete(evalStoredSearches, key)
		return
	}
	evalStoredSearches[key] = s
}

func evalStoredSearchOf(key string) *evalStoredSearch {
	evalBaseMu.Lock()
	defer evalBaseMu.Unlock()
	return evalStoredSearches[key]
}

// %[1]s the repo, %[2]s the commit, %[3]s when the search was made, %[4]d named, %[5]d taken
const evalSearchReusedFmt = "eval: %[1]s %[2]s: the search of %[3]s, read from the commit's record on the state branch, is reused — %[4]d repositor(ies) named, %[5]d taken; not searched again"

// evalIntegration is the evaluation dev_run registers for an integration unit.
func evalIntegration(pid int64, repo, sha, devRepo, unitID string, benches []EvalBench, mask func(string) string) func(string, []EvalBench) (string, string) {
	return func(ws string, shown []EvalBench) (string, string) {
		// no e2e.sh: nothing the reference or the search would measure can be compared with
		// anything, so the unit is told before either runs (11/20 01:25–02:49 a reference
		// build of 21 minutes and a search of 56 for an integration that had none)
		if _, err := os.Stat(filepath.Join(ws, devE2EScript(unitID))); err != nil {
			br := EvalBenchRun{Bench: EvalBench{File: devE2EScript(unitID), Kind: "e2e", Name: "e2e.sh"}, Exit: -1, Tail: "missing"}
			k, t := e2eGate(br)
			log.Printf("eval: %s %s: %s does not exist — the reference is not built and nothing is searched; gate=%q", repo, shortSHA(sha), br.Bench.File, k)
			return k, t
		}
		var prev *EvalRecord
		var stored *EvalRun
		if dir, err := evalStateDir(devRepo); err == nil {
			prev = prevEvalRecord(dir, sha)
			// the reference at sha measured by an earlier run is on the state branch: it is
			// not built again (11/21 06:04:48-06:26:42 a build of 21m54s for 0 benchmarks,
			// after a restart, of a commit whose reference an earlier run had built)
			stored = storedReference(dir, repo, sha, benches)
			noteEvalStoredSearch(repo+"@"+sha, storedSearch(dir, repo, sha))
		} else {
			log.Printf("eval: %s: the state branch could not be read (%v) — judged against the reference only", repo, err)
		}
		rec := EvalRecord{Repo: repo, RefSHA: sha, When: time.Now().UTC(), Conditions: measureEvalConditions(repo, sha)}
		if prev != nil {
			rec.PrevSHA = prev.RefSHA
		}
		// the port is measured on GPUs nothing else here holds: what a command run for a
		// conversation left running is killed first
		if killed := KillLeftoverProcessGroups(); len(killed) > 0 {
			log.Printf(evalLeftoversKilledFmt, repo, shortSHA(sha), len(killed), strings.Join(killed, "; "))
		}
		// the port's own run on the model comes first, and the reference is built and the
		// search run only for a run that is the port's: 11/21 the restarted integration was to
		// build the reference for 22 minutes and search for 39 before its e2e.sh — vllm and a
		// formula's rates — was looked at
		start := time.Now()
		log.Printf("eval: %s %s: running %s on the model at %s", repo, shortSHA(sha), devE2EScript(unitID), evalModel())
		guard := guardModelDir(evalModel())
		_, gpuUsable := pr_gpu_args(pid)
		rec.E2E = evalRunE2EOn(ws, unitID, gpuUsable)
		log.Printf("eval: %s %s: %s exited %d in %s, %d metric(s)%s", repo, shortSHA(sha), devE2EScript(unitID), rec.E2E.Exit, time.Since(start).Round(time.Second), len(rec.E2E.Metrics), metricsText(rec.E2E.Metrics))
		// what the run changed in the model's directory is put back, and the run is not evaluated
		if changed := guard.restore(); len(changed) > 0 {
			k, t := "integration_e2e_modifies_model", fmt.Sprintf(gateE2EModifiesModelFmt, devE2EScript(unitID), guard.dir, len(changed), shownPaths(changed, 12))
			log.Printf(evalE2EFirstFmt, repo, shortSHA(sha), devE2EScript(unitID), k)
			log.Printf(evalE2EGateTextFmt, repo, shortSHA(sha), truncStr(t, evalE2EGateTextMax))
			return k, t
		}
		// the run's direction, as its processes measured it (eval_direction.go)
		var book *DirectionBook
		var others []otherAgreed
		if dir, err := evalStateDir(devRepo); err == nil {
			book = loadDirections(dir, unitID)
			others = otherAgreedDirections(dir, unitID)
		}
		rateRan := e2eRateCounterpartText(ws, integrationRatePrograms(unitID), rec.E2E, lastUnitBuild(unitID))
		perUnit := e2eUsedPortKernels(ws, unitID)
		key := directionKey(ws, rec.E2E, perUnit)
		var sameText string
		// the process the direction is named by, the runner or, with none, the one that took in the
		// most of the model: 12/07 11:54:46 build/gen_run12, compiled from src/driver/generate_cli.cpp,
		// stopped on its own check while loading, launched no kernel, was no runner, and was counted
		// verification 1 of 3 of a direction by its name, generate_cli's having closed at 12/06 09:01
		if r, ok := directionLoader(ws, rec.E2E, perUnit); ok {
			if src := runnerSource(ws, r.Exe, lastUnitBuild(unitID), rateCounterpartFiles(ws, integrationRatePrograms(unitID))); src != "" {
				if i := strings.LastIndex(key, " ["); i >= 0 {
					named := key[:i]
					key = src + key[i:]
					sameText = fmt.Sprintf(directionSourceFmt, named, src, key)
					log.Printf("eval: %s %s: %s", repo, shortSHA(sha), strings.TrimSpace(sameText))
				}
			}
		}
		if same, text := book.sameBytes(ws, key); text != "" {
			log.Printf("eval: %s %s: %s", repo, shortSHA(sha), strings.TrimSpace(text))
			key, sameText = same, sameText+text
		}
		// progress measured from the most tokens a tree on a branch agreed on (eval_direction.go)
		if book != nil {
			book.Dirs[key].measureFromKept(unitID, key)
		}
		changed := ""
		if book != nil && book.Dirs[key].Closed() {
			changed = book.Dirs[key].portHiddenChanged(portHiddenFirst(rec.E2E))
			if changed != "" {
				log.Printf(directionClosedEvaluatedFmt, repo, shortSHA(sha), key, book.Dirs[key].ClosedAt.UTC().Format("01/02 15:04"), changed)
			}
		}
		if book != nil && book.Dirs[key].Closed() && changed == "" {
			// a closed direction is rejected as measured, its gates not run again
			k, t := directionClosedGate(rec.E2E.Bench.File, book.Dirs[key])
			t += directionBestText(unitID, book.Dirs[key]) + sameText + rateRan + book.summary(rec.E2E.ModelBytes)
			// the closed direction's last measure beside the other units' whose tokens agreed
			if d := book.Dirs[key]; d.LastMeasured {
				t += otherAgreedBeside(ws, key, d.Last.Tokens, d.Last.Rate, others)
			}
			log.Printf(evalE2EFirstFmt, repo, shortSHA(sha), devE2EScript(unitID), k)
			log.Printf(evalE2EGateTextFmt, repo, shortSHA(sha), truncStr(t, evalE2EGateTextMax))
			return k, t
		}
		evalTokensAgreed, evalFirstWrongRank = 0, 0
		evalPortRank, evalPortGap = 0, 0
		evalHiddenAgreed, evalHiddenMeasured = 0, false
		evalModulesAgreed, evalModulesMeasured, evalModulesOffered = 0, false, false
		k, t := e2eGates(repo, sha, ws, unitID, rec.E2E, prev)
		// what the run measured, kept for the unit as the preview's run is (e2e_measured.go)
		noteEvalE2E(unitID, rec.E2E, k, time.Now())
		if book != nil {
			m := measureDirection(rec.E2E, e2eUsedPortKernels(ws, unitID), evalTokensAgreed)
			m.Rank = evalFirstWrongRank
			m.PortRank, m.PortGap = evalPortRank, evalPortGap
			m.Hidden, m.HiddenMeasured = evalHiddenAgreed, evalHiddenMeasured
			m.Modules, m.ModulesMeasured, m.ModulesOffered = evalModulesAgreed, evalModulesMeasured, evalModulesOffered
			if evalPortRank > 0 && evalPortGap < 0 {
				m.PortRank, m.PortGap = directionPortAbsent, 0
			}
			d, progressed := book.noteDirection(key, k, time.Now(), m)
			if h := portHiddenFirst(rec.E2E); len(h) > 0 {
				d.PortHidden = h
			}
			log.Printf(evalDirectionFmt, repo, shortSHA(sha), key, d.Verifications, d.Budget, m.TookPermille/10, m.Units, m.UnitsOf, m.Tokens, progressed, m.Groups, m.GroupsOf, m.Rank, directionPortText(m.PortRank, m.PortGap), directionHiddenText(m.Hidden, m.HiddenMeasured), m.Rate, d.BestRate)
			if err := storeDirections(devRepo, book); err != nil {
				log.Printf("eval: %s %s: the directions were not stored: %v", repo, shortSHA(sha), err)
			}
			if k != "" {
				t += book.summary(rec.E2E.ModelBytes) // the conversation and the next attempt are told
				if beside := otherAgreedBeside(ws, key, m.Tokens, m.Rate, others); beside != "" {
					log.Printf(otherBesideLogFmt, repo, shortSHA(sha), unitID, strings.TrimSpace(fmt.Sprintf(otherBesideRunFmt, key, m.Tokens, m.Rate)), otherAgreedLog(others))
					t += beside
				}
			}
		}
		if k != "" {
			t += sameText + rateRan
			log.Printf(evalE2EFirstFmt, repo, shortSHA(sha), devE2EScript(unitID), k)
			// what the conversation is told, here too: the run's record is not stored, and the
			// gate's name alone does not say which process or file it is about
			log.Printf(evalE2EGateTextFmt, repo, shortSHA(sha), truncStr(t, evalE2EGateTextMax))
			return k, t
		}
		base := evalBaseFor(repo, sha, benches, stored)
		rec.Reference, rec.External, rec.Clues, rec.Discover = base.reference, base.external, base.clues, base.discover
		rec.Dev = evalRunPort(ws, shown)
		external, trace := evalComparisons(pid, repo, rec.Conditions, rec.E2E, rec.Clues, base.docs)
		rec.Compare = trace
		var own []EvalComparison
		rec.Gate, rec.GateText, own = evalGateCompared(rec, prev, mask)
		rec.Compared = append(own, external...)
		if rec.Gate == "" {
			rec.Gate, rec.GateText = evalExternalGate(external)
		}
		// nothing else compared: the run against the unit's fastest run whose tokens agreed
		if rec.Gate == "" && len(rec.Compared) == 0 {
			var also []float64
			if r, when, had := e2ePreviewRateOf(unitID, ws); had {
				also = append(also, r)
				log.Printf(evalSameBuildRunFmt, repo, shortSHA(sha), r, when.UTC().Format("15:04:05"))
			}
			if c, k, t, ok := evalAgainstBest(unitID, rec.E2E, also...); ok {
				rec.Compared = append(rec.Compared, c)
				rec.Gate, rec.GateText = k, t
			}
		}
		if rec.Gate == "" && len(rec.Compared) == 0 {
			rec.Gate, rec.GateText = GateNothingCompared, evalNothingComparedText(rec, prev)
		}
		log.Printf("eval: %s %s: reference build=%d %d metric(s); port %d metric(s); end-to-end on %s exit=%d %d metric(s); %d searched repo(s); %d clue(s); previous %q; gate=%q",
			repo, shortSHA(sha), rec.Reference.BuildExit, len(rec.Reference.Metrics()), len(rec.Dev.Metrics()),
			rec.Conditions.ModelName, rec.E2E.Exit, len(rec.E2E.Metrics), len(rec.External), len(rec.Clues), shortSHA(rec.PrevSHA), rec.Gate)
		if err := storeEvalRecord(devRepo, rec); err != nil {
			log.Printf("eval: %s %s: record NOT stored: %v", repo, shortSHA(sha), err)
		}
		return rec.Gate, rec.GateText
	}
}

// %[1]s repo, %[2]s commit, %[3]s the script, %[4]s the gate
const evalE2EFirstFmt = "eval: %[1]s %[2]s: %[3]s is not yet the port's run on the model (gate=%[4]q) — the reference is not built and nothing is searched"

// %[1]s repo, %[2]s commit, %[3]s the direction, %[4]d its verifications, %[5]d its budget,
// %[6]d%% of the model taken in by its runner, %[7]d of %[8]d units, %[9]d tokens, %[10]v progress
const evalDirectionFmt = "eval: %[1]s %[2]s: the run's direction: %[3]s — verification %[4]d of %[5]d; its runner took in %[6]d%% of the model, launched kernels of %[7]d of %[8]d units, %[9]d token(s) agree, a kernel launched for %[11]d of the %[12]d tensor groups the planner's op lines name, the model's implementation ranking the port's token %[13]d at the first position they differ (0: not measured), the port's logits ranking the implementation's token %[14]s, %[15]s of the implementation's hidden states agreeing from the first, %.2[16]f tok/s (the direction's fastest at these tokens %.2[17]f); meaningful progress: %[10]v"

// %[1]s repo, %[2]s commit, %[3]s the gate's text
const evalE2EGateTextFmt = "eval: %[1]s %[2]s: the gate's text, as sent to the conversation:\n%[3]s"

// evalE2EGateTextMax: how much of the gate's text the log keeps.
const evalE2EGateTextMax = 4000

// e2eGates: the first gate the end-to-end run itself fails, in order — it ran, changed nothing
// of the machine, loaded the model it was given, is the port (its kernels, its loading
// process, every shard), has the kernel's measured rate, followed the reference, printed its
// tokens, and generated what the model's own implementation does.
func e2eGates(repo, sha, ws, unitID string, br EvalBenchRun, prev *EvalRecord) (string, string) {
	gates := []func() (string, string){
		func() (string, string) { return e2eGateTheory(unitID, br) },
		func() (string, string) { return e2eMachineGate(br) },
		func() (string, string) { return e2eOtherImplGate(br, e2eModelNames()) },
		func() (string, string) { return e2eModelGate(br, evalModel()) },
		func() (string, string) { return e2ePortGateOf(unitID, br, e2eUsedPortKernels(ws, unitID)) },
		func() (string, string) { return e2eLoaderGate(br, e2eUsedPortKernels(ws, unitID)) },
		func() (string, string) { return e2eShardsGate(br, evalModel()) },
		func() (string, string) { return e2eModelTakenGate(br, evalModel()) },
		func() (string, string) { return e2eRateGate(br) },
		func() (string, string) { return e2eUnchangedSince(repo, sha, ws, br, prev) },
		func() (string, string) { return e2eTokensGate(br) },
		func() (string, string) { return evalCorrectGate(br, evalModel()) },
	}
	return e2eFirstGate(gates, e2eRateGateAt)
}

// e2eRateGateAt: where e2eGates checks the kernel's measured rate.
const e2eRateGateAt = 8

// %[1]s the rate gate's text
const e2eAlsoRateFmt = "\n[THE SAME RUN HAS NO RATE THE KERNEL MEASURED EITHER — measured]\n%[1]s"

// e2eFirstGate: the first of gates that fails; when it comes before the rate's (rateAt) and the
// run has no measured rate either, with the rate gate's text after its own — the run's output
// and why there is no rate being facts of the same run. 12/21 16:16:32 the integration unit was
// given integration_e2e_loader_not_port (linear_attn.norm.weight with none of its ported kernels
// launched) and not that build/generate_cli had printed no generated token ids at all, its rate
// 0.00 tok/s and 0 metric(s), where its runs since 13:50 had printed 64.
func e2eFirstGate(gates []func() (string, string), rateAt int) (string, string) {
	for i, g := range gates {
		k, t := g()
		if k == "" {
			continue
		}
		if i < rateAt && rateAt < len(gates) {
			if rk, rt := gates[rateAt](); rk != "" {
				t += fmt.Sprintf(e2eAlsoRateFmt, rt)
			}
		}
		return k, t
	}
	return "", ""
}

// evalClueDocs reads the documents the clues are in, once each.
func evalClueDocs(clues []EvalClue) map[string]string {
	docs := map[string]string{}
	for _, c := range clues {
		k := c.Repo + " " + c.File
		if _, ok := docs[k]; ok {
			continue
		}
		bare := evalBareDir(c.Repo)
		if !fileExists(bare) {
			bare = refBareDir(c.Repo)
		}
		if text, err := refGitFn(bare, "show", c.SHA+":"+c.File); err == nil {
			docs[k] = text
		}
	}
	return docs
}

// e2eUnchangedSince: e2eUnchangedGate against the previous record, the reference's changes
// read from its bare clone.
func e2eUnchangedSince(repo, sha, ws string, cur EvalBenchRun, prev *EvalRecord) (string, string) {
	if prev == nil {
		return "", ""
	}
	out, err := refGitFn(refBareDir(repo), "diff", "--name-only", prev.RefSHA, sha)
	if err != nil {
		log.Printf("eval: %s: the reference's changes since %s could not be read (%v)", repo, shortSHA(prev.RefSHA), err)
		return "", ""
	}
	return e2eUnchangedGate(cur, prev.E2E, prev.RefSHA, strings.Fields(out), portMapRefFiles(ws))
}

// gateNothingComparedFmt: why each side gave nothing to compare with
const (
	gateNothingComparedFmt = GateNothingCompared + ": the port's end-to-end run was compared with nothing outside the pipeline — the reference here: %[1]s; the previous integration: %[2]s; searched repositories: %[3]s; published numbers: %[4]s"
	evalNoPrevFirst        = "none, this is the first integrated commit"
	evalNoPrevRatesFmt     = "%[1]s has no rate the port's run also printed"
	evalRefNothingFmt      = "built exit %[1]d, %[2]d benchmark(s) run, %[3]d number(s)%[4]s"
	evalExtNothingFmt      = "%[1]s %[2]s"
	evalPublishedFmt       = "%[1]d read, the planner named %[2]d comparable%[3]s"
)

// evalNothingComparedText: integration_nothing_compared's text, from the record. 11/09 and
// 11/10 the integration passed with nothing compared: the reference shipped no runnable
// benchmark, the one searched repository (triton-lang/triton) failed its checkout, and the
// planner found none of 68 published numbers comparable — an empty verdict passed.
func evalNothingComparedText(rec EvalRecord, prev *EvalRecord) string {
	why := func(s string) string {
		if s == "" {
			return ""
		}
		return " (" + s + ")"
	}
	ref := fmt.Sprintf(evalRefNothingFmt, rec.Reference.BuildExit, len(rec.Reference.Benches), len(rec.Reference.Metrics()), why(rec.Reference.Err))
	p := evalNoPrevFirst
	if prev != nil {
		p = fmt.Sprintf(evalNoPrevRatesFmt, shortSHA(prev.RefSHA))
	}
	var ext []string
	for _, e := range rec.External {
		w := e.Err
		if w == "" {
			w = fmt.Sprintf("%d number(s)", len(e.Metrics()))
		}
		ext = append(ext, fmt.Sprintf(evalExtNothingFmt, e.Repo, tailText(w, 200)))
	}
	if len(ext) == 0 {
		ext = append(ext, fmt.Sprintf("none taken of %d named", len(rec.Discover.Named)))
	}
	pub := fmt.Sprintf(evalPublishedFmt, rec.Compare.Published, rec.Compare.Named, why(rec.Compare.NotAsked))
	return fmt.Sprintf(gateNothingComparedFmt, ref, p, strings.Join(ext, "; "), pub)
}

// evalSearchFacts: what the search for repositories to compare with is given — the
// conditions the kernel measured on this machine (the model, the GPUs, the memory, the
// reference), inserted as they are, and not the user's task. 11/10 it had the task alone and
// named llvm/llvm-project, ROCm/HIP and triton-lang/triton, compilers, none running the model
// here (534d7731 put the conditions beside the task). 11/20 01:51:53 conversation 1db7c0db,
// given the task beside them, did what the task asks of the pipeline: it collected Strata's
// 1384 new commits, pushed three commits to the dev repository's main (01:54:49–01:57:31) and
// answered with the reference and the dev repository, both excluded.
func evalSearchFacts(cond EvalConditions) string {
	cj, _ := json.Marshal(cond)
	return string(cj)
}

var (
	integrationRateMu    sync.Mutex
	integrationRateProgs = map[string][]RateProgram{}
)

// RegisterIntegrationRatePrograms: the reference's rate programs, under the port's names, for the
// evaluation of unitID's end-to-end run.
func RegisterIntegrationRatePrograms(unitID string, ps []RateProgram) {
	integrationRateMu.Lock()
	defer integrationRateMu.Unlock()
	integrationRateProgs[unitID] = ps
}

func integrationRatePrograms(unitID string) []RateProgram {
	integrationRateMu.Lock()
	defer integrationRateMu.Unlock()
	return integrationRateProgs[unitID]
}

// e2eRateNoneKnown: what the run's text says when no program of the theory is known to print
// the rate (the theory's program facts read when the planner was asked name none).
const e2eRateNoneKnown = "\nno program of the theory is known to print the rate it generates tokens at: the theory's program facts, as read when the planner was asked, name none"

// %[1]s the theory's module, %[2]s its sources, %[3]s the programs that ran
const e2eRateCounterpartNoneFmt = "\nthe program of the theory's module %[1]s (%[2]s), which prints the rate it generates tokens at, has no counterpart in the port: no port map maps its main; the workspace's executables the run's processes ran: %[3]s"

// %[1]s the counterpart, %[2]s the theory's module, %[3]s the programs that ran
// %[1]s the counterpart, %[2]s the rate program, %[3]s the executable that ran, built from it
const e2eRateCounterpartRanAsFmt = "\n%[1]s, in the port the counterpart of the program of the theory's module %[2]s, ran as %[3]s, which build.sh compiled from it"

// e2eBuiltFrom: the first executable of the run's processes, by name, that build compiled from
// the counterpart c (runnerSource), "" when none.
func e2eBuiltFrom(ws string, br EvalBenchRun, build ProcTrace, c string) string {
	var progs []string
	for p := range br.Programs {
		progs = append(progs, p)
	}
	sort.Strings(progs)
	for _, p := range progs {
		abs := p
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(ws, abs)
		}
		if runnerSource(ws, abs, build, []string{c}) == c {
			return filepath.Base(p)
		}
	}
	return ""
}

const e2eRateCounterpartNotRunFmt = "\n%[1]s, in the port the counterpart of the program of the theory's module %[2]s, which prints the rate it generates tokens at, ran as no executable of the run's processes; the workspace's executables they ran: %[3]s"

// e2eRateCounterpartText: for each rate program of the reference whose source's main has a
// counterpart in the port, that no executable the run's processes ran is built from it (named as
// it, its extension aside), with the executables they did run; "" when one ran. 11/28 05:24 e2e.sh
// ran build/e2e_all_check and three Python scripts, and src/driver/generate_cli.cpp — the
// counterpart of src/program/generate.cpp, whose program strata prints the reference's tok/s —
// ran in none, which no gate text said.
// An executable build.sh compiled from the counterpart, whatever its name, is the counterpart
// having run (runnerSource, as the run's direction takes it): 12/07 05:54:38 the text said
// src/driver/generate_cli.cpp ran as no executable of the run's processes, which ran
// build/gen_run12, while the evaluation takes a runner compiled from generate_cli.cpp, by any
// name, as generate_cli.cpp's direction (eb8b6ab5) — the two texts said opposite things.
func e2eRateCounterpartText(ws string, progs []RateProgram, br EvalBenchRun, build ProcTrace) string {
	if len(progs) == 0 {
		// no rate program known: said. 12/03 09:34:07 the run's text said nothing of the rate
		// program, and no line of it named generate_cli
		return e2eRateNoneKnown
	}
	ran := map[string]bool{}
	var names []string
	for p := range br.Programs {
		b := filepath.Base(p)
		ran[b] = true
		names = append(names, b)
	}
	sort.Strings(names)
	shown := strings.Join(names, " ")
	if shown == "" {
		shown = "none"
	}
	var out strings.Builder
	counterparts := map[string][]string{}
	maps, _ := filepath.Glob(filepath.Join(ws, ".einsteinOS", "port", "*.tsv"))
	for _, m := range maps {
		for _, e := range readPortMap(ws, strings.TrimSuffix(filepath.Base(m), ".tsv")) {
			if e.refName == "main" {
				counterparts[e.refFile] = append(counterparts[e.refFile], e.file)
			}
		}
	}
	for _, p := range progs {
		seen := map[string]bool{}
		var cs []string
		for _, f := range rateSources(p) {
			cs = append(cs, counterparts[f]...)
		}
		if len(cs) == 0 {
			// no port map gives its main a counterpart: said, with its sources and what ran. 12/03
			// 08:37:05 the run's text said nothing of the rate program, no row mapping the main of
			// src/program/generate.cpp, and src/driver/generate_cli.cpp, built, ran in no process
			fmt.Fprintf(&out, e2eRateCounterpartNoneFmt, p.Target, strings.Join(rateSources(p), " "), shown)
			continue
		}
		for _, c := range cs {
			if seen[c] {
				continue
			}
			seen[c] = true
			if ran[strings.TrimSuffix(filepath.Base(c), filepath.Ext(c))] {
				continue
			}
			if exe := e2eBuiltFrom(ws, br, build, c); exe != "" {
				fmt.Fprintf(&out, e2eRateCounterpartRanAsFmt, c, p.Target, exe)
				continue
			}
			fmt.Fprintf(&out, e2eRateCounterpartNotRunFmt, c, p.Target, shown)
		}
	}
	return out.String()
}
