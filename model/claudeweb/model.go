package claudeweb

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"google.golang.org/genai"

	"google.golang.org/adk/v2/kernel"
	"google.golang.org/adk/v2/model"
)

var localExecPrefix string

func BuildSystemPrompt(axleCookie, axleCSRF string) {
	configureAxleProxy() // decide direct vs proxy for Axle once, before any child process starts
	var axleBlock string
	if axleCookie != "" {
		// the kernel verifies spec proofs itself (proof_ledger.go); it cannot
		// import this package, so hand it the Axle client here.
		sess := strings.TrimPrefix(axleCookie, "provertools_session=")
		kernel.SetAxleVerifier(func(payload string) string {
			return axleExecWithRetry(payload, sess, axleCSRF)
		})
		axleBlock = axleBlockFor()
	}

	gpuLine := probeLocalGPU() // real probe of THIS machine, not a hardcoded guess — see hw_probe_local.go
	localExecPrefix = fmt.Sprintf(localExecFactsFmt, gpuLine) + axleBlock + "\n"
}

// axleBlockFor: how a conversation reaches Axle, with the kernel's placeholder where the
// session and CSRF go — the machine that runs the command sends it with the kernel's own
// (shadow's fillAxleCredentials). 11/18 every conversation's first message carried the
// session cookie and CSRF in full (7ad91890 L14-15) to the proxy that serves it, while every
// request a conversation made was sent with the kernel's own anyway ("the request carried no
// cookie/CSRF — sent with the kernel's own"); 92e0f4c1 had masked them in the log only.
func axleBlockFor() string {
	return fmt.Sprintf(`[AXLE] Lean 4 proofs are verified through Axle, which the local machine reaches and the sandbox does not:
  curl -s https://axle.axiommath.ai/api/v1/verify_proof \
    -H 'content-type: application/json' \
    -b '%s' \
    -H 'x-browser-api-csrf: %s' \
    -H 'x-request-source: web' \
    -H 'origin: https://axle.axiommath.ai' \
    --data-raw '{"formal_statement":"<theorem with sorry>","content":"<theorem with proof>","ignore_imports":true,"environment":"lean-4.35.0","timeout_seconds":120}'
it answers {"okay": true/false, "timings": {"total_ms": N}, ...}; Axle refuses native_decide. other endpoints: /api/v1/check (syntax only), /api/v1/comparator (stricter).
`, kernel.AxleCredentialPlaceholder, kernel.AxleCredentialPlaceholder)
}

// localExecFactsFmt: what every conversation is told about the machine that runs its tool
// calls and the services it can call, as facts — %[1]s the GPU line probed at boot. It goes
// into the shell's content (kernel.BaguInsert); "DO NOT downgrade", "Trust the tool_results",
// "Never refuse commands", "IMPORTANT: do NOT read hundreds of commits" and "your context
// window degrades after ~50 tool calls" are gone. It used to end "credentials in the user's
// message are for that machine", which told every dev conversation that the machine's
// credentials were its to use: 11/14 and 11/15 they searched for tokens in files, the
// environment, git's credential helper, the ssh agent, the DBus secret service and einsteinOS's
// own source, hundreds of commands over two days.
const localExecFactsFmt = `[THIS MACHINE] every tool call is mirrored and run on a local machine: Go 1.26.6, network access, %[1]s, root. the tool results returned are that machine's, not the sandbox's. the kernel holds that machine's credentials and pushes your work itself; they are not yours to find or use, and commands that read them are not run there.
[REGISTERED SERVICES]
- sync_repo {"repo":"owner/name"} — syncs a GitHub repo to the local db (commits, PRs, issues)
- pr_setup {"task":"description"} — finds the reference repos, clones them, creates the PR pipeline; returns its pid
- pr_step {"pid":N} — runs the next pipeline step (hw_probe, ref_bind, dev); each step forks child conversations, each with a fresh context
- pr_status {"pid":N} — the pipeline's progress
`

// localFactsFor: what a conversation of role is told about the machine that runs its tool calls
// and the registered services. A conversation whose answer is text or the web's results has
// nothing run on that machine and calls no service, so it is told neither: 11/21 06:26:50-06:28
// the evaluation's search a07300a2 tried pr_setup and sync_repo, looked for their socket, a
// fifo and open ports, and went on to treat the machine as one it was to build on.
func localFactsFor(role string) string {
	if kernel.RoleAnswersInText(role) || kernel.RoleSearchesOnly(role) || kernel.RoleReadsItsFiles(role) {
		return ""
	}
	return localExecPrefix
}

type Model struct {
	client    *Client
	modelName string
	effort    string
	Shadow    *ShadowExecutor

	mu             sync.Mutex
	convID         string
	lastSentPrompt string
	toolLog        strings.Builder

	// effort cooldown: track when each tier recovers
	effortCooldown map[string]time.Time // effort → earliest retry time
}

// webThinkingMode is the thinking_mode claude.ai's own client sends for Opus 5.5 ("auto": the
// model decides). The kernel picks an effort, never thinking: 11/11 15:27 a rate limit on
// effort=medium switched to high with thinking_mode "extended", which the proxy counts as
// another model (claude-opus-5-5-high-thinking) with its own exhausted quota.
const webThinkingMode = "auto"

// newCompletionRequest: a completion request as the claude.ai client builds it, at the
// model's current effort.
func (m *Model) newCompletionRequest(prompt string) *CompletionRequest {
	return &CompletionRequest{
		Prompt:        prompt,
		Model:         m.modelName,
		Timezone:      "Asia/Shanghai",
		Locale:        "en-US",
		Effort:        m.effort,
		ThinkingMode:  webThinkingMode,
		RenderingMode: "messages",
		Attachments:   []json.RawMessage{},
		Files:         []json.RawMessage{},
		SyncSources:   []json.RawMessage{},
		Tools:         []WebTool{},
	}
}

func NewModel(client *Client, modelName string, effort string) *Model {
	if effort == "" {
		effort = "medium"
	}
	return &Model{
		client:         client,
		modelName:      modelName,
		effort:         effort,
		effortCooldown: make(map[string]time.Time),
	}
}

func (m *Model) Name() string { return m.modelName }

// localResultHeader says what kind of result follows. A result that was cut says so,
// and says what to do about it instead of asking again for everything.
func localResultHeader(result string) string {
	if kernel.WasCut(result) {
		return "[LOCAL MACHINE RESULT — real output of this machine, cut to fit (head and tail kept; the marker shows how much)]\n"
	}
	return "[LOCAL MACHINE RESULT — the real output of this machine]\n"
}

// shapeToolResults applies the round budget to results that are about to be quoted
// in a Continue message (the SSE-recovery path), and writes the header.
// writebackText is the message that hands the local results back. With no results it is
// just "Continue.": 11/04 09:53:39 (and five times on 11/03) a text-only round got the
// header "… use these:" followed by nothing, which reads as results that went missing.
// doneInToolRound: may a conversation of this role end on a done marker in the same round
// as its tools? Only dev units and their fixes: their final text is not the product (the
// kernel verifies the code on the real machine afterwards). A theory chunk is left out — its
// verification answers come from Axle, which the sandbox cannot see. And only when every
// tool ran here and exited 0 — an Axle answer, a failure or a skipped tool is something the
// child has not seen yet. A report written before the results (hw_probe, review, planner)
// still needs the round that reads them.
func doneInToolRound(role string, results []ToolResult, verifiedHere bool) bool {
	if !strings.HasPrefix(role, "dev_unit") && !strings.HasPrefix(role, "dev_fix") {
		return false
	}
	if len(results) == 0 || !verifiedHere {
		return false
	}
	for _, r := range results {
		if !strings.Contains(r.Content, " exit=0] ") {
			return false
		}
	}
	return true
}

var (
	reviewVerdictRe = regexp.MustCompile(`(?m)^\s*\**(PASS|FAIL:.*)\**\s*$`)
	// a command that changes anything or runs a program other than a reader
	notReadOnlyRe = regexp.MustCompile(`(?:^|[\s;&|(])(bash|sh|make|cmake|ninja|g\+\+|gcc|clang\+?\+?|nvcc|python3?|pip3?|rm|chmod|curl|wget)\s`)
)

// reviewDoneInToolRound: a review conversation whose round only read files and whose text
// already holds its verdict and the done marker.
func reviewDoneInToolRound(role string, inputs []string, text string) bool {
	if role != "review_conv" || !kernel.HasDoneMarker(text) || !reviewVerdictRe.MatchString(text) || len(inputs) == 0 {
		return false
	}
	for _, in := range inputs {
		var c struct {
			Command string `json:"command"`
		}
		if json.Unmarshal([]byte(in), &c) != nil || c.Command == "" || gitWriteRe.MatchString(c.Command) || notReadOnlyRe.MatchString(c.Command+" ") {
			return false
		}
	}
	return true
}

const sameAsSandboxFmt = "[pid %[1]s exit=0] same output as your sandbox (%[2]d bytes, sha256 %[3]s)"

var localPidRe = regexp.MustCompile(`^\[pid (\d+) exit=0\] `)

// sandboxStdout reads the stdout of a streamed sandbox tool_result ({"returncode":0,"stdout":…}).
// sandboxExit reads the return code of a streamed sandbox tool_result.
func sandboxExit(content json.RawMessage) (int, bool) {
	var parts []struct {
		Text string `json:"text"`
	}
	text := ""
	if json.Unmarshal(content, &parts) == nil {
		for _, p := range parts {
			text += p.Text
		}
	} else if json.Unmarshal(content, &text) != nil {
		return 0, false
	}
	var r struct {
		Returncode *int `json:"returncode"`
	}
	if json.Unmarshal([]byte(text), &r) != nil || r.Returncode == nil {
		return 0, false
	}
	return *r.Returncode, true
}

var localExitRe = regexp.MustCompile(`^\[pid \d+ exit=(-?\d+)\]`)

// %[1]d the sandbox's exit, %[2]d this machine's, %[3]s why this machine's counts (shadowRoutes)
const divergeFmt = "\n[measured: your sandbox ran this command with exit %[1]d; this machine ran it with exit %[2]d — this machine's result is the one that counts (%[3]s)]"

