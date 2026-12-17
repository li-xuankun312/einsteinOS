package kernel

// eval_discover.go — the repository search that ref_discover keeps sealed, run for evaluation.
//
// 8a9627bd (10-19) made ref_discover return as soon as the task names a reference: the
// child that searches GitHub for more repositories never runs once the task says
// "Niko1221/Strata". The integration unit needs exactly that search — repositories outside
// the pipeline whose code measures the same work — so this is a copy of the sealed path:
// same prompt, same parse, same clone check, but its repositories are clones of their own
// (/tmp/eval_<owner>_<name>.git), never registered as references, never theorized or ported.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

const evalBareDirFmt = "/tmp/eval_%[1]s_%[2]s.git"

// evalCloneTimeout: how long a searched repository's clone may take.
var evalCloneTimeout = 120 * time.Second

// runKillingGroup runs name args in a process group of its own and, at timeout, kills the
// whole group and stops waiting for its output. 11/10 the clone's 120 s context killed git
// only; git-remote-https held the output pipe, CombinedOutput waited on it, and the llvm
// clone was reported "not taken" 37 minutes after it started (19:15 → 19:52).
func runKillingGroup(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	setProcGroup(cmd)
	cmd.Cancel = func() error { killProcGroup(cmd); return nil }
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		err = fmt.Errorf("killed after %v", timeout)
	}
	return string(out), err
}

func evalBareDir(repo string) string {
	owner, name, _ := strings.Cut(repo, "/")
	return fmt.Sprintf(evalBareDirFmt, owner, name)
}

var (
	// evalAskFn asks a child the search prompt and returns its reply (a variable for tests).
	// It is forked with its role, as ref_discover's search is: 11/20 01:51:53 conversation
	// 1db7c0db, forked without one, ran under the default termination (a git push or 20
	// rounds), ran a script of its own here for 44 minutes and ended after pushing three
	// commits to the dev repository's main.
	evalAskFn = func(prompt string) (string, error) {
		pid, err := ForkWithRole(prompt, ".", "eval_discover")
		if err != nil {
			return "", err
		}
		Wait(pid)
		return GetResult(pid), nil
	}
	// evalCloneFn makes the blobless bare clone of owner/name at dir
	evalCloneFn = func(owner, name, dir string) error {
		if exec.Command("git", "--git-dir", dir, "rev-parse", "HEAD").Run() == nil {
			return nil
		}
		// each route the reference's fetches are tried on, directly then through the machine's
		// proxy (ref_proxy.go): 12/14 12:38:55 and 12:42:27 kvcache-ai/ktransformers and
		// EfficientMoE/MoE-Infinity were killed after 2m cloning directly, and no other route
		// was tried
		var whys []string
		for _, route := range refFetchRoutes() {
			os.RemoveAll(dir)
			out, err := runKillingGroup(evalCloneTimeout, "git", evalCloneArgs(route, owner, name, dir)...)
			if err == nil {
				return nil
			}
			whys = append(whys, fmt.Sprintf("%s: %v: %s", refRouteName(route), err, tailText(out, 200)))
		}
		os.RemoveAll(dir)
		return errors.New(strings.Join(whys, "; "))
	}
	evalTaskMu sync.Mutex
	evalTask   string // the task ref_discover was given (PRSetup)
)

// SetEvalTask records the task the evaluation search runs on, without its credentials, as
// ref_discover gives it (strip_credentials). 11/20 01:51:53 the integration's search
// conversation was given the task with the GitHub token the user's line carried, and at
// 01:53:07 ran "TOKEN=ghp_… python3 …" with it.
func SetEvalTask(task string) {
	evalTaskMu.Lock()
	evalTask = strip_credentials(task)
	evalTaskMu.Unlock()
}

// evalDiscover runs the sealed search: up to MAX_REFS candidates the child names that clone,
// excluding the dev repositories and the ones in exclude (the reference itself is evaluated
// as the baseline, not as a candidate). accept measures what a clone must hold
// (evalAcceptRepo: a benchmark the kernel can run).
// what the evaluation's search keeps of the answer (be244ef9, 6851fefd, a47fad18)
const evalDiscoverKeepFact = "only a repository under 200 MiB, with benchmark code the kernel can run, that publishes a number in tok/s is kept; it is run beside the port, never built into it."

