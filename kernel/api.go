package kernel

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	. "google.golang.org/adk/v2/include"
)

type TaskMeta struct {
	Prompt       string
	Pwd          string
	ConvID       string
	Result       string
	StdErr       string
	Role         string // from d2aaf709: hw_probe, theorize_chunk_N, dev_draft, dev_fix, ref_discover
	Ctx          context.Context
	Cancel       context.CancelFunc
	Cmd          *exec.Cmd
	stdout       strings.Builder
	stderr       strings.Builder
	Done         chan struct{}
	LastActivity int64
	// Abandoned: the task did not end on SIGINT nor on cancel (stopUnresponsive)
	Abandoned bool
}

func Touch(pid int64) {
	metaMu.Lock()
	if m, ok := taskMeta[pid]; ok {
		m.LastActivity = time.Now().Unix()
	}
	metaMu.Unlock()
}

var (
	taskMeta = make(map[int64]*TaskMeta)
	metaMu   sync.Mutex
)

func getMeta(pid int64) *TaskMeta {
	metaMu.Lock()
	defer metaMu.Unlock()
	m, ok := taskMeta[pid]
	if !ok {
		m = &TaskMeta{}
		taskMeta[pid] = m
	}
	return m
}

func Init() {
	SchedInit()
	if Task[0] == nil {
		Task[0] = &TaskStruct{}
	}
	Current = Task[0]
	Current.State = TASK_RUNNING
	Current.Pid = 0
	Current.Father = -1
	Current.Pgrp = 0
	Current.Session = 0
	Current.Leader = 1
	Current.Tty = -1
	Current.Umask = 0022
	Current.Counter = 15
	Current.Priority = 15
	taskMeta[0] = &TaskMeta{Pwd: "."}
}

// convExecFn runs a forked child's conversation. It is handed the child's own pid: the
// conversation it starts is that pid's, whatever was forked since. 11/19 08:10–08:17, with
// units side by side, the model layer took "the most recently forked pid" (GetLastForkedPid)
// for its child, and conversations were bound to other units' children.
var convExecFn func(pid int64, prompt string) (string, string)

// forkRole: set by ForkWithRole before convExecFn, read by RunConversation
// to determine child lifecycle (max rounds). follows d2aaf709 architecture.
// Protected by forkConvMu. A child's conversation is on its TaskMeta (SetConvID, by the pid
// its fork handed it) and nowhere else: the global forkConvID and the per-pid map 38affe4a
// added beside it, never written, are gone — every returning child read the global and took
// the conversation set last anywhere (11/19 08:17:01 unit 36's dev child became 07bce9de).
var forkRole string
var forkConvMu sync.Mutex

func SetForkRole(role string) {
	forkConvMu.Lock()
	forkRole = role
	forkConvMu.Unlock()
}

// ForkFile is a file given to a forked conversation: uploaded into its sandbox
// (/mnt/user-data/uploads/<Name>) before its first message, read there with its tools.
type ForkFile struct {
	Name string
	Data []byte
}

var forkFiles []ForkFile

// SetForkFiles gives files to the next fork, like SetForkRole.
func SetForkFiles(files []ForkFile) {
	forkConvMu.Lock()
	forkFiles = files
	forkConvMu.Unlock()
}

// ConsumeForkFiles takes the files set for this fork.
func ConsumeForkFiles() []ForkFile {
	forkConvMu.Lock()
	f := forkFiles
	forkFiles = nil
	forkConvMu.Unlock()
	return f
}

// PeekForkRole: the role set for this fork, left in its slot for the child to take
// (ConsumeForkRole) — what the conversation is told depends on it before its first message.
func PeekForkRole() string {
	forkConvMu.Lock()
	defer forkConvMu.Unlock()
	return forkRole
}

// ConsumeForkRole takes the role, the last of what a fork hands its child: the slots are
// free for the next fork (fork_slot.go).
func ConsumeForkRole() string {
	forkConvMu.Lock()
	r := forkRole
	forkRole = ""
	forkConvMu.Unlock()
	ForkSlotTaken()
	return r
}

