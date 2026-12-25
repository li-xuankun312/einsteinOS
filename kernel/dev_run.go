package kernel

// dev_run.go — dev_from_theorems, rebuilt around three facts the Strata run
// (2026/11/01) exposed:
//
//  1. THE PLAN IS ONE OBJECT (dev_plan_store.go). Planned once, stored on the
//     branch, units identified by their module set, pass state on the modules.
//     Re-entering this function resumes; it never re-plans.
//  2. THE KERNEL JUDGES COMPILE/TEST, ON THE REAL MACHINE, AND PUSHES (dev_verify.go).
//     The child writes code and two scripts and stops. It does not push.
//  3. A FAILED UNIT IS FIXED AS THAT UNIT. The failure (real build output) and the
//     branch holding the failing code travel with the unit in the plan, so the
//     next attempt starts from the code, with the error, in the same loop —
//     not as a separate whole-project dev_fix that never knew which unit failed.
//
// Per unit, one attempt is: prime the local mirror from the branch tip → fork a
// work (or fix) conversation → wait for it and everything it started → the
// kernel verifies + pushes → a reviewer judges the real branch. A unit that keeps
// failing is SPLIT (dev_split_node), not retried forever.

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// devMaxSilentAttempts: conversations in a row that wrote no file before the run stops.
// One may be a fluke; the second, started fresh with the first one's last words in front
// of it, is not.
const devMaxSilentAttempts = 2

func passedLeaves(p *DevPlan) int {
	n := 0
	for _, l := range p.Leaves() {
		if p.UnitPass(l) {
			n++
		}
	}
	return n
}

// devCompletionPR opens the PR that marks a finished dev branch; a variable so a
// test does not reach for the GitHub API.
var devCompletionPR = dev_open_completion_pr

// devBranchFor names the branch a dev run works on. It used to be einsteinOS/dev-<pid>, and
// a restarted process has a different pid (6, 7, … from the same small range), so the
// plan and the units that had already passed were on a branch the new process never
// looked at: a restart began again from unit 1. The branch is now named by what it
// develops (the reference repo at its commit); the pid is the fallback when the commit
// is not known.
func devBranchFor(repo, refSHA string, pid int64) string {
	if refSHA == "" {
		return fmt.Sprintf("einsteinOS/dev-%d", pid)
	}
	return "einsteinOS/dev-" + shortHash(repo + "@" + refSHA)[:10]
}

// devRefSHA identifies the reference commit the theory was made from. The dev
// step does not carry it, so take the last theory stored for the repo.
func devRefSHA(repo, stepSHA string) string {
	if stepSHA != "" {
		return stepSHA
	}
	theorem_mu.Lock()
	defer theorem_mu.Unlock()
	sha := ""
	for i := 0; i < nr_theorems; i++ {
		if theorem_table[i].repo == repo {
			sha = theorem_table[i].sha
		}
	}
	return sha
}

// devUnitFromNode turns a plan node into the (Files, Theory) pair the proof
// gate and the reviewer read.
func devUnitFromNode(n DevPlanNode, sections []devFileSection) devUnit {
	byName := map[string]string{}
	for _, s := range sections {
		byName[strings.TrimSpace(s.path)] = s.content
	}
	var th strings.Builder
	for _, m := range n.Modules {
		th.WriteString(byName[m])
		th.WriteString("\n\n")
	}
	return devUnit{Files: append([]string(nil), n.Modules...), Theory: strings.TrimSpace(th.String())}
}

func nodeDesc(n DevPlanNode) string {
	d := strings.Join(n.Modules, ", ")
	if n.Scope != "" {
		d += " [" + n.Scope + "]"
	}
	return d
}

// devRun carries what every unit of one dev_from_theorems call shares.
type devRun struct {
	halt                        error // a decision before a unit that stops the run (prepareUnit)
	pid                         int64
	repo, devRepo, branch, task string
	hwInfo, gpuAll              string
	plan                        *DevPlan
	sections                    []devFileSection
	reqs                        map[string]UnitRequirements // per unit, measured once (unit_requirements.go)
	raw                         map[string]UnitRequirements // before definition ownership
	owners                      map[string]string           // "file\tname" -> the unit that ports it
	ownersFor                   string                      // the leaves the owners were computed for
	alone                       map[string]bool             // units that run with no other beside them (dev_schedule.go)
	unusableSaid                time.Time                   // the proxy's refusal of the account last logged (dev_schedule.go)
	// mu holds the plan and the measurement caches above for the unit whose goroutine uses
	// them; a unit lets go of it while it waits on a conversation (whileWaiting), so units
	// side by side (dev_schedule.go) never touch the plan at once
	mu sync.Mutex
}

// whileWaiting runs f — a wait on a conversation, a fork, a review — with the run's lock let go.
func (r *devRun) whileWaiting(f func()) {
	r.mu.Unlock()
	defer r.mu.Lock()
	f()
}

// markAlone: unit's next attempt runs with no other unit beside it.
func (r *devRun) markAlone(unitID string) {
	if r.alone == nil {
		r.alone = map[string]bool{}
	}
	r.alone[unitID] = true
}

// devNothingToBuildFmt: a unit closed without a conversation (args: repo, n, total, id,
// definitions of its sources, modules no reference file was found for).
const devNothingToBuildFmt = "dev_from_theorems: %[1]s unit %[2]d/%[3]d id=%[4]s has nothing of its own to build (definitions of its sources: %[5]d, all ported by other units; modules with no reference file: %[6]v; no GPU source or ISA path of its own) — closed without a conversation"

// definitionOwners assigns every reference definition to exactly one unit, in plan order:
// the first unit whose sources hold it ports it, the others do not list it. Units split
// from one node divide its sources between them (file i to sibling i mod k). 11/05
// src/program/generate.cpp was a source of 4 units, and the three units split from
// u042aaf67ce each had to port the same 90 definitions.
func (r *devRun) definitionOwners() map[string]string {
	leaves := r.plan.Leaves()
	var ids []string
	for _, l := range leaves {
		ids = append(ids, l.ID)
	}
	key := strings.Join(ids, ",")
	if r.owners != nil && r.ownersFor == key {
		return r.owners
	}
	r.owners, r.ownersFor, r.reqs = map[string]string{}, key, nil
	siblings := map[string][]string{}
	for _, l := range leaves {
		if l.Parent != "" {
			siblings[l.Parent] = append(siblings[l.Parent], l.ID)
		}
	}
	for _, l := range leaves {
		if l.Integration {
			continue
		}
		raw := r.rawRequirements(l)
		mine := map[string]bool{}
		if sib := siblings[l.Parent]; l.Parent != "" && len(sib) > 1 {
			files := append([]string(nil), raw.Sources...)
			sort.Strings(files)
			at := 0
			for i, id := range sib {
				if id == l.ID {
					at = i
				}
			}
			for i, f := range files {
				if i%len(sib) == at {
					mine[f] = true
				}
			}
		}
		for _, sym := range raw.Symbols {
			k := sym.File + "\t" + sym.Name
			if _, taken := r.owners[k]; taken {
				continue
			}
			if len(mine) > 0 && !mine[sym.File] {
				continue
			}
			r.owners[k] = l.ID
		}
	}
	return r.owners
}

// requirements measures what the reference says the unit is made of, once per unit.
// shown is what a conversation is given of the unit's requirements: the reference masked.
func (r *devRun) shown(unit DevPlanNode) UnitRequirements {
	return maskRequirements(r.requirements(unit), newRefMask(refMaskIdent, r.repo))
}

// requirements: what the unit is measured against — its raw requirements, with only the
// definitions it owns (definitionOwners).
func (r *devRun) requirements(unit DevPlanNode) UnitRequirements {
	req := r.rawRequirements(unit)
	if unit.Integration || r.plan == nil {
		return req
	}
	owners := r.definitionOwners()
	if cached, ok := r.reqs[unit.ID]; ok {
		return cached
	}
	if r.reqs == nil {
		r.reqs = map[string]UnitRequirements{}
	}
	var own []RefSymbol
	for _, sym := range req.Symbols {
		if owners[sym.File+"\t"+sym.Name] == unit.ID {
			own = append(own, sym)
		}
	}
	if len(own) != len(req.Symbols) {
		log.Printf("dev_requirements: %s unit %s ports %d of its sources' %d definitions; the rest belong to other units", r.repo, unit.ID, len(own), len(req.Symbols))
	}
	req.Symbols = own
	// the GPU and ISA requirements follow the files whose definitions the unit ports: 11/05
	// u0868e10073 owned none of its 90 and still had to write and run GPU code for its
	// sources' .cu files, which other units port
	if len(req.Symbols) != len(r.rawRequirements(unit).Symbols) {
		ownedFile := map[string]bool{}
		for _, sym := range own {
			ownedFile[sym.File] = true
		}
		var gpu []string
		for _, f := range req.GPUSources {
			if ownedFile[f] {
				gpu = append(gpu, f)
			}
		}
		req.GPUSources = gpu
		flagFiles := map[string][]string{}
		isa := map[string]bool{}
		for f, fl := range req.FlagFiles {
			if ownedFile[f] {
				flagFiles[f] = fl
				for _, x := range fl {
					isa[x] = true
				}
			}
		}
		req.FlagFiles, req.ISAFlags = flagFiles, nil
		for x := range isa {
			req.ISAFlags = append(req.ISAFlags, x)
		}
		sort.Strings(req.ISAFlags)
	}
	r.reqs[unit.ID] = req
	return req
}

func (r *devRun) rawRequirements(unit DevPlanNode) UnitRequirements {
	if req, ok := r.raw[unit.ID]; ok {
		return req
	}
	if r.raw == nil {
		r.raw = map[string]UnitRequirements{}
	}
	sha := ""
	if r.plan != nil {
		sha = r.plan.RefSHA
	}
	var req UnitRequirements
	if unit.Integration {
		tests, excluded, cuda := refIntegrationTestsWithExcluded(r.repo, sha)
		req = UnitRequirements{Tests: tests, RequireGPU: cuda, Repo: r.repo, SHA: sha}
		// the tests must be the reference's tests: every definition of the files the reference
		// builds them from is the unit's to port (11/06 uintegration01529aaa82b9 passed 28 tests
		// named like the reference's, each a wrapper running other units' invariant checks)
		req.Sources, req.Symbols = integrationTestSymbols(refBareDir(r.repo), sha, tests)
		// and the reference's own benchmarks: their counterparts are built and run by the port,
		// so the files the reference builds them from are the unit's to port too
		if b, err := evalBenchmarks(refBareDir(r.repo), sha); err == nil {
			req.Benches = b
			req.Sources, req.Symbols = withBenchSources(refBareDir(r.repo), sha, req.Sources, req.Symbols, b)
		}
		log.Printf("dev_requirements: %s integration unit %s: %d benchmark(s) of the reference to run here", r.repo, unit.ID, len(req.Benches))
		log.Printf("dev_requirements: %s integration unit %s: %d registered test(s) of the reference required, %d not (they need what the reference does not contain); GPU required=%v", r.repo, unit.ID, len(tests), len(excluded), cuda)
		for name, why := range excluded {
			log.Printf("dev_requirements:   %s not required: %s", name, why)
		}
		r.raw[unit.ID] = req
		return req
	} else if len(unit.Sources) > 0 {
		req = requirementsForSources(r.repo, sha, unit.Sources)
	} else {
		req = measureUnitRequirements(r.repo, sha, devUnitFromNode(unit, r.sections).Theory)
	}
	logUnitRequirements(r.repo, unit.ID, req)
	r.raw[unit.ID] = req
	return req
}

func (r *devRun) gpuUsable() string {
	_, u := pr_gpu_args(r.pid)
	return u
}

