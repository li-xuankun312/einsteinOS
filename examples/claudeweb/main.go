package main

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"google.golang.org/genai"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/chr_drv"
	"google.golang.org/adk/v2/fs"
	"google.golang.org/adk/v2/kernel"
	"google.golang.org/adk/v2/model/claudeweb"
	"google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/vikingdb"
)

type appConfig struct {
	baseURL    string
	orgID      string
	cookie     string
	modelName  string
	effort     string
	workDir    string
	axleCookie string
	axleCSRF   string
}

var cfg *appConfig
var dbEngine = vikingdb.NewEngine(64)
var projectDB *vikingdb.ProjectDB

func main() {
	// Any subprocess this program isolated into its own process group (a git
	// clone/fetch/push, an Axle curl fallback — see kernel/proc_registry.go) is
	// invisible to the terminal's own Ctrl-C: that isolation is what lets OUR
	// timeouts kill a hung one reliably, but it also means those children do NOT
	// die with the terminal's SIGINT on their own. Without this, interrupting the
	// program mid-push or mid-verification left that subprocess (and whatever it
	// spawned) running in the background indefinitely. Catch the signal here and
	// kill them ourselves before exiting.
	keepOnHangup()
	log.SetOutput(newRunLog(os.Stderr))
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, terminationSignals()...)
	go func() {
		sig := <-sigCh
		n := kernel.KillAllTrackedProcessGroups()
		log.Printf("claudeweb: received %v — killed %d isolated subprocess group(s) that would otherwise be orphaned", sig, n)
		// a plan whose last store failed exists only in memory: store it before exiting
		if stored := kernel.FlushDevPlans(60 * time.Second); stored > 0 {
			log.Printf("claudeweb: stored %d dev plan(s) that were only in memory", stored)
		}
		log.Printf("claudeweb: exiting")
		os.Exit(130)
	}()

	cfg = &appConfig{
		baseURL:    envOr("CLAUDE_WEB_BASE_URL", "https://c.aimonkey.plus"),
		orgID:      envRequired("CLAUDE_WEB_ORG_ID"),
		cookie:     envRequired("CLAUDE_WEB_COOKIE"),
		modelName:  envOr("CLAUDE_WEB_MODEL", "claude-sonnet-5-5"),
		effort:     envOr("CLAUDE_WEB_EFFORT", "medium"),
		workDir:    envOr("CLAUDE_WEB_WORKDIR", mustGetwd()),
		// no default: a default here was a live session cookie committed to git
		axleCookie: os.Getenv("AXLE_COOKIE"),
		axleCSRF:   os.Getenv("AXLE_CSRF"),
	}

	kernel.SetAxleCredentials(cfg.axleCookie, cfg.axleCSRF)
	// the CSRF token is read from inside the cookie when AXLE_CSRF is not set
	cfg.axleCookie, cfg.axleCSRF = kernel.AxleCredentials()
	if !kernel.AxleConfigured() {
		log.Printf("WARNING: AXLE_COOKIE is not set — proofs cannot be verified, and the theory phase will refuse to start")
	}

	// a GitHub token from the environment goes where the kernel reads it, so it never
	// has to be typed into the terminal (and the screen log) or sent in the task text
	kernel.WriteGHTokenFromEnv()

	claudeweb.BuildSystemPrompt(cfg.axleCookie, cfg.axleCSRF)

	fmt.Println("einsteinOS v0.11-go booting...")

	kernel.Init()
	kernel.SyscallInit()

	// the request window survives a restart: the proxy still remembers what the last
	// process sent, so a new process must not start with a full budget
	apiWindowPath := os.Getenv("EINSTEINOS_API_WINDOW")
	if apiWindowPath == "" {
		if home, herr := os.UserHomeDir(); herr == nil {
			apiWindowPath = home + "/.einsteinos/api_window.json"
		}
	}
	claudeweb.SetAPIWindowPath(apiWindowPath)

	// more accounts: CLAUDE_WEB_ACCOUNTS names a file, one account a line — the organization,
	// white space, the cookie — read again whenever a conversation is started or an account's
	// quota is spent; which account each conversation is in is kept across a restart
	accountsBind := os.Getenv("EINSTEINOS_CONV_ACCOUNTS")
	if accountsBind == "" {
		if home, herr := os.UserHomeDir(); herr == nil {
			accountsBind = home + "/.einsteinos/conv_accounts.json"
		}
	}
	clocks := claudeweb.NewClient(claudeweb.ClientConfig{BaseURL: cfg.baseURL, OrgID: cfg.orgID, Cookie: cfg.cookie})
	claudeweb.SetAccountsFile(os.Getenv("CLAUDE_WEB_ACCOUNTS"), accountsBind)
	// new conversations are started where the run's model has quota, from the start
	claudeweb.SetRunModel(cfg.modelName)
	// each account but the first is asked once, so its quota window runs while the first's is used
	clocks.StartAccountClocks(cfg.modelName, cfg.effort)

	// the conversation tree survives a restart: who started whom, what is done
	regPath := os.Getenv("EINSTEINOS_CONV_REGISTRY")
	if regPath == "" {
		if home, herr := os.UserHomeDir(); herr == nil {
			regPath = home + "/.einsteinos/conv_registry.json"
		}
	}
	if regPath != "" {
		if lerr := kernel.LoadConvRegistry(regPath); lerr != nil {
			log.Printf("conv_registry: could not load %s: %v (starting empty)", regPath, lerr)
		}
		kernel.SetConvRegistryPath(regPath)
	}
	initTask := kernel.GetCurrent()
	kernel.SetPwd(initTask, cfg.workDir)
	kernel.SetTokenBudget(0, 500000)
	kernel.SetContextLimit(0, 200000)
	kernel.SetEffort(0, kernel.EFFORT_MEDIUM)
	kernel.SetAgentCaps(0, kernel.CAP_ALL)
	cowCtx0 := kernel.NewCOWContext(0)
	cowCtx0.Append(fmt.Sprintf("system: model=%s effort=%s", cfg.modelName, cfg.effort))
	chr_drv.GetAgentTty(0)
	kernel.GlobalSessionTable.Create("main", 0, "", cfg.modelName)

	fmt.Printf("  task[0]: pid=0 budget=500000 caps=all ctx=%d pages\n", cowCtx0.Len())
	fmt.Printf("  tty0: cooked | model: %s | effort: %s\n", cfg.modelName, cfg.effort)
	fmt.Printf("  cwd: %s\n", cfg.workDir)
	fmt.Println("  ready.")
	fmt.Println()

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 1024*1024), 1024*1024)

	var mainLLM *claudeweb.Model
	var mainRunner *runner.Runner
	var mainSessID string
	mainLLM, mainRunner, mainSessID = newConversation("init")

	for {
		fmt.Print("You > ")
		if !scanner.Scan() {
			break
		}
		input := strings.TrimSpace(scanner.Text())
		if input == "" {
			continue
		}

		switch {
		case input == "/quit" || input == "/exit" || input == "/q":
			fmt.Println("Bye!")
			return

		case input == "/ps":
			kernel.Ps()
			fmt.Println()

		case input == "/new":
			// clean file system from previous runs to prevent writeback pollution.
			// keep /tmp/ref_Niko1221_Strata.git (clone takes minutes).
			// delete everything else that leaks into child conversations.
			cleanPaths := []string{"/home/claude/Strata", "/home/claude/strata-ref.git",
				"/home/claude/baloon", "/home/claude/ikun",
				"/tmp/Strata", "/tmp/strata-bare", "/tmp/strata-shallow",
				"/tmp/strata_checkout", "/tmp/strata-check",
				"/tmp/baloon", "/tmp/mooncake.git", "/tmp/mooncake_co",
				"/tmp/ikun"}
			for _, p := range cleanPaths {
				os.RemoveAll(p)
			}
			// clean /tmp/ref_* except Strata (which takes too long to re-clone) and the
			// kernel's own clones of the dev repositories (/tmp/ref_store_<repo>): no child
			// conversation reads them, every use fetches and resets them to the remote, and
			// 11/08 07:08 re-cloning the dev repo after /new took ~30 minutes at 25 KiB/s
			entries, _ := os.ReadDir("/tmp")
			for _, e := range entries {
				name := e.Name()
				if strings.HasPrefix(name, "ref_") && !strings.Contains(name, "Strata") && !strings.HasPrefix(name, "ref_store_") {
					os.RemoveAll("/tmp/" + name)
				}
			}
			mainLLM, mainRunner, mainSessID = newConversation("init")
			fmt.Println("  ✓ Main conversation reset")
			fmt.Println()

		case strings.HasPrefix(input, "/spawn "):
			prompt := strings.TrimSpace(strings.TrimPrefix(input, "/spawn "))
			if prompt == "" {
				fmt.Println("  Usage: /spawn <prompt>")
				continue
			}
			pid, err := kernel.Fork(prompt, cfg.workDir)
			if err != nil {
				fmt.Printf("  fork() failed: %v\n", err)
				continue
			}
			fmt.Printf("\n┌─ [PID=%d] fork() ok, running...\n", pid)
			go runChildProcess(pid, prompt)
			fmt.Printf("│  (backgrounded — /wait %d to collect result)\n", pid)
			fmt.Printf("└─\n\n")

		case strings.HasPrefix(input, "/wait"):
			args := strings.TrimSpace(strings.TrimPrefix(input, "/wait"))
			var waitPid int64
			if args == "" {
				waitPid = -1
			} else {
				n, err := strconv.ParseInt(args, 10, 64)
				if err != nil {
					fmt.Printf("  Usage: /wait [pid]\n")
					continue
				}
				waitPid = n
			}
			fmt.Printf("  waitpid(%d)...\n", waitPid)
			childPid, exitInfo, err := kernel.AgentWait(waitPid)
			if err != nil {
				fmt.Printf("  waitpid error: %v\n", err)
			} else {
				fmt.Printf("  PID=%d exited: %s (tokens=%d)\n",
					childPid, kernel.ExitCodeName(exitInfo.Code), exitInfo.Tokens)
				if exitInfo.Reason != "" {
					fmt.Printf("  reason: %s\n", exitInfo.Reason)
				}
				if exitInfo.Result != "" {
					fmt.Printf("  Result:\n%s\n", exitInfo.Result)
				}
			}
			fmt.Println()

		case strings.HasPrefix(input, "/kill "):
			args := strings.TrimSpace(strings.TrimPrefix(input, "/kill "))
			n, err := strconv.ParseInt(args, 10, 64)
			if err != nil {
				fmt.Println("  Usage: /kill <pid>")
				continue
			}
			if err := kernel.Kill(n, kernel.SIG_KILL); err != nil {
				fmt.Printf("  kill() error: %v\n", err)
			} else {
				fmt.Printf("  kill(%d, SIGKILL) sent\n", n)
			}
			fmt.Println()

		case input == "/top":
			fmt.Print(kernel.TokenPs())
			fmt.Println()

		case strings.HasPrefix(input, "/budget "):
			parts := strings.Fields(input)
			if len(parts) != 3 {
				fmt.Println("  Usage: /budget <pid> <tokens>")
				continue
			}
			pid, _ := strconv.ParseInt(parts[1], 10, 64)
			budget, _ := strconv.ParseInt(parts[2], 10, 64)
			kernel.SetTokenBudget(pid, budget)
			fmt.Printf("  pid %d budget = %d tokens\n\n", pid, budget)

		case strings.HasPrefix(input, "/effort "):
			parts := strings.Fields(input)
			if len(parts) != 3 {
				fmt.Println("  Usage: /effort <pid> l|m|h")
				continue
			}
			pid, _ := strconv.ParseInt(parts[1], 10, 64)
			var eff uint8 = kernel.EFFORT_MEDIUM
			switch parts[2] {
			case "l", "low":
				eff = kernel.EFFORT_LOW
			case "h", "high":
				eff = kernel.EFFORT_HIGH
			}
			kernel.SetEffort(pid, eff)
			fmt.Printf("  pid %d effort = %d\n\n", pid, eff)

		case strings.HasPrefix(input, "/pipe "):
			parts := strings.Fields(input)
			if len(parts) != 3 {
				fmt.Println("  Usage: /pipe <from_pid> <to_pid>")
				continue
			}
			pipeID := kernel.CreateAgentPipe()
			fmt.Printf("  pipe %d created\n\n", pipeID)

		case strings.HasPrefix(input, "/exec "):
			rest := strings.TrimPrefix(input, "/exec ")
			parts := strings.SplitN(rest, " ", 2)
			if len(parts) != 2 {
				fmt.Println("  Usage: /exec <pid> <new system prompt>")
				continue
			}
			pid, _ := strconv.ParseInt(parts[0], 10, 64)
			ret := kernel.AgentExec(pid, &kernel.AgentImage{
				SystemPrompt: parts[1],
			})
			if ret < 0 {
				fmt.Printf("  exec failed: %d\n\n", ret)
			} else {
				fmt.Printf("  pid %d: system prompt swapped\n\n", pid)
			}

		case strings.HasPrefix(input, "/tty "):
			parts := strings.Fields(input)
			if len(parts) != 3 {
				fmt.Println("  Usage: /tty <pid> raw|cooked")
				continue
			}
			pid, _ := strconv.ParseInt(parts[1], 10, 64)
			mode := chr_drv.AGENT_TTY_COOKED
			if parts[2] == "raw" {
				mode = chr_drv.AGENT_TTY_RAW
			}
			chr_drv.SetAgentTtyMode(pid, mode)
			fmt.Printf("  pid %d tty mode = %s\n\n", pid, parts[2])

		case input == "/cache":
			total, used, dirty := kernel.GlobalPromptCache.Stats()
			fmt.Printf("  prompt cache: %d/%d tokens used, %d dirty\n\n", used, total, dirty)

		case strings.HasPrefix(input, "/ctx"):
			args := strings.TrimSpace(strings.TrimPrefix(input, "/ctx"))
			if args == "" {
				fmt.Println("  Usage: /ctx <pid>")
				continue
			}
			pid, _ := strconv.ParseInt(args, 10, 64)
			ctx := kernel.GetCOWContext(pid)
			if ctx == nil {
				fmt.Printf("  pid %d: no context\n\n", pid)
			} else {
				fmt.Printf("  pid %d: %d pages, %d shared, ~%d tokens\n\n",
					pid, ctx.Len(), ctx.SharedPages(), ctx.TotalTokens())
			}

		case strings.HasPrefix(input, "/artifact "):
			rest := strings.TrimSpace(strings.TrimPrefix(input, "/artifact "))
			switch {
			case rest == "ls":
				names := fs.GlobalArtifactFS.List()
				if len(names) == 0 {
					fmt.Println("  (no artifacts)")
				}
				for name, inum := range names {
					atype, size, nlinks, _ := fs.GlobalArtifactFS.Stat(name)
					fmt.Printf("  %-4d %-8s %6d bytes  nlinks=%d  %s\n",
						inum, artifactTypeName(int(atype)), size, nlinks, name)
				}
				fmt.Println()
			case strings.HasPrefix(rest, "cat "):
				name := strings.TrimPrefix(rest, "cat ")
				inode := fs.GlobalArtifactFS.Open(name)
				if inode == nil {
					fmt.Printf("  artifact %q not found\n\n", name)
				} else {
					data := inode.Read()
					fmt.Printf("%s\n\n", string(data))
				}
			default:
				fmt.Println("  Usage: /artifact ls | /artifact cat <name>")
			}

		case strings.HasPrefix(input, "/pr "):
			task := strings.TrimSpace(strings.TrimPrefix(input, "/pr "))
			if task == "" {
				fmt.Println("  Usage: /pr <development task>")
				continue
			}
			fmt.Println()
			osRunPrompt(mainLLM, mainRunner, mainSessID, task)
			fmt.Println()

		case strings.HasPrefix(input, "/pr_status"):
			args := strings.TrimSpace(strings.TrimPrefix(input, "/pr_status"))
			if args == "" {
				fmt.Print(kernel.PRPs())
			} else {
				pid, _ := strconv.ParseInt(args, 10, 64)
				fmt.Print(kernel.PRStepLog(pid))
				fmt.Print(kernel.PRScheduleInfo())
			}
			fmt.Println()

		case strings.HasPrefix(input, "/sync "):
			parts := strings.Fields(input)
			if len(parts) < 2 {
				fmt.Println("  Usage: /sync owner/repo [token]")
				continue
			}
			repoPath := parts[1]
			rp := strings.SplitN(repoPath, "/", 2)
			if len(rp) != 2 {
				fmt.Println("  Usage: /sync owner/repo")
				continue
			}
			token := ""
			if len(parts) >= 3 {
				token = parts[2]
			} else {
				token = os.Getenv("GITHUB_TOKEN")
			}
			if projectDB == nil {
				projectDB = vikingdb.NewProjectDB(dbEngine)
				projectDB.AddRoot("li-xuankun312", "20224550109@stu.usc.edu.cn")
				projectDB.AddRoot("zeng-bin3123", "20210820209@stu.usc.edu.cn")
			}
			syncer := vikingdb.NewGitHubSync(token, projectDB)
			go func() {
				if err := syncer.SyncRepo(rp[0], rp[1]); err != nil {
					log.Printf("[vikingdb] sync error: %v", err)
					return
				}
				kernel.RegisterDevRepo(rp[0], rp[1], "")
			}()
			fmt.Printf("  syncing %s in background...\n", repoPath)

		case input == "/db" || input == "/db stats":
			if projectDB == nil {
				fmt.Println("  no project db yet. use /sync owner/repo first")
			} else {
				fmt.Println(dbEngine.Summary())
			}

		case strings.HasPrefix(input, "/db search "):
			if projectDB == nil {
				fmt.Println("  no project db yet. use /sync owner/repo first")
				continue
			}
			query := strings.TrimPrefix(input, "/db search ")
			results := projectDB.SearchRelated(query, 5)
			if len(results) == 0 {
				fmt.Println("  no results")
			}
			for i, r := range results {
				fmt.Printf("  %d. [%.3f] %s\n", i+1, r.Score, r.ID)
				if goal, ok := r.Data["goal"]; ok {
					fmt.Printf("     %v\n", goal)
				}
			}

		case strings.HasPrefix(input, "/db project "):
			if projectDB == nil {
				fmt.Println("  no project db yet")
				continue
			}
			repo := strings.TrimPrefix(input, "/db project ")
			fmt.Println(projectDB.ProjectSummary(repo))

		case strings.HasPrefix(input, "/db prs "):
			if projectDB == nil {
				fmt.Println("  no project db yet")
				continue
			}
			repo := strings.TrimPrefix(input, "/db prs ")
			prs := projectDB.PendingPRs(repo)
			if len(prs) == 0 {
				fmt.Println("  no open PRs")
			}
			for _, pr := range prs {
				fmt.Printf("  %s — %s (by %v)\n", pr.ID, pr.Name, pr.Properties["author"])
			}

		default:
			fmt.Println()
			osRunPrompt(mainLLM, mainRunner, mainSessID, input)
			fmt.Println()
		}
	}
	// the terminal is gone (or stdin was a file that ended): what the run started goes on until
	// Ctrl-C or SIGTERM ends it (terminationSignals), as a run that outlives its terminal does
	// (keepOnHangup) — returning from main would end it here
	log.Printf("claudeweb: stdin ended — the run goes on; SIGTERM (kill %d) stops it, storing its plans first", os.Getpid())
	select {}
}