func SetConvExec(fn func(pid int64, prompt string) (string, string)) {
	convExecFn = fn
}

// GetConvExec: the hook that runs a conversation; a caller that is not a fork's child passes
// pid 0, and its conversation is bound to no task.
func GetConvExec() func(pid int64, prompt string) (string, string) {
	return convExecFn
}

// ForkWithRole creates a child conversation with a registered role.
// the role controls the child's lifecycle via TerminationCondition (not hardcoded rounds).
// also attaches a ToolSignalCollector so the kernel can extract structured
// results from tool calls instead of parsing text.
func ForkWithRole(prompt string, pwd string, role string) (int64, error) {
	// set role + termination BEFORE fork — child consumes both atomically
	cond := TerminationForRole(role)
	waitConversationRoom(role) // before the slots: a waiting fork holds nothing another needs
	slot := claimForkSlot(role)
	SetForkRole(role)
	SetPendingTermination(cond)

	pid, err := Fork(prompt, pwd)
	if err != nil {
		SetForkRole("")
		SetPendingTermination(nil)
		releaseForkSlot(slot)
		return 0, err
	}
	releaseForkSlotWhenDone(pid, slot)
	metaMu.Lock()
	if m, ok := taskMeta[pid]; ok {
		m.Role = role
	}
	metaMu.Unlock()

	log.Printf("fork_role: pid=%d role=%s termination=%s", pid, role, cond.String())

	// attach tool signal collector for this child
	collector := NewToolSignalCollector()
	SetCollector(pid, collector)

	// store termination per-pid so ContinueConv can look it up by convID
	StorePidTermination(pid, cond)

	return pid, err
}

// forkRoleBusyFmt: a dev unit has one conversation at a time. 11/10 from 22:39 9a378854,
// b7563fcf and e8e9ed00 — three conversations of role dev_unit_41 — changed the integration
// unit's files at once.
const forkRoleBusyFmt = "a conversation of role %[1]s is still running (pid %[2]d): no second one is started"

// liveRole: a task of role that has not ended, if any.
func liveRole(role string) (int64, bool) {
	metaMu.Lock()
	defer metaMu.Unlock()
	for pid, m := range taskMeta {
		if m.Role != role || m.Done == nil {
			continue
		}
		select {
		case <-m.Done:
		default:
			return pid, true
		}
	}
	return 0, false
}

// ForkWithTermination creates a child with a custom termination condition.
// Use when the caller needs finer control than role-based defaults.
func ForkWithTermination(prompt string, pwd string, role string, cond TerminationCondition) (int64, error) {
	if pid, alive := liveRole(role); alive && strings.HasPrefix(role, "dev_") {
		return 0, fmt.Errorf(forkRoleBusyFmt, role, pid)
	}
	// set both role and termination BEFORE fork — child consumes atomically
	waitConversationRoom(role) // before the slots: a waiting fork holds nothing another needs
	slot := claimForkSlot(role)
	SetForkRole(role)
	SetPendingTermination(cond)
	log.Printf("fork_term: role=%s termination=%s", role, cond.String())

	pid, err := Fork(prompt, pwd)
	if err != nil {
		SetForkRole("")
		SetPendingTermination(nil)
		releaseForkSlot(slot)
		return 0, err
	}
	releaseForkSlotWhenDone(pid, slot)
	metaMu.Lock()
	if m, ok := taskMeta[pid]; ok {
		m.Role = role
	}
	metaMu.Unlock()

	// attach tool signal collector for this child
	collector := NewToolSignalCollector()
	SetCollector(pid, collector)

	// store termination per-pid so ContinueConv can look it up by convID
	StorePidTermination(pid, cond)

	return pid, err
}

