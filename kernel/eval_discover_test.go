package kernel

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The search runs even though the task names its reference (ref_discover returns before it
// then), the reference and the dev repo are not candidates, a candidate that does not clone
// is asked again with the same prompt, and only accepted clones are kept.
func TestEvalDiscoverRunsTheSealedSearch(t *testing.T) {
	resetEvalSearch()
	oa, oc, os := evalAskFn, evalCloneFn, evalSizeFn
	defer func() { evalAskFn, evalCloneFn, evalSizeFn = oa, oc, os }()
	evalSizeFn = func(owner, name string) (int64, error) { return 1024, nil }
	var prompts []string
	replies := []string{"Niko1221/Strata\nggml-org/llama.cpp\nnobody/missing\n", "vllm-project/vllm\n"}
	evalAskFn = func(p string) (string, error) {
		prompts = append(prompts, p)
		r := replies[0]
		replies = replies[1:]
		return r, nil
	}
	var cloned []string
	evalCloneFn = func(owner, name, dir string) error {
		if name == "missing" {
			return errNotExist
		}
		cloned = append(cloned, dir)
		return nil
	}
	task := "项目在 zeng-bin3123/baloon，直接参考 github.com/Niko1221/Strata"
	got, _ := evalDiscover(task, []string{"Niko1221/Strata"}, func(repo string) (bool, string) {
		return repo != "vllm-project/vllm", "measured"
	})
	if len(got) != 1 || got[0].Owner+"/"+got[0].Name != "ggml-org/llama.cpp" {
		t.Fatalf("kept %v", got)
	}
	if len(prompts) != 2 || !strings.Contains(prompts[0], task) || !strings.Contains(prompts[0], refDiscoverWhere) || !strings.Contains(prompts[0], evalDiscoverKeepFact) {
		t.Fatalf("prompts: %q", prompts)
	}
	if strings.Contains(strings.Join(cloned, " "), "Strata") || !strings.Contains(strings.Join(cloned, " "), "/tmp/eval_ggml-org_llama.cpp.git") {
		t.Fatalf("clones: %v", cloned)
	}
}

var errNotExist = &notExistErr{}

type notExistErr struct{}

func (*notExistErr) Error() string { return "repository not found" }

// 11/10 the search named llvm/llvm-project (GitHub size about 2.6 GiB) and cloned it until the
// clone was killed. A repository larger than the limit is not cloned; one whose size cannot be
// read is.
func TestALargeRepositoryIsNotCloned(t *testing.T) {
	resetEvalSearch()
	oa, oc, os := evalAskFn, evalCloneFn, evalSizeFn
	defer func() { evalAskFn, evalCloneFn, evalSizeFn = oa, oc, os }()
	evalAskFn = func(string) (string, error) { return "llvm/llvm-project\ntriton-lang/triton\nsomeone/unknown\n", nil }
	evalSizeFn = func(owner, name string) (int64, error) {
		switch name {
		case "llvm-project":
			return 2700000, nil
		case "triton":
			return 150000, nil
		}
		return 0, errNotExist
	}
	var cloned []string
	evalCloneFn = func(owner, name, dir string) error { cloned = append(cloned, owner+"/"+name); return nil }
	got, tr := evalDiscover("task", nil, func(string) (bool, string) { return true, "measured" })
	// a repository whose size cannot be read is not cloned either (eval_size.go)
	if strings.Join(cloned, " ") != "triton-lang/triton" {
		t.Fatalf("cloned: %v", cloned)
	}
	if len(got) != 1 || !strings.Contains(strings.Join(tr.NotTaken, " "), "llvm/llvm-project: too large to clone here (GitHub size 2636 MiB") ||
		!strings.Contains(strings.Join(tr.NotTaken, " "), "someone/unknown: its size could not be read") {
		t.Fatalf("kept %v, not taken %v", got, tr.NotTaken)
	}
}

// A command whose child keeps the output pipe open is killed with its child at the timeout,
// and the call returns then — not when the child ends.
func TestATimedOutCommandIsKilledWithItsChildren(t *testing.T) {
	start := time.Now()
	_, err := runKillingGroup(time.Second, "sh", "-c", "sleep 30 & sleep 30")
	if err == nil || !strings.Contains(err.Error(), "killed after 1s") {
		t.Fatalf("err: %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("returned after %v", d)
	}
	if out, err := runKillingGroup(5*time.Second, "sh", "-c", "echo ok"); err != nil || strings.TrimSpace(out) != "ok" {
		t.Fatalf("a command that ends: %q %v", out, err)
	}
}

// A repository the search did not take is not cloned again when the search runs again.
func TestARepositoryNotTakenIsNotMeasuredAgain(t *testing.T) {
	resetEvalSearch()
	oa, oc, os := evalAskFn, evalCloneFn, evalSizeFn
	defer func() { evalAskFn, evalCloneFn, evalSizeFn = oa, oc, os }()
	evalNotTakenMu.Lock()
	evalNotTaken = map[string]string{}
	evalNotTakenMu.Unlock()
	evalAskFn = func(string) (string, error) { return "llvm/llvm-project\n", nil }
	evalSizeFn = func(string, string) (int64, error) { return 1024, nil }
	clones := 0
	evalCloneFn = func(owner, name, dir string) error { clones++; return errNotExist }
	for i := 0; i < 2; i++ {
		evalDiscover("task", nil, func(string) (bool, string) { return true, "" })
	}
	if clones != 1 {
		t.Fatalf("cloned %d times", clones)
	}
	_, tr := evalDiscover("task", nil, func(string) (bool, string) { return true, "" })
	if !strings.Contains(strings.Join(tr.NotTaken, " "), "llvm/llvm-project: does not clone (repository not found) (measured before in this run)") {
		t.Fatalf("not taken: %v", tr.NotTaken)
	}
}

// Three verifications of the integration unit asked for the same commit's measurement at the
// same time; it is measured once and the others wait for it.
func TestTheCommitIsMeasuredOnceForVerificationsSideBySide(t *testing.T) {
	resetEvalSearch()
	oa := evalAskFn
	defer func() { evalAskFn = oa }()
	var mu sync.Mutex
	asks := 0
	evalAskFn = func(string) (string, error) {
		mu.Lock()
		asks++
		mu.Unlock()
		time.Sleep(100 * time.Millisecond)
		return "", nil
	}
	repo, sha := "nobody/side-by-side", "0000000000000000000000000000000000000000"
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); evalBaseFor(repo, sha, nil, nil) }()
	}
	wg.Wait()
	one := asks
	evalBaseFor(repo, sha, nil, nil)
	if one == 0 || asks != one || one > 3 {
		t.Fatalf("asks: %d side by side, %d after", one, asks)
	}
}