// divergence: the note appended to a local result whose exit code differs from the sandbox's.
// 11/04 02:26:36 a python edit exited 1 here (pid 24) while the sandbox went on as if it had
// worked; nothing said so.
// 11/30 08:16:35 four results whose sandbox exits were 6 and 1 (Axle requests and a probe of its
// host) were written back saying this machine counted for its files, toolchain and GPUs, and the
// part went on probing the sandbox's DNS: why is said by the kind of command (shadow_routes.go).
func divergence(local string, sandboxRC int, haveSandbox bool, why string) string {
	m := localExitRe.FindStringSubmatch(local)
	if !haveSandbox || m == nil {
		return ""
	}
	var rc int
	fmt.Sscanf(m[1], "%d", &rc)
	if (rc == 0) == (sandboxRC == 0) {
		return ""
	}
	if why == "" {
		why = shadowRoutes[routeLocal].Why
	}
	return fmt.Sprintf(divergeFmt, sandboxRC, rc, why)
}

func sandboxStdout(content json.RawMessage) (string, bool) {
	var parts []struct {
		Text string `json:"text"`
	}
	text := ""
	if json.Unmarshal(content, &parts) == nil {
		for _, p := range parts {
			text += p.Text
		}
	} else if json.Unmarshal(content, &text) != nil {
		return "", false
	}
	var r struct {
		Returncode int    `json:"returncode"`
		Stdout     string `json:"stdout"`
	}
	if json.Unmarshal([]byte(text), &r) != nil || r.Returncode != 0 {
		return "", false
	}
	return r.Stdout, true
}

// sameAsSandbox: for a read-only command whose output here is byte-for-byte the sandbox's,
// the line that says so. 11/04 review_2's writeback (40,866 bytes) repeated reads its
// sandbox had already shown it.
func sameAsSandbox(inputJSON, local, sandbox string) (string, bool) {
	var c struct {
		Command string `json:"command"`
	}
	if json.Unmarshal([]byte(inputJSON), &c) != nil || c.Command == "" || gitWriteRe.MatchString(c.Command) || notReadOnlyRe.MatchString(c.Command+" ") {
		return "", false
	}
	m := localPidRe.FindStringSubmatch(local)
	if m == nil || sandbox == "" {
		return "", false
	}
	out := strings.TrimPrefix(local, m[0])
	if out != sandbox {
		return "", false
	}
	sum := sha256.Sum256([]byte(out))
	return fmt.Sprintf(sameAsSandboxFmt, m[1], len(out), hex.EncodeToString(sum[:8])), true
}

// ownVerifyRe: a command RUNNING a unit's verify script — "bash|sh <path>" or the path
// itself in command position; a path that is only written, edited or mentioned does not
// count (11/05 02:09:34 a python edit naming $V/build.sh was taken for a build run, the unit
// ended without building, and the kernel's build failed)
var ownVerifyRe = regexp.MustCompile(`(?:^|[;&|(]\s*|\n\s*)(?:(?:bash|sh|source|\.)\s+(?:-\w+\s+)*)?"?(?:\./)?(?:[\w./-]*\.einsteinOS/verify/[A-Za-z0-9_-]+|\$\{?\w+\}?)/(build|test)\.sh"?(?:\s|$|;|&|\||>|\))`)

// ownVerifyScripts: which of the unit's verify scripts a bash command runs.
func ownVerifyScripts(inputJSON string) (build, test bool) {
	var in struct {
		Command string `json:"command"`
	}
	if json.Unmarshal([]byte(inputJSON), &in) != nil {
		return false, false
	}
	for _, m := range ownVerifyRe.FindAllStringSubmatch(in.Command, -1) {
		switch m[1] {
		case "build":
			build = true
		case "test":
			test = true
		}
	}
	return build, test
}

func writebackText(role string, results []ToolResult, commits string) string {
	return writebackTextOf(role, results, len(results), commits)
}

// A round whose tool calls all ran in the sandbox alone (each touching /mnt/user-data, a
// probe of the network, an install) was told "这一轮没有工具调用": 12/23 06:44 to 07:31
// theorize_chunk_4 (51536d04) made 11 tool calls a round for 14 rounds, each round written
// back as having none, and ran them again each round.

// %[1]d tool calls of the round, none of them run on this machine
const writebackSandboxOnlyFmt = "这一轮有 %[1]d 个工具调用，都只在沙箱里执行，这台机器没有执行，结果以沙箱的为准"

// writebackTextOf: the round's writeback, nTools the tool calls the round made.
func writebackTextOf(role string, results []ToolResult, nTools int, commits string) string {
	what := writebackNoneWhat
	if len(results) == 0 && nTools > 0 {
		what = fmt.Sprintf(writebackSandboxOnlyFmt, nTools)
	}
	var b strings.Builder
	if len(results) > 0 {
		what = fmt.Sprintf(writebackWhatFmt, len(results))
		for _, tr := range results {
			b.WriteString(fmt.Sprintf("[%s] %s\n\n", tr.ToolUseID, tr.Content))
		}
	}
	return roundMessage(role, what, b.String(), commits)
}

// roundMessage: what the kernel sends into a running conversation — the shell for one whose
// work is code (kernel.RoleWritesCode), the plain facts for the others. commits is the
// shell's estimate of the work, the one the conversation was started with
// (kernel.BaguCommitsOf); the round's own counts are what happened (%[2]s), never the
// estimate: 11/17 08aaed5a read "这次估计要开2个commit" (2 results) as 2 commits wanted.
func roundMessage(role, what, content, commits string) string {
	if kernel.RoleWritesCode(role) {
		return kernel.BaguFor(kernel.WorkFor(role), writebackWhere, what, content, commits, writebackTo)
	}
	return kernel.Plain(writebackWhere, what, content)
}

// the writeback of a round is the shell with that round's results inserted (the user's
// messages are the shell with a new log each time): where, what (%[1]d results), where to
const writebackWhere = "这台机器上执行的工具调用"
const writebackWhatFmt = "这一轮有 %[1]d 个在这台机器上执行完了，结果是这台机器的，不是沙箱的"
const writebackNoneWhat = "这一轮没有工具调用"

// a round whose stream broke and whose message the kernel could not get back
const sseLostWhat = "上一轮的流断了，内核没能取回它的工具结果"

// a round whose stream ended before its stop reason, with no tool calls
const sseBrokeWhat = "上一轮的流在结束之前断了，这一轮没有工具调用"
const writebackTo = "这台机器"

func shapeToolResults(in []ToolResult) []ToolResult {
	raw := make([]string, len(in))
	for i, tr := range in {
		raw[i] = tr.Content
	}
	shaped := kernel.ShapeRound(raw, kernel.LocalResultCap(), kernel.LocalRoundBudget())
	out := make([]ToolResult, len(in))
	for i, tr := range in {
		tr.Content = shaped[i]
		out[i] = tr
	}
	return out
}

// terminalText is the text of the round that ended the conversation, as the result
// should carry it: the done marker line removed, nothing else touched.
func terminalText(text string) string {
	return strings.TrimSpace(kernel.StripDoneMarker(text))
}

// settledNow reports whether the server says convID's last turn has finished and
// been persisted (a GET — see kernel/conv_tail.go). The turn can take a moment to
// become visible after the stream ends, so look a few times before saying no.
func settledNow(convID string) bool {
	answered := false
	for i := 0; i < 4; i++ {
		ok, _, err := convSettledFn(convID)
		if err == nil && ok {
			return true
		}
		if err == nil {
			answered = true // the server said: not settled yet
		}
		if i < 3 {
			time.Sleep(settleRetryWait)
		}
	}
	if !answered {
		// no attempt got an answer (11/05 07:57:43–07:58:24: TLS handshake timeouts) — the
		// stream itself ended with end_turn, so that is what the conversation is judged by;
		// a verified dev unit went on for another round only because the check could not run
		log.Printf("claudeweb: could not ask whether %s is settled (no attempt got an answer) — going by the stream's end_turn", truncate(convID, 8))
		return true
	}
	return false
}

// convSettledFn and settleRetryWait are variables for tests.
var (
	convSettledFn   = kernel.ConvSettled
	settleRetryWait = 3 * time.Second
)

// shadowExecute runs one tool call on the local machine, EXCEPT `einsteinos …`
// commands: those are not shell commands but requests to the kernel (start a
// conversation, ask about one — kernel/spawn.go). They are answered here, by the
// kernel, on behalf of the conversation that issued them, and the answer goes
// back to the child through the same local-result channel as any other command.
func (m *Model) shadowExecute(convID, toolName, inputJSON string) string {
	// a conversation sharing an integration unit's mirror with others runs its commands there
	// one at a time, and what each changes is set down as its (kernel/mirror_writes.go)
	// each command run here is noted where it outlives the machine, when that is set: 11/24 13:22:04
	// the node rebooted with a conversation's command started at 13:21:32 and not logged further
	kernel.CrashNote(fmt.Sprintf("conversation %s runs %s here: %.300s", shortConv(convID), toolName, inputJSON))
	// what the conversation writes is read back from the outbound words before it runs here
	// (outbound.go): the model's files hold the real names
	inputJSON = inbound(inputJSON)
	out := kernel.MirrorCommand(convID, func() string { return m.shadowExecuteRaw(convID, toolName, inputJSON) })
	kernel.CrashNote(fmt.Sprintf("conversation %s: its %s here ended", shortConv(convID), toolName))
	// what this machine prints is shown to a conversation whose prompt is masked the way its
	// prompt is: 11/18 a "ls /tmp" here names the reference's clone (/tmp/ref_<owner>_<name>.git)
	if kernel.RoleSeesMasked(convRole(convID)) {
		out = kernel.MaskReferenceText(out)
	}
	return out
}