func Fork(prompt string, pwd string) (int64, error) {
	nr := FindEmptyProcess()
	if nr < 0 {
		// reap zombies and retry
		for retry := 0; retry < 10; retry++ {
			ReapZombies()
			nr = FindEmptyProcess()
			if nr >= 0 {
				log.Printf("fork: slot freed after reap (retry %d)", retry)
				break
			}
			log.Printf("fork: no free slots, waiting 30s (retry %d/10)", retry)
			time.Sleep(30 * time.Second)
		}
		if nr < 0 {
			return 0, fmt.Errorf("fork: no free task slots after 10 retries")
		}
	}

	pid := CopyProcess(nr, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
	if pid < 0 {
		return 0, fmt.Errorf("fork: copy_process failed (%d)", pid)
	}

	SetTokenBudget(int64(pid), DEFAULT_TOKEN_BUDGET)
	SetContextLimit(int64(pid), DEFAULT_CONTEXT_LIMIT)
	SetEffort(int64(pid), EFFORT_MEDIUM)

	parentCtx := GetCOWContext(int64(Current.Pid))
	if parentCtx != nil {
		parentCtx.ForkTo(int64(pid))
	} else {
		cowCtx := NewCOWContext(int64(pid))
		cowCtx.Append(prompt)
	}

	ctx, cancel := context.WithCancel(context.Background())
	meta := &TaskMeta{
		Prompt: prompt,
		Pwd:    pwd,
		Ctx:    ctx,
		Cancel: cancel,
		Done:   make(chan struct{}),
	}
	metaMu.Lock()
	taskMeta[int64(pid)] = meta
	metaMu.Unlock()

	if convExecFn != nil {
		go func() {
			convStarted()
			stdout, stderr := convExecFn(int64(pid), prompt)
			convEnded()

			// the child's conversation is the one bound to its pid while it ran (SetConvID)
			metaMu.Lock()
			meta.Result = StripDoneMarker(stdout)
			meta.StdErr = stderr
			childConvID := meta.ConvID
			metaMu.Unlock()
			// every forked conversation is done when its fork returns — reviews, the planner and
			// the probe used to stay "running" in the registry because only some callers said so
			if childConvID != "" {
				ConvDone(childConvID, "done")
			}

			schedMu.Lock()
			for i := 1; i < NR_TASKS; i++ {
				if Task[i] != nil && int64(Task[i].Pid) == int64(pid) {
					Task[i].State = TASK_ZOMBIE
					Task[i].ExitCode = 0
					TellFather(Task[i].Father)
					break
				}
			}
			schedMu.Unlock()

			close(meta.Done)
		}()
	}

	return int64(pid), nil
}

func ForkExec(command string, workDir string) (int64, error) {
	return ForkExecLabeled(command, workDir, "")
}

// ForkExecLabeled is ForkExec with a name for the live window (live_exec.go); an
// empty label is derived from the command.
func ForkExecLabeled(command string, workDir string, label string) (int64, error) {
	return forkExecRun(command, workDir, label, false)
}

// ForkExecVerify is ForkExec for the kernel's own verification of a unit: its runs are told
// apart from the commands conversations run here (fork_runs.go).
func ForkExecVerify(command string, workDir string) (int64, error) {
	return forkExecRun(command, workDir, "", true)
}

func forkExecRun(command string, workDir string, label string, verify bool) (int64, error) {
	nr := FindEmptyProcess()
	if nr < 0 {
		return 0, fmt.Errorf("fork: %d tasks full", NR_TASKS)
	}

	pid := CopyProcess(nr, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
	if pid < 0 {
		return 0, fmt.Errorf("fork: copy_process failed (%d)", pid)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, "bash", "-c", command)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if workDir != "" {
		cmd.Dir = workDir
	}

	meta := &TaskMeta{
		Prompt: command,
		Pwd:    workDir,
		Ctx:    ctx,
		Cancel: cancel,
		Cmd:    cmd,
		Done:   make(chan struct{}),
	}
	cmd.Stdout = &meta.stdout
	cmd.Stderr = &meta.stderr
	// live view (live_exec.go): the same bytes also go, redacted and line by line, to a
	// file a window can follow. nil when it is off, and then nothing here changes.
	live := liveBegin(int64(pid), label, command)
	if live != nil {
		cmd.Stdout = io.MultiWriter(&meta.stdout, live.writer())
		cmd.Stderr = io.MultiWriter(&meta.stderr, live.writer())
	}

	metaMu.Lock()
	taskMeta[int64(pid)] = meta
	metaMu.Unlock()

	// its own process group: what it leaves running when it returns is found and can be
	// killed (proc_leftover.go); tracked so a Ctrl-C kills the group (proc_registry.go)
	setProcGroup(cmd)
	err := cmd.Start()
	if err == nil {
		TrackProcessGroup(cmd.Process.Pid)
	}
	run := noteForkRunStart(command, verify)
	if err != nil {
		if live != nil {
			live.finish(1)
		}
		schedMu.Lock()
		Task[nr] = nil
		schedMu.Unlock()
		cancel()
		return 0, fmt.Errorf("exec: %v", err)
	}

	go func() {
		werr := cmd.Wait()
		noteForkRunEnd(run)
		noteReturned(cmd.Process.Pid, command)
		exitCode := int32(0)
		if werr != nil {
			if exitErr, ok := werr.(*exec.ExitError); ok {
				exitCode = int32(exitErr.ExitCode())
			} else {
				exitCode = 1
			}
		}
		if live != nil {
			live.finish(int(exitCode))
		}

		metaMu.Lock()
		meta.Result = meta.stdout.String()
		meta.StdErr = meta.stderr.String()
		metaMu.Unlock()

		schedMu.Lock()
		for i := 1; i < NR_TASKS; i++ {
			if Task[i] != nil && int64(Task[i].Pid) == int64(pid) {
				Task[i].State = TASK_ZOMBIE
				// wait-status convention (SysExit stores code<<8, WaitTimeout reads
				// >>8). Storing the raw code made every non-zero exit of a local
				// command read as 0 — a failing build was reported as a pass.
				Task[i].ExitCode = exitCode << 8
				TellFather(Task[i].Father)
				break
			}
		}
		schedMu.Unlock()

		close(meta.Done)
	}()

	return int64(pid), nil
}

func Exit(pid int64, code int) {
	if cowCtx := GetCOWContext(pid); cowCtx != nil {
		cowCtx.Release()
	}

	schedMu.Lock()
	saved := Current
	for i := 1; i < NR_TASKS; i++ {
		if Task[i] != nil && int64(Task[i].Pid) == pid {
			Current = Task[i]
			schedMu.Unlock()

			metaMu.Lock()
			if m, ok := taskMeta[pid]; ok && m.Done != nil {
				select {
				case <-m.Done:
				default:
					close(m.Done)
				}
			}
			metaMu.Unlock()

			DoExit(int32(code) << 8)

			schedMu.Lock()
			Current = saved
			schedMu.Unlock()
			return
		}
	}
	schedMu.Unlock()
}

const SIG_INT int64 = 2

func Wait(pid int64) (int64, int, error) {
	return WaitTimeout(pid, 150*time.Minute)
}

func WaitTimeout(pid int64, idleTimeout time.Duration) (int64, int, error) {
	if pid >= 0 {
		metaMu.Lock()
		meta := taskMeta[pid]
		metaMu.Unlock()
		if meta != nil && meta.Done != nil {
			Touch(pid)
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-meta.Done:
					goto waited
				case <-ticker.C:
					metaMu.Lock()
					last := meta.LastActivity
					metaMu.Unlock()
					idle := time.Since(time.Unix(last, 0))
					if idle > idleTimeout {
						log.Printf("wait: pid %d idle %v (no activity for %v), sending SIGINT", pid, idle, idleTimeout)
						sendSigint(pid)
						select {
						case <-meta.Done:
							log.Printf("wait: pid %d exited after SIGINT", pid)
						case <-time.After(10 * time.Second):
							stopUnresponsive(pid, meta, waitCancelGrace)
						}
						goto waited
					}
				}
			}
		}
	}
waited:

	// SysWaitpid requires Current.Pid == Father, which fails in goroutines.
	// force-release the zombie slot directly instead.
	exitCode := int32(0)
	schedMu.Lock()
	for i := 1; i < NR_TASKS; i++ {
		if Task[i] != nil && int64(Task[i].Pid) == pid && Task[i].State == TASK_ZOMBIE {
			exitCode = Task[i].ExitCode
			Task[i] = nil
			break
		}
	}
	schedMu.Unlock()
	return pid, int(exitCode >> 8), nil
}