// 11/10 triton-lang/triton was taken for its benchmark scripts; its documents publish no
// number in tok/s, and none of its numbers was comparable with the port's run. A repository
// is taken only when it publishes a number in the port's unit.
func TestARepositoryWithoutANumberInThePortsUnitIsNotTaken(t *testing.T) {
	for _, c := range []struct {
		name, readme string
		taken        bool
	}{
		{"matmul", "dense matmul reaches 812 TFLOPS on H100\n", false},
		{"engine", "decode: 45.2 tok/s on Qwen3.6-35B-A3B\n", true},
	} {
		repo := fmt.Sprintf("einsteinos-test-%d/%s", os.Getpid(), c.name)
		work, bare := t.TempDir(), evalBareDir(repo)
		defer os.RemoveAll(bare)
		run := func(dir string, a ...string) {
			cmd := exec.Command("git", append([]string{"-C", dir}, a...)...)
			cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %s", a, out)
			}
		}
		os.MkdirAll(filepath.Join(work, "benchmarks"), 0o755)
		os.WriteFile(filepath.Join(work, "benchmarks", "bench_run.py"), []byte("if __name__ == \"__main__\":\n    print('x')\n"), 0o755)
		os.WriteFile(filepath.Join(work, "README.md"), []byte(c.readme), 0o644)
		run(work, "init", "-q", "-b", "main")
		run(work, "add", "-A")
		run(work, "commit", "-qm", "x")
		os.RemoveAll(bare)
		if out, err := exec.Command("git", "clone", "-q", "--bare", work, bare).CombinedOutput(); err != nil {
			t.Fatalf("clone: %s", out)
		}
		ok, why := evalAcceptRepo(repo)
		if ok != c.taken {
			t.Fatalf("%s: taken=%v (%s)", c.name, ok, why)
		}
		if !ok && !strings.Contains(why, "no published number in tok/s") {
			t.Fatalf("%s: why %q", c.name, why)
		}
	}
}