// dev_from_theorems drives the plan to "every unit passed".
func dev_from_theorems(pid int64, step *Step) (string, error) {
	repo := step.Owner + "/" + step.Repo

	theory := theorem_get(repo, "")
	if theory == "" {
		return "", fmt.Errorf("dev_from_theorems: no theory for %s", repo)
	}

	pr := GetPR(pid)
	task, hwInfo := "", ""
	gpuAll, _ := pr_gpu_args(pid)
	if pr != nil {
		task = strip_credentials(pr.Title)
		hwInfo = pr.HWInfo
		writeGHToken(pr.Title)
		// the dev conv must NOT know the source repo: only the dev repo and the abstract theory
		var refs []string
		for _, ref := range pr.RefRepos {
			refs = append(refs, ref.Owner+"/"+ref.Name)
		}
		task = newRefMask(refMaskText, refs...).Replace(task)
	}

	devRepos := GetDevRepos()
	if len(devRepos) == 0 {
		return "", fmt.Errorf("dev_from_theorems: no dev repo registered — the kernel pushes the code itself and has nowhere to push")
	}
	devRepo := devRepos[0]
	refSHA := devRefSHA(repo, step.SHA)
	branch := devBranchFor(repo, refSHA, pid)
	// a run started before the branch was named by what it develops left its work on a
	// pid-named branch: continue from it instead of starting over (dev_adopt.go)
	adoptLegacyDevBranch(devRepo, repo, refSHA, branch)

	// proofs are verified by the KERNEL before any dev child runs
	patchedTheory, perr := dev_proof_preflight(pid, repo, branch, theory)
	if perr != nil {
		PRFeedbackAdd(pid, "- "+perr.Error())
		return "", perr
	}
	theory = patchedTheory
	// what the modules are as one program, read in the theory stage and written into the theory
	theory = withTheoryProgramFacts(pid, repo, refSHA, theory, devRepo)
	if serr := dev_store_theory(theory, repo, branch); serr != nil {
		PRFeedbackAdd(pid, "- "+serr.Error())
		return "", serr
	}
	devMaskSweep(repo, devRepo, branch)

	plan := dev_get_plan(pid, repo, devRefSHA(repo, step.SHA), theory, branch)
	if err := devLeaseCheck(plan.Holder, thisHolder(time.Now()), time.Now(), os.Getenv(devTakeLeaseEnv) != "", holderRunning); err != nil {
		log.Printf("dev_from_theorems: %s %s: %v", repo, branch, err)
		PRFeedbackAdd(pid, "- dev_from_theorems: "+err.Error())
		return "", err
	}

	// a conversation of this run that ends abnormally leaves its record on a branch of this
	// repository (diag.go)
	SetDiagRepo(devRepo)

	run := &devRun{
		pid: pid, repo: repo, devRepo: devRepo, branch: branch, task: task,
		hwInfo: hwInfo, gpuAll: gpuAll,
		plan: plan, sections: dev_extract_file_sections(theory),
	}

	if n := plan.RejudgeIfGatesChanged(); n > 0 {
		log.Printf("dev_plan: %s %d unit(s) passed under another gate set — judged again under %s", repo, n, devGateSet)
		devPlanSave(repo, devRepo, branch, plan, "plan: rejudge under "+devGateSet)
	}
	// every code file of the reference commit has a unit: the ones no theory unit's measured
	// sources include get port units, one per directory
	// the measurements below grep and read the reference commit; a blobless clone that still
	// lacks some of its blobs would fetch them one at a time (11/06: 35 minutes between the
	// plan and the first measured unit, nothing pushed in between)
	prefetchCommitBlobs(refBareDir(repo), plan.RefSHA)
	measureStart := time.Now()
	if all := refPortSources(repo, plan.RefSHA); len(all) > 0 {
		covered := map[string]bool{}
		for _, l := range plan.Leaves() {
			if len(l.Sources) == 0 {
				for _, f := range run.requirements(l).Sources {
					covered[f] = true
				}
			}
		}
		if tests, _ := refIntegrationTests(repo, plan.RefSHA); len(tests) > 0 && plan.SetIntegrationUnit(IntegrationUnitID(plan.RefSHA)) {
			log.Printf("dev_plan: %s the reference registers %d tests: integration unit %s is the last unit", repo, len(tests), IntegrationUnitID(plan.RefSHA))
			devPlanSave(repo, devRepo, branch, plan, "plan: integration unit")
		}
		log.Printf("dev_requirements: %s %d unit(s) measured against the reference in %s", repo, len(plan.Leaves()), time.Since(measureStart).Round(time.Second))
		if n := plan.AddPortUnits(all, covered); n > 0 {
			log.Printf("dev_plan: %s reference has %d code files; theory units cover %d; %d port unit(s) added for the rest", repo, len(all), len(covered), n)
			devPlanSave(repo, devRepo, branch, plan, fmt.Sprintf("plan: %d port units", n))
		}
		// the units that passed, held to what the reference requires as measured now
		devPortRecheck(run)
	}

	staleRerun := map[string]bool{} // units after which the integration was run again (integrationStale)
	// units that nothing links run side by side (dev_schedule.go)
	lastStdout, stopErr, requeued := run.schedule(theory, staleRerun, run.runUnit)
	if stopErr != nil {
		return lastStdout, stopErr
	}
	if requeued {
		pr_push_step(pid, &Step{Kind: STEP_DEV_FROM_THEOREMS, Owner: step.Owner, Repo: step.Repo})
		return lastStdout, nil
	}
	// every unit passed verification on the real machine and review on the real branch,
	// except the deferred ones, whose files the integration unit's end-to-end run answers for
	if ids := plan.DeferredUnits(); len(ids) > 0 {
		for _, id := range ids {
			log.Printf("dev_from_theorems: %s unit %s was deferred; the last thing its review said: %s; %s", repo, id, truncStr(plan.Deferred[id].Text, 300), plan.Deferred[id].Attribution)
		}
		PRFeedbackAdd(pid, fmt.Sprintf("- dev_from_theorems: %d unit(s) deferred to the integration unit: %s", len(ids), strings.Join(ids, " ")))
	}
	leaves := plan.Leaves()
	var verdicts []string
	for i, l := range leaves {
		verdicts = append(verdicts, fmt.Sprintf("unit %d/%d: PASS — %s", i+1, len(leaves), nodeDesc(l)))
	}
	log.Printf("dev_from_theorems: %s all %d units pass. pipeline complete, branch %s ready for main conv.\n%s",
		repo, len(leaves), branch, plan.Summary())
	PRFeedbackAdd(pid, fmt.Sprintf("- dev_from_theorems: all %d units pass, branch %s ready", len(leaves), branch))
	devCompletionPR(pid, step.Owner, step.Repo, repo, branch, step.SHA, verdicts)
	log.Printf("dev_from_theorems: conv_registry:\n%s", ConvRegistryStatus())
	// one pr_pipeline is complete: the next reference commit (ref_cursor.go), whose dev
	// branch starts from this one
	recordCompletedBranch(devRepo, branch)
	advanceAfterPipeline(pid, step.Owner, step.Repo)
	return lastStdout, nil
}

// accountSpentGoesOn: whether the unit's conversation, which wrote what the mirror holds and ended
// for its account's spent quota, another account having quota (accountSpentWords), is followed in
// the same attempt by another — while tries are left. 12/09 09:27:29, 10:06:35 and 14:14:22 the
// integration conversations 6ba3170b, b66594d4 and cc0356d6 ended so after 5, 9 and 3 rounds;
// the first two each ended their attempt, judged on the tree as they left it, and the next
// attempt asked the planner again and began without what they had found.
func accountSpentGoesOn(stdout string, holdsWork bool, try int) bool {
	return holdsWork && try < 5 && strings.Contains(stdout, accountSpentWords)
}

// accountSpentGoesOnAfter: accountSpentGoesOn after pre, the last verification run at a done line
// or a change of the mirror — never after one that let the attempt end (preverifyMayEnd): the
// kernel's verdict follows it, as it does when the conversation ends itself. 12/10 10:21:51 the
// integration unit's verification passed at 5.48 tok/s and its conversation 998df6aa was told it
// may end; 8 s later it ended for its account's quota, and 213d7ccb went on from the passed tree
// as from a failure, given gate="ok", for 1h17m. Nor after endWhy, why the last check let the
// conversation end, says the branch changed files of the delta under it (mirrorEndBranchMovedFmt):
// nothing another conversation writes on that mirror can be verified, and the unit runs again.
func accountSpentGoesOnAfter(pre *preVerifyResult, endWhy, stdout string, holdsWork bool, try int) bool {
	if pre == nil || preverifyMayEnd(pre.ok, pre.out.Result.Gate) || endWhy == mirrorEndBranchMovedFmt {
		return false
	}
	return accountSpentGoesOn(stdout, holdsWork, try)
}

// %[1]s repo, %[2]s unit, %[3]s the conversation, %[4]d the try, %[5]s the last verification's gate
const accountSpentGoesOnFmt = "dev_from_theorems: %[1]s unit %[2]s: conversation %[3]s ended for its account's quota, another account having quota (try %[4]d/5) — the attempt goes on in another conversation on the same mirror, given the last verification (gate=%[5]q)"

// parkRejectedTree: whether a tree a done line's verification rejected is parked — every
// verified one: a run stopped before the attempt ends starts the unit again from it.
func parkRejectedTree(branch, baseRef string, verified bool) bool {
	return verified
}

// parkTarget: where an attempt from baseRef parks the tree a done line rejected — never its
// own base, which a park would move under its delta (branchMovedUnder). A first attempt (from
// the dev branch) parks on the unit's wip branch; a fix attempt (from that wip branch, or from
// where an earlier stopped attempt parked) on the other of the wip branch and its -cont twin.
// 11/21 08:44-10:05 a fix attempt of the integration unit had its tree rejected at seven done
// lines and parked none (its base was the wip branch): each restart, at 08:35 and 10:19,
// started it again from cbb5dc6 of 03:01.
func parkTarget(branch, baseRef, unitID string) string {
	wip := devWipBranch(branch, unitID)
	if baseRef == wip {
		return devContBranch(branch, unitID)
	}
	return wip
}