// waitCancelGrace: how long a task is given to end once its context is cancelled and its
// process killed.
var waitCancelGrace = 2 * time.Minute

// stopUnresponsive ends a task that did not end on SIGINT: its context is cancelled, its
// process killed, and Wait returns only when it has ended or the grace has passed — then it
// says so, and the task is marked Abandoned. 11/10 18:31 and 21:15 "still alive 10s after
// SIGINT, giving up" returned at once with the conversation still running; the unit's next
// conversation was started beside it.
func stopUnresponsive(pid int64, meta *TaskMeta, grace time.Duration) {
	log.Printf("wait: pid %d still alive 10s after SIGINT — cancelling it", pid)
	if meta.Cancel != nil {
		meta.Cancel()
	}
	if meta.Cmd != nil && meta.Cmd.Process != nil {
		meta.Cmd.Process.Kill()
	}
	select {
	case <-meta.Done:
		log.Printf("wait: pid %d ended after cancel", pid)
	case <-time.After(grace):
		metaMu.Lock()
		meta.Abandoned = true
		metaMu.Unlock()
		log.Printf("wait: pid %d still running %v after cancel — abandoned", pid, grace)
	}
}

func sendSigint(pid int64) {
	metaMu.Lock()
	m := taskMeta[pid]
	metaMu.Unlock()
	if m != nil && m.Cmd != nil && m.Cmd.Process != nil {
		m.Cmd.Process.Signal(os.Interrupt)
	}
}