// resetEvalSearch forgets what the search measured, for a test that measures anew.
func resetEvalSearch() {
	evalNotTakenMu.Lock()
	evalNotTaken = map[string]string{}
	evalNotTakenMu.Unlock()
}

// The search for repositories to compare with is given what the kernel measured on this
// machine — the model, the GPUs, the memory, the reference — and not the user's task. 11/10
// it had the task alone and named llvm/llvm-project, ROCm/HIP and triton-lang/triton,
// compilers, none running the model here (534d7731 added the conditions beside the task).
// 11/20 01:51:53 conversation 1db7c0db, given the task beside them, did what the task asks of
// the pipeline: it collected Strata's 1384 new commits, pushed three commits to the dev
// repository's main (f611539, 7d71afe, f6f29d7, 01:54:49–01:57:31) and answered with the
// reference and the dev repository, both of which the search excludes.
func TestTheSearchIsGivenTheMeasuredConditionsNotTheTask(t *testing.T) {
	model := filepath.Join(t.TempDir(), "Qwen3.6-35B-A3B")
	os.MkdirAll(model, 0o755)
	os.WriteFile(filepath.Join(model, "config.json"), []byte(`{"architectures":["Qwen3_5MoeForCausalLM"],"model_type":"qwen3_5_moe","num_experts":256}`), 0o644)
	os.WriteFile(filepath.Join(model, "model-00001-of-00026.safetensors"), []byte("x"), 0o644)
	old, oldAsk, oldTask := evalModelDir, evalAskFn, evalTask
	defer func() { evalModelDir, evalAskFn = old, oldAsk; SetEvalTask(oldTask) }()
	evalModelDir = model
	var prompt string
	evalAskFn = func(p string) (string, error) { prompt = p; return "", nil }
	SetEvalTask("项目在 zeng-bin3123/baloon … 收集github Strata 仓库的所有commit(先在你的code exec环境遍历,然后慢慢扫。)")
	evalDiscover(evalSearchFacts(measureEvalConditions("Niko1221/Strata", "07b4a6263ab9")), []string{"Niko1221/Strata"}, evalAcceptRepo)
	for _, want := range []string{`"model_name":"Qwen3.6-35B-A3B"`, "Qwen3_5MoeForCausalLM", `"num_experts":256`, `"ref_repo":"Niko1221/Strata"`} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the search prompt lacks %s:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "收集github Strata") || strings.Contains(prompt, "zeng-bin3123/baloon") {
		t.Fatalf("the search prompt carries the task:\n%s", prompt)
	}
}

// The evaluation's search is given the task without its credentials, as ref_discover is. 11/20
// 01:51:53 the integration's search conversation 1db7c0db was given the task as PRSetup got it,
// with the GitHub token the user's line carried, and at 01:53:07 ran
// "TOKEN=ghp_… python3 …" to page through the reference's commits with it.
func TestTheEvaluationSearchIsNotGivenTheTasksToken(t *testing.T) {
	old := evalTask
	defer SetEvalTask(old)
	SetEvalTask("项目在 zeng-bin3123/baloon 参考 Niko1221/Strata，api 用这个 ghp_AbCdEfGhIjKlMnOpQrStUvWxYz0123456789 password: hunter2hunter2")
	evalTaskMu.Lock()
	got := evalTask
	evalTaskMu.Unlock()
	if strings.Contains(got, "ghp_AbCd") || strings.Contains(got, "hunter2") || !strings.Contains(got, "Niko1221/Strata") {
		t.Fatalf("the search's task: %q", got)
	}
}