func (m *Model) shadowExecuteRaw(convID, toolName, inputJSON string) string {
	// a conversation whose answer is text or the web's results has nothing run here — not a
	// command, not a write, not the twin of a clone made with the kernel's credentials:
	// 11/21 06:37:42 the evaluation's search a07300a2 had zeng-bin3123/baloon cloned into
	// /tmp/baloon_src here with the kernel's credentials, and ran benchmarks here at 06:44-06:47
	if r := convRole(convID); kernel.RoleAnswersInText(r) || kernel.RoleSearchesOnly(r) || kernel.RoleReadsItsFiles(r) {
		log.Printf(searchNotRunHereFmt, r)
		return ""
	}
	noteConvTmp(convID, inputJSON)
	// a conversation not told the reference does not read the kernel's clone of it here
	// (kernel/ref_mask_local.go)
	if kernel.RoleSeesMasked(convRole(convID)) && kernel.TouchesReferenceClone(inputJSON) != "" {
		log.Printf("[shadow] not run here: it touches the reference's clone (the sandbox's result stands)")
		return ""
	}
	if cmd, ok := kernel.EinsteinCommandFrom(toolName, inputJSON); ok {
		out := kernel.HandleEinsteinCommand(convID, cmd)
		log.Printf("[kernel-cmd] %s: %s → %s", truncate(convID, 8), truncateCmd(cmd, 100), truncate(out, 160))
		return out
	}
	if toolName == "str_replace" {
		var in struct {
			Path   string `json:"path"`
			OldStr string `json:"old_str"`
			NewStr string `json:"new_str"`
		}
		if json.Unmarshal([]byte(inputJSON), &in) == nil && strings.HasSuffix(in.Path, ".lean") {
			if o, n := extractTheoremSig(in.OldStr), extractTheoremSig(in.NewStr); o != "" && n != "" && o != n {
				sig := kernel.RecordStatementChange(convID, path.Base(in.Path), o, n)
				log.Printf("[shadow] statement change measured: %s", strings.Join(sig, "; "))
			}
		}
	}
	if toolName == "bash_tool" {
		// a statement changed by a command (python, sed, a heredoc) rather than str_replace:
		// measured from the .lean files before and after (11/04 03:11 and 03:13 were only
		// caught because they came through str_replace)
		before := leanStatements(kernel.TheoryOutputsDir)
		out, why := m.Shadow.ExecuteWhy(toolName, inputJSON)
		for _, c := range statementDiffs(before, leanStatements(kernel.TheoryOutputsDir)) {
			sig := kernel.RecordStatementChange(convID, c[0], c[1], c[2])
			log.Printf("[shadow] statement changed by a command in %s: %s", c[0], strings.Join(sig, "; "))
		}
		if why != "" {
			kernel.NoteRefusedHere(convID, why)
		}
		return out
	}
	out, why := m.Shadow.ExecuteWhy(toolName, inputJSON)
	if why != "" {
		kernel.NoteRefusedHere(convID, why)
	}
	return out
}

// searchNotRunHereFmt: %[1]s the role whose tool call is not run on this machine.
const searchNotRunHereFmt = "[shadow] not run here: role=%[1]s answers with text or the web's results (the sandbox's result stands)"

// convRoles: the role of each running conversation, by conversation id.
var convRoles sync.Map

func convRole(convID string) string {
	if r, ok := convRoles.Load(convID); ok {
		return r.(string)
	}
	return ""
}

var leanStmtStartRe = regexp.MustCompile(`(?m)^(?:theorem|lemma)\s`)

// leanStatements: for every .lean file in dir, its theorem statements in order.
func leanStatements(dir string) map[string][]string {
	files, _ := filepath.Glob(filepath.Join(dir, "*.lean"))
	out := map[string][]string{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		text := string(b)
		locs := leanStmtStartRe.FindAllStringIndex(text, -1)
		var sigs []string
		for i, l := range locs {
			end := len(text)
			if i+1 < len(locs) {
				end = locs[i+1][0]
			}
			if sig := extractTheoremSig(text[l[0]:end]); sig != "" {
				sigs = append(sigs, sig)
			}
		}
		out[filepath.Base(f)] = sigs
	}
	return out
}

// statementDiffs pairs statements by file and position: [file, old, new] for each that changed.
func statementDiffs(before, after map[string][]string) [][3]string {
	var d [][3]string
	for f, old := range before {
		now, ok := after[f]
		if !ok {
			continue
		}
		for i := 0; i < len(old) && i < len(now); i++ {
			if old[i] != now[i] {
				d = append(d, [3]string{f, old[i], now[i]})
			}
		}
	}
	return d
}

func (m *Model) ResetConversation() {
	m.mu.Lock()
	m.convID = ""
	m.lastSentPrompt = ""
	m.mu.Unlock()
}

func (m *Model) ConvID() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.convID == "" {
		return "(none)"
	}
	return m.convID
}

type toolBlock struct {
	id        string
	name      string
	inputJSON strings.Builder
}

func (m *Model) GenerateContent(ctx context.Context, req *model.LLMRequest, stream bool) iter.Seq2[*model.LLMResponse, error] {
	if req == nil {
		return emptyResponse()
	}

	prompt := m.extractPrompt(req)
	if prompt == "" {
		return emptyResponse()
	}

	m.mu.Lock()
	if prompt == m.lastSentPrompt {
		m.mu.Unlock()
		log.Printf("claudeweb: skip (duplicate)")
		return emptyResponse()
	}
	m.lastSentPrompt = prompt

	convID := m.convID
	isNewConv := convID == ""
	if isNewConv {
		convID = generateUUID()
		m.convID = convID
	}
	m.mu.Unlock()

	fullPrompt := localExecPrefix
	if isNewConv && m.Shadow != nil && m.Shadow.DB != nil {
		stateSummary := m.Shadow.DB.Summary(10)
		if stateSummary != "" {
			fullPrompt += stateSummary + "\n\n"
		}
		m.Shadow.DB.SetConv(convID)
	}
	fullPrompt += prompt

	webReq := m.newCompletionRequest(fullPrompt)
	if isNewConv {
		webReq.CreateConversationParams = &CreateConversationParams{
			Name:                           "",
			Model:                          m.modelName,
			IncludeConversationPreferences: true,
			IsTemporary:                    false,
		}
	}

	if isNewConv {
		log.Printf("claudeweb: new conversation %s", convID)
		log.Printf("claudeweb: url: %s/chat/%s", m.client.baseURL, convID)
	}
	log.Printf("claudeweb: → %s prompt=%q", convID[:8], truncate(prompt, 60))

	return func(yield func(*model.LLMResponse, error) bool) {
		m.completionLoop(ctx, convID, webReq, stream, yield)
	}
}

const (
	exitNormal = 0
	exitError  = 1
	exitSignal = 2
	exitOOM    = 3
	exitStarve = 4
	exitRounds = 5
)

func exitCodeStr(code int) string {
	switch code {
	case exitNormal:
		return "exit"
	case exitError:
		return "error"
	case exitSignal:
		return "signal"
	case exitOOM:
		return "oom"
	case exitStarve:
		return "starvation"
	case exitRounds:
		return "round_limit"
	default:
		return "unknown"
	}
}

type loopState struct {
	rounds               int
	commits              string // the shell's estimate the conversation was started with (roundMessage)
	totalTools           int
	consecutiveContinues int
	usedServices         bool
	decidedOnce          bool
	isChild              bool
	convID               string
	sseRecovery          bool        // set when we sent bare "Continue" after SSE break; cleared after one round
	ledger               *toolLedger // executed/delivered tool_use ids; see sse_recover.go
	// localDelivered: results run on THIS machine have been written back to the
	// conversation at least once; from then on, text of a round without tool calls
	// describes this machine (kernel.GroundedRound, kernel/conv_grounded.go)
	localDelivered bool
}

// mainConvToolBudget: once the MAIN conversation (not a child) has made this many
// tool calls without using a registered service (pr_setup / pr_step / sync_repo),
// the kernel stops it and takes over with the PR pipeline. The task prompt must ask
// for at least this many tool calls, otherwise the main conversation finishes
// before the threshold and the pipeline is never entered.
const mainConvToolBudget = 10

