package kernel

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	. "google.golang.org/adk/v2/include"
)

const (
	PR_DRAFT   = TASK_RUNNING
	PR_WORKING = TASK_INTERRUPTIBLE
	PR_BLOCKED = TASK_UNINTERRUPTIBLE
	PR_CLOSED  = TASK_ZOMBIE
	PR_MERGED  = TASK_STOPPED
)

type RefRepo struct {
	Owner    string
	Name     string
	CloneDir string
}

type PRProcess struct {
	Repo        string
	Branch      string
	PRNumber    int
	Title       string
	RefRepos    []RefRepo
	Commits     []PRCommit
	HWInfo      string
	GPUAll      string // from hw_probe: "0,1,2,3"
	GPUUsable   string // computed from P2P test: "1,2"
	GPUPairsOK  string // from child: "1-2,2-3"
	Feedback    []string
	BenchResult string // last benchmark output text
	CreateTime  time.Time
	MergeTime   time.Time
}

type PRCommit struct {
	SHA     string
	Message string
	Files   []string
	Diff    string
	Time    time.Time
}

var (
	prTable = make(map[int64]*PRProcess)
	prMu    sync.Mutex
)

func PRSetup(task string) []RefRepo {
	writeGHToken(task) // write token early so all children can use it
	SetEvalTask(task)
	refs := ref_discover(task)
	log.Printf("pr_setup: %d refs", len(refs))
	return refs
}

func PRFork(repo, branch, title string, refs []RefRepo) (int64, error) {
	nr := FindEmptyProcess()
	if nr < 0 {
		return 0, fmt.Errorf("pr_fork: table full")
	}
	pid := CopyProcess(nr, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
	if pid < 0 {
		return 0, fmt.Errorf("pr_fork: copy_process %d", pid)
	}

	SetTokenBudget(int64(pid), DEFAULT_TOKEN_BUDGET)
	SetContextLimit(int64(pid), DEFAULT_CONTEXT_LIMIT)
	SetEffort(int64(pid), EFFORT_HIGH)

	pr := &PRProcess{
		Repo:       repo,
		Branch:     branch,
		Title:      title,
		RefRepos:   refs,
		CreateTime: time.Now(),
	}

	prMu.Lock()
	prTable[int64(pid)] = pr
	prMu.Unlock()

	metaMu.Lock()
	taskMeta[int64(pid)] = &TaskMeta{
		Prompt: prPrompt(repo, title),
		Pwd:    ".",
		Done:   make(chan struct{}),
	}
	metaMu.Unlock()

	pr_push_step(int64(pid), &Step{
		Kind: STEP_HW_PROBE,
	})

	for _, ref := range refs {
		pr_push_step(int64(pid), &Step{
			Kind:  STEP_REF_BIND,
			Owner: ref.Owner,
			Repo:  ref.Name,
		})
		pr_push_step(int64(pid), &Step{
			Kind:  STEP_DEV_FROM_THEOREMS,
			Owner: ref.Owner,
			Repo:  ref.Name,
		})
	}

	return int64(pid), nil
}

func pr_push_step(pid int64, s *Step) {
	PRPushStep(pid, s)
}

func PRAddCommit(pid int64, sha, message string, files []string, diff string) {
	prMu.Lock()
	defer prMu.Unlock()
	pr := prTable[pid]
	if pr == nil {
		return
	}
	pr.Commits = append(pr.Commits, PRCommit{
		SHA: sha, Message: message, Files: files, Diff: diff, Time: time.Now(),
	})
}

func PRMerge(pid int64) error {
	schedMu.Lock()
	for i := 1; i < NR_TASKS; i++ {
		t := Task[i]
		if t != nil && int64(t.Pid) == pid {
			t.State = PR_MERGED
			t.ExitCode = 0
			schedMu.Unlock()
			prMu.Lock()
			if pr := prTable[pid]; pr != nil {
				pr.MergeTime = time.Now()
			}
			prMu.Unlock()
			TellFather(t.Father)
			return nil
		}
	}
	schedMu.Unlock()
	return fmt.Errorf("pr_merge: pid %d not found", pid)
}

func PRClose(pid int64, reason string) error {
	schedMu.Lock()
	for i := 1; i < NR_TASKS; i++ {
		t := Task[i]
		if t != nil && int64(t.Pid) == pid {
			t.State = PR_CLOSED
			t.ExitCode = 1
			schedMu.Unlock()
			TellFather(t.Father)
			return nil
		}
	}
	schedMu.Unlock()
	return fmt.Errorf("pr_close: pid %d not found", pid)
}

func PRBlock(pid int64) {
	schedMu.Lock()
	defer schedMu.Unlock()
	for i := 1; i < NR_TASKS; i++ {
		t := Task[i]
		if t != nil && int64(t.Pid) == pid && t.State == PR_DRAFT {
			t.State = PR_BLOCKED
			return
		}
	}
}

func PRUnblock(pid int64) {
	schedMu.Lock()
	defer schedMu.Unlock()
	for i := 1; i < NR_TASKS; i++ {
		t := Task[i]
		if t != nil && int64(t.Pid) == pid && t.State == PR_BLOCKED {
			t.State = PR_DRAFT
			return
		}
	}
}

func GetPR(pid int64) *PRProcess {
	prMu.Lock()
	defer prMu.Unlock()
	return prTable[pid]
}

func parseRefRepos(raw string) []RefRepo {
	seen := make(map[string]bool)
	var repos []RefRepo
	tails := map[int]string{} // repo index -> what followed its name's '/' on the line
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimLeft(line, "0123456789.-*) ")
		line = strings.TrimPrefix(line, "github.com/")
		line = strings.TrimPrefix(line, "https://github.com/")
		if idx := strings.Index(line, " "); idx > 0 {
			line = line[:idx]
		}
		parts := strings.SplitN(line, "/", 3)
		if len(parts) >= 2 && parts[0] != "" && parts[1] != "" {
			owner := strings.TrimSpace(parts[0])
			// a name ends at the first character GitHub's names cannot hold: 12/10 06:49:00 the
			// line "Deep-Spark/DeepSparkInference明白，这一轮我也没有调用工具…" was read as one
			// repository, whose size was asked of GitHub under that whole name
			name := githubNameRun(strings.TrimSpace(parts[1]))
			name = strings.TrimRight(name, ".,;:!?")
			if githubNameRun(owner) != owner {
				continue
			}
			key := owner + "/" + name
			if !seen[key] && len(owner) > 1 && len(name) > 1 {
				seen[key] = true
				if len(parts) == 3 && name == strings.TrimSpace(parts[1]) {
					tails[len(repos)] = githubNameRun(parts[2])
				}
				repos = append(repos, RefRepo{Owner: owner, Name: name})
			}
		}
	}
	return splitJoinedRepos(repos, tails)
}