// runUnit makes ONE attempt at a unit. Returns the child's last text, whether
// the unit passed, and whether infrastructure (git) failed so the whole call
// should be re-queued.
func (r *devRun) runUnit(unit DevPlanNode, idx, total int) (stdout string, passed, requeue bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	plan := r.plan
	fail := plan.ResumeFrom(unit.ID)
	if ip, ok := plan.InProgress[unit.ID]; ok && fail.BaseRef == ip.BaseRef && ip.Kind == passedTreeOnBaseKind {
		log.Printf(passedTreeResumeLogFmt, r.repo, unit.ID, ip.BaseRef, shortSHA(ip.BaseSHA))
	} else if ok && fail.BaseRef == ip.BaseRef {
		log.Printf("dev_from_theorems: %s unit %s: its last attempt was stopped before it ended — continuing from the tree it had rejected at %s (gate=%q)", r.repo, unit.ID, ip.BaseRef, ip.Kind)
		// a park the plan recorded without its gates' text: the newest whole text written for
		// the unit (gatesTextDir) is what the parked tree was rejected for
		if ip.Kind != "" && ip.Text == "" {
			if text := newestGatesText(unit.ID); text != "" {
				fail.Text, fail.Copies = text, gateSection(text, gateKindsOf(text), "kernel_copied")
			}
		}
	}
	// a unit another unit's review faulted starts from that verdict, as a fix attempt, on
	// the branch as it stands (its own code is already there)
	if f, ok := plan.TakeReopen(unit.ID); ok {
		fail = f
		plan.LastFailure[unit.ID] = f
		plan.FixAttempts[unit.ID] = 1
		log.Printf("dev_from_theorems: %s unit %s runs again on a later review's verdict: %s", r.repo, unit.ID, truncStr(f.Text, 300))
		devPlanSave(r.repo, r.devRepo, r.branch, plan, fmt.Sprintf("plan: unit %s reopened", unit.ID))
	}
	attempt := plan.FixAttempts[unit.ID] + 1
	baseRef := r.branch
	if fail.BaseRef != "" {
		baseRef = fail.BaseRef
	}

	// a unit with nothing measured to build: no definition of its own (every one belongs to
	// another unit, or its theory names no reference file), no GPU source, no ISA path. 11/05
	// u208dfb4222 ("sources []; definitions to port 0") would have passed on anything written.
	if req := r.requirements(unit); !unit.Integration && req.RefRead && len(req.Symbols) == 0 && !req.GPU() && len(req.ISAFlags) == 0 {
		log.Printf(devNothingToBuildFmt, r.repo, idx+1, total, unit.ID, len(r.rawRequirements(unit).Symbols), req.Unmeasured)
		plan.MarkUnitPass(unit)
		devPlanSave(r.repo, r.devRepo, r.branch, plan, fmt.Sprintf("plan: unit %s has nothing of its own to build", unit.ID))
		return "", true, false
	}
	if st, ok := plan.ReviewPending[unit.ID]; ok {
		log.Printf("dev_from_theorems: %s unit %d/%d id=%s was verified and pushed before the run stopped — resuming with its review",
			r.repo, idx+1, total, unit.ID)
		return r.reviewUnit(unit, idx, total, "", st, "")
	}

	endWait := gitWaitBegin(r.devRepo, "unit "+unit.ID, fmt.Sprintf(gitUnitWaitNextFmt, baseRef))
	cloneDir, err := devUnitCloneDir(r.devRepo, unit.ID)
	// a round of attempts of the sync ended without one: how the attempt goes on is the
	// conversation's answer to what the kernel measured (git_judge.go)
	for round := 1; err != nil && gitJudge(r.devRepo, unit.ID, round, err); round++ {
		cloneDir, err = devUnitCloneDir(r.devRepo, unit.ID)
		if err == nil {
			gitJudgeFollowed(r.devRepo, unit.ID, "the round after it synced")
		} else {
			gitJudgeFollowed(r.devRepo, unit.ID, fmt.Sprintf("the round after it ended without a sync too (%v)", err))
		}
	}
	endWait()
	if err != nil {
		log.Printf("dev_run: %s no local clone: %v", r.repo, err)
		return "", false, true
	}
	if baseRef != r.branch && fail.BaseSHA != "" {
		keepKernelWip(cloneDir, r.devRepo, baseRef, fail.BaseSHA)
	}
	if err := gitUseBranchFromRemote(cloneDir, baseRef, r.branch); err != nil {
		log.Printf("dev_run: %s checkout %s: %v", r.repo, baseRef, err)
		return "", false, true
	}
	mirror := devUnitMirrorDir(r.devRepo, unit.ID)
	// parts of the unit's last attempt still writing its mirror would write into this one's
	if n := partsRunning(unit.ID); n > 0 {
		log.Printf(partsOfLastAttemptWaitFmt, r.repo, unit.ID, n)
		ended := true
		r.whileWaiting(func() { ended = waitPartsEnded(unit.ID, partsOfLastAttemptMax, 10*time.Second) })
		if !ended {
			log.Printf(partsOfLastAttemptStillFmt, r.repo, unit.ID, partsRunning(unit.ID), partsOfLastAttemptMax)
		}
	}
	base, err := primeMirror(cloneDir, mirror)
	if err != nil {
		log.Printf("dev_run: %s %v", r.repo, err)
		return "", false, true
	}
	if unit.Integration {
		// other units' maps are theirs as the dev branch holds them (port_gate.go)
		if back := otherMapsToBranch(cloneDir, mirror, r.branch, unit.ID); len(back) > 0 {
			log.Printf(otherMapsToBranchLogFmt, r.repo, unit.ID, len(back), strings.Join(back, " "), "origin/"+r.branch)
		}
		// the outbound words written into code read back (outbound_back.go)
		if back := readBackOutboundWords(mirror); len(back) > 0 {
			log.Printf(readBackLogFmt, r.repo, unit.ID, len(back), strings.Join(back, " "))
		}
		// a variable defined twice word for word does not compile (drop_redefinitions.go)
		if dropped := dropRepeatedDefinitions(mirror); len(dropped) > 0 {
			log.Printf(dropRepeatedLogFmt, r.repo, unit.ID, len(dropped), strings.Join(dropped, "; "))
		}
	}
	// a clone the conversation makes into the mirror gives it this commit's tree here too
	if sha := gitHeadOf(cloneDir); sha != "" {
		RegisterMirrorTip(mirror, cloneDir, sha)
		defer UnregisterMirrorTip(mirror)
	}

	forgetUnitWon(unit.ID) // the attempt's parts start until a tree of this attempt passes
	// a tree of the unit that passed every gate and was pushed before this run, its review not
	// given: the unit is reviewed from it, with no planner, conversation or verification
	resumed, hasResumed := plan.PassedPushedOf(unit.ID)
	if hasResumed {
		// the record stands for the tree only while its commit is in the branch the run pushes to
		if ok, why := passedPushStands(cloneDir, r.branch, resumed); !ok {
			log.Printf(devPassedPushedGoneFmt, r.repo, unit.ID, resumed.At.UTC().Format("01/02 15:04:05"), why)
			plan.DropPassedPushed(unit.ID)
			devPlanSave(r.repo, r.devRepo, r.branch, plan, fmt.Sprintf("plan: %s pushed tree no longer on %s", unit.ID, r.branch))
			hasResumed = false
		}
	}
	prompt := ""
	if !hasResumed {
		prompt = r.unitPrompt(unit, idx, total, attempt, fail, baseRef)
	}
	role := devUnitRole(unit.ID, idx, attempt)
	log.Printf("dev_from_theorems: %s unit %d/%d id=%s attempt %d forking %s (prompt %d bytes, base %s, modules: %s)",
		r.repo, idx+1, total, unit.ID, attempt, role, len(prompt), baseRef, nodeDesc(unit))

	if unit.Integration {
		raw := r.rawRequirements(unit)
		RegisterIntegrationEval(unit.ID, evalIntegration(r.pid, r.repo, raw.SHA, r.devRepo, unit.ID, raw.Benches, newRefMask(refMaskIdent, r.repo).Replace))
		defer UnregisterIntegrationEval(unit.ID)
	}
	cond := devUnitCondition()
	var child int64
	var pre *preVerifyResult // the last verification run at a done line (dev_preverify.go)
	// leanCopied: the newest lean_copied text a verification of this attempt measured
	// (leanCopiedKept)
	var leanCopied string
	// won: the attempt's first verification that passed every gate — its tree, as it was taken,
	// is pushed at once (devPushWon), and the plan records it (PassedPushed); wonOut, wonPushed:
	// that push
	var won *preVerifyResult
	var wonOut UnitVerifyOutcome
	wonPushed := false
	if hasResumed {
		wonOut = wonOutcomeFromRecord(resumed)
		// gates a restart brought are not measured on a tree verified before it
		if facts, text := passedPushReviewFacts(resumed, kernelBuild()); text != "" {
			for k, v := range facts {
				wonOut.Status[k] = v
			}
			log.Printf("dev_from_theorems: %s unit %s: %s", r.repo, unit.ID, text)
		}
		won, wonPushed = &preVerifyResult{ok: true, out: wonOut, at: resumed.At}, true
		log.Printf(devPassedPushedResumeFmt, r.repo, unit.ID, resumed.At.UTC().Format("01/02 15:04:05"), resumed.Pushed)
	}
	var convID string
	var status map[string]string
	verifying := 0 // the attempt's verifications running with the run's lock let go
	for try := 1; won == nil && try <= 5; try++ {
		var ferr error
		r.whileWaiting(func() { waitRoleEnded(role, r.repo, unit.ID) })
		unchanged := 0
		endWhy := "" // why the last check let the conversation end, as the mirror's verification reports it
		checkFrom := func(fromMirror bool) (bool, string) {
			preVerifySettle(r.repo, unit.ID)
			r.mu.Lock() // the conversation's goroutine; the unit's waits on it with the lock let go
			defer r.mu.Unlock()
			if won != nil {
				// a tree of the attempt passed every gate: it is what the attempt pushes, and a
				// change written since is neither verified nor in it (devPushWon)
				log.Printf(devWonAgainLogFmt, r.repo, unit.ID, won.at.UTC().Format("15:04:05"))
				endWhy = fmt.Sprintf(devWonReportFmt, won.at.UTC().Format("15:04:05"), preVerifyLogFields(won.out), len(won.heldChanged), len(won.heldRemoved))
				return true, endWhy
			}
			if changed, removed, err := treeDelta(mirror, base); err == nil && pre.sameRejected(deltaDigest(mirror, changed, removed)) {
				if fromMirror {
					// a change of the mirror that left its delta that of the last verification is not a
					// done line: it is not verified again and does not count toward ending the attempt
					log.Printf(preVerifyMirrorSameFmt, r.repo, unit.ID, pre.out.Result.Gate)
					return false, ""
				}
				unchanged++
				if pre.unchangedEnd(unchanged) {
					log.Printf("dev_preverify: %s unit %s (%s): the files are those of the last rejected verification (gate=%q) for the %d%s time — the conversation ends and the tree is judged",
						r.repo, unit.ID, role, pre.out.Result.Gate, unchanged, ordinalSuffix(unchanged))
					endWhy = fmt.Sprintf(mirrorEndUnchangedFmt, pre.out.Result.Gate)
					return true, ""
				}
				log.Printf("dev_preverify: %s unit %s (%s): the files are those of the last rejected verification (gate=%q) — the conversation is told nothing changed (%d of %d)",
					r.repo, unit.ID, role, pre.out.Result.Gate, unchanged, preVerifyUnchangedMax)
				if unchanged > 1 {
					return false, UnchangedReport(mirror, unchanged)
				}
				noteMirrorVerifyGates(unit.ID, pre.out.Result.Gates)
				return false, preVerifyReport(pre.out)
			}
			unchanged = 0
			startedAt := time.Now()
			mapThen, _ := os.ReadFile(filepath.Join(mirror, PortMapPath(unit.ID)))
			tree := verifiedTreeOf(mirror, base)
			if l := filesSinceLastLog(r.repo, unit.ID, pre, tree.files); l != "" {
				log.Print(l)
			}
			// the files this verification builds, as they are now: pushed to the unit's best
			// branch if its run's tokens agree (e2e_agreed_tree.go), and, if it passes, what the
			// attempt pushes (devPushWon)
			held, heldChanged, heldRemoved := keepVerifiedDelta(mirror, tree.files)
			// the build and test hold no plan: the run's lock is let go while they run, the slots
			// bounding how many run at once (verify_slots.go). 12/12 from 16:04:59 the done-line
			// verifications of five units ran one after another for 34 minutes with the lock held,
			// and u4decb4e657, whose conversation had ended at 16:04:58, took it at 16:38:28 to
			// push; p3798e66f3c, passed at 16:28:18, was reviewed from 17:42:02
			gpu, shown := r.gpuUsable(), r.shown(unit)
			verifying++ // read under the lock: the attempt's verdict waits for it (below)
			o := r.verifyLetGo(func() UnitVerifyOutcome {
				return devVerifyOnly(cloneDir, mirror, r.branch, baseRef, unit.ID, gpu, base, shown)
			})
			verifying--
			noteMirrorVerifyGates(unit.ID, o.Result.Gates)
			noteMirrorTold(unit.ID, time.Now(), time.Since(startedAt))
			if errors.Is(o.Err, errBranchMoved) {
				os.RemoveAll(held)
				endWhy = mirrorEndBranchMovedFmt
				return true, "" // nothing it writes now can be verified: the unit runs again, alone
			}
			passed := o.Err == nil && o.Verified && o.Result.Passed()
			// the mirror as it is now, written while the build ran too: what a rejected tree parks
			changed, removed, _ := treeDelta(mirror, base)
			judged := pre.lastJudged()
			// the tree whose tokens agreed, and what differs from it now (e2e_agreed_tree.go)
			whole := wholeTreeOf(base, tree.files)
			if m, had := e2eMeasureOf(unit.ID); had && m.TokensAgree && !m.At.Before(startedAt) {
				keptNow := noteE2EAgreedTree(unit.ID, whole, startedAt, m.Rate)
				noteE2EAgreedRun(unit.ID, startedAt, m.Rate, m.RateLife, tree.digest)
				if !keptNow {
					if t, ok := e2eAgreedTreeOf(unit.ID); ok {
						log.Printf(e2eAgreedSlowerLogFmt, r.repo, unit.ID, m.Rate, t.At.Format("15:04:05"), t.Rate)
					}
				} else {
					// pushed where no park goes over it, and the park the unit continues from
					best := devBestBranch(r.branch, unit.ID)
					msg := fmt.Sprintf(e2eAgreedBestMsgFmt, unit.ID, m.Rate, startedAt.Format("2006-01-02 15:04:05"))
					if held == "" {
						log.Printf(e2eAgreedBestFailedLogFmt, r.repo, unit.ID, best, "its files were not kept as the verification began")
					} else if err := commitDelta(cloneDir, r.devRepo, baseRef, best, held, heldChanged, heldRemoved, msg); err != nil {
						log.Printf(e2eAgreedBestFailedLogFmt, r.repo, unit.ID, best, err)
					} else {
						sha := KernelPushed(r.devRepo, best)
						noteE2EAgreedPark(unit.ID, best, sha, startedAt)
						log.Printf(e2eAgreedParkFmt, best, startedAt.Format("15:04:05"), r.repo, unit.ID)
						// the plan's tree to continue from is this push (e2e_agreed_tree.go)
						noteBestInProgress(plan, unit.ID, o.Result, best, sha)
						devPlanSave(r.repo, r.devRepo, r.branch, plan, fmt.Sprintf("plan: %s tree whose tokens agreed pushed to %s", unit.ID, best))
					}
					if err := storeE2EAgreed(r.devRepo, unit.ID); err != nil {
						log.Printf(e2eAgreedStoreFailedLogFmt, unit.ID, err)
					}
				}
			}
			// test.sh failing where a verification of the unit passed it (smoke_since.go)
			fewer := noteSmoke(unit.ID, whole, startedAt, o.Result.Smoke)
			rateNow := 0.0
			if m, had := e2eMeasureOf(unit.ID); had && !m.At.Before(startedAt) {
				rateNow = m.Rate
				// a judged run: its tokens agreeing from the first beside the most the unit's did,
				// and the most pushed where the conversation can take its files (e2e_most_tree.go)
				if m.Pos >= 0 && !m.TokensAgree {
					since, keptNow := noteE2EMost(unit.ID, whole, startedAt, m.Pos, m.Generated)
					fewer += since
					if keptNow {
						most := devMostBranch(r.branch, unit.ID)
						msg := fmt.Sprintf(e2eMostMsgFmt, unit.ID, m.Pos, m.Generated, startedAt.Format("2006-01-02 15:04:05"))
						if held == "" {
							log.Printf(e2eMostPushFailedLogFmt, r.repo, unit.ID, most, "its files were not kept as the verification began")
						} else if err := commitDelta(cloneDir, r.devRepo, baseRef, most, held, heldChanged, heldRemoved, msg); err != nil {
							log.Printf(e2eMostPushFailedLogFmt, r.repo, unit.ID, most, err)
						} else {
							sha := KernelPushed(r.devRepo, most)
							noteE2EMostPushed(unit.ID, startedAt, most, sha)
							log.Printf(e2eMostPushedLogFmt, most, sha, r.repo, unit.ID, m.Pos)
						}
					}
				}
			}
			if held != "" && !passed {
				os.RemoveAll(held)
			}
			regressed := e2eAgreedSince(unit.ID, whole, e2eAgreedTextIn(cloneDir, unit.ID), mirrorText(mirror), rateNow) + fewer +
				gatesRegressed(judged, o, string(mapThen), PortMapPath(unit.ID)) +
				portIncompleteGrew(judged, o, string(mapThen), PortMapPath(unit.ID), r.shown(unit).Symbols) +
				kernelUnportedGrew(judged, o, string(mapThen), PortMapPath(unit.ID)) +
				kernelCopiedRowsChanged(judged, o, string(mapThen), PortMapPath(unit.ID))
			filesNow := tree.files
			onMap := gatesPassedOnMap(judged, o, filesNow, string(mapThen), PortMapPath(unit.ID))
			runs := gateRunsFrom(judged, o, startedAt)
			// the verdict of the last verification again, with a quota wait between them (quota_wait.go)
			sameOverWait := quotaSameVerdict(pre, o, startedAt)
			if sameOverWait != "" {
				log.Printf(quotaSameVerdictLogFmt, r.repo, unit.ID, strings.ReplaceAll(strings.TrimSpace(sameOverWait), "\n", " "))
			}
			pre = &preVerifyResult{ok: passed, digest: tree.digest, out: o, portMap: string(mapThen), at: startedAt, ended: time.Now(), judged: judged, files: filesNow, gateRuns: runs}
			if c := gateSection(o.Result.GateText, o.Result.Gates, "lean_copied"); c != "" {
				leanCopied = c
			}
			if passed && held != "" {
				pre.held, pre.heldChanged, pre.heldRemoved = held, heldChanged, heldRemoved
				if won == nil {
					won = pre
					noteUnitWon(unit.ID, startedAt) // no part is started after it (integration_model_plan.go)
					log.Printf(devWonLogFmt, r.repo, unit.ID, startedAt.UTC().Format("15:04:05"), len(heldChanged), len(heldRemoved))
					// pushed at once, and the plan records it: a run stopped before the attempt
					// ends reviews the unit from it, not verifying the tree again
					if o := devPushWon(cloneDir, r.devRepo, r.branch, baseRef, unit.ID, nodeDesc(unit), won); o.Err == nil {
						wonOut, wonPushed = o, true
						conv := "" // the attempt's conversation, for a review resumed from the record
						if child != 0 {
							conv = getMeta(child).ConvID
						}
						plan.NotePassedPushed(unit.ID, DevPassedPush{Pushed: o.Pushed, SHA: wonPushSHA(r.devRepo, r.branch, baseRef), Kernel: kernelBuild(), At: startedAt, Status: passedPushStatus(o.Status, conv), Changed: o.Changed, Removed: o.Removed})
						devPlanSave(r.repo, r.devRepo, r.branch, plan, fmt.Sprintf("plan: %s passed every gate, pushed into %s at once", unit.ID, r.branch))
						log.Printf(devWonPushedLogFmt, r.repo, unit.ID, o.Pushed)
					} else {
						log.Printf(devWonPushLaterLogFmt, r.repo, unit.ID, o.Err)
					}
				} else {
					os.RemoveAll(held)
				}
			}
			still := gatesStillFailing(runs)
			if still != "" {
				log.Printf("dev_preverify: %s unit %s: %s", r.repo, unit.ID, strings.ReplaceAll(strings.TrimSpace(still), "\n", "; "))
			}
			if onMap != "" {
				log.Printf("dev_preverify: %s unit %s: %s", r.repo, unit.ID, onMap)
			}
			if regressed != "" {
				log.Printf("dev_preverify: %s unit %s: %s", r.repo, unit.ID, truncStr(strings.TrimSpace(regressed), preVerifyGateTextLogMax))
			}
			end := preverifyMayEnd(passed, o.Result.Gate)
			log.Printf("dev_preverify: %s unit %s (%s): %s — %s", r.repo, unit.ID, role,
				preVerifyLogFields(o), map[bool]string{true: "the conversation may end", false: "sent back to the conversation"}[end])
			if o.Result.GateText != "" {
				log.Print(gatesLogLine(r.repo, unit.ID, o.Result.GateText, o.Result.Gates, time.Now()))
			}
			if o.Result.Smoke == "fail" {
				// 11/26 19:55:06 test.sh exited 1 and the log held nothing of why
				// its head: the lines telling of a failure come first (smokeFailLines); 11/27
				// 03:24:08 the log kept the output's last 3000 bytes, sections that all passed
				log.Printf(preVerifySmokeLogFmt, r.repo, unit.ID, o.Result.TestExit, truncStr(o.Result.TestOut, preVerifyGateTextLogMax))
			}
			if o.Result.Compile == "fail" {
				log.Print(compileLogLine(r.repo, unit.ID, o.Result.BuildOut, time.Now()))
			}
			if end {
				endWhy = preVerifyReport(o)
				return true, ""
			}
			// what it rejected is parked, so a run stopped before this attempt ends starts the
			// unit again from it, not from the dev branch (11/20 02:49 → 03:38)
			if notePreverifySeen(plan, unit.ID, o) {
				devPlanSave(r.repo, r.devRepo, r.branch, plan, fmt.Sprintf("plan: %s's conversation saw its scripts run here", unit.ID))
			}
			if parkRejectedTree(r.branch, baseRef, o.Verified && o.Err == nil) {
				wip := parkTarget(r.branch, baseRef, unit.ID)
				msg := fmt.Sprintf("unit %s: rejected at a done line, parked [compile=%s smoke=%s gate=%s]", unit.ID, o.Result.Compile, o.Result.Smoke, gateOf(o.Result))
				if err := commitDelta(cloneDir, r.devRepo, baseRef, wip, mirror, changed, removed, msg); err != nil {
					log.Printf("dev_preverify: %s unit %s: the rejected tree was not parked on %s: %v", r.repo, unit.ID, wip, err)
				} else {
					sha := KernelPushed(r.devRepo, wip)
					// the tree whose tokens agreed is where a stopped attempt continues from
					// (e2e_agreed_tree.go)
					// parked here only when it was not pushed to its own branch
					if _, pushed := e2eAgreedParkOf(unit.ID); !pushed && e2eAgreedParks(unit.ID, whole) {
						noteE2EAgreedPark(unit.ID, wip, sha, startedAt)
						log.Printf(e2eAgreedParkFmt, wip, startedAt.Format("15:04:05"), r.repo, unit.ID)
					}
					parked := parkedTreeFailure(o.Result, wip, sha)
					if p, had := e2eAgreedParkOf(unit.ID); had && p.Branch != wip {
						parked = parkedTreeFailure(o.Result, p.Branch, p.SHA)
					}
					// a run stopped before the attempt ends continues with the attempt's newest
					// lean_copied too (leanCopiedKept)
					parked.LeanCopied = leanCopiedKept(parked, leanCopied)
					plan.NoteInProgress(unit.ID, parked)
					if err := mirrorKnowsPark(mirror, cloneDir, wip, sha); err != nil {
						log.Printf("dev_preverify: %s unit %s: the mirror was not given %s: %v", r.repo, unit.ID, wip, err)
					}
					devPlanSave(r.repo, r.devRepo, r.branch, plan, fmt.Sprintf("plan: %s rejected tree parked on %s", unit.ID, wip))
					log.Printf("dev_preverify: %s unit %s: the rejected tree is parked on %s — a run stopped before this attempt ends continues from it", r.repo, unit.ID, wip)
				}
			}
			ported := portedChangedText(portedKernelsChanged(mirror, unit.ID, func(f string) ([]byte, bool) {
				b, has, _, known := mirrorBranchFile(unit.ID, f)
				return b, known && has
			}))
			if ported != "" {
				log.Printf("dev_preverify: %s unit %s: %s", r.repo, unit.ID, truncStr(strings.TrimSpace(ported), preVerifyGateTextLogMax))
			}
			leanConst := leanConstantTheorems(cloneDir, mirror, changed)
			if leanConst != "" {
				log.Printf("dev_preverify: %s unit %s: %s", r.repo, unit.ID, strings.ReplaceAll(strings.TrimSpace(leanConst), "\n", "; "))
			}
			callsGone := runCallsRemovedSince(cloneDir, mirror, unit.ID, baseRef) + e2eModelRunsDropped(cloneDir, mirror, unit.ID, baseRef)
			if callsGone != "" {
				log.Printf("dev_preverify: %s unit %s: %s", r.repo, unit.ID, strings.ReplaceAll(strings.TrimSpace(callsGone), "\n", "; "))
			}
			report := preVerifyReport(o) + quotaWrittenInWait(time.Now()) + sameOverWait + still + leanConst + callsGone + regressed + ported + preVerifySince(startedAt, mirrorWritesSince(unit.ID, startedAt)) + compileSymbolFacts(o.Result.Compile, mirror)
			if o.Result.Compile != "fail" {
				compileRepeatReset(unit.ID)
			}
			if o.Result.Compile == "fail" {
				if same := compileRepeatText(unit.ID, mirror, o.Result.BuildOut, time.Now()); same != "" {
					log.Printf("dev_preverify: %s unit %s: %s", r.repo, unit.ID, strings.ReplaceAll(strings.TrimSpace(same), "\n", "; "))
					report += same
				}
				// build.sh's output once: compile_error is "build.sh exit=N: " and the same output
				if owners := compileErrorOwners(unit.ID, o.Result.BuildOut); owners != "" {
					// what the conversation is told of the files, in the log too: 11/25 06:31-06:48 it
					// could not be read from the log whose src/rt/graph.cpp was said to be
					log.Printf(preVerifyOwnersLogFmt, r.repo, unit.ID, owners)
					report += owners
				}
				if lost := linkLostDefinitions(unit.ID, o.Result.BuildOut); lost != "" {
					log.Printf("dev_preverify: %s unit %s: %s", r.repo, unit.ID, strings.ReplaceAll(strings.TrimSpace(lost), "\n", "; "))
					report += lost
				}
				if inc := includeLinesOf(unit.ID, o.Result.BuildOut); inc != "" {
					log.Printf("dev_preverify: %s unit %s: %s", r.repo, unit.ID, strings.ReplaceAll(strings.TrimSpace(inc), "\n", "; "))
					report += inc
				}
				if notIn := linkNotTakenIn(mirror, o.Result.BuildOut, o.Result.Build, unit.ID); notIn != "" {
					log.Printf("dev_preverify: %s unit %s: %s", r.repo, unit.ID, strings.ReplaceAll(strings.TrimSpace(notIn), "\n", "; "))
					report += notIn
				}
			}
			if len(o.Result.GateFiles) > 0 {
				report += "\n" + gateFileOwners(unit.ID, o.Result.Gate, o.Result.GateFiles)
			}
			return false, report
		}
		check := func() (bool, string) {
			end, rep := checkFrom(false)
			if unit.Integration && !end {
				// what the done line was answered goes to the unit's parts too (mirror_verify.go)
				mirrorVerifyShare(unit.ID, rep)
			}
			return end, rep
		}
		RegisterPreVerify(role, check)
		if unit.Integration {
			// a change of its port map is answered at once by the map's gates (port_check_now.go)
			portReq := r.shown(unit)
			cancelAfterIntegrationParts(unit.ID)
			registerPortSymbols(unit.ID, portReq.Symbols)
			// the copies the tree continued from holds, measured before any verification of the
			// attempt: its rows into them and its parts' lines of them go by them (mirror_writes.go)
			noteMirrorBranch(unit.ID, cloneDir, "origin/"+r.branch)
			if held := startCopiedKernels(mirror, unit.ID); len(held) > 0 {
				noteCopiedHeld(unit.ID, held)
				log.Printf(startCopiedLogFmt, r.repo, unit.ID, len(held))
			}
			// the map continued from holds no row no gate counts (mirror_writes.go)
			if gone := startMapRowsNoGateCounts(mirror, unit.ID); len(gone) > 0 {
				log.Printf(startMapRowsLogFmt, r.repo, unit.ID, len(gone), PortMapPath(unit.ID), strings.Join(gone, "; "))
			}
			if gone := startMapDuplicateRows(mirror, unit.ID, portReq.Symbols); len(gone) > 0 {
				log.Printf(startMapDuplicatesLogFmt, r.repo, unit.ID, len(gone), PortMapPath(unit.ID), strings.Join(gone, "; "))
			}
			registerPortCheck(unit.ID, func() string {
				changed, _, err := treeDelta(mirror, base)
				if err != nil {
					return ""
				}
				in := unitGateInput(mirror, unit.ID, portReq, changed, ProcTrace{}, ProcTrace{}, NoToolchainBuild{})
				return portGatesNow(in, PortMapPath(unit.ID))
			})
			// a change of the mirror by any of the unit's conversations is verified too
			// (mirror_verify.go)
			registerMirrorVerify(unit.ID, func() (bool, string) {
				end, rep := checkFrom(true)
				if end && rep == "" {
					rep = endWhy
				}
				return end, rep
			})
		}
		// an attempt continuing from the unit's parked tree whose tokens agreed verifies that tree
		// as it was parked before any conversation writes over it; passed, it is the attempt's, and
		// no conversation is started (devPushWon)
		if try == 1 && won == nil && unit.Integration {
			if p, ok := e2eAgreedParkOf(unit.ID); ok && p.Branch == baseRef {
				log.Printf(devParkedFirstLogFmt, r.repo, unit.ID, baseRef, shortSHA(p.SHA))
				r.whileWaiting(func() { checkFrom(true) })
				if won != nil {
					UnregisterPreVerify(role)
					registerMirrorVerify(unit.ID, nil)
					registerPortCheck(unit.ID, nil)
					registerPortSymbols(unit.ID, nil)
					log.Printf(devParkedPassedLogFmt, r.repo, unit.ID, baseRef)
					break
				}
			}
		}
		r.whileWaiting(func() { child, ferr = ForkWithTermination(prompt, ".", role, cond) })
		if ferr != nil {
			UnregisterPreVerify(role)
			registerMirrorVerify(unit.ID, nil)
			registerPortCheck(unit.ID, nil)
			registerPortSymbols(unit.ID, nil)
			log.Printf("dev_from_theorems: %s unit %s fork failed (try %d/5): %v", r.repo, unit.ID, try, ferr)
			continue
		}
		if unit.Integration {
			// the planner's parts, each a work conversation under this one on the same tree
			a := integrationAnswerOf(unit.ID)
			body := newRefMask(refMaskIdent, r.repo).Replace(integrationModelBlock(evalModel()) + a.Block() + newDevRepoFacts(r.devRepo, baseRef, mirror).Block())
			notePartMirrorBase(unit.ID, mirror)
			noteMirrorBranch(unit.ID, cloneDir, "origin/"+r.branch)
			startIntegrationPartsOf(unit.ID, child, partsE2EFirst(unit.ID, partsCopiesFirst(a.Parts, a.PartFiles, a.Facts), a.PartFiles), body, a.PartFiles)
		}
		// the fork returns at once and the conversation runs until Wait returns: the check
		// stays registered for all of it (11/05 07:14:08 dev_fix_1 of u12d8dd5102 ended with no
		// check at all — it had been unregistered the moment the fork returned)
		r.whileWaiting(func() {
			Wait(child)
			waitAbandoned(child, r.repo, unit.ID)
		})
		// a verification a part's write started, running with the lock let go, ends before the
		// attempt reads what it found (won, pre)
		waitVerifications(r, &verifying)
		unitID := unit.ID
		afterIntegrationParts(unitID, func() {
			registerMirrorVerify(unitID, nil)
			registerPortCheck(unitID, nil)
			registerPortSymbols(unitID, nil)
		})
		UnregisterPreVerify(role)
		if m := getMeta(child); m != nil && m.ConvID != "" {
			convID = m.ConvID
			RegisterConv(r.pid, convID, r.repo, role, idx+1)
			ConvDone(convID, "done")
			plan.SetConv(unit.ID, convID)
		}
		stdout, status = devCollectLite(child, r.repo)
		// only "the child did nothing" is worth a fresh child; anything else is
		// judged by what is in the mirror, not by what the child says about it
		if status["compile"] == "no_response" && mirrorHoldsWork(mirror, base) && !strings.Contains(stdout, ModelDowngradeMarker) {
			// the tree holds work — the conversation's or the conversations it or the kernel
			// started under it — and is judged, not reset: 11/23 03:33:34 the integration
			// conversation 7b343129 ended on the provider's 502s having written nothing itself,
			// was read as no response, and primeMirror wiped what its part conversations had
			// written in the mirror for an hour
			log.Printf(mirrorHoldsWorkFmt, r.repo, unit.ID, shortID(convID))
			delete(status, "compile")
		}
		if status["compile"] == "no_response" || strings.Contains(stdout, ModelDowngradeMarker) {
			log.Printf("dev_from_theorems: %s unit %s no response (try %d/5), retrying fresh", r.repo, unit.ID, try)
			base, _ = primeMirror(cloneDir, mirror)
			continue
		}
		// a conversation the proxy's refusals ended before it wrote anything is not an
		// attempt at the unit: judging the mirror would judge the branch's existing code and
		// spend one of the unit's fix attempts on the proxy. 11/19 units p45808a8a9c,
		// pb0569948de and p984d0d954f each lost one that way between 06:53 and 07:08.
		if status[apiEndedKey] == "true" {
			if changed, removed, err := treeDelta(mirror, base); err == nil && len(changed) == 0 && len(removed) == 0 {
				log.Printf("dev_from_theorems: %s unit %s: its conversation ended on an API error with nothing written (try %d/5) — not an attempt, starting another", r.repo, unit.ID, try)
				continue
			}
		}
		// a conversation ended for its account's spent quota, another account having quota, is
		// not the end of its attempt: another is started in an account with quota on the same
		// mirror, given the last verification as an attempt's failure is (accountSpentGoesOn)
		if accountSpentGoesOnAfter(pre, endWhy, stdout, mirrorHoldsWork(mirror, base), try) {
			f := parkedTreeFailure(pre.out.Result, parkTarget(r.branch, baseRef, unit.ID), "")
			f.LeanCopied = leanCopiedKept(f, leanCopied)
			log.Printf(accountSpentGoesOnFmt, r.repo, unit.ID, shortID(convID), try, gateOf(pre.out.Result))
			prompt = r.unitPrompt(unit, idx, total, max(attempt, 2), f, baseRef)
			continue
		}
		break
	}

	// the conversation may have started others; do not judge half a unit
	if convID != "" && VerifySeen(convID) {
		if plan.VerifySeen == nil {
			plan.VerifySeen = map[string]bool{}
		}
		plan.VerifySeen[unit.ID] = true
	}
	if convID != "" {
		waited, settled := attemptWaitsBelow(wonPushed, func() bool {
			var settled bool
			r.whileWaiting(func() { settled = WaitConvTree(convID, 90*time.Minute, 10*time.Second) })
			return settled
		})
		if !waited {
			log.Printf(attemptNotWaitedBelowFmt, r.repo, unit.ID, shortID(convID), won.at.UTC().Format("15:04:05"), wonOut.Pushed)
		} else if !settled {
			log.Printf("dev_from_theorems: %s unit %s: conversations below %s still running after 90 min", r.repo, unit.ID, shortID(convID))
		}
		if m := ConvManifest(convID); len(m.Children) > 0 {
			log.Printf("dev_from_theorems: %s unit %s started %d conversation(s): %v", r.repo, unit.ID, len(m.Flatten()), sortedStatuses(m))
		}
	}

	// gpu bookkeeping still reads the child's own p2p report (a measurement it made)
	if status != nil {
		dev_update_gpu(r.pid, status, r.gpuAll, r.gpuUsable())
	}

	// ---- the kernel's verdict, on the real machine -------------------------------------------------
	var out UnitVerifyOutcome
	if won != nil {
		defer os.RemoveAll(won.held)
	}
	baseBefore := KernelPushed(r.devRepo, baseRef) // a commit the verdict's push puts on baseRef differs
	for try := 1; try <= 3; try++ {
		if won != nil {
			out = wonVerdict(wonPushed, wonOut, func() UnitVerifyOutcome {
				return devPushWon(cloneDir, r.devRepo, r.branch, baseRef, unit.ID, nodeDesc(unit), won)
			})
		} else if out.Verified {
			out = devRetryPush(cloneDir, mirror, r.devRepo, r.branch, baseRef, unit.ID, out)
		} else {
			if changed, removed, _ := treeDelta(mirror, base); try == 1 && pre.endedOn(deltaDigest(mirror, changed, removed)) {
				// the tree the conversation ended on is the one the kernel just verified — passed,
				// or failed on a gate outside the unit (11/22 16:58:43 integration_reference_impl_missing
				// let the conversation end, and the same tree was built and run again from 16:59:06)
				log.Printf("dev_verify: unit %s: the tree is the one verified at the done line — that verification is used", unit.ID)
				out = pre.out
				out.msg = fmt.Sprintf("unit %s: %s [compile=%s smoke=%s gate=%s kernels=%s, verified by the kernel]", unit.ID, truncStr(nodeDesc(unit), 120), out.Result.Compile, out.Result.Smoke, gateOf(out.Result), out.Result.Test.LaunchCount())
				out = devRetryPush(cloneDir, mirror, r.devRepo, r.branch, baseRef, unit.ID, out)
			} else {
				out = devVerifyAndPush(cloneDir, mirror, r.devRepo, r.branch, baseRef, unit.ID, nodeDesc(unit), r.gpuUsable(), base, r.shown(unit))
			}
		}
		if out.Err == nil {
			break
		}
		if errors.Is(out.Err, errMergeConflict) {
			break // the trees conflict: no retry of the push changes that
		}
		if errors.Is(out.Err, errBranchMoved) {
			r.markAlone(unit.ID)
			log.Printf("dev_from_theorems: %s unit %s: %v — it runs again, alone (not counted as an attempt)", r.repo, unit.ID, out.Err)
			return stdout, false, false
		}
		what := "verify/push error"
		if out.Verified {
			what = "push error after the verification (only the push is retried)"
		}
		log.Printf("dev_from_theorems: %s unit %s %s (try %d/3): %v", r.repo, unit.ID, what, try, out.Err)
		time.Sleep(20 * time.Second)
	}
	if f, ok := mergeConflictFailure(out.Err, r.devRepo); ok {
		log.Printf(mergeConflictLogFmt, r.repo, unit.ID, out.Err)
		// what the dev branch did to the files, and the unit's own version of them
		var mc *mergeConflictError
		if errors.As(out.Err, &mc) {
			if facts := mergeConflictFacts(cloneDir, f.BaseSHA, r.branch, mc.Files); facts != "" {
				f.Text += "\n" + facts
			}
		}
		// the next attempt continues from the unit's tree with the dev branch merged in
		if sha, err := mergeBranchIntoUnit(cloneDir, r.devRepo, f.BaseRef, r.branch); err != nil {
			log.Printf("dev_from_theorems: %s unit %s: %v", r.repo, unit.ID, err)
		} else {
			f.BaseSHA = sha
			log.Printf(mergeBranchIntoUnitLogFmt, r.repo, unit.ID, r.branch, f.BaseRef, shortSHA(sha))
		}
		plan.Fail(unit.ID, f)
		devPlanSave(r.repo, r.devRepo, r.branch, plan, fmt.Sprintf("plan: unit %s %s", unit.ID, FailMergeConflict))
		return stdout, false, false
	}
	if out.Err != nil {
		// the code is still in the mirror; this is the network's failure, not the child's
		if f, ok := passedTreeOnBase(out, baseRef, r.branch, baseBefore, KernelPushed(r.devRepo, baseRef)); ok {
			plan.NoteInProgress(unit.ID, f) // the requeued attempt continues from the passed tree
			devPlanSave(r.repo, r.devRepo, r.branch, plan, fmt.Sprintf("plan: unit %s passed tree on %s", unit.ID, baseRef))
			log.Printf(passedTreeOnBaseLogFmt, r.repo, unit.ID, baseRef, shortSHA(f.BaseSHA))
		}
		return stdout, false, true
	}
	st := out.Status
	st["unit_id"] = unit.ID
	for k, v := range r.requirements(unit).Status() {
		st[k] = v // the reviewer sees what the reference says the unit is, next to what was measured
	}
	if status != nil {
		if f := status["files_written"]; f != "" {
			st["files_written"] = f
		}
	}
	m, measured := e2eMeasureOf(unit.ID)
	reviewKernelFacts(st, out, m, measured && unit.Integration)
	PRFeedbackAdd(r.pid, fmt.Sprintf("- dev[%s] unit %d/%d (%s): compile=%s smoke=%s [kernel, real machine]",
		r.repo, idx+1, total, unit.ID, st["compile"], st["smoke"]))

	if !out.Result.Passed() {
		kind := "compile_fail"
		text := st["compile_error"]
		switch {
		case out.Status["existing_code"] == "true":
			// it wrote nothing and the existing code failed: that failure is the evidence
			kind, text = "existing_code_fails", "the conversation wrote no file, and the code already on the branch for this unit fails on the real machine:\n"+st["compile_error"]+st["smoke_error"]+out.Result.GateText
		case len(out.Changed) == 0 && len(out.Removed) == 0:
			kind = "nothing_written"
			// the only evidence of WHY is what the conversation said: 2026/11/02 unit 2 spent
			// two attempts (27 rounds) writing nothing, and the log held none of it
			words := tailText(stdout, 1500)
			text = "the conversation wrote no file. what it said last:\n" + words
			log.Printf("dev_from_theorems: %s unit %s wrote nothing; its last words: %s", r.repo, unit.ID,
				truncStr(strings.Join(strings.Fields(tailText(stdout, 600)), " "), 600))
		case out.Result.Compile == "pass" && out.Result.Smoke != "pass":
			kind, text = "smoke_fail", st["smoke_error"]
			if out.Result.Gate != "" {
				// test.sh was not run, for a measured reason (test_down.go)
				kind, text = out.Result.Gate, out.Result.GateText
			}
		case out.Result.Gate != "":
			// the scripts passed; a measured requirement did not (unit_gates.go)
			kind, text = out.Result.Gate, out.Result.GateText
		case out.Result.Compile == "missing":
			kind = "missing"
		}
		next := out.Pushed
		if next == "" {
			next = baseRef
		}
		if kind == "nothing_written" {
			plan.NoteSilent(unit.ID)
		} else {
			plan.ClearSilent(unit.ID) // it wrote something: whatever is wrong now is the unit's, not the conversation's
		}
		failed := DevFailure{Kind: kind, Text: text, BaseRef: next, BaseSHA: KernelPushed(r.devRepo, next)}
		// the attempt's newest lean_copied, the kernel's verdict's own included, goes with the
		// failure the attempt ends on (leanCopiedKept)
		if c := gateSection(out.Result.GateText, out.Result.Gates, "lean_copied"); c != "" {
			leanCopied = c
		}
		failed.LeanCopied = leanCopiedKept(failed, leanCopied)
		n := plan.Fail(unit.ID, failed)
		log.Printf("dev_from_theorems: %s unit %d/%d id=%s FAILED verification (%s), attempt %d; code on %q",
			r.repo, idx+1, total, unit.ID, kind, n, out.Pushed)
		// what failed, as the next attempt is given it: 11/26 19:55:15 uintegration01529aaa82b9
		// FAILED verification (smoke_fail) with test.sh exiting 1, and nothing in the log said
		// which test or why
		log.Printf(failureTextLogFmt, r.repo, unit.ID, kind, truncStr(text, preVerifyGateTextLogMax))
		devPlanSave(r.repo, r.devRepo, r.branch, plan, fmt.Sprintf("plan: %s %s attempt %d", unit.ID, kind, n))
		return stdout, false, false
	}

	// ---- verified on the real machine and pushed; now the reviewer reads the real branch -----------------
	if convID != "" {
		st["dev_conv"] = convID // a run that stops before the review resumes it with this
	}
	plan.MarkReviewPending(unit.ID, st)
	devPlanSave(r.repo, r.devRepo, r.branch, plan, fmt.Sprintf("plan: unit %s verified, review pending", unit.ID))
	return r.reviewUnit(unit, idx, total, convID, st, stdout)
}