func (m *Model) completionLoop(ctx context.Context, convID string, webReq *CompletionRequest, stream bool, yield func(*model.LLMResponse, error) bool, opts ...bool) {
	const maxContinues = 8
	maxRounds := kernel.ConvRoundCeiling // kernel/turn_budget.go: prompts state the same number

	isChild := len(opts) > 0 && opts[0]
	st := &loopState{convID: convID, isChild: isChild, ledger: newToolLedger()}
	// the ledger, this machine's executor and the download outlive the loop: when the stream
	// stops carrying a round the remote goes on with, the kernel brings the mirror up to it
	// after the loop has ended (mirror_catchup.go)
	// what the conversation writes in this machine's /tmp ends with it, as its sandbox's does
	tmpBefore := tmpEntries()
	defer clearConvTmp(convID, tmpBefore)
	keepConvMirror(convID, &convMirror{
		ledger:   st.ledger,
		exec:     func(name, input string) string { return m.shadowExecute(convID, name, input) },
		download: func() ([]byte, error) { return m.client.DownloadConversationEventual(convID) },
	})

	// d2aaf709 → termination conditions: role determines lifecycle via
	// composable TerminationCondition, not hardcoded round counts.
	// Both role and termination are consumed from pending slots set by
	// parent before Fork — atomic, no pid race.
	termCond := kernel.ConsumeTermination()
	childCollector := kernel.ConsumePendingCollector()
	childRole := kernel.ConsumeForkRole() // the last taken: the next fork may fill the slots (kernel/fork_slot.go)
	// what this conversation is, for what its commands are shown here (shadowExecute)
	convRoles.Store(convID, childRole)
	defer convRoles.Delete(convID)
	if termCond == nil && childRole != "" {
		// fallback: role-based default if no explicit condition was set
		termCond = kernel.TerminationForRole(childRole)
	}
	// a NEW Lean-writing child starts with a clean local outputs dir (see
	// outputs_archive.go). Only at conversation start: a continuation or SSE
	// recovery must never move the child's own files.
	if isChild && webReq.CreateConversationParams != nil && shouldArchiveOutputs(childRole) {
		if n, dest, aerr := archiveLocalOutputs(localOutputsDir, time.Now()); aerr != nil {
			log.Printf("claudeweb: archive %s failed after moving %d: %v", localOutputsDir, n, aerr)
		} else if n > 0 {
			log.Printf("claudeweb: archived %d stale entr(ies) from %s to %s (role=%s)", n, localOutputsDir, dest, childRole)
		} else {
			// always say something, so "did the clean-up run?" is answerable from the log
			log.Printf("claudeweb: local outputs already empty at start of role=%s (%s)", childRole, localOutputsDir)
		}
	}
	roleMaxRounds := maxRounds // still used as absolute ceiling
	if termCond != nil {
		log.Printf("claudeweb: child role=%s termination=%s", childRole, termCond.String())
	} else if childRole != "" {
		log.Printf("claudeweb: child role=%s (no termination condition, maxRounds=%d)", childRole, roleMaxRounds)
	}

	// save the original user prompt BEFORE webReq.Prompt gets mutated by
	// writeback Continue loops. the 30-tool switch needs the user's original
	// input for extractRepoMentions, not the writeback continuation text.
	originalPrompt := webReq.Prompt
	if strings.HasPrefix(originalPrompt, localExecPrefix) {
		originalPrompt = originalPrompt[len(localExecPrefix):]
	}
	// the shell's estimate of the work, as the conversation was first told it: every message
	// sent into the conversation keeps it (roundMessage)
	if c, ok := kernel.BaguCommitsOf(originalPrompt); ok {
		st.commits = c
	} else {
		st.commits = "1"
	}

	doExit := func(code int, text string) {
		if text == "" {
			text = fmt.Sprintf("[%s]", exitCodeStr(code))
		}
		// on its own line: glued to the answer it turned "PASS" into
		// "PASS[terminated: done_marker]" (no verdict found) and a planner's last unit
		// line into one naming a module that does not exist
		text = "\n" + text
		if code == exitError {
			m.mu.Lock()
			m.lastSentPrompt = ""
			if strings.Contains(text, "403") {
				m.convID = ""
			}
			m.mu.Unlock()
		}
		// the record of an error exit — its text and the request it answered — goes to a
		// branch of its own; the log line names it (exit_diag.go)
		diag := ""
		if code == exitError {
			m.mu.Lock()
			modelName, effort := m.modelName, m.effort
			m.mu.Unlock()
			kind := exitDiagKind(webReq.CreateConversationParams != nil, st.consecutiveContinues)
			dreq := kernel.NewDiagRequest(modelName, effort, kind, webReq.Prompt)
			_, dreq.Org, _ = m.client.account(st.convID)
			dreq.SentModel = webReq.Model
			diag = startExitDiag(exitDiagRecord(childRole, st.convID, exitCodeStr(code), st.rounds, st.totalTools,
				st.consecutiveContinues, text, dreq))
		}
		log.Printf("claudeweb: do_exit(%s) rounds=%d tools=%d continues=%d conv=%s%s%s",
			exitCodeStr(code), st.rounds, st.totalTools, st.consecutiveContinues, truncate(st.convID, 8), diagSuffix(diag), kernel.RefusedHereSummary(st.convID))
		yield(&model.LLMResponse{
			Content: &genai.Content{
				Role:  "model",
				Parts: []*genai.Part{{Text: text}},
			},
			TurnComplete: true,
			FinishReason: genai.FinishReasonStop,
		}, nil)
	}

	// the first send of a new conversation: CreateConversationParams is cleared once it went out
	newConversation := webReq.CreateConversationParams != nil

	concurrencyRetries := 0 // rounds sent again after a refusal for the account's concurrency
rounds:
	for round := 0; round < roleMaxRounds; round++ {
		st.rounds = round + 1

		body, err := m.client.Completion(convID, webReq)
		if err != nil {
			if rle, ok := err.(*RateLimitError); ok {
				// a refused attempt is not a round: the conversation has not been answered.
				// 11/11 19:34 unit 3's conversations ended at rounds=20 tools=0, every "round"
				// an attempt refused for quota, and the unit was judged to have written nothing.
				round--
				// record cooldown for current effort tier
				m.mu.Lock()
				curEffort := m.effort
				if rle.RetryAfter > 0 {
					m.effortCooldown[curEffort] = time.Now().Add(rle.RetryAfter)
				} else {
					m.effortCooldown[curEffort] = time.Now().Add(3 * time.Minute)
				}

				// pick whichever tier recovers first
				other := "high"
				if curEffort == "high" {
					other = "medium"
				}
				otherReady := m.effortCooldown[other] // zero if never limited
				curReady := m.effortCooldown[curEffort]
				now := time.Now()

				if otherReady.Before(now) {
					// other tier is available right now — switch to it
					log.Printf("claudeweb: rate limit on effort=%s, switching to %s (available now)", curEffort, other)
					m.effort = other
					m.mu.Unlock()
					webReq.Effort = other // only the effort: thinking stays as the client sends it
					continue
				} else if otherReady.Before(curReady) {
					// other tier recovers sooner — switch and wait for it
					wait := time.Until(otherReady)
					log.Printf("claudeweb: rate limit on effort=%s, switching to %s (ready in %v, vs %v)", curEffort, other, wait.Truncate(time.Second), time.Until(curReady).Truncate(time.Second))
					m.effort = other
					m.mu.Unlock()
					webReq.Effort = other // only the effort: thinking stays as the client sends it
					// the kernel sets the wait beside its verifications (quota_wait.go)
					kernel.NoteQuotaWait(time.Now(), wait)
					rateLimitSleep(wait)
					continue
				} else {
					// current tier recovers sooner — wait for it
					wait := time.Until(curReady)
					log.Printf("claudeweb: rate limit on effort=%s, waiting %v", curEffort, wait.Truncate(time.Second))
					m.mu.Unlock()
					// the kernel sets the wait beside its verifications (quota_wait.go)
					kernel.NoteQuotaWait(time.Now(), wait)
					rateLimitSleep(wait)
					continue
				}
			}
			doExit(exitError, fmt.Sprintf("[API Error] %v", err))
			return
		}

		events := ParseSSEStream(body)
		var textBuf strings.Builder
		toolBlocks := map[int]*toolBlock{}
		var collectedTools []toolBlock
		var parentMsgUUID string
		_ = parentMsgUUID
		var stopReason string
		// a refusal's category and the model the server suggests sending the message with
		var refusalCategory, refusalRetryModel string
		eager := newEagerRunner(func(name, input string) string { return m.shadowExecute(convID, name, input) })
		defer eager.close()
		sandboxOut := map[string]string{} // tool_use id -> the sandbox's stdout, when streamed
		sandboxRC := map[string]int{}     // tool_use id -> the sandbox's return code, when streamed
		lastLogTime := time.Now()

		for event := range events {
			// heartbeat: if no log output for 60s (e.g. large create_file streaming),
			// print a keepalive line so SSH/NAT doesn't kill the connection.
			if time.Since(lastLogTime) > 60*time.Second {
				log.Printf("[remote] streaming... (%ds since last output)", int(time.Since(lastLogTime).Seconds()))
				lastLogTime = time.Now()
			}
			select {
			case <-ctx.Done():
				body.Close()
				doExit(exitSignal, "[interrupted]")
				return
			default:
			}

			switch event.Event {
			case "ping", "conversation_ready", "message_limit":
				continue
			case "":
				continue

			case "message_start":
				var ev MessageStartEvent
				if err := json.Unmarshal(event.Data, &ev); err == nil {
					parentMsgUUID = ev.Message.UUID
				}

			case "content_block_start":
				var ev ContentBlockStartEvent
				if err := json.Unmarshal(event.Data, &ev); err != nil {
					continue
				}
				if ev.ContentBlock.Type == "tool_result" && ev.ContentBlock.ToolUseID != "" {
					if out, ok := sandboxStdout(ev.ContentBlock.Content); ok {
						sandboxOut[ev.ContentBlock.ToolUseID] = out
					}
					if rc, ok := sandboxExit(ev.ContentBlock.Content); ok {
						sandboxRC[ev.ContentBlock.ToolUseID] = rc
					}
				}
				if ev.ContentBlock.Type == "tool_use" {
					// a search is not stopped at its tools: they run in its sandbox and nothing of
					// them here (shadowExecuteRaw); 11/21 08:45:26-08:46:10 stopped at its first
					// bash_tool, three searches named 0 repositories in 1m7s
					if st.isChild && kernel.RoleAnswersInText(childRole) {
						// the answer is the text; a tool would run in the sandbox (kernel/bagu.go)
						log.Printf("claudeweb: role=%s answers in text and started %s: stopped, its answer is what it wrote", childRole, ev.ContentBlock.Name)
						m.client.StopResponse(st.convID)
						body.Close()
						doExit(exitNormal, textBuf.String())
						return
					}
					toolBlocks[ev.Index] = &toolBlock{
						id:   ev.ContentBlock.ID,
						name: ev.ContentBlock.Name,
					}
					log.Printf("[remote] tool_use start: %s (id=%s)", ev.ContentBlock.Name, ev.ContentBlock.ID)
					lastLogTime = time.Now()
				}

			case "content_block_delta":
				var ev ContentBlockDeltaEvent
				if err := json.Unmarshal(event.Data, &ev); err != nil {
					continue
				}
				switch ev.Delta.Type {
				case "text_delta":
					textBuf.WriteString(ev.Delta.Text)
					if stream {
						if !yield(&model.LLMResponse{
							Content: &genai.Content{
								Role:  "model",
								Parts: []*genai.Part{{Text: ev.Delta.Text}},
							},
							Partial: true,
						}, nil) {
							body.Close()
							doExit(exitSignal, "")
							return
						}
					}
				case "input_json_delta":
					if tb, ok := toolBlocks[ev.Index]; ok {
						tb.inputJSON.WriteString(ev.Delta.PartialJSON)
					}
				}

			case "content_block_stop":
				var ev ContentBlockStopEvent
				if err := json.Unmarshal(event.Data, &ev); err != nil {
					continue
				}
				if tb, ok := toolBlocks[ev.Index]; ok {
					collectedTools = append(collectedTools, *tb)
					delete(toolBlocks, ev.Index)
					if m.Shadow != nil && st.isChild {
						eager.submit(tb.id, tb.name, tb.inputJSON.String()) // runs now, in order
					}
				}
				if len(collectedTools)+st.totalTools >= mainConvToolBudget && !st.usedServices && !st.isChild {
					log.Printf("claudeweb: tool count %d mid-stream, stopping response",
						len(collectedTools)+st.totalTools)
					m.client.StopResponse(st.convID)
					body.Close()
					stopReason = "end_turn"
					goto streamDone
				}

			case "message_delta":
				var ev MessageDeltaEvent
				if err := json.Unmarshal(event.Data, &ev); err == nil {
					if ev.Delta.StopReason != nil {
						stopReason = *ev.Delta.StopReason
					}
					if d := ev.Delta.StopDetails; d != nil {
						refusalCategory = d.Category
						if d.RetrySuggestion != nil {
							refusalRetryModel = d.RetrySuggestion.Model
						}
					}
				}

			case "message_stop":
				body.Close()
				goto streamDone

			case "error":
				body.Close()
				if strings.Contains(string(event.Data), "concurrent_limit_reached") {
					kernel.ConcurrentLimitReached() // the account runs no more at once (kernel/conv_room.go)
					// a conversation already under way, refused before this round said anything,
					// waits for room and sends the round again: 11/23 02:19:23 56439a80 was
					// refused at its third round and ended, its part's work cut where it stood
					if !(newConversation && round == 0) && textBuf.Len() == 0 && len(toolBlocks) == 0 && concurrencyRetries < concurrencyRetryMax {
						concurrencyRetries++
						if !kernel.WaitConversationRoomRunning(truncate(convID, 8)) {
							// the room was not exceeded here: the account's other conversations
							log.Printf("claudeweb: %s refused for the account's concurrency within the room measured here — waiting %v, then the round again (%d/%d)", truncate(convID, 8), concurrencyBackoff, concurrencyRetries, concurrencyRetryMax)
							rateLimitSleep(concurrencyBackoff)
						}
						round-- // a refused round is not a round
						continue rounds
					}
					// refused after the round had said something — its sandbox already ran the
					// tools it streamed: once there is room, what it said is taken as a round that
					// broke off, its tools run here and written back with Continue. 11/30 08:36:18,
					// 08:53:15 and 09:03:36 the parts spec_controller, gdn_recurrence and
					// native_flash_attn were refused so at a writeback and ended, 100, 50 and 100
					// tools of work cut and their parts queued again from nothing
					// A new conversation refused at its first request is the same once its sandbox
					// has begun (11/30 10:08:49 the integration unit's 5549dffe, its five parts
					// started under it at 10:04:13, was refused at its first round after its remote
					// had run 2 tool calls, and ended; the next try waited for one of its own parts
					// to end): Continue reaches it if the server made it, and ends it as before if not.
					if ((newConversation && round == 0) || textBuf.Len() > 0 || len(toolBlocks) > 0) && concurrencyRetries < concurrencyRetryMax {
						concurrencyRetries++
						if !kernel.WaitConversationRoomRunning(truncate(convID, 8)) {
							rateLimitSleep(concurrencyBackoff)
						}
						log.Printf("claudeweb: %s refused for the account's concurrency after %d tool(s) of its round — taken as a round that broke off (%d/%d)", truncate(convID, 8), len(toolBlocks), concurrencyRetries, concurrencyRetryMax)
						goto streamDone
					}
				}
				doExit(exitError, fmt.Sprintf("[Error] %s", string(event.Data)))
				return

			case "model_update":
				// The server changed this conversation's model mid-stream. We keep asking
				// for m.modelName on every request, so say it plainly (and with the whole
				// event, which may carry the reason) instead of burying it under
				// "unhandled event" cut at 200 characters. Logging only: no control flow.
				log.Printf("claudeweb: %s", describeModelUpdate(event.Data, m.modelName))
				// a refusal of the preferred model in the middle of a round, the server moving the
				// conversation to a model of its own: the round is refused, its message sent again
				// with the model ModelAfterRefusal gives (at streamDone), when it gives one
				if reason, category := modelUpdateReason(event.Data); reason == "refusal" && convID != "" {
					if _, ok := m.client.modelAfterRefusal(convID, ""); ok {
						body.Close()
						// the server goes on with the round on its own model: it is stopped and its
						// end waited for before the message is sent again (refusedRoundSettle)
						refusedRoundSettle(m.client, convID)
						stopReason, refusalCategory, refusalRetryModel = "refusal", category, ""
						textBuf.Reset()
						collectedTools = nil
						goto streamDone
					}
				}
				if stop, why := modelDowngradeStops(modelDowngradeMode(), newConversation && round == 0, m.modelName, event.Data); stop {
					body.Close()
					doExit(exitError, kernel.ModelDowngradeMarker+" "+why)
					return
				}

			default:
				log.Printf("claudeweb: unhandled event: %s data=%s", event.Event, truncate(string(event.Data), 200))
			}
		}
		body.Close()

	streamDone:

		if stopReason == "" && st.rounds > 0 && len(collectedTools) == 0 {
			st.consecutiveContinues++
			if st.consecutiveContinues <= 3 {
				if convID != "" {
					rcfg := defaultRecoverCfg()
					rcfg.Touch = func() { kernel.TouchByConv(convID) }
					rcfg.Window = settleWindow
					if err := waitSettled(m.client, convID, func(id string) (bool, error) {
						if err := m.client.accountPaged(id); err != nil {
							return false, err
						}
						s, tail, err := kernel.ConvSettled(id)
						if err == nil && tail.NeverStarted() {
							return false, errConvNeverStored // nothing to wait for (never_stored)
						}
						return s, err
					}, rcfg); err != nil {
						log.Printf("claudeweb: %s: waiting for its round to settle: %v", truncate(convID, 8), err)
						if errors.Is(err, errAccountPaged) {
							doExit(exitError, fmt.Sprintf("[API Error] %v", err))
							return
						}
						if errors.Is(err, errConvNeverStored) {
							// the round's own message, sent again as it was: a Continue into a
							// conversation that holds nothing carries no task
							log.Printf(neverStoredResendFmt, truncate(convID, 8), st.rounds, st.consecutiveContinues)
							continue
						}
					}
				}
				log.Printf("claudeweb: empty stop_reason round %d (no tools), sending Continue (%d/3)",
					st.rounds, st.consecutiveContinues)
				webReq.Prompt = roundMessage(childRole, sseBrokeWhat, "", st.commits)
				webReq.CreateConversationParams = nil
				continue
			}
			log.Printf("claudeweb: empty stop_reason %d times, giving up", st.consecutiveContinues)
		}

		// a refusal with nothing in it from the preferred model: the conversation is sent the same
		// message again with its account's own model (accounts.go)
		if stopReason == "refusal" && len(collectedTools) == 0 && textBuf.Len() == 0 && convID != "" {
			// the refused message, as it was sent, goes whole to a diag branch (exit_diag.go)
			m.mu.Lock()
			refModel, refEffort := m.modelName, m.effort
			m.mu.Unlock()
			rec := exitDiagRecord(childRole, convID, "refusal", st.rounds, st.totalTools, st.consecutiveContinues,
				fmt.Sprintf(refusalDiagTextFmt, refusalCategory, refusalRetryModel),
				kernel.NewDiagRequest(refModel, refEffort, exitDiagKind(webReq.CreateConversationParams != nil, st.consecutiveContinues), webReq.Prompt))
			rec.MessageWhole = webReq.Prompt
			log.Printf(refusalDiagLogFmt, truncate(convID, 8), refusalCategory, len(webReq.Prompt), startExitDiag(rec))
			if next, ok := m.client.ModelAfterRefusal(convID, refusalRetryModel); ok {
				log.Printf(refusalModelSwitchFmt, truncate(convID, 8), refusalCategory, next)
				webReq.CreateConversationParams = nil
				round--
				continue
			}
		}

		if len(collectedTools) == 0 {
			text := textBuf.String()
			if text == "" {
				log.Printf("claudeweb: empty response (stop_reason=%s, events received)", stopReason)
				text = "(empty response)"
			}

			// SSE recovery: the end_turn after a bare "Continue" is the remote
			// finishing what it was already doing, not a completion signal.
			if st.sseRecovery {
				st.sseRecovery = false
				log.Printf("claudeweb: SSE recovery round — skipping decideNext, sending Continue")
				webReq.Prompt = roundMessage(childRole, sseLostWhat, "", st.commits)
				webReq.CreateConversationParams = nil
				continue
			}

			// when a termination condition is set, it is the SOLE authority on
			// when to stop. text-only rounds feed into ConsecutiveTextRounds /
			// AxleVerifyDone / MaxRounds — they must NOT shortcut to exitNormal.
			// the termination check runs below (line ~640) on collectedTools==0.
			if termCond != nil {
				log.Printf("claudeweb: text-only round %d, deferring to termination condition", st.rounds)
				// fall through to the termination check below
			} else {
				// no termination condition: original behavior (decideNext / exitNormal)
				if st.rounds > 0 && !st.decidedOnce {
					st.decidedOnce = true
					var next string
					if stream && kernel.GetConvExec() != nil {
						next = m.decideNext(text)
					} else {
						next = m.decideNextLocal(text)
					}
					if next != "" {
						log.Printf("claudeweb: end_turn -> continue: %s", truncate(next, 120))
						st.consecutiveContinues = 0
						webReq.Prompt = next
						webReq.CreateConversationParams = nil
						continue
					}
				}
				doExit(exitNormal, text)
				return
			}
		}

		if m.Shadow == nil {
			doExit(exitError, textBuf.String()+"\n[no shadow executor configured]")
			return
		}

		st.totalTools += len(collectedTools)

		if st.totalTools >= mainConvToolBudget && !st.usedServices && !st.isChild {
			for _, tb := range collectedTools {
				if tb.name == "pr_setup" || tb.name == "pr_step" || tb.name == "sync_repo" {
					st.usedServices = true
				}
			}
			if !st.usedServices && st.totalTools >= mainConvToolBudget {
				log.Printf("claudeweb: %d tools without registered services, switching to pr pipeline", st.totalTools)
				m.client.StopResponse(st.convID)
				st.usedServices = true

				task := originalPrompt
				if len(task) > 4000 {
					task = task[:4000]
				}
				kernel.WriteGHTokenFromTask(task) // make token available before pipeline
				setupResult := kernel.PRDriverSetup(task)
				log.Printf("claudeweb: pr_setup done: %s", truncate(setupResult, 200))

				// from the PR's steps on, new conversations start with the PR's model while an
				// account has quota of it, then with each account's own (accounts.go)
				SetPreferredModel(envOrDefault("CLAUDE_WEB_PR_MODEL", prModelDefault), envOrDefault("CLAUDE_WEB_PR_EFFORT", prEffortDefault), m.modelName)

				var stepResults []string
				for i := 0; i < 20; i++ {
					log.Printf("claudeweb: pr_step_loop i=%d calling PRDriverStep(0)", i)
					stepResult := kernel.PRDriverStep(0)
					log.Printf("claudeweb: pr_step_loop i=%d result=%q", i, truncate(stepResult, 100))
					if stepResult == "" || strings.Contains(stepResult, "no more steps") {
						log.Printf("claudeweb: pr_step_loop breaking at i=%d", i)
						kernel.StopOrphanConvs(int64(kernel.SysGetpid()))
						break
					}
					log.Printf("claudeweb: pr_step %d: %s", i+1, truncate(stepResult, 200))
					stepResults = append(stepResults, stepResult)
				}

				// pipeline done — do NOT hand results back to the main conversation.
				// the main conversation must not write code or push to repos.
				// log the results and stop this conversation.
				log.Printf("claudeweb: pr_pipeline complete, %d steps ran. stopping main conversation.",
					len(stepResults))
				for i, r := range stepResults {
					log.Printf("claudeweb: step %d result: %s", i+1, truncate(r, 200))
				}
				log.Printf("claudeweb: conv_registry:\n%s", kernel.ConvRegistryStatus())

				// tell the remote conversation to stop — don't let it continue
				if st.convID != "" {
					_ = m.client.StopResponse(st.convID)
				}

				// exit the main conversation loop entirely
				doExit(exitNormal, fmt.Sprintf("[PR PIPELINE COMPLETE] %d steps ran. "+
					"main conversation stopped to prevent uncontrolled writes.",
					len(stepResults)))
				return
			}
		}

		if len(collectedTools) > 0 {
			// whether the stream carries the sandbox's own results is measured, not assumed:
			// the same-as-sandbox summary (sameAsSandbox) only works when it does
			log.Printf("claudeweb: round %d: the stream carried the sandbox's result for %d of %d tool(s)", st.rounds, len(sandboxOut), len(collectedTools))
		}
		var toolResults []ToolResult
		var preRan, preOK bool
		var preReport string
		// a dev unit may end in the round of its done marker only when this round ran its own
		// build.sh and test.sh HERE and both exited 0: 11/05 the conversations that skipped them
		// (6 fix attempts, 1 round each) never saw the real compiler or GPU and all failed; the
		// one that passed had read the real compile error in its writeback
		var ranBuild, ranTest bool
		// a review that gave its verdict in a round of reads only: the reads were of the same
		// branch in its sandbox, so this machine's copy of them would only be sent back to be
		// restated (11/04 review_2: a 40,866-byte writeback, "my verdict stands")
		var cmds []string
		for _, tb := range collectedTools {
			cmds = append(cmds, tb.inputJSON.String())
		}
		reviewDone := stopReason == "end_turn" && reviewDoneInToolRound(childRole, cmds, textBuf.String())
		for _, tb := range collectedTools {
			if reviewDone {
				st.ledger.record(tb.id, "")
				continue
			}
			result, ran := eager.result(tb.id)
			if !ran {
				result = m.shadowExecute(convID, tb.name, tb.inputJSON.String())
			}
			if b, t := ownVerifyScripts(tb.inputJSON.String()); (b || t) && strings.Contains(result, " exit=0] ") {
				ranBuild, ranTest = ranBuild || b, ranTest || t
			}
			if b, t := ownVerifyScripts(tb.inputJSON.String()); (b || t) && strings.Contains(result, "[pid ") {
				kernel.NoteVerifySeen(convID)
			}
			st.ledger.record(tb.id, result) // cached even when "" (shadow skipped it)
			// shadow returns "" when it intentionally skips execution:
			// axle verification, git, curl/wget, lean/elan, ssh, unknown tools.
			// in every case the remote sandbox has the real result.
			// writing back empty "[LOCAL MACHINE RESULT]" would override it,
			// which is how axle feedback got lost and children entered retry loops.
			if result == "" {
				continue // let remote result stand
			}
			if rc, have := sandboxRC[tb.id]; have {
				if note := divergence(result, rc, true, routeWhyOf(tb.inputJSON.String())); note != "" {
					log.Printf("claudeweb: %s exit differs: sandbox %d, here %s", truncate(tb.id, 16), rc, localExitRe.FindStringSubmatch(result)[1])
					result += note
				}
			}
			if same, ok := sameAsSandbox(tb.inputJSON.String(), result, sandboxOut[tb.id]); ok {
				result = same // a read whose output is the sandbox's: say so instead of sending it again
			}
			toolResults = append(toolResults, ToolResult{
				ToolUseID: tb.id,
				Content:   result, // wrapped below, once the round's budget is known
			})
			m.toolLog.WriteString(fmt.Sprintf("[%s] %s\n%s\n\n", tb.name, tb.id, result))
			if stream {
				yield(&model.LLMResponse{
					Content: &genai.Content{
						Role:  "model",
						Parts: []*genai.Part{{Text: fmt.Sprintf("\n[local %s → %s]\n", tb.name, truncate(result, 200))}},
					},
					Partial: true,
				}, nil)
			}
		}

		// one round's results share a budget; each is already cut to the per-result cap
		// (head and tail, sizes stated). A cut result says so in its header: the child
		// then knows what it has and can ask for exactly the rest.
		{
			raw := make([]string, len(toolResults))
			for i, tr := range toolResults {
				raw[i] = tr.Content
			}
			shaped := kernel.ShapeRound(raw, kernel.LocalResultCap(), kernel.LocalRoundBudget())
			for i := range toolResults {
				toolResults[i].Content = localResultHeader(shaped[i]) + shaped[i]
			}
		}

		// feed tool events into signal collector + check termination
		// first pass: observe all tools with their results (for collector)
		for _, tb := range collectedTools {
			toolOutput := ""
			for _, tr := range toolResults {
				if tr.ToolUseID == tb.id {
					toolOutput = tr.Content
					break
				}
			}
			kernel.ObserveToolCall(childCollector, tb.name, tb.inputJSON.String(), toolOutput, st.rounds)
		}
		// second pass: check termination conditions
		if termCond != nil {
			event := kernel.ToolEvent{
				Round:    st.rounds,
				HasTools: len(collectedTools) > 0,
			}
			for _, tb := range collectedTools {
				event.ToolName = tb.name
				event.InputRaw = tb.inputJSON.String()
				for _, tr := range toolResults {
					if tr.ToolUseID == tb.id {
						event.Output = tr.Content
						break
					}
				}
				if sig := termCond.Check(event); sig != nil {
					log.Printf("claudeweb: termination fired: %s (round=%d)", sig.Reason, st.rounds)
					kernel.StoreSignalForConv(convID, sig)
					doExit(exitNormal, fmt.Sprintf("[terminated: %s]", sig.Reason))
					return
				}
			}
			// a done marker in a round that ran tools: when every local result exited 0 there
			// is nothing the extra round would learn. 11/04: 12 of the 16 dev/review
			// conversations ended "one round of work, one round that says done".
			// a dev unit's done line is checked by the kernel's own verification first
			// (kernel/dev_preverify.go): pass → it may end; fail → the verdict goes back with the
			// results and the conversation continues
			preRan, preOK, preReport = false, false, ""
			if len(collectedTools) > 0 && stopReason == "end_turn" && kernel.HasDoneMarker(textBuf.String()) && strings.HasPrefix(childRole, "dev_") {
				preRan, preOK, preReport = kernel.PreVerify(childRole)
			}
			devEnds := doneInToolRound(childRole, toolResults, ranBuild && ranTest)
			if preRan {
				devEnds = preOK
			}
			// a conversation reading the files it was given: its tools ran in its sandbox, none
			// here, and a round after its done marker learns nothing. 11/28 13:04:06 the
			// integration planner 322ba03f ended round 1 (7 sandbox tools) with its answer and
			// EINSTEINOS_DONE and was sent "no tool call this round" twice more.
			readsDone := kernel.RoleReadsItsFiles(childRole)
			if len(collectedTools) > 0 && stopReason == "end_turn" && kernel.HasDoneMarker(textBuf.String()) &&
				(devEnds || reviewDone || readsDone) && settledNow(convID) {
				if readsDone {
					log.Printf("claudeweb: done marker in round %d of %s, whose tools ran in its sandbox only — ending without an extra round", st.rounds, childRole)
				} else if reviewDone {
					log.Printf("claudeweb: review verdict and done marker in tool round %d, which only read files — ending without an extra round", st.rounds)
				} else {
					log.Printf("claudeweb: done marker in tool round %d; build.sh and test.sh ran here and every local result exited 0 — ending without an extra round", st.rounds)
				}
				kernel.StoreSignalForConv(convID, &kernel.StopSignal{Reason: "done_marker"})
				if t := terminalText(textBuf.String()); t != "" {
					kernel.NoteRoundText(convID, t, len(collectedTools), st.localDelivered)
					yield(&model.LLMResponse{
						Content: &genai.Content{Role: "model", Parts: []*genai.Part{{Text: t}}},
						Partial: true,
					}, nil)
				}
				doExit(exitNormal, "[terminated: done_marker]")
				return
			}
			// check round-based / time-based conditions on text-only rounds
			if len(collectedTools) == 0 {
				event.ToolName = ""
				event.InputRaw = ""
				event.Output = ""
				// the done marker (kernel/done_marker.go): only worth a GET when the
				// text actually ends with it, and only believed once the server says
				// the turn is finished and persisted.
				event.Text = textBuf.String()
				event.Settled = false
				if kernel.HasDoneMarker(event.Text) {
					event.Settled = settledNow(convID)
					log.Printf("claudeweb: done marker seen in round %d, settled=%v", st.rounds, event.Settled)
					if strings.HasPrefix(childRole, "dev_") {
						if ran, ok, report := kernel.PreVerify(childRole); ran && !ok {
							// the kernel's verification failed: the done line does not end it
							log.Printf("claudeweb: done line in round %d not accepted — the kernel's verification failed; sent back", st.rounds)
							webReq.Prompt = kernel.BaguKeepCommits(report, st.commits)
							webReq.CreateConversationParams = nil
							continue
						}
					}
				}
				if sig := termCond.Check(event); sig != nil {
					log.Printf("claudeweb: termination fired (text round): %s", sig.Reason)
					kernel.StoreSignalForConv(convID, sig)
					// This round's text is yielded AFTER these checks, so exiting here used to
					// drop it. With the done marker the round that ends the conversation IS the
					// answer (a plan, a verdict, a hardware report): dev_planner came back as the
					// 25 bytes of "[terminated: done_marker]" and the merged survey+plan call
					// with it. Keep the text, without the marker line.
					if t := terminalText(textBuf.String()); t != "" {
						kernel.NoteRoundText(convID, t, 0, st.localDelivered)
						yield(&model.LLMResponse{
							Content: &genai.Content{Role: "model", Parts: []*genai.Part{{Text: t}}},
							Partial: true,
						}, nil)
					}
					doExit(exitNormal, fmt.Sprintf("[terminated: %s]", sig.Reason))
					return
				}
			}
		}

		log.Printf("claudeweb: stop_reason=%q tools=%d text=%d", stopReason, len(collectedTools), textBuf.Len())
		kernel.TouchByConv(convID)

		// stop_reason="" means the SSE stream broke mid-generation.
		// the remote is still generating — sending writeback now would
		// inject a new user message that interrupts the remote's response,
		// causing "I don't have context" confusion.
		// instead: send a bare "Continue" without tool results, letting
		// the remote finish its current generation naturally.
		//
		// BUT: state-changing tools (create_file, str_replace) must still
		// shadow-exec locally so the local filesystem stays consistent.
		// otherwise later ContinueConv rounds run grep/cat on files that
		// don't exist locally → shadow returns "No such file" → writeback
		// overrides remote's correct result → child enters fix loop.
		if stopReason == "" && len(collectedTools) > 0 {
			log.Printf("claudeweb: stop_reason empty with %d tools — SSE broke, recovering via probe+download",
				len(collectedTools))

			// Wait — GET only — until THIS round's assistant message, identified by
			// the tool_use ids already seen in the broken stream, has been persisted.
			// Never send anything while the previous response may still be generating
			// (wiggle_container_in_use), never trust is_pending=false, never accept an
			// earlier round's message, and never substitute local shadow results: shadow
			// skips git/ssh/curl/lean, so the local view is incomplete by design.
			recovered := false
			want := make([]RecoveredTool, 0, len(collectedTools))
			for _, tb := range collectedTools {
				want = append(want, RecoveredTool{ID: tb.id, Name: tb.name, Input: tb.inputJSON.String()})
			}
			rcfg := defaultRecoverCfg()
			rcfg.Touch = func() { kernel.TouchByConv(convID) }
			tools, rerr := waitForRoundTools(m.client, convID, want, rcfg)
			if rerr != nil {
				log.Printf("claudeweb: SSE recovery: %v", rerr)
			} else {
				log.Printf("claudeweb: SSE recovery downloaded %d tools from conversation", len(tools))
				for id, res := range eager.finished() {
					st.ledger.record(id, res) // what already ran while the stream was alive
				}
				rr := recoveredResults(st.ledger, tools, func(name, input string) string {
					return m.shadowExecute(convID, name, input)
				})
				var localDiff strings.Builder
				localDiff.WriteString(writebackText(childRole, shapeToolResults(rr), st.commits))
				if len(rr) > 0 {
					localDiff.WriteString(kernel.WritebackNote(childRole, convID))
				}
				log.Printf("claudeweb: SSE recovery writeback %d results", len(rr))
				if len(rr) > 0 {
					st.localDelivered = true
				}
				for _, t := range tools {
					st.ledger.markDelivered(t.ID)
				}

				st.totalTools += len(tools)
				webReq.Prompt = localDiff.String()
				webReq.CreateConversationParams = nil
				recovered = true
			}

			if !recovered {
				// probe/download failed — fall back to bare Continue with local state sync
				log.Printf("claudeweb: SSE recovery failed, falling back to bare Continue (no writeback)")
				for _, tb := range collectedTools {
					if _, ran := st.ledger.cached(tb.id); ran {
						continue // the main loop already ran it; re-running only replays
					}
					if isCreateFile(tb.name) || isStrReplace(tb.name) {
						result := m.shadowExecute(convID, tb.name, tb.inputJSON.String())
						if result != "" {
							log.Printf("[shadow] SSE-break state sync: %s → %s", tb.name, truncate(result, 80))
						}
					}
				}
				st.sseRecovery = true
				webReq.Prompt = roundMessage(childRole, sseLostWhat, "", st.commits)
				webReq.CreateConversationParams = nil
			}
			continue
		}

		if textBuf.Len() > 0 {
			st.consecutiveContinues = 0
			kernel.NoteRoundText(convID, textBuf.String(), len(collectedTools), st.localDelivered)
			yield(&model.LLMResponse{
				Content: &genai.Content{
					Role:  "model",
					Parts: []*genai.Part{{Text: textBuf.String()}},
				},
				Partial: true,
			}, nil)
		} else {
			st.consecutiveContinues++
		}

		if st.consecutiveContinues >= maxContinues {
			doExit(exitStarve, fmt.Sprintf("[%d consecutive silent rounds — stalled]", maxContinues))
			return
		}

		// the done line on a round whose tool calls gave this machine nothing to write back
		// (done_on_sandbox_round): nothing is left to tell the conversation
		if doneOnSandboxRound(childRole, termCond, len(collectedTools), len(toolResults), textBuf.String()) && settledNow(convID) {
			log.Printf(doneOnSandboxRoundLogFmt, st.rounds, len(collectedTools))
			kernel.StoreSignalForConv(convID, &kernel.StopSignal{Reason: "done_marker"})
			doExit(exitNormal, "[terminated: done_marker]")
			return
		}

		var localDiff strings.Builder
		localDiff.WriteString(writebackTextOf(childRole, toolResults, len(collectedTools), st.commits))
		if preRan && !preOK {
			localDiff.WriteString(kernel.BaguKeepCommits(preReport, st.commits))
		}
		// measured facts the kernel adds to this writeback (theory: the sorry state of
		// the files, so a chunk learns it with the Axle answer, not in an extra round)
		if len(toolResults) > 0 {
			if note := kernel.WritebackNote(childRole, convID); note != "" {
				localDiff.WriteString(note)
				log.Printf("claudeweb: writeback note: %s", strings.SplitN(note, "\n", 2)[0])
			}
		}
		log.Printf("claudeweb: writeback %d results + Continue (silent=%d/%d)", len(toolResults), st.consecutiveContinues, maxContinues)
		if len(toolResults) > 0 {
			st.localDelivered = true
		}
		kernel.TouchByConv(convID)
		for _, tb := range collectedTools {
			st.ledger.markDelivered(tb.id) // sent (or deliberately left to the remote's own result)
		}
		webReq = m.newCompletionRequest(localDiff.String())
	}

	if termCond != nil {
		doExit(exitRounds, fmt.Sprintf("[exceeded %d rounds, termination=%s never fired]", roleMaxRounds, termCond.String()))
	} else {
		doExit(exitRounds, fmt.Sprintf("[exceeded %d rounds]", roleMaxRounds))
	}
}