func runChildProcess(pid int64, prompt string) {
	llm, r, sessID := newConversation(fmt.Sprintf("pid_%d", pid))
	kernel.SetConvID(pid, llm.ConvID())
	kernel.SetupBudgetAlarm(pid)
	kernel.InheritCaps(0, pid)
	kernel.GlobalSessionTable.Create(fmt.Sprintf("pid_%d", pid), pid, llm.ConvID(), cfg.modelName)

	filtered, ok := chr_drv.AgentTtyProcess(pid, prompt)
	if !ok {
		kernel.AgentExit(pid, &kernel.AgentExitInfo{
			Code:   kernel.EXIT_FILTER_BLOCK,
			Reason: "input blocked by tty filter",
			Result: filtered,
		})
		log.Printf("[PID=%d] blocked by tty filter", pid)
		return
	}

	cowCtx := kernel.GetCOWContext(pid)
	if cowCtx != nil {
		cowCtx.Append(fmt.Sprintf("user: %s", filtered))
	}

	var result strings.Builder
	ctx := context.Background()
	t := kernel.GetTask(pid)
	if t != nil {
		ctx = kernel.TaskCtx(t)
	}

	var totalTokens int64
	msg := genai.NewContentFromText(filtered, "user")
	for event, err := range r.Run(ctx, "user", sessID, msg, agent.RunConfig{}) {
		if err != nil {
			result.WriteString(fmt.Sprintf("[Error] %v", err))
			break
		}

		if pending := kernel.AgentCheckSignals(pid); pending != 0 {
			result.WriteString("[interrupted by signal]")
			break
		}

		if event.Content != nil {
			for _, part := range event.Content.Parts {
				if part.Text != "" {
					result.WriteString(part.Text)
					chunkTokens := int64(len(part.Text) / 4)
					totalTokens += chunkTokens
					kernel.AccountTokens(pid, chunkTokens)

					if cowCtx != nil {
						kernel.AccountContext(pid, cowCtx.TotalTokens()+totalTokens)
					}
				}
			}
		}
	}

	resultStr := result.String()
	kernel.SetResult(pid, resultStr)

	if cowCtx != nil {
		cowCtx.Append(fmt.Sprintf("assistant: %s", resultStr))
	}

	kernel.GlobalPromptCache.Put(
		fmt.Sprintf("pid_%d_conv_%s", pid, llm.ConvID()),
		resultStr,
		totalTokens,
	)

	artName := fmt.Sprintf("pid_%d_result", pid)
	fs.GlobalArtifactFS.Create(artName, fs.ARTIFACT_RESULT, pid, []byte(resultStr))

	exitCode := kernel.EXIT_SUCCESS
	exitReason := ""
	if t != nil && t.TokenUsed > t.TokenBudget && t.TokenBudget > 0 {
		exitCode = kernel.EXIT_BUDGET_EXCEED
		exitReason = fmt.Sprintf("used %d > budget %d", t.TokenUsed, t.TokenBudget)
	}

	var ctxTokens int64
	if cowCtx != nil {
		ctxTokens = cowCtx.TotalTokens()
	}
	kernel.AgentExit(pid, &kernel.AgentExitInfo{
		Code:    exitCode,
		Reason:  exitReason,
		Result:  resultStr,
		Tokens:  totalTokens,
		Context: ctxTokens,
	})
	log.Printf("[PID=%d] exited code=%s tokens=%d", pid, kernel.ExitCodeName(exitCode), totalTokens)
}