func Kill(pid int64, sig int64) error {
	ret := SysKill(int32(pid), int32(sig))
	if ret != 0 {
		return fmt.Errorf("kill: no such process %d", pid)
	}

	metaMu.Lock()
	m := taskMeta[pid]
	metaMu.Unlock()
	if m != nil {
		if m.Cmd != nil && m.Cmd.Process != nil {
			switch sig {
			case SIG_INT:
				m.Cmd.Process.Signal(os.Interrupt)
			case int64(SIGKILL):
				m.Cmd.Process.Kill()
			}
		}
		if sig == int64(SIGKILL) && m.Cancel != nil {
			m.Cancel()
		}
	}
	return nil
}

func Ps() {
	schedMu.Lock()
	defer schedMu.Unlock()

	fmt.Printf("  %-6s %-6s %-10s %-8s %s\n", "PID", "PPID", "STATE", "CONVID", "CMD")
	fmt.Printf("  %-6s %-6s %-10s %-8s %s\n", "---", "----", "-----", "------", "---")
	for i := 0; i < NR_TASKS; i++ {
		t := Task[i]
		if t == nil {
			continue
		}
		stateName := "?"
		switch t.State {
		case TASK_RUNNING:
			stateName = "R"
		case TASK_INTERRUPTIBLE:
			stateName = "S"
		case TASK_UNINTERRUPTIBLE:
			stateName = "D"
		case TASK_ZOMBIE:
			stateName = "Z"
		case TASK_STOPPED:
			stateName = "T"
		}
		pid := int64(t.Pid)
		metaMu.Lock()
		m := taskMeta[pid]
		prompt := ""
		convID := ""
		if m != nil {
			prompt = m.Prompt
			convID = m.ConvID
			if len(prompt) > 60 {
				prompt = prompt[:60] + "..."
			}
			if len(convID) > 8 {
				convID = convID[:8]
			}
		}
		metaMu.Unlock()
		fmt.Printf("  %-6d %-6d %-10s %-8s %s\n", t.Pid, t.Father, stateName, convID, prompt)
	}
}