// reviewUnit runs the review of a verified unit and records its verdict.
func (r *devRun) reviewUnit(unit DevPlanNode, idx, total int, convID string, st map[string]string, stdout string) (string, bool, bool) {
	plan := r.plan
	plan.TakeReviewPending(unit.ID)
	st = reviewStatus(st, unit.ID, r.shown(unit))
	// what the unit's own files did to the other passed units, measured on the branch it was
	// merged into (review_others.go)
	if dir, err := devUnitCloneDir(r.devRepo, unit.ID); err == nil {
		// the unit's files as the branch holds them, for the reviewer to read (reviewTreeFile)
		if f, n, ok := reviewTreeArchive(dir, r.branch, unit.ID); ok {
			noteReviewTree(unit.ID, f)
			st["unit_files_on_branch"] = fmt.Sprintf("%d", n)
		}
		if tree, err := branchTree(r.devRepo, r.branch, func() (string, error) { return dir, nil }); err == nil {
			port, build := reviewOthersFacts(plan, unit.ID, tree, devUnitPriorFiles(dir, r.branch, unit.ID), r.shown, readBuildMemo)
			os.RemoveAll(tree)
			if len(port) > 0 {
				st["other_units_port"] = strings.Join(port, "\n")
			}
			if len(build) > 0 {
				st["other_units_build"] = strings.Join(build, "\n")
			}
		}
	}
	du := devUnitFromNode(unit, r.sections)
	if convID != "" {
		st["dev_conv"] = convID
	}
	// what the review changes in the mirror is measured (review_edits.go); the review works in
	// the unit's own mirror, primed from the branch when the run resumes with the review
	mirror, own := reviewMirrorFor(devUnitMirrorDir(r.devRepo, unit.ID), partsRunning(unit.ID))
	if own {
		os.RemoveAll(mirror) // a review's mirror of an earlier review is not this one's
		log.Printf(reviewOwnMirrorLogFmt, r.repo, unit.ID, partsRunning(unit.ID), mirror)
	}
	du.Mirror = mirror
	if _, err := os.Stat(mirror); err != nil {
		if dir, derr := devUnitCloneDir(r.devRepo, unit.ID); derr == nil && gitUseBranchFromRemote(dir, r.branch, r.branch) == nil {
			primeMirror(dir, mirror)
		}
	}
	before, beforeErr := snapshotTree(mirror)
	var verdict string
	r.whileWaiting(func() { verdict = dev_review_unit(r.pid, r.repo, r.branch, idx+1, total, du, st) })
	// a review that ended without a verdict judged nothing: the code is not at fault, so the
	// review is asked again, in a new conversation, not counted against the unit
	for try := 2; try <= reviewVerdictTries && strings.HasPrefix(verdict, reviewNoVerdict); try++ {
		log.Printf("dev_from_theorems: %s unit %d/%d id=%s review %d/%d gave no verdict — asking a new review", r.repo, idx+1, total, unit.ID, try-1, reviewVerdictTries)
		r.whileWaiting(func() { verdict = dev_review_unit(r.pid, r.repo, r.branch, idx+1, total, du, st) })
	}
	if strings.HasPrefix(verdict, reviewNoVerdict) {
		verdict = fmt.Sprintf(reviewNoVerdictFailFmt, reviewVerdictTries)
	}
	if beforeErr == nil {
		verdict = reviewEditVerdict(verdict, mirror, before, func(f string) string {
			dir, err := devUnitCloneDir(r.devRepo, unit.ID)
			if err != nil {
				return ""
			}
			out, _ := refGitFn(filepath.Join(dir, ".git"), "show", r.branch+":"+f)
			return out
		})
	}
	log.Printf("dev_from_theorems: %s unit %d/%d id=%s review → %s", r.repo, idx+1, total, unit.ID, verdict)
	if strings.HasPrefix(verdict, "PASS") {
		plan.MarkUnitPass(unit)
		if convID != "" {
			plan.SetConv(unit.ID, convID)
		}
		devPlanSave(r.repo, r.devRepo, r.branch, plan, fmt.Sprintf("plan: unit %s PASS", unit.ID))
		return stdout, true, false
	}

	PRFeedbackAdd(r.pid, fmt.Sprintf("- review[%s] unit %d/%d: %s", r.repo, idx+1, total, verdict))
	reason := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(verdict, "FAIL"), ":"))
	// the files the verdict names decide whose failure it is (review_owner.go)
	if blames := r.reviewBlame(unit, verdict); len(plan.ReopenableUnits(blames)) > 0 {
		blames = plan.ReopenableUnits(blames)
		copies := ""
		if dir, err := devUnitCloneDir(r.devRepo, unit.ID); err == nil {
			copies = reviewCopiesText(r.branch, definitionCopies(dir, r.branch, verdict))
		}
		for _, id := range blames {
			plan.MarkReopen(id, DevFailure{Kind: "review_fail", Text: fmt.Sprintf(reopenReasonFmt, reason, unit.ID), BaseRef: r.branch, Copies: copies})
		}
		log.Printf("dev_from_theorems: %s unit %s: the review faulted files of %s — %s reopened, unit %s is not held to answer for it",
			r.repo, unit.ID, strings.Join(blames, " "), strings.Join(blames, " "), unit.ID)
		plan.MarkUnitPass(unit)
		if convID != "" {
			plan.SetConv(unit.ID, convID)
		}
		devPlanSave(r.repo, r.devRepo, r.branch, plan, fmt.Sprintf("plan: unit %s PASS, %s reopened by its review", unit.ID, strings.Join(blames, " ")))
		return stdout, true, false
	}
	kind := "review_fail"
	if strings.Contains(verdict, "proof_failed:") {
		// a proof problem is not a code problem: re-entering re-runs the preflight,
		// which repairs the proof or blocks with its name. Not counted against the unit.
		log.Printf("dev_from_theorems: %s unit %s proof gate FAIL — re-running preflight", r.repo, unit.ID)
		return stdout, false, true
	}
	plan.ClearSilent(unit.ID)
	failure := DevFailure{Kind: kind, Text: reason, BaseRef: r.branch}
	if dir, err := devUnitCloneDir(r.devRepo, unit.ID); err == nil {
		failure.Copies = reviewCopiesText(r.branch, definitionCopies(dir, r.branch, verdict))
	}
	n := plan.Fail(unit.ID, failure)
	log.Printf("dev_from_theorems: %s unit %d/%d id=%s review FAIL, attempt %d", r.repo, idx+1, total, unit.ID, n)
	devPlanSave(r.repo, r.devRepo, r.branch, plan, fmt.Sprintf("plan: %s review_fail attempt %d", unit.ID, n))
	return stdout, false, false
}