func osRunPrompt(llm *claudeweb.Model, r *runner.Runner, sessID string, input string) {
	pid := int64(kernel.GetCurrent().Pid)

	filtered, ok := chr_drv.AgentTtyProcess(pid, input)
	if !ok {
		fmt.Printf("[tty filter blocked]\n")
		return
	}

	if !kernel.HasCap(pid, kernel.CAP_TOOL_USE) {
		fmt.Printf("[no capability: tool_use]\n")
		return
	}

	cowCtx := kernel.GetCOWContext(pid)
	if cowCtx != nil {
		cowCtx.Append(fmt.Sprintf("user: %s", filtered))
	}

	ctx := context.Background()
	t := kernel.GetTask(pid)
	if t != nil {
		ctx = kernel.TaskCtx(t)
	}

	var result strings.Builder
	var totalTokens int64
	msg := genai.NewContentFromText(filtered, "user")
	for event, err := range r.Run(ctx, "user", sessID, msg, agent.RunConfig{}) {
		if err != nil {
			fmt.Printf("[Error] %v\n", err)
			break
		}
		if event.Content != nil {
			for _, part := range event.Content.Parts {
				if part.Text != "" {
					fmt.Print(part.Text)
					result.WriteString(part.Text)
					chunkTokens := int64(len(part.Text) / 4)
					totalTokens += chunkTokens
					kernel.AccountTokens(pid, chunkTokens)
				}
			}
		}
	}
	fmt.Println()

	resultStr := result.String()
	if cowCtx != nil {
		cowCtx.Append(fmt.Sprintf("assistant: %s", resultStr))
		kernel.AccountContext(pid, cowCtx.TotalTokens())
	}

	cacheKey := fmt.Sprintf("turn_%d_%d", pid, kernel.GetCurrent().Stime)
	kernel.GlobalPromptCache.Put(cacheKey, resultStr, totalTokens)

	sess := kernel.GlobalSessionTable.GetByPid(pid)
	if sess != nil {
		kernel.GlobalSessionTable.Touch(sess.ID, totalTokens)
	}
}