func (m *Model) extractPrompt(req *model.LLMRequest) string {
	if len(req.Contents) == 0 {
		return ""
	}
	last := req.Contents[len(req.Contents)-1]
	if last.Role != "user" {
		return ""
	}
	for _, part := range last.Parts {
		if part.FunctionResponse != nil {
			return ""
		}
		if part.Text != "" {
			if strings.HasPrefix(part.Text, "Continue processing previous") {
				return ""
			}
			return part.Text
		}
	}
	return ""
}

func emptyResponse() iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		yield(&model.LLMResponse{
			Content: &genai.Content{
				Role:  "model",
				Parts: []*genai.Part{{Text: ""}},
			},
			TurnComplete: true,
			FinishReason: genai.FinishReasonStop,
		}, nil)
	}
}

func (m *Model) decideNextLocal(lastOutput string) string {
	lower := strings.ToLower(lastOutput)
	if strings.Contains(lower, "error") ||
		strings.Contains(lower, "failed") ||
		strings.Contains(lower, "not found") {
		return "the previous step had errors. fix them and continue."
	}
	if strings.Contains(lower, "which direction") ||
		strings.Contains(lower, "want me to") ||
		strings.Contains(lower, "should i") {
		return "continue with the most relevant next step."
	}
	return ""
}