// unitPrompt: the shell (Bagu) with this unit inserted. Attempt 1 and every fix attempt are
// the same shell; a fix attempt differs only by what is inserted — the failure the kernel
// measured or the review's words go first in the content, as the user's review did.
func (r *devRun) unitPrompt(unit DevPlanNode, idx, total, attempt int, fail DevFailure, baseRef string) string {
	plan := r.plan
	var c strings.Builder
	// a gate outside the unit (the machine's, the kernel's judge) is not the unit's failure:
	// 11/22 23:29 dev_fix_7 was given integration_reference_impl_missing — the judge's
	// environment could not be built — as its last failure, and at 23:47 wrote
	// pytools/patch_import_utils.py to change this machine's transformers
	if gateOutsideUnit(fail.Kind) {
		fail.Text, fail.Kind, fail.Copies, fail.LeanCopied = "", "", "", ""
	}
	if attempt > 1 {
		if fail.Text != "" {
			c.WriteString(truncStr(fail.Text, 3500) + "\n")
		}
		if fail.Copies != "" {
			c.WriteString(fail.Copies + "\n")
		}
		if fail.LeanCopied != "" {
			c.WriteString(fail.LeanCopied + "\n")
		}
		c.WriteString("\n")
	} else if fail.LeanCopied != "" {
		// a unit split from another: the parent's lean_copied on its modules (leanCopiedOfModules)
		c.WriteString(fail.LeanCopied + "\n\n")
	}
	c.WriteString(hardwareSection(r.hwInfo))
	if r.plan != nil {
		// the measured requirements name reference files: masked like everything else shown
		c.WriteString(newRefMask(refMaskIdent, r.repo).Replace(r.requirements(unit).Block("(reference)", r.plan.RefSHA)))
		c.WriteString(r.shown(unit).PortChecklist("(reference)", r.plan.RefSHA, unit.ID))
		c.WriteString(r.shown(unit).IntegrationBlock("(reference)", r.plan.RefSHA, unit.ID))
		if unit.Integration {
			c.WriteString(newRefMask(refMaskIdent, r.repo).Replace(r.integrationModelAnswer(unit, baseRef).Block()))
		}
	}
	passed := 0
	for _, l := range plan.Leaves() {
		if l.ID != unit.ID && plan.UnitPass(l) {
			files := nodeDesc(l)
			if len(files) > 120 {
				files = files[:120] + "..."
			}
			addr := l.Conv
			if addr == "" {
				addr = "-"
			}
			c.WriteString(fmt.Sprintf(devPriorUnitFmt, l.ID, shortID(addr), files))
			passed++
		}
	}
	c.WriteString(fmt.Sprintf(devTheoryFmt, idx+1, total, unit.ID, len(unit.Modules), plan.UnitTheoryBytes(unit), strings.Join(unit.Modules, ", ")))
	if unit.Scope != "" {
		c.WriteString(fmt.Sprintf(devScopeFmt, unit.Scope))
	}
	if tbl := Proofs.Table(SpecTheorems(devUnitFromNode(unit, r.sections).Theory)); tbl != "" {
		c.WriteString("[PROOF STATUS]\n" + tbl)
	}
	c.WriteString(fmt.Sprintf("[TASK]\n%s\n\n", r.task))
	c.WriteString(newDevRepoFacts(r.devRepo, baseRef, devUnitMirrorDir(r.devRepo, unit.ID)).Block())
	build, test := devVerifyScripts(unit.ID)
	c.WriteString(fmt.Sprintf(dev_unit_instruction, idx+1, total, unit.ID, r.gpuAll, r.gpuUsable(), r.gpuUsable(), build, test, einsteinHelp, DoneInstruction()+DevDoneInToolRound, toolchainPATH()))
	if fb := pr_feedback(r.pid); fb != "" {
		c.WriteString(fmt.Sprintf("\n[PRIOR FEEDBACK]\n%s\n", fb))
	}
	bytes := 0
	for _, m := range unit.Modules {
		if r.plan != nil {
			bytes += r.plan.Modules[m].Bytes
		}
	}
	c.WriteString("\n" + BudgetBlock(devWorkLoad(len(unit.Modules), bytes), RoundBudgetOf(devUnitCondition())))

	what := fmt.Sprintf(devWhatFmt, passed, idx+1, total, unit.ID, attempt)
	if attempt > 1 && fail.Kind != "" {
		what += fmt.Sprintf(devWhatFailFmt, fail.Kind)
	}
	commits := devCommitsEstimate(devUnitMirrorDir(r.devRepo, unit.ID), unit.ID, r.shown(unit).Symbols, len(unit.Modules))
	return maskShownPrompt(r.repo, Bagu(fmt.Sprintf(devWhereFmt, baseRef), what, c.String(), fmt.Sprint(commits), devCommitsTo))
}