func GetTask(pid int64) *TaskStruct {
	schedMu.Lock()
	defer schedMu.Unlock()
	for i := 0; i < NR_TASKS; i++ {
		if Task[i] != nil && int64(Task[i].Pid) == pid {
			return Task[i]
		}
	}
	return nil
}

func GetCurrent() *TaskStruct {
	schedMu.Lock()
	defer schedMu.Unlock()
	return Current
}

func SetPwd(t *TaskStruct, pwd string) {
	m := getMeta(int64(t.Pid))
	m.Pwd = pwd
}

func GetPwd(t *TaskStruct) string {
	m := getMeta(int64(t.Pid))
	return m.Pwd
}

func TaskCtx(t *TaskStruct) context.Context {
	pid := int64(t.Pid)
	metaMu.Lock()
	defer metaMu.Unlock()
	if m, ok := taskMeta[pid]; ok && m.Ctx != nil {
		return m.Ctx
	}
	return context.Background()
}

func SetConvID(pid int64, convID string) {
	m := getMeta(pid)
	m.ConvID = convID
}

// FindPidByConvID scans the process table for a matching convID.
// Returns the pid, or 0 if not found.
func FindPidByConvID(convID string) int64 {
	metaMu.Lock()
	defer metaMu.Unlock()
	for pid, m := range taskMeta {
		if m != nil && m.ConvID == convID {
			return pid
		}
	}
	return 0
}

func TouchByConv(convID string) {
	metaMu.Lock()
	defer metaMu.Unlock()
	now := time.Now().Unix()
	for _, m := range taskMeta {
		if m.ConvID == convID {
			m.LastActivity = now
			return
		}
	}
}

type ConvRecord struct {
	ConvID    string
	ParentPid int64
	Repo      string
	Role      string // "theorize_chunk_1", "dev_draft", "dev_fix", "dev_verify", "hw_probe", "ref_discover"
	Phase     int    // for multi-phase: 1,2,3
	Status    string // "running", "done", "error", "timeout"
	Created   time.Time

	// the conversation-to-conversation edge (conv_tree.go): the CONVERSATION that
	// started this one, not the kernel pid. "" for conversations the kernel
	// itself forked.
	ParentConv string
	// work | judge | plan: judge and plan conversations are leaves — they never
	// start further conversations. "" is read as work (see convKindOf).
	Kind string
}

var (
	convRegistry   []ConvRecord
	convRegistryMu sync.Mutex
	stopConvFn     func(convID string)
)

func SetStopConvFn(fn func(string)) {
	stopConvFn = fn
}

var downloadConvFn func(convID string) (string, error)

func SetDownloadConvFn(fn func(string) (string, error)) {
	downloadConvFn = fn
}

func DownloadConv(convID string) (string, error) {
	if downloadConvFn == nil {
		return "", fmt.Errorf("no download function set")
	}
	return downloadConvFn(convID)
}

// DownloadConvRaw returns the raw JSON of a conversation (for custom parsing).
// unlike DownloadConv which extracts text+tools into markdown, this returns
// the full API response so callers can parse selectively.
var downloadConvRawFn func(convID string) ([]byte, error)

func SetDownloadConvRawFn(fn func(string) ([]byte, error)) {
	downloadConvRawFn = fn
}

func DownloadConvRaw(convID string) ([]byte, error) {
	if downloadConvRawFn == nil {
		return nil, fmt.Errorf("no download-raw function set")
	}
	return downloadConvRawFn(convID)
}

var continueConvFn func(convID, prompt string) (string, string)

func SetContinueConvFn(fn func(string, string) (string, string)) {
	continueConvFn = fn
}