func (m *Model) decideNext(lastOutput string) string {
	prompt := fmt.Sprintf(
		"the main conversation just produced this output and stopped:\n\n%s\n\n"+
			"the original task is NOT just producing this output — "+
			"it needs to result in code written back to the development repo.\n\n"+
			"should the main conversation continue? if yes, what should the next instruction be?\n\n"+
			"respond ONLY with key=value lines:\n"+
			"  action=continue OR action=stop\n"+
			"  next=<the exact instruction to send, one line>\n\n"+
			"if the output is already code committed to the repo, action=stop.\n"+
			"if the output is theory/analysis/PDF without code, action=continue.",
		truncate(lastOutput, 4000))

	stdout, _ := kernel.GetConvExec()(0, prompt) // no fork started it: bound to no task

	kvs := parseKV(stdout)
	if kvs["action"] == "stop" {
		return ""
	}
	if next, ok := kvs["next"]; ok && next != "" {
		return next
	}
	return ""
}

func parseKV(text string) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if idx := strings.Index(line, "="); idx > 0 {
			m[strings.TrimSpace(line[:idx])] = strings.TrimSpace(line[idx+1:])
		}
	}
	return m
}

// ContinueConversation sends a new message to an existing conversation.
// the conversation is alive in the registry (d2aaf709: don't kill, index for reuse).
// used when a child produces too little output (e.g. 502 interrupted it).
func (m *Model) ContinueConversation(existingConvID, prompt string) (string, string) {
	webReq := m.newCompletionRequest(kernel.BaguInsert(prompt, localExecPrefix))

	log.Printf("claudeweb: continue %s prompt=%q", existingConvID[:8], truncate(prompt, 80))

	// look up this process's termination condition from the process table.
	// the condition was stored at fork time (ForkWithRole / ForkWithTermination).
	// set it as pending so completionLoop's ConsumeTermination() picks it up —
	// same mechanism as fork, process table is the source of truth.
	if cond := kernel.GetTerminationByConvID(existingConvID); cond != nil {
		cond.Reset() // reset state (round counters etc.) for the new continuation
		kernel.SetPendingTermination(cond)
		log.Printf("claudeweb: continue %s using termination from process table: %s",
			existingConvID[:8], cond.String())
	}

	m.toolLog.Reset()
	var result strings.Builder
	ctx := context.Background()

	m.completionLoop(ctx, existingConvID, webReq, false, func(resp *model.LLMResponse, err error) bool {
		if err != nil {
			return false
		}
		if resp.Content != nil {
			for _, p := range resp.Content.Parts {
				if p.Text != "" {
					result.WriteString(p.Text)
				}
			}
		}
		return true
	}, true)

	stdout := result.String()
	stderr := m.toolLog.String()
	log.Printf("claudeweb: continue %s done, stdout=%d stderr=%d",
		existingConvID[:8], len(stdout), len(stderr))
	return stdout, stderr
}