// how many review conversations a unit is given to reach a verdict, and what is said when
// none did (%[1]d of them)
var reviewVerdictTries = 3

const reviewNoVerdictFailFmt = "FAIL: %[1]d review conversations ended without a verdict"

// inserted into the shell for a dev unit: %[1]s the branch to build on
const devWhereFmt = "分支 %[1]s 上最近的提交"

// %[1]d units passed, unit %[2]d of %[3]d, id %[4]s, attempt %[5]d
const devWhatFmt = "有 %[1]d 个 unit 已经通过，现在是 unit %[2]d/%[3]d（%[4]s）第 %[5]d 次"

// %[1]s the kind of the last failure
const devWhatFailFmt = "，上一次 %[1]s"

// a passed unit: %[1]s id, %[2]s its conversation, %[3]s its modules
const devPriorUnitFmt = "[PRIOR UNIT] %[1]s conv=%[2]s modules=[%[3]s]\n"

// the unit's theory: %[1]d/%[2]d unit, %[3]s id, %[4]d modules, %[5]d bytes, %[6]s module names
const devTheoryFmt = "[THEORY — unit %[1]d/%[2]d, id=%[3]s, %[4]d module(s), %[5]d bytes] .einsteinOS/theory.md, its sections headed '## FILE: <path>' or '## MODULE: <name>': %[6]s\n"

// %[1]s the part of a split module that is this unit's
const devScopeFmt = "[SCOPE] %[1]s\n"

// the kernel's contracts with a dev unit, as facts: %[1]d/%[2]d/%[3]s unit, %[4]s all GPUs,
// %[5]s/%[6]s usable, %[7]s/%[8]s the scripts it runs, %[9]s the commands, %[10]s the done
// line, %[11]s where the compilers are.
const dev_unit_instruction = `[UNIT %[1]d/%[2]d id=%[3]s]
GPUs: %[4]s; usable: %[5]s (CUDA_VISIBLE_DEVICES=%[6]s)
build: %[7]s
test: %[8]s
the kernel runs both on the real machine, with EINSTEINOS_GPUS and CUDA_VISIBLE_DEVICES set to the usable GPUs; their exit codes are compile= and smoke=.
the compilers are in %[11]s on this machine.
LAYER 2 placeholders: prjname, adj, Obj, typenameType, objtype, argname
[CONVERSATION COMMANDS]
%[9]s
%[10]s`

// devSettleSleep: how long to wait between looks at a conversation the remote
// may still be running. A variable so a test does not sleep.
var devSettleSleep = 30 * time.Second