// ContinueConv sends a new message to an existing conversation.
// the conversation must be alive in the registry (d2aaf709).
func ContinueConv(convID, prompt string) (string, string) {
	if continueConvFn == nil {
		return "", "no continue function set"
	}
	return continueConvFn(convID, prompt)
}

// DEPRECATED for waiting/polling: ProbeConvBusy WRITES to the conversation — it
// POSTs a "continue" completion, then stops it when the server accepts. Use
// remoteBusy / ConvSettled (conv_tail.go), which only read. Kept for reference.
//
// ProbeConvBusy checks if a remote conversation is still executing.
// Sends a lightweight completion request ("continue"). Three outcomes:
//   - returns true, nil  → remote is busy (wiggle_container_in_use)
//   - returns false, nil → remote is idle (accepted the completion, or empty response)
//   - returns false, err → network/API error, inconclusive
//
// If the remote is idle and accepts the "continue", that's fine — it resumes work,
// which is the best outcome (free ContinueConv recovery).
var probeConvFn func(convID string) (busy bool, err error)

func SetProbeConvFn(fn func(string) (bool, error)) {
	probeConvFn = fn
}

func ProbeConvBusy(convID string) (bool, error) {
	if probeConvFn == nil {
		return false, fmt.Errorf("no probe function set")
	}
	return probeConvFn(convID)
}

var downloadFileFn func(convID, path string) ([]byte, error)

func SetDownloadFileFn(fn func(string, string) ([]byte, error)) {
	downloadFileFn = fn
}

// DownloadFile downloads a create_file output from the remote sandbox.
// convID: the child conversation that created the file
// path: the absolute path (e.g. /mnt/user-data/outputs/strata_layer1_layer2.md)
func DownloadFile(convID, path string) ([]byte, error) {
	if downloadFileFn == nil {
		return nil, fmt.Errorf("no download-file function set")
	}
	return downloadFileFn(convID, path)
}

// RegisterConv records a conversation, one row per conversation: registering it again (the
// fork registers it as "child" before its role is known; the caller then registers its role)
// fills in what the first registration did not know instead of adding a row. The 11/03
// registry listed every conversation twice, once with an empty repo.
func RegisterConv(parentPid int64, convID, repo, role string, phase int) {
	convRegistryMu.Lock()
	for i := range convRegistry {
		r := &convRegistry[i]
		if r.ConvID != convID {
			continue
		}
		if repo != "" {
			r.Repo = repo
		}
		if role != "" && role != "child" {
			r.Role, r.Kind = role, convKindForRole(role)
		}
		if phase != 0 {
			r.Phase = phase
		}
		if parentPid != 0 && r.ParentPid == 0 {
			r.ParentPid = parentPid
		}
		persistConvRegistryLocked()
		convRegistryMu.Unlock()
		log.Printf("conv_registry: updated %s repo=%s role=%s phase=%d", shortID(convID), r.Repo, r.Role, r.Phase)
		return
	}
	convRegistry = append(convRegistry, ConvRecord{
		ConvID:    convID,
		ParentPid: parentPid,
		Repo:      repo,
		Role:      role,
		Phase:     phase,
		Status:    "running",
		Created:   time.Now(),
		Kind:      convKindForRole(role),
	})
	persistConvRegistryLocked()
	convRegistryMu.Unlock()
	log.Printf("conv_registry: registered %s repo=%s role=%s phase=%d",
		shortID(convID), repo, role, phase)
}

// ConvDone marks every registry row for convID as no longer running.
//
// A single real conversation gets TWO rows: a generic one from TrackChildConv
// at fork time (before its role is known) and a role-specific one from
// RegisterConv once it is. They share convID, so every row must be updated —
// the original version here stopped at the first match, which meant the
// role-specific row (added second) was the one that stayed "running" forever
// in practice, even when ConvDone was called. status is purely informational:
// nothing in this codebase branches on it, so getting it wrong is confusing,
// not unsafe — but confusing is still worth fixing, see the table a `/status`
// dump prints.
func ConvDone(convID string, status string) {
	convRegistryMu.Lock()
	for i := range convRegistry {
		if convRegistry[i].ConvID == convID {
			convRegistry[i].Status = status
		}
	}
	persistConvRegistryLocked()
	convRegistryMu.Unlock()
	wakeMirrorSettle()
}