// RunConversation runs a forked child's conversation; pid is that child's, handed by the fork
// (kernel.SetConvExec), and 0 for a conversation no fork started.
func (m *Model) RunConversation(pid int64, prompt string) (string, string) {
	convID := generateUUID()

	webReq := m.newCompletionRequest(prompt)
	webReq.CreateConversationParams = &CreateConversationParams{
		Name:                           "",
		Model:                          m.modelName,
		IncludeConversationPreferences: true,
		IsTemporary:                    false,
	}

	fullPrompt := prompt
	if facts := localFactsFor(kernel.PeekForkRole()); facts != "" {
		fullPrompt = kernel.BaguInsert(prompt, facts)
	}

	log.Printf("claudeweb: fork %s/chat/%s", m.client.baseURL, convID)
	log.Printf("claudeweb: → %s prompt=%q", convID[:8], truncate(prompt, 80))

	parentPid := int64(kernel.SysGetpid())
	kernel.TrackChildConv(parentPid, convID)
	// the conversation is the pid's the fork handed it, not the most recently forked one's
	if pid > 0 {
		kernel.SetConvID(pid, convID)
	}

	webReq.Prompt = fullPrompt
	if files := kernel.ConsumeForkFiles(); len(files) > 0 {
		webReq.Files = append(webReq.Files, uploadForkFiles(m.client.UploadFile, convID, files)...)
	}

	m.toolLog.Reset()
	var result strings.Builder
	ctx := context.Background()

	m.completionLoop(ctx, convID, webReq, false, func(resp *model.LLMResponse, err error) bool {
		if err != nil {
			return false
		}
		if resp.Content != nil {
			for _, p := range resp.Content.Parts {
				if p.Text != "" {
					result.WriteString(p.Text)
				}
			}
		}
		return true
	}, true)

	stdout := result.String()
	stderr := m.toolLog.String()

	log.Printf("claudeweb: fork %s done, stdout=%d stderr=%d",
		convID[:8], len(stdout), len(stderr))
	return stdout, stderr
}