func newConversation(name string) (*claudeweb.Model, *runner.Runner, string) {
	client := claudeweb.NewClient(claudeweb.ClientConfig{
		BaseURL: cfg.baseURL,
		OrgID:   cfg.orgID,
		Cookie:  cfg.cookie,
	})
	llm := claudeweb.NewModel(client, cfg.modelName, cfg.effort)

	kernel.SetConvExec(func(pid int64, prompt string) (string, string) {
		return llm.RunConversation(pid, prompt)
	})

	kernel.SetStopConvFn(func(convID string) {
		client.StopResponse(convID)
	})

	kernel.SetDownloadConvFn(func(convID string) (string, error) {
		return client.DownloadConversation(convID)
	})
	kernel.SetDownloadFileFn(func(convID, path string) ([]byte, error) {
		return client.DownloadFile(convID, path)
	})
	kernel.SetContinueConvFn(func(convID, prompt string) (string, string) {
		return llm.ContinueConversation(convID, prompt)
	})
	kernel.SetProbeConvFn(func(convID string) (bool, error) {
		return client.ProbeConvBusy(convID)
	})
	// the browser's own download form (eventual + dangling human message): the only
	// one that shows a turn that has been sent but not yet answered/persisted
	kernel.SetConvTailFn(func(convID string) ([]byte, error) {
		return client.DownloadConversationEventual(convID)
	})
	kernel.SetDownloadConvRawFn(func(convID string) ([]byte, error) {
		return client.DownloadConversationRaw(convID)
	})

	shadow := &claudeweb.ShadowExecutor{
		WorkDir: cfg.workDir,
		Enabled: true,
		DB:      claudeweb.NewShadowDB(),
	}
	shadow.RegisterDriver(&kernel.PRDriver{})
	shadow.RegisterDriver(&vikingdb.SyncDriver{
		Engine:    dbEngine,
		ProjectDB: &projectDB,
		Token:     os.Getenv("GITHUB_TOKEN"),
		Roots: map[string]string{
			"li-xuankun312": "20224550109@stu.usc.edu.cn",
			"zeng-bin3123":  "20210820209@stu.usc.edu.cn",
		},
		RegisterDevRepo: kernel.RegisterDevRepo,
	})
	if projectDB != nil {
		shadow.RegisterDriver(vikingdb.NewVikingDBDriver(dbEngine, projectDB))
	}
	llm.Shadow = shadow
	a, err := llmagent.New(llmagent.Config{
		Name:        fmt.Sprintf("claude_%s", name),
		Model:       llm,
		Description: "Claude with shadow execution",
		Instruction: "You are a helpful assistant.",
	})
	if err != nil {
		log.Fatalf("agent create failed: %v", err)
	}
	sessSvc := session.InMemoryService()
	r, err := runner.New(runner.Config{
		AppName:        name,
		Agent:          a,
		SessionService: sessSvc,
	})
	if err != nil {
		log.Fatalf("runner create failed: %v", err)
	}
	sess, err := sessSvc.Create(context.Background(), &session.CreateRequest{
		AppName: name,
		UserID:  "user",
	})
	if err != nil {
		log.Fatalf("session create failed: %v", err)
	}
	return llm, r, sess.Session.ID()
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envRequired(key string) string {
	v := os.Getenv(key)
	if v == "" {
		log.Fatalf("set %s", key)
	}
	return v
}

func mustGetwd() string {
	d, _ := os.Getwd()
	return d
}

func truncLog(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

func artifactTypeName(t int) string {
	switch fs.ArtifactType(t) {
	case fs.ARTIFACT_FILE:
		return "file"
	case fs.ARTIFACT_MEMORY:
		return "memory"
	case fs.ARTIFACT_RESULT:
		return "result"
	case fs.ARTIFACT_LOG:
		return "log"
	default:
		return "?"
	}
}