func FindConv(repo, role string, phase int) *ConvRecord {
	convRegistryMu.Lock()
	defer convRegistryMu.Unlock()
	for i := len(convRegistry) - 1; i >= 0; i-- {
		r := &convRegistry[i]
		if r.Repo == repo && r.Role == role && (phase == 0 || r.Phase == phase) {
			return r
		}
	}
	return nil
}

func FindConvsByRepo(repo string) []ConvRecord {
	convRegistryMu.Lock()
	defer convRegistryMu.Unlock()
	var out []ConvRecord
	for _, r := range convRegistry {
		if r.Repo == repo {
			out = append(out, r)
		}
	}
	return out
}

func ConvRegistryStatus() string {
	convRegistryMu.Lock()
	defer convRegistryMu.Unlock()
	if len(convRegistry) == 0 {
		return "no conversations registered"
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("  %-8s %-20s %-20s %-3s %-8s %s\n",
		"CONVID", "REPO", "ROLE", "PH", "STATUS", "AGE"))
	for _, r := range convRegistry {
		age := time.Since(r.Created).Truncate(time.Second)
		sb.WriteString(fmt.Sprintf("  %-8s %-20s %-20s %-3d %-8s %v\n",
			r.ConvID[:8], truncDiff(r.Repo, 20), r.Role, r.Phase, r.Status, age))
	}
	return sb.String()
}

// TrackChildConv — backwards compat, calls RegisterConv with generic role
func TrackChildConv(parentPid int64, convID string) {
	RegisterConv(parentPid, convID, "", "child", 0)
}

// StopOrphanConvs — now just logs, does NOT kill conversations
func StopOrphanConvs(parentPid int64) {
	running := 0
	convRegistryMu.Lock()
	for _, r := range convRegistry {
		if r.ParentPid == parentPid && r.Status == "running" {
			running++
		}
	}
	convRegistryMu.Unlock()
	if running > 0 {
		log.Printf("conv_registry: pid %d has %d conversations still alive (preserved for reuse)", parentPid, running)
	}
}

func SetResult(pid int64, result string) {
	m := getMeta(pid)
	m.Result = result
}

func GetResult(pid int64) string {
	metaMu.Lock()
	defer metaMu.Unlock()
	if m, ok := taskMeta[pid]; ok {
		return m.Result
	}
	return ""
}

func GetStderr(pid int64) string {
	metaMu.Lock()
	defer metaMu.Unlock()
	if m, ok := taskMeta[pid]; ok {
		return m.StdErr
	}
	return ""
}

var (
	convFiles   = make(map[string][]string)
	convFilesMu sync.Mutex
)

func StoreConvFiles(convID string, files []string) {
	convFilesMu.Lock()
	convFiles[convID] = files
	convFilesMu.Unlock()
}

func GetConvFiles(convID string) []string {
	convFilesMu.Lock()
	defer convFilesMu.Unlock()
	return convFiles[convID]
}

// ReapZombies: force-release all zombie task slots.
func ReapZombies() {
	schedMu.Lock()
	reaped := 0
	for i := 1; i < NR_TASKS; i++ {
		if Task[i] != nil && Task[i].State == TASK_ZOMBIE {
			Task[i] = nil
			reaped++
		}
	}
	schedMu.Unlock()
	if reaped > 0 {
		log.Printf("ReapZombies: freed %d slots", reaped)
	}
}

func SetStartupTime(t int64) {
	StartupTime = int32(t)
}

const SIG_KILL int64 = 9

func errName(code int) string {
	switch code {
	case -ECHILD:
		return "ECHILD"
	case -EINTR:
		return "EINTR"
	default:
		return fmt.Sprintf("errno %d", -code)
	}
}