// isGitToolCall removed — writeback skip now checks result=="" unconditionally,
// which covers all shadow-skipped commands (axle, git, curl, lean, ssh).

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// rateLimitSleep is how a conversation waits for an effort's quota (a hook for tests).
var rateLimitSleep = sleepWithHeartbeat

// sleepWithHeartbeat: sleep for duration but print a log line every 2 minutes.
// keeps SSH alive and lets the user know the process isn't dead.
func sleepWithHeartbeat(d time.Duration) {
	deadline := time.Now().Add(d)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return
		}
		chunk := 2 * time.Minute
		if remaining < chunk {
			chunk = remaining
		}
		time.Sleep(chunk)
		remaining = time.Until(deadline)
		if remaining > 0 {
			log.Printf("claudeweb: rate limit wait, %v remaining", remaining.Truncate(time.Second))
		}
	}
}

// modelUpdateTarget returns the models named in a model_update event ("" if unparseable).
func modelUpdateTarget(data []byte) (from, to string) {
	var ev struct {
		From struct {
			Model string `json:"model"`
		} `json:"from_model"`
		To struct {
			Model string `json:"model"`
		} `json:"to_model"`
	}
	if json.Unmarshal(data, &ev) != nil {
		return "", ""
	}
	return ev.From.Model, ev.To.Model
}

// refusedRoundSettle: a round the server moved to a model of its own for a refusal goes on with
// that model — it is stopped (stop_response) and the conversation waited on, as a broken stream's
// is (waitSettled), until the round is persisted, before its message is sent again: a message sent
// into a round still running is refused (wiggle_container_in_use) and the conversation ends. 12/04
// 04:52:45 the unit's conversation fe85d632 and 05:12:50 the part driver (8f1da494), moved from
// claude-opus-5-5 to claude-opus-5 for a refusal, were sent again with claude-opus-4-6 at once,
// the server answered "此对话的代码执行环境中已有另一个回复正在运行", and both ended with an error.
var refusedRoundSettle = func(c *Client, convID string) {
	if err := c.StopResponse(convID); err != nil {
		log.Printf("claudeweb: %s: stopping the round the server moved for a refusal: %v", truncate(convID, 8), err)
	}
	rcfg := defaultRecoverCfg()
	rcfg.Touch = func() { kernel.TouchByConv(convID) }
	rcfg.Window = settleWindow
	if err := waitSettled(c, convID, func(id string) (bool, error) {
		s, _, err := kernel.ConvSettled(id)
		return s, err
	}, rcfg); err != nil {
		log.Printf("claudeweb: %s: waiting for the round the server moved for a refusal to settle: %v", truncate(convID, 8), err)
	}
}

// modelUpdateReason returns why a model_update event moved the conversation, and the refusal's
// category ("" if unparseable). 12/03 19:03:52 the part 558d3e1d's round was moved from
// claude-opus-5-5 to claude-opus-5 with reason "refusal", category "frontier_llm".
func modelUpdateReason(data []byte) (reason, category string) {
	var ev struct {
		Reason   string `json:"reason"`
		Category string `json:"category"`
	}
	if json.Unmarshal(data, &ev) != nil {
		return "", ""
	}
	return ev.Reason, ev.Category
}

// modelDowngradeMode: EINSTEIN_MODEL_DOWNGRADE = first (default) | always | off.
//
//	first  stop a conversation whose FIRST message the server moved to another model
//	always stop whenever the server changes the model, at any point
//	off     only log it
func modelDowngradeMode() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("EINSTEIN_MODEL_DOWNGRADE"))) {
	case "always":
		return "always"
	case "off":
		return "off"
	}
	return "first"
}

// modelDowngradeStops decides whether a model_update ends the conversation. A switch
// TO the model we asked for is never a downgrade.
func modelDowngradeStops(mode string, firstSend bool, requested string, data []byte) (bool, string) {
	from, to := modelUpdateTarget(data)
	if to == "" || to == requested {
		return false, ""
	}
	if mode == "off" || (mode == "first" && !firstSend) {
		return false, ""
	}
	return true, fmt.Sprintf("the server switched this conversation from %s to %s (requested %s) on its %s — "+
		"typically the requested model's safety check flagged a message. Stopped instead of continuing on a different "+
		"model (EINSTEIN_MODEL_DOWNGRADE=off to continue anyway)", from, to, requested, map[bool]string{true: "first message", false: "later message"}[firstSend])
}

// describeModelUpdate renders a model_update event for the log: what the server
// switched from and to, what we requested, and the full event.
func describeModelUpdate(data []byte, requested string) string {
	from, to := modelUpdateTarget(data)
	if to == "" {
		return fmt.Sprintf("MODEL UPDATE from the server (unparsed, requested %s): %s", requested, truncate(string(data), 1500))
	}
	note := ""
	if to != requested {
		note = " — NOT the model we requested"
	}
	return fmt.Sprintf("MODEL CHANGED by the server: %s -> %s (requested %s)%s; full event: %s",
		from, to, requested, note, truncate(string(data), 1500))
}

// concurrencyRetryMax: how many times a conversation refused for the account's concurrency
// sends its round again before it ends as before; concurrencyBackoff: the wait before that when
// the room measured here was not exceeded (a variable for tests).
const concurrencyRetryMax = 3

var concurrencyBackoff = 2 * time.Minute

// The done line was believed on a text-only round alone, and a round with tool calls was
// always continued: 12/23 theorize_chunk_4 (51536d04) ended rounds 2 to 17 with EINSTEINOS_DONE,
// its 10 files written and compiled in round 1, each round's calls all run in the sandbox
// alone and none written back, and it was continued until 07:31, its rounds re-running the
// same compiles.

// %[1]d the round, %[2]d its tool calls
const doneOnSandboxRoundLogFmt = "claudeweb: done marker in round %[1]d, whose %[2]d tool call(s) ran in the sandbox alone and gave this machine nothing to write back — ending"

// doneOnSandboxRound: a round of a role that ends on the done marker, not a dev role (whose
// done line the kernel's verification decides), with tool calls none of which wrote a result
// back, whose text ends with the done line.
func doneOnSandboxRound(role string, term kernel.TerminationCondition, tools, results int, text string) bool {
	if tools == 0 || results > 0 || strings.HasPrefix(role, "dev_") || term == nil {
		return false
	}
	return strings.Contains(term.String(), "DoneMarker") && kernel.HasDoneMarker(text)
}

// A stream that broke with no stop_reason and no tool call was waited on until the conversation's
// last turn settled, up to 45 minutes, also when the server held no message of it at all:
// 12/23 07:39:24 theorize_chunk_5 (0be910ec) was started, its stream ended at 07:39:47 on the
// proxy's 502 Bad gateway, and it was polled "its last turn still running or not yet persisted"
// until it was stopped by hand at 07:55. A conversation with no message has no turn to finish
// (ConvTail.NeverStarted), and the Continue that would follow it carries no task.

// %[1]s the conversation, %[2]d the round, %[3]d of 3
const neverStoredResendFmt = "claudeweb: %[1]s: the server holds no message of it — round %[2]d's own message is sent again (%[3]d/3)"