// evalNotTakenFmt: the repositories the search measured and did not take, and why, inserted
// as the kernel recorded them (tr.NotTaken)
const evalNotTakenFmt = "[NOT TAKEN]\n%[1]s\n"

// evalNotTakenSection: evalNotTakenFmt with each "<repo>: <why>" line once, or nothing when
// there is none
func evalNotTakenSection(lists ...[]string) string {
	seen := map[string]bool{}
	var lines []string
	for _, l := range lists {
		for _, x := range l {
			if !seen[x] {
				seen[x] = true
				lines = append(lines, x)
			}
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return fmt.Sprintf(evalNotTakenFmt, strings.Join(lines, "\n"))
}

// why a repository the search named is not one it compares with
const (
	evalNotTakenReference   = "the reference, measured here as the baseline"
	evalNotTakenDevRepo     = "a dev repository, the code being evaluated"
	evalNotTakenNamedBefore = "named before in this search"
)

func evalDiscover(task string, exclude []string, accept func(repo string) (bool, string)) ([]RefRepo, EvalDiscoverTrace) {
	var tr EvalDiscoverTrace
	excluded := map[string]bool{}
	for _, e := range exclude {
		excluded[strings.ToLower(e)] = true
	}
	skip := map[string]bool{}
	var good []RefRepo
	// the repositories it does not compare are inserted from the start, with their reasons:
	// 11/20 1db7c0db had the reference's name in the conditions and nothing saying it is not
	// compared, and answered the reference and the dev repository
	var upfront []string
	for _, e := range exclude {
		upfront = append(upfront, e+": "+evalNotTakenReference)
	}
	devs := GetDevRepos()
	sort.Strings(devs)
	for _, d := range devs {
		upfront = append(upfront, d+": "+evalNotTakenDevRepo)
	}
	prompt := refDiscoverPrompt(truncDiff(task, 3000), MAX_REFS, evalDiscoverKeepFact) + evalNotTakenSection(upfront, nil)
	for tried := 1; tried <= 3 && len(good) < MAX_REFS; tried++ {
		raw, err := evalAskFn(prompt)
		tr.Asked++
		if err != nil {
			log.Printf("eval_discover: ask: %v", err)
			tr.AskError = err.Error()
			return good, tr
		}
		cands := parseRefRepos(raw)
		log.Printf("eval_discover: attempt %d: %d candidate(s) named", tried, len(cands))
		var failed, notCompared []string
		for _, r := range cands {
			key := r.Owner + "/" + r.Name
			tr.Named = append(tr.Named, key)
			why := ""
			switch {
			case excluded[strings.ToLower(key)]:
				why = evalNotTakenReference
			case is_dev_repo(r.Owner, r.Name):
				why = evalNotTakenDevRepo
			case skip[strings.ToLower(key)]:
				why = evalNotTakenNamedBefore
			}
			if why != "" {
				log.Printf(evalNotTakenLogFmt, key, why)
				tr.NotTaken = append(tr.NotTaken, key+": "+why)
				notCompared = append(notCompared, key)
				continue
			}
			skip[strings.ToLower(key)] = true
			if why, ok := evalNotTakenBefore(key); ok {
				log.Printf(evalNotTakenLogFmt, key, why+" (measured before in this run)")
				tr.NotTaken = append(tr.NotTaken, key+": "+why+" (measured before in this run)")
				failed = append(failed, key)
				continue
			}
			var st evalStageTimes
			began := time.Now()
			whyLarge := evalTooLarge(r.Owner, r.Name)
			st.size = time.Since(began)
			if why := whyLarge; why != "" {
				log.Printf("eval_discover: %s not taken: %s%s", key, why, st)
				tr.NotTaken = append(tr.NotTaken, key+": "+why)
				evalRecordNotTaken(key, why)
				continue
			}
			began = time.Now()
			errClone := evalCloneFn(r.Owner, r.Name, evalBareDir(key))
			st.clone = time.Since(began)
			if err := errClone; err != nil {
				log.Printf("eval_discover: %s not taken: does not clone (%v)%s", key, err, st)
				tr.NotTaken = append(tr.NotTaken, fmt.Sprintf("%s: does not clone (%v)", key, err))
				evalRecordNotTaken(key, fmt.Sprintf("does not clone (%v)", err))
				failed = append(failed, key)
				continue
			}
			began = time.Now()
			ok, why := accept(key)
			st.measure = time.Since(began)
			if !ok {
				log.Printf("eval_discover: %s not taken: %s%s", key, why, st)
				tr.NotTaken = append(tr.NotTaken, key+": "+why)
				evalRecordNotTaken(key, why)
				continue
			} else {
				log.Printf("eval_discover: %s taken: %s%s", key, why, st)
				tr.Taken = append(tr.Taken, key+": "+why)
			}
			good = append(good, r)
			if len(good) == MAX_REFS {
				break
			}
		}
		// an answer naming only repositories the search does not compare is asked again:
		// 11/20 1db7c0db answered the reference and the dev repository, and the search ended
		// with nothing to compare
		if len(failed) == 0 && len(cands) > len(notCompared) {
			break
		}
		prompt = refDiscoverPrompt(truncDiff(task, 3000), MAX_REFS-len(good), evalDiscoverKeepFact) +
			evalNotTakenSection(upfront, tr.NotTaken)
	}
	return good, tr
}

// evalNotTaken: the repositories the search measured and did not take in this run, and why.
// 11/10 llvm/llvm-project was named, cloned and not taken at 16:48, 19:52 and 22:28, each time
// after the same clone; a repository not taken is not measured again.
var (
	evalNotTakenMu sync.Mutex
	evalNotTaken   = map[string]string{}
)

func evalRecordNotTaken(repo, why string) {
	evalNotTakenMu.Lock()
	evalNotTaken[strings.ToLower(repo)] = why
	evalNotTakenMu.Unlock()
}

func evalNotTakenBefore(repo string) (string, bool) {
	evalNotTakenMu.Lock()
	defer evalNotTakenMu.Unlock()
	why, ok := evalNotTaken[strings.ToLower(repo)]
	return why, ok
}

// EvalDiscoverTrace: what the search did, kept in the evaluation record — 11/09 the first
// record on the machine said "external": null, and whether the search had been asked, named
// anything or rejected everything could be read only from a log nobody had kept.
type EvalDiscoverTrace struct {
	Asked    int      `json:"asked"`               // times the search conversation was asked
	AskError string   `json:"ask_error,omitempty"` // why asking it failed
	Named    []string `json:"named"`               // every owner/name it replied
	Taken    []string `json:"taken"`               // "<repo>: <why>"
	NotTaken []string `json:"not_taken"`           // "<repo>: <why>"
}

// evalCloneArgs: git's arguments cloning owner/name into dir on route — bare, blobless and of the
// default branch's last commit alone, the evaluation reading HEAD (evalBenchmarks, evalClues,
// evalRunRepo). 12/14 12:38:55 and 12:42:27 kvcache-ai/ktransformers and EfficientMoE/MoE-Infinity
// were killed after 2m cloning their whole history, and after them `git ls-remote` of
// EfficientMoE/MoE-Infinity answered at once, directly, through the proxy and over SSH.
func evalCloneArgs(route, owner, name, dir string) []string {
	return append(refProxyArgs(route), "clone", "--bare", "--filter=blob:none", "--depth", "1",
		fmt.Sprintf("https://github.com/%s/%s.git", owner, name), dir)
}

// %[1]s the candidate, %[2]s why it is not taken: the reference, a dev repository, named before in
// this search or measured before in this run, said as every other candidate not taken is. 12/14
// 12:42:54 attempt 2 named 4 candidates, and the log said of one of them alone what became of it.
const evalNotTakenLogFmt = "eval_discover: %[1]s not taken: %[2]s"

// evalStageTimes: how long a candidate's size, clone and measuring took, said after what came of it.
// 12/14 12:42:54 attempt 2 named 4 candidates, and the log said nothing until 13:04:16, when
// efeslab/fiddler was not taken — of the 21 minutes nothing said what had taken them, nor what
// had become of the other three.
type evalStageTimes struct{ size, clone, measure time.Duration }

func (s evalStageTimes) String() string {
	var p []string
	for _, x := range []struct {
		name string
		d    time.Duration
	}{{"its size read in", s.size}, {"cloned in", s.clone}, {"measured in", s.measure}} {
		if x.d > 0 {
			p = append(p, x.name+" "+x.d.Round(time.Second).String())
		}
	}
	if len(p) == 0 {
		return ""
	}
	return " [" + strings.Join(p, ", ") + "]"
}