// splitJoinedRepos: a name that ends in an owner the answer names, its line going on with '/' and a
// name, is two repositories written together — the name without that owner, and the owner with
// what followed. 12/14 12:39:55 "EfficientMoE/MoE-InfinityDeep-Spark" was asked of GitHub as one
// repository, EfficientMoE/MoE-Infinity and Deep-Spark/DeepSparkInference having been named.
func splitJoinedRepos(repos []RefRepo, tails map[int]string) []RefRepo {
	if len(tails) == 0 {
		return repos
	}
	owners := map[string]bool{}
	for _, r := range repos {
		owners[r.Owner] = true
	}
	seen := map[string]bool{}
	var out []RefRepo
	add := func(r RefRepo) {
		if k := r.Owner + "/" + r.Name; !seen[k] && len(r.Owner) > 1 && len(r.Name) > 1 {
			seen[k] = true
			out = append(out, r)
		}
	}
	for i, r := range repos {
		tail, joined := tails[i]
		split := false
		if joined && tail != "" {
			for o := range owners {
				if o != r.Owner && len(o) > 1 && len(r.Name) > len(o) && strings.HasSuffix(r.Name, o) {
					add(RefRepo{Owner: r.Owner, Name: strings.TrimSuffix(r.Name, o)})
					add(RefRepo{Owner: o, Name: strings.TrimRight(tail, ".,;:!?")})
					split = true
					break
				}
			}
		}
		if !split {
			add(r)
		}
	}
	return out
}

// githubNameRun: s up to the first character a GitHub owner or repository name cannot hold
// (letters and digits of ASCII, '-', '_' and '.').
func githubNameRun(s string) string {
	for i, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return s[:i]
		}
	}
	return s
}

func PRPs() string {
	schedMu.Lock()
	defer schedMu.Unlock()
	prMu.Lock()
	defer prMu.Unlock()

	out := fmt.Sprintf("  %-6s %-8s %-10s %-4s %-30s %s\n",
		"PID", "COUNTER", "STATE", "C#", "REPO", "TITLE")

	for i := 1; i < NR_TASKS; i++ {
		t := Task[i]
		if t == nil {
			continue
		}
		pr := prTable[int64(t.Pid)]
		if pr == nil {
			continue
		}

		state := "?"
		switch t.State {
		case PR_DRAFT:
			state = "DRAFT"
		case PR_WORKING:
			state = "WORKING"
		case PR_BLOCKED:
			state = "BLOCKED"
		case PR_CLOSED:
			state = "CLOSED"
		case PR_MERGED:
			state = "MERGED"
		}

		title := pr.Title
		if len(title) > 40 {
			title = title[:40] + "..."
		}
		repo := pr.Repo
		if len(repo) > 30 {
			repo = repo[:30]
		}

		out += fmt.Sprintf("  %-6d %-8d %-10s %-4d %-30s %s\n",
			t.Pid, t.Counter, state, len(pr.Commits), repo, title)
	}
	return out
}

// prPrompt is the task line of a PR. A PR created before its repo is known has repo ".":
// 11/04 every [TASK] began "[PR] .: 项目在 …".
func prPrompt(repo, title string) string {
	if r := strings.TrimSpace(repo); r != "" && r != "." {
		return fmt.Sprintf("[PR] %s: %s", r, title)
	}
	return "[PR] " + title
}