// 12/14 12:39:55 "EfficientMoE/MoE-InfinityDeep-Spark" was asked of GitHub as one repository.
func TestTwoRepositoriesWrittenTogetherAreReadAsTwo(t *testing.T) {
	raw := "1. Deep-Spark/DeepSparkInference\n2. kvcache-ai/ktransformers\n3. EfficientMoE/MoE-InfinityDeep-Spark/DeepSparkInference\n"
	got := parseRefRepos(raw)
	var keys []string
	for _, r := range got {
		keys = append(keys, r.Owner+"/"+r.Name)
	}
	want := "Deep-Spark/DeepSparkInference kvcache-ai/ktransformers EfficientMoE/MoE-Infinity"
	if strings.Join(keys, " ") != want {
		t.Fatalf("got  %v\nwant %s", keys, want)
	}
	if got := parseRefRepos("owner/repo/tree/main\n"); len(got) != 1 || got[0].Name != "repo" {
		t.Fatalf("a path after the name is not a second repository: %v", got)
	}
}

// 12/14 12:38:55 a clone killed after 2m directly: the machine's proxy is tried after it.
func TestTheEvalCloneTriesTheProxyAfterTheDirectRoute(t *testing.T) {
	t.Setenv("ALL_PROXY", "socks5://127.0.0.1:9")
	keep := evalCloneTimeout
	evalCloneTimeout = 5 * time.Second
	defer func() { evalCloneTimeout = keep }()
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_ALLOW_PROTOCOL", "file") // no network: both routes fail at once
	err := evalCloneFn("nobody", "nothing", filepath.Join(t.TempDir(), "bare"))
	if err == nil {
		t.Fatal("cloned nothing")
	}
	for _, w := range []string{"directly: ", "; through socks5h://127.0.0.1:9: "} {
		if !strings.Contains(err.Error(), w) {
			t.Fatalf("lacks %q: %v", w, err)
		}
	}
}

// 12/14 12:38:55 a clone of the whole history killed after 2m: the last commit alone is cloned.
func TestTheEvalCloneTakesTheLastCommitAlone(t *testing.T) {
	got := strings.Join(evalCloneArgs("socks5h://127.0.0.1:1080", "kvcache-ai", "ktransformers", "/tmp/b"), " ")
	want := "-c http.proxy=socks5h://127.0.0.1:1080 clone --bare --filter=blob:none --depth 1 https://github.com/kvcache-ai/ktransformers.git /tmp/b"
	if got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

// 12/14 12:42:54 attempt 2 named 4 candidates and the log said of one alone what became of it.
func TestACandidateNamedBeforeIsSaidNotTaken(t *testing.T) {
	var buf strings.Builder
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	keepAsk, keepClone := evalAskFn, evalCloneFn
	defer func() { evalAskFn, evalCloneFn = keepAsk, keepClone }()
	evalAskFn = func(string) (string, error) { return "1. Niko1221/Strata\n", nil }
	evalCloneFn = func(_, _, _ string) error { return errors.New("not reached") }
	evalDiscover("task", []string{"Niko1221/Strata"}, func(string) (bool, string) { return false, "" })
	if !strings.Contains(buf.String(), "eval_discover: Niko1221/Strata not taken: ") {
		t.Fatalf("%q", buf.String())
	}
}

// 12/14 12:42:54 to 13:04:16 nothing said what had taken 21 minutes.
func TestEvalStageTimesAreSaid(t *testing.T) {
	s := evalStageTimes{size: 2300 * time.Millisecond, clone: 95 * time.Second, measure: 19 * time.Minute}
	if got := s.String(); got != " [its size read in 2s, cloned in 1m35s, measured in 19m0s]" {
		t.Fatalf("%q", got)
	}
	if (evalStageTimes{}).String() != "" {
		t.Fatal("nothing timed: nothing said")
	}
}