// devCollectLite is what the dev flow needs from a finished conversation: its
// last text, any measurement it printed itself (the p2p report), and whether it
// did anything at all. It does NOT judge compile/test (the kernel does, from
// exit codes) and it never polls for a status block or sends "continue" —
// dev_collect_child did both, and a child that is told to stop without claiming
// a result would have sat in its 3-minute poll loop for up to 45 minutes and
// then been told to go and push, which is no longer its job.
func devCollectLite(childPid int64, repo string) (string, map[string]string) {
	stdout := GetResult(childPid)
	status := parse_last_status(stdout)
	if status == nil {
		status = map[string]string{}
	}
	delete(status, "compile") // the child's word on compile is not an input
	delete(status, "smoke")
	if files := dev_child_files(childPid); len(files) > 0 {
		status["files_written"] = strings.Join(files, ",")
	}

	// an SSE drop ends our wait while the remote may still be working
	caughtUp := 0 // tool calls of the remote the mirror got only now; they are work done
	if m := getMeta(childPid); m != nil && m.ConvID != "" {
		for i := 0; i < 40; i++ {
			busy, err := remoteBusy(m.ConvID)
			if err != nil || !busy {
				break
			}
			log.Printf("dev_collect: %s conversation %s still running remotely, waiting", repo, shortID(m.ConvID))
			time.Sleep(devSettleSleep)
		}
		stdout = GetResult(childPid)
		// the mirror is brought up to what the remote ran before anything judges it: calls the
		// stream did not carry ran normally there and are run here now (mirror_catchup.go)
		ran, err := mirrorCatchUp(m.ConvID)
		switch {
		case err != nil:
			log.Printf("dev_collect: %s conversation %s: the mirror could not be brought up to the remote (%v)", repo, shortID(m.ConvID), err)
		case len(ran) > 0:
			log.Printf("dev_collect: %s conversation %s: the remote ran %d tool call(s) the stream did not carry; run here so the mirror holds them: %s",
				repo, shortID(m.ConvID), len(ran), strings.Join(ran, " "))
			caughtUp = len(ran)
		}
	}

	apiErr := endedOnAPIError(stdout)
	// a conversation that wrote files or had its scripts run on this machine did something:
	// an API error that ends it is not "no response", and its mirror is judged, not reset.
	// 11/14 13:50 dev_unit_16 (f0e4c486) ended on 502s after 11 rounds, 151 tool calls and 7
	// verifications; it was read as no response, primeMirror reset the mirror, and the next
	// conversation (14:37) found no port map and no verify scripts and started from theory.md.
	if apiErr {
		status[apiEndedKey] = "true"
	}
	worked := status["files_written"] != "" || caughtUp > 0
	if m := getMeta(childPid); m != nil && VerifySeen(m.ConvID) {
		worked = true
	}
	if strings.Contains(stdout, ModelDowngradeMarker) || (!worked && (apiErr || len(strings.TrimSpace(stdout)) < 100)) {
		status["compile"] = "no_response"
	}
	return stdout, status
}

// devUnitCondition is how a dev unit conversation ends; its prompt states the same
// round budget (RoundBudgetOf).
func devUnitCondition() TerminationCondition {
	return WithDoneMarker(OrConditions(
		&ConsecutiveTextRounds{Threshold: 4},
		&MaxRounds{Limit: 30},
	))
}

// reviewStatus adds what the kernel measured about the unit's port to the status the
// reviewer reads: the reference files, the port map, and that every definition was found.
// 11/04 the reviewers of u89be81de0b and u0e60a9f272 judged the code against the theory only,
// never against the reference files it was meant to port.
func reviewStatus(st map[string]string, unitID string, req UnitRequirements) map[string]string {
	out := map[string]string{}
	for k, v := range st {
		out[k] = v
	}
	if len(req.Symbols) > 0 {
		out["port_map"] = PortMapPath(unitID)
		out["port"] = fmt.Sprintf("every one of the %d definitions has a counterpart defined where the map says (measured by the kernel)", len(req.Symbols))
	}
	return out
}

// what the kernel did with a unit's tree before its review, as the review is given it
const (
	reviewGatesPassed = "every gate the kernel measures passed"
	// %[1]d tokens generated, %[2]t whether they are the implementation's, %.2[3]f tok/s
	reviewE2EFmt = "%[1]d token(s) generated on the model by the unit's runner, the implementation's: %[2]t, at %.2[3]f tok/s, measured by the kernel"
)

// reviewKernelFacts puts in st, the status a review is given, what the kernel did with the
// tree the review reads: that every gate passed, the branch it pushed the tree to, and — for
// the integration unit (e2e), with m its end-to-end run — the tokens and the rate. The status
// held compile= and smoke= alone: 12/10 12:17:42 the integration unit's review, reading the
// last of its 49 attempts' conversations, said the "commit never pushed or verified by the
// kernel" of the tree the kernel had verified at 12:15:07 at 5.48 tok/s and merged into
// einsteinOS/dev-c880662efd at 12:16:34.
func reviewKernelFacts(st map[string]string, out UnitVerifyOutcome, m e2eMeasure, e2e bool) {
	if out.Result.Passed() {
		st["gates"] = reviewGatesPassed
	}
	if out.Pushed != "" {
		st["kernel_pushed_to"] = out.Pushed
	}
	if e2e && m.Generated > 0 {
		st["end_to_end"] = fmt.Sprintf(reviewE2EFmt, m.Generated, m.TokensAgree, m.Rate)
	}
}

// devPushWon pushes the tree the attempt's first verification that passed every gate took, from
// where it kept it (held), not the mirror: a change of the mirror after it is not in the
// attempt's commit. 12/11 03:09:09 the integration unit's tree was taken, and 03:54:03 it passed
// every gate and its evaluation at 5.55 tok/s; its parts had written 9 files of the mirror while it
// was verified, the mirror was verified again (cb9cc9a0), the tree the conversation would end on
// was no longer that one (426254d1), and 04:08:01 the newer tree's tokens were not the
// implementation's — the tree that had passed, parked on <wip>-best, was not the commit.
func devPushWon(cloneDir, devRepo, branch, baseRef, unitID, desc string, won *preVerifyResult) UnitVerifyOutcome {
	out := won.out
	out.Changed, out.Removed = won.heldChanged, won.heldRemoved
	out.msg = fmt.Sprintf(devWonMsgFmt, unitID, truncStr(desc, 120), out.Result.Compile, out.Result.Smoke, gateOf(out.Result), out.Result.Test.LaunchCount(), won.at.UTC().Format("2006-01-02 15:04:05"))
	out.Pushed, out.Err = devPushVerdict(cloneDir, won.held, devRepo, branch, baseRef, unitID, out.Changed, out.Removed, out.msg, true)
	return out
}

// %[1]s the unit, %[2]s what it is, %[3]s compile, %[4]s smoke, %[5]s the gate, %[6]s the kernels
// launched, %[7]s when the tree was taken
const devWonMsgFmt = "unit %[1]s: %[2]s [compile=%[3]s smoke=%[4]s gate=%[5]s kernels=%[6]s, verified by the kernel on the tree taken at %[7]s]"

// %[1]s the repo, %[2]s the unit, %[3]s where it is pushed
const devWonPushedLogFmt = "dev_verify: %[1]s unit %[2]s: the tree that passed every gate is pushed into %[3]s at once and the plan records it — a run started before its review reviews it from there"

// %[1]s the repo, %[2]s the unit, %[3]v the error
const devWonPushLaterLogFmt = "dev_verify: %[1]s unit %[2]s: the tree that passed every gate was not pushed at once (%[3]v) — it is pushed when the attempt ends"

// %[1]s the repo, %[2]s the unit, %[3]s when its tree was taken, %[4]s why the record does not stand
const devPassedPushedGoneFmt = "dev_from_theorems: %[1]s unit %[2]s: its tree taken at %[3]s was recorded as pushed after passing every gate, but %[4]s — the record is dropped and the unit's attempt runs"

// %[1]s the repo, %[2]s the unit, %[3]s when its tree was taken, %[4]s where it was pushed.
// 12/11 13:20:22 pd8e380f419's tree passed every gate and was held in memory until its attempt
// ended; a restart then would have verified it again, and every restart of the day had to be
// timed around such a unit.
const devPassedPushedResumeFmt = "dev_from_theorems: %[1]s unit %[2]s: its tree taken at %[3]s passed every gate and was pushed into %[4]s before this run — it is reviewed from that, with no planner, conversation or verification"

// %[1]s the repo, %[2]s the unit, %[3]s the branch, %[4]s its commit. 12/11 07:33:57 an attempt
// continued from the parked tree and the unit's conversation wrote src/driver/generate_cli.cpp at
// 07:38:49, calling bf16_moe_expert_cache_enable, _stats and _release, defined nowhere; the first
// verification, of that tree, failed to compile at 07:46:51, and the parked tree was not verified
// as itself.
const devParkedFirstLogFmt = "dev_from_theorems: %[1]s unit %[2]s: the attempt continues from %[3]s (%[4]s), the unit's parked tree whose tokens agreed — verified as it was parked before a conversation is started"

// %[1]s the repo, %[2]s the unit, %[3]s the branch
const devParkedPassedLogFmt = "dev_from_theorems: %[1]s unit %[2]s: %[3]s passed every gate as it was parked — it is the attempt's; no conversation is started"

// %[1]s when the tree was taken, %[2]s its verification's fields, %[3]d files changed, %[4]d removed
const devWonReportFmt = "[THE ATTEMPT'S TREE] the verification of the tree taken at %[1]s passed every gate (%[2]s); that tree — %[3]d file(s) changed, %[4]d removed — is what the kernel pushes when the attempt ends. What was written to the mirror since is not in it and is not verified.\n"

// %[1]s the repo, %[2]s the unit, %[3]s when the passed tree was taken
const devWonAgainLogFmt = "dev_preverify: %[1]s unit %[2]s: a done line or a change of the mirror after the tree taken at %[3]s passed every gate — not verified; the conversations are told that tree is what the attempt pushes"

// %[1]s the repo, %[2]s the unit, %[3]s when the tree was taken, %[4]d files changed, %[5]d removed
const devWonLogFmt = "dev_verify: %[1]s unit %[2]s: the verification of the tree taken at %[3]s passed every gate — that tree (%[4]d file(s) changed, %[5]d removed) is what the attempt pushes when it ends"

// reopenReasonFmt: a reopened unit's failure — what the reviewer said (%[1]s) and which unit
// it was reviewing (%[2]s).
const reopenReasonFmt = "%[1]s (said by the review of unit %[2]s, whose files these are not)"

// reviewBlame: the other units whose files the verdict named. A unit is blamed only for files
// it owns and only while this unit owns none of the named ones, so a verdict about its own
// code stays its own.
func (r *devRun) reviewBlame(unit DevPlanNode, verdict string) []string {
	dir, err := devUnitCloneDir(r.devRepo, unit.ID)
	if err != nil {
		return nil
	}
	sources := map[string][]string{}
	inPlan := map[string]bool{}
	for _, l := range r.plan.Leaves() {
		inPlan[l.ID] = true
		if req := r.rawRequirements(l); len(req.Sources) > 0 {
			sources[l.ID] = req.Sources
		}
	}
	own := devUnitPriorFiles(dir, r.branch, unit.ID)
	show := func(f string) string {
		b, _ := exec.Command("git", "-C", dir, "show", r.branch+":"+f).Output()
		return string(b)
	}
	build, test := devVerifyScripts(unit.ID)
	if tests := reviewOwnTests(verdict, own, show(build)+show(test), show); len(tests) > 0 {
		log.Printf(reviewOwnTestsFmt, r.repo, unit.ID, strings.Join(tests, " "))
		return nil
	}
	blames := blameOnBranch(dir, r.branch, unit.ID, verdict, sources, inPlan, own)
	if dropped := outsidePlan(blameOnBranch(dir, r.branch, unit.ID, verdict, sources, nil, own), inPlan); len(dropped) > 0 {
		log.Printf(reviewOutsidePlanFmt, r.repo, unit.ID, strings.Join(dropped, " "), map[bool]string{true: "the verdict is unit " + unit.ID + "'s", false: "units of this plan: " + strings.Join(blames, " ")}[len(blames) == 0])
	}
	return blames
}

// %[1]s the repository, %[2]s the unit, %[3]s its own test's files the verdict is on (reviewOwnTests)
const reviewOwnTestsFmt = "dev_from_theorems: %[1]s unit %[2]s: the review faulted its own test (%[3]s) — the verdict is the unit's"

// reviewOutsidePlanFmt: said whenever a verdict names code that port maps of earlier plans give
// to units that will not run — 11/10 14:36 it went unsaid, and the bug with it.
const reviewOutsidePlanFmt = "dev_from_theorems: %[1]s unit %[2]s: the review faulted files the port maps give to %[3]s, units of earlier plans that do not run — %[4]s"

// outsidePlan: the ids not in inPlan.
func outsidePlan(ids []string, inPlan map[string]bool) []string {
	var out []string
	for _, id := range ids {
		if !inPlan[id] {
			out = append(out, id)
		}
	}
	return out
}

// blameOnBranch: the units other than unitID that own what verdict faults, measured on the
// dev branch in the clone at dir — by the files it names, else by the definitions it names.
// Nobody, when unitID owns any of it. Only units of this plan (inPlan; nil: every port map)
// are owners: the dev branch keeps the port maps of earlier commits' plans, whose units never
// run again — 11/10 14:36 unit p81030368e8's review faulted src/ilu_kv_q8.cu, owned only by
// u02c65ed515, u649794726a, ub6cd72ef49 and uebd9b81357 of earlier plans; those four were
// "reopened", none ran, and p81030368e8 passed with the bug in place. Nobody either when a file
// whose owners it finds is one of own, the files unitID's own commits on the branch wrote
// (devUnitPriorFiles): a verdict on what the unit under review changed in another unit's file
// is the unit's — 12/10 the integration unit had renamed THREADS of src/kernels/gpu/gemv_bf16.cu,
// pcd027bc02f's counterpart, to GEMV_THREADS, and a verdict on it would have reopened
// pcd027bc02f for the integration unit's doing.
func blameOnBranch(dir, branch, unitID, verdict string, sources map[string][]string, inPlan map[string]bool, own []string) []string {
	owners := planOwners(reviewOwners(verdict, portMapOwners(dir, branch), sources), inPlan)
	if len(owners) == 0 {
		owners = planOwners(reviewSymbolOwners(verdict, portMapEntries(dir, branch), func(f string) string {
			b, _ := exec.Command("git", "-C", dir, "show", branch+":"+f).Output()
			return string(b)
		}), inPlan)
	}
	mine := map[string]bool{}
	for _, f := range own {
		mine[f] = true
	}
	for f, units := range owners {
		if mine[f] {
			return nil
		}
		for _, u := range units {
			if u == unitID {
				return nil
			}
		}
	}
	return reviewBlames(unitID, owners)
}

// waitAbandoned: a conversation Wait gave up on is still the unit's conversation — the next
// one is not started beside it. 11/10 18:31 and 21:15 the integration unit's conversation
// was given up on while it ran, and fresh ones (b7563fcf, e8e9ed00) were started; from 22:39
// three conversations of the unit changed its files at once.
func waitAbandoned(child int64, repo, unitID string) {
	m := getMeta(child)
	if m == nil || m.Done == nil {
		return
	}
	metaMu.Lock()
	abandoned := m.Abandoned
	metaMu.Unlock()
	if !abandoned {
		return
	}
	for {
		select {
		case <-m.Done:
			log.Printf("dev_from_theorems: %s unit %s: the conversation given up on (pid %d) has ended", repo, unitID, child)
			return
		case <-time.After(waitAbandonedReport):
			log.Printf("dev_from_theorems: %s unit %s: waiting for the conversation given up on (pid %d) to end before another is started", repo, unitID, child)
		}
	}
}

// waitRoleEnded: the check of role is registered only when no conversation of role runs. The
// check is kept per role; 11/10 the verification that decided the integration unit at 23:33
// was run from 9a378854's done line through the check e8e9ed00's start had registered, on a
// tree three conversations had written.
func waitRoleEnded(role, repo, unitID string) {
	for {
		pid, alive := liveRole(role)
		if !alive {
			return
		}
		m := getMeta(pid)
		if m == nil || m.Done == nil {
			return
		}
		log.Printf("dev_from_theorems: %s unit %s: a conversation of role %s (pid %d) still runs — its check stays until it ends", repo, unitID, role, pid)
		select {
		case <-m.Done:
		case <-time.After(waitAbandonedReport):
		}
	}
}

// waitAbandonedReport: how often waitAbandoned says it is still waiting.
var waitAbandonedReport = 10 * time.Minute

// integrationStale: the unit of leaves whose commit on branch is newer than the integration
// unit's last commit, or "" (also when the integration unit has no commit). Read from the
// branch, it holds whatever code recorded the passes: 11/11 the integration unit's last
// commit was 3b95c93 (11/10 23:34); units uf4e6ff5513, uf9f69c2c43 and ua9684a588f committed
// after it, under a kernel that did not withdraw the integration's pass, and the pipeline
// completed at 05:48 with the integration judged on the tree before their fixes.
func integrationStale(dir, branch string, plan *DevPlan, leaves []DevPlanNode) string {
	if plan.IntegrationUnit == nil {
		return ""
	}
	out, err := exec.Command("git", "-C", dir, "log", "--first-parent", "--format=%s", branch).Output()
	if err != nil {
		return ""
	}
	ids := map[string]bool{}
	for _, l := range leaves {
		if !l.Integration {
			ids[l.ID] = true
		}
	}
	var newer string
	for _, subj := range strings.Split(string(out), "\n") {
		if !strings.HasPrefix(subj, "unit ") {
			continue
		}
		id := strings.TrimSuffix(strings.Fields(subj)[1], ":")
		if id == plan.IntegrationUnit.ID {
			return newer
		}
		if newer == "" && ids[id] {
			newer = id
		}
	}
	return ""
}

// planOwners: owners with every unit outside inPlan dropped, and files left with no owner
// dropped (nil inPlan keeps every unit).
func planOwners(owners map[string][]string, inPlan map[string]bool) map[string][]string {
	if inPlan == nil {
		return owners
	}
	out := map[string][]string{}
	for f, units := range owners {
		for _, u := range units {
			if inPlan[u] {
				out[f] = append(out[f], u)
			}
		}
	}
	return out
}

// resumeStoredReviewFailure: a unit that comes back from the plan with a review failure
// stored against it, whose files blame measures as other units', has those units reopened
// with that verdict and its own attempts and failure cleared, so it starts again instead of
// being asked to split. It returns the units reopened (none: the plan is left as it was).
// dev_from_theorems runs it before the split question; it is a function so that what the
// loop does is what a test runs — 11/08 the test of this step (6dfd2f13) wrote the same
// steps out itself and passed on the code before the fix.
func resumeStoredReviewFailure(plan *DevPlan, unit DevPlanNode, branch string, blame func(DevPlanNode, string) []string) []string {
	lf := plan.LastFailure[unit.ID]
	if lf.Kind != "review_fail" || plan.FixAttempts[unit.ID] == 0 {
		return nil
	}
	blames := plan.ReopenableUnits(blame(unit, lf.Text))
	if len(blames) == 0 {
		return nil
	}
	for _, id := range blames {
		plan.MarkReopen(id, DevFailure{Kind: "review_fail", Text: fmt.Sprintf(reopenReasonFmt, lf.Text, unit.ID), BaseRef: branch})
	}
	delete(plan.FixAttempts, unit.ID)
	delete(plan.LastFailure, unit.ID)
	return blames
}

// nextUnitIndex: the unit to run now — the first that has not passed and was not reopened,
// and only when none of those is left, the first reopened one. A unit another unit's review
// faulted is extra work queued behind what was already queued, not a step back: 11/08 the
// units pf7b804cf95's review faulted (u41e2bf114f, u4decb4e657) sit before it in the plan.
//
// The integration unit is not one of those: it runs the port on the model end to end, so it
// waits for every reopened unit. 11/10 16:01 it started while units
// uf4e6ff5513, uf9f69c2c43, ua9684a588f and u0063babba8 were reopened, and judged the code
// before their fixes.
func nextUnitIndex(plan *DevPlan, leaves []DevPlanNode) int {
	reopened, integration := -1, -1
	for i, l := range leaves {
		if plan.UnitPass(l) {
			continue
		}
		if l.Integration {
			if integration < 0 {
				integration = i
			}
			continue
		}
		if !plan.Reopened(l.ID) {
			return i
		}
		if reopened < 0 {
			reopened = i
		}
	}
	if reopened >= 0 {
		return reopened
	}
	return integration
}

// why the run stops on a gate outside the unit: %[1]s unit, %[2]s what it is, %[3]s the
// gate's text, %[4]s where its code is kept
const (
	devStopMachineFmt         = "unit %[1]s (%[2]s): %[3]s. this is a fact about the machine, not the unit; the code is kept on %[4]s; fix the machine to continue"
	devStopLinkOutsideFmt     = "unit %[1]s (%[2]s): %[3]s. the functions are written in files the unit's changes do not touch and the same link failed other units of the run: this is a fact about the tree the units were given, not the unit; the code is kept on %[4]s; fix the tree's link to continue"
	devStopNothingComparedFmt = "unit %[1]s (%[2]s): %[3]s. what the integration is compared with is not the unit's code; the code is kept on %[4]s; give the evaluation something outside the pipeline to compare with to continue"
)

// devCommitsEstimate is the shell's estimate of the unit's work: the definitions the reference
// requires of it that have no counterpart yet in the tree the conversation starts from (the
// mirror, primed from the attempt's base) — measured as the port gate measures them. A first
// attempt has no port map, and that is every definition; when every definition has its
// counterpart, the unit's modules. 11/18 dev_fix_1 of uf7cdc0dcca (7ad91890, 91780a4f) was told
// "这次估计要开196个commit" — its 196 definitions — with 162 of them on the branch: it added the
// 34 lines in 6 commits, then made one comment-only commit per definition ("Clock：steady_clock
// 别名", "GGML_Q8_0 = 8") to come near 196.
func devCommitsEstimate(tree, unitID string, shown []RefSymbol, modules int) int {
	if len(shown) > 0 {
		if n := len(portMissing(tree, unitID, shown)); n > 0 {
			return n
		}
	}
	if modules > 0 {
		return modules
	}
	return 1
}

// devUnitRole: the role of a unit's conversation. A first attempt is dev_unit_<n>; a fix
// attempt is dev_fix_<k>_<unit>: the role keys the kernel's check at its done line
// (RegisterPreVerify) and the one-conversation-per-role rule (ForkWithTermination), and two
// units on their first fix at once were both dev_fix_1 — each would have run the other's
// verification.
func devUnitRole(unitID string, idx, attempt int) string {
	if attempt > 1 {
		return fmt.Sprintf("dev_fix_%d_%s", attempt-1, unitID)
	}
	return fmt.Sprintf("dev_unit_%d", idx+1)
}

// apiEndedKey marks a conversation the model layer could not finish: an API error, which the
// proxy's refusals are (dev_collect sets it, runUnit reads it).
const apiEndedKey = "ended_on_api_error"

// streamErrorMarker begins what the model layer writes when the server answers a request with
// an error event inside its stream (model/claudeweb/model.go: "[Error] " + the event's data):
// the request went out and the refusal came back in the stream, not as a failed request.
const streamErrorMarker = `[Error] {"type":"error"`

// endedOnAPIError: the conversation's output is the model layer's word that the API ended it —
// a request that failed ("[API Error]", a transport error) or a refusal in the stream
// (streamErrorMarker). 11/19 08:17:01 a2983f70 (dev_fix_1_pcd027bc02f) ended on a stream error
// event, rate_limit_error concurrent_limit_reached, having written nothing; only "[API Error]"
// was read as one, so the branch's existing code was judged (existing_code_fails, attempt 2).
func endedOnAPIError(stdout string) bool {
	return strings.Contains(stdout, "[API Error]") || strings.Contains(stdout, streamErrorMarker) ||
		strings.Contains(stdout, "http request:") || strings.Contains(stdout, "TLS handshake timeout") ||
		strings.Contains(stdout, "net/http:")
}

// %[1]s repo, %[2]s unit, %[3]s the conversation
const mirrorHoldsWorkFmt = "dev_from_theorems: %[1]s unit %[2]s: conversation %[3]s ended without a word of its own, but the mirror differs from the tree it started on — it is judged, not reset"

// mirrorHoldsWork: the mirror differs from base, the tree the attempt started on.
func mirrorHoldsWork(mirror string, base fileDigest) bool {
	changed, removed, err := treeDelta(mirror, base)
	return err == nil && (len(changed) > 0 || len(removed) > 0)
}

// parkedTreeFailure: what the verification that rejected a parked tree measured — its gate and the
// gates' text, kernel_copied's own text apart (Copies) — for the attempt that continues the tree
// after a restart to start from (DevPlan.ResumeFrom). 12/02 14:36:57 the attempt continuing
// einsteinOS/dev-c880662efd-wip-uintegration01529aaa82b9-cont, rejected at 14:07:01 for
// kernel_unported and kernel_copied, was started told "上一次 compile_fail" with the errors of
// src/ilu_gdn_prep.cu:147 an attempt long ended had had, and its conversation never read a line of
// kernel_copied: it mapped bf16_f32_mmvf_kernel and rows_dot_kernel and wrote its done line.
func parkedTreeFailure(res VerifyResult, wip, sha string) DevFailure {
	f := DevFailure{Kind: res.Gate, Text: res.GateText, BaseRef: wip, BaseSHA: sha}
	if res.Compile == "fail" {
		f.Kind, f.Text = "compile_fail", res.BuildOut
	}
	f.Copies = gateSection(res.GateText, res.Gates, "kernel_copied")
	return f
}

// leanCopiedKept: newest, the lean_copied text a verification of the attempt measured last, for
// f when f's own text holds no lean_copied — what the next conversation of the attempt is given
// beside it, as the gate wrote it. 12/24 09:49:30 and 09:49:38 the conversations 1c034208 and
// 13158b46 of u8f88bbe0ea and u6b6e9d378b ended for their account's quota, their last lean_copied
// (09:44:23 and 09:19:22) naming 1 and 31 declarations; the conversations that went on,
// 9bf7d69f and 1c28ea36, were given the last verification's lean_unproved alone, read
// .einsteinOS/theory.md and wrote its Lean again, and lean_copied measured 202 and 188 at 10:28:50
// and 10:30:13.
func leanCopiedKept(f DevFailure, newest string) string {
	if newest == "" || gateSection(f.Text, gateKindsOf(f.Text), "lean_copied") != "" {
		return ""
	}
	return newest
}

// gateSection: the text of one gate, kind, among the gates' joined text of kinds (unitGatesAll's
// order, each text starting "<kind>: "), or "".
func gateSection(text string, kinds []string, kind string) string {
	start := -1
	if strings.HasPrefix(text, kind+": ") {
		start = 0
	} else if i := strings.Index(text, "\n"+kind+": "); i >= 0 {
		start = i + 1
	}
	if start < 0 {
		return ""
	}
	end := len(text)
	for _, k := range kinds {
		if k == kind {
			continue
		}
		if i := strings.Index(text[start:], "\n"+k+": "); i >= 0 && start+i < end {
			end = start + i
		}
	}
	return strings.TrimRight(text[start:end], "\n")
}

// newestGatesText: the whole gates' text the newest verification of unitID wrote
// (writeGatesText), or "". 12/02 14:36:57 the park recorded at 14:07:01 held its gate alone,
// and the text of uintegration01529aaa82b9-20261202-140701.txt — kernel_copied's 8 copies and
// where each is launched — was read by no conversation of the attempt that continued it.
func newestGatesText(unitID string) string {
	d := gatesTextDir()
	if d == "" {
		return ""
	}
	names, _ := filepath.Glob(filepath.Join(d, unitID+"-2*.txt"))
	var best string
	for _, n := range names {
		if strings.Contains(filepath.Base(n), "-compile-") {
			continue
		}
		if filepath.Base(n) > filepath.Base(best) {
			best = n
		}
	}
	if best == "" {
		return ""
	}
	b, err := os.ReadFile(best)
	if err != nil {
		return ""
	}
	return string(b)
}

// gateKindsOf: the gates whose texts a joined gates' text holds, each at the start of a line as
// "<kind>: ".
func gateKindsOf(text string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`(?m)^([a-z][a-z0-9_]+): `).FindAllStringSubmatch(text, -1) {
		out = append(out, m[1])
	}
	return out
}
