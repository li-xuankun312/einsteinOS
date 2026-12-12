package kernel

// dev_plan_io.go — getting THE plan: load it if it exists, otherwise ask the
// planner conversation exactly once and store the result on the dev branch.
//
// The planner conversation decides HOW to split (cc17ad67: the dev conv must not
// decide its own scope — it always tries to do everything). The kernel decides
// WHETHER to split, from numbers (bytes / modules per unit, fix attempts per
// unit): see rebalanceGroups, dev_node_needs_split.

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	devPlanMu  sync.Mutex
	devPlanMem = map[string]*DevPlan{} // repo|branch -> plan, first-level cache

	// devPlannerRunner runs one planner conversation and returns its text. It is a
	// variable so the planning logic can be tested without a model.
	devPlannerRunner = func(pid int64, repo, prompt, role string) string {
		child, err := ForkWithRole(prompt, ".", role)
		if err != nil {
			log.Printf("dev_plan: %s planner fork failed: %v", repo, err)
			return ""
		}
		var convID string
		if m := getMeta(child); m != nil && m.ConvID != "" {
			convID = m.ConvID
			RegisterConv(pid, m.ConvID, repo, role, 0)
		}
		Wait(child)
		if convID == "" {
			if m := getMeta(child); m != nil {
				convID = m.ConvID
			}
		}
		if convID != "" {
			ConvDone(convID, "done")
		}
		out := GetResult(child)
		if !HasDoneMarker(out) && convID != "" {
			// the assistant's own text of the message that ended with the marker first; the
			// rendered transcript, where tool output and that text run together, when the
			// raw conversation is not to be had
			a := ""
			if raw, err := DownloadConvRaw(convID); err == nil {
				a = answerWithDoneMarkerRaw(raw)
			}
			if a == "" {
				if t, err := DownloadConv(convID); err == nil {
					a = answerWithDoneMarker(t)
				}
			}
			if a != "" {
				log.Printf(plannerAnswerFromConvFmt, repo, role, convID, len(out), len(a))
				out = a
			}
		}
		return out
	}
)

// %[1]s repo, %[2]s the role, %[3]s the conversation, %[4]d the last message's bytes, %[5]d the answer's
const plannerAnswerFromConvFmt = "dev_plan: %[1]s %[2]s: its last message (%[4]d bytes) carries no done marker — the answer is read from conversation %[3]s, where a message ended with it (%[5]d bytes)"

// answerWithDoneMarker: in a downloaded conversation, the text of the answer that ended with the
// done marker last — the fenced block just before it when the marker follows a closing fence,
// else the 200 lines before it — with the marker; "" when no line is the marker. 11/29 15:22:30
// the integration planner 94452155 gave its answer and EINSTEINOS_DONE in a round whose stream
// broke; the kernel recovered the round's tools, sent two more rounds, took the last message,
// "受到。…" (192 bytes), and the answer — five parts, generate_driver's src/driver/generate_cli.cpp
// among them — was not read.
func answerWithDoneMarker(transcript string) string {
	lines := strings.Split(transcript, "\n")
	end := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) == DoneMarker {
			end = i
			break
		}
	}
	if end < 0 {
		return ""
	}
	j := end - 1
	for j >= 0 && strings.TrimSpace(lines[j]) == "" {
		j--
	}
	start := end - 200
	if j >= 0 && strings.HasPrefix(strings.TrimSpace(lines[j]), "```") {
		for k := j - 1; k >= 0; k-- {
			if strings.HasPrefix(strings.TrimSpace(lines[k]), "```") {
				start = k
				break
			}
		}
	}
	if start < 0 {
		start = 0
	}
	return strings.Join(lines[start:end+1], "\n")
}

// answerWithDoneMarkerRaw: in a conversation's raw JSON, the text the assistant wrote in the
// last message where a line of its text is the done marker — that message's text blocks up to
// the marker, joined, with the marker; its tool calls and their output are not part of it.
// "" when no assistant text has the marker, or the JSON is not a conversation. 11/30 04:16:20
// the integration planner 520d27d9's last message (23630 bytes) carried no done marker; the
// transcript's fenced block just before the marker was read as the answer — 83 bytes,
// beginning "```" — the kernel read no line of it, and the previous answer stood: 5 parts,
// 23 tensor groups on the model's text path named by none of them.
func answerWithDoneMarkerRaw(raw []byte) string {
	var conv struct {
		ChatMessages []struct {
			Sender  string            `json:"sender"`
			Content []json.RawMessage `json:"content"`
		} `json:"chat_messages"`
	}
	if json.Unmarshal(raw, &conv) != nil {
		return ""
	}
	for m := len(conv.ChatMessages) - 1; m >= 0; m-- {
		msg := conv.ChatMessages[m]
		if msg.Sender != "assistant" {
			continue
		}
		var texts []string
		last := -1
		for _, c := range msg.Content {
			var b struct {
				Type string `json:"type"`
				Text string `json:"text"`
			}
			if json.Unmarshal(c, &b) != nil || b.Type != "text" || strings.TrimSpace(b.Text) == "" {
				continue
			}
			texts = append(texts, b.Text)
			if markerLineIndex(b.Text) >= 0 {
				last = len(texts) - 1
			}
		}
		if last < 0 {
			continue
		}
		lines := strings.Split(strings.Join(texts[:last+1], "\n\n"), "\n")
		return strings.TrimSpace(strings.Join(lines[:markerLineIndex(strings.Join(lines, "\n"))+1], "\n"))
	}
	return ""
}

// markerLineIndex: the index of the last line of text that is the done marker, -1 if none.
func markerLineIndex(text string) int {
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) == DoneMarker {
			return i
		}
	}
	return -1
}

// devUnitBudget returns the per-unit limits, overridable per run.
func devUnitBudget() (maxBytes, maxModules int) {
	maxBytes, maxModules = DevUnitMaxTheoryBytes, DevUnitMaxModules
	if v, err := strconv.Atoi(os.Getenv("EINSTEINOS_DEV_UNIT_BYTES")); err == nil && v > 0 {
		maxBytes = v
	}
	if v, err := strconv.Atoi(os.Getenv("EINSTEINOS_DEV_UNIT_MODULES")); err == nil && v > 0 {
		maxModules = v
	}
	return
}

func devPlanKey(repo, branch string) string { return repo + "|" + branch }

// ---- storage on the branch ------------------------------------------------------

func loadDevPlanFromBranch(devRepo, branch string) (*DevPlan, error) {
	dir, err := devRepoLocalDir(devRepo)
	if err != nil {
		return nil, err
	}
	// the plan lives on the kernel's state branch, which no conversation clones; an older
	// plan still on the dev branch is read from there once and moves on its next store
	if gitUseBranchFromRemote(dir, devStateBranch, devNewBranchBase(devRepo)) == nil {
		if b, err := os.ReadFile(filepath.Join(dir, devStatePlanPath(branch))); err == nil {
			return unmarshalDevPlan(b)
		}
	}
	if err := gitUseBranchFromRemote(dir, branch, devNewBranchBase(devRepo)); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(dir + "/" + devPlanFile)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil // no plan yet: the normal first-run case
		}
		return nil, err
	}
	return unmarshalDevPlan(b)
}

// devStateBranch holds the kernel's plans, one file per dev branch. 11/05 08:52:07 a reviewer
// read .einsteinOS/plan.json on the dev branch, which names the reference (its "ref" and the
// port units' source paths are what the kernel measures with, so they cannot be masked).
// Conversations clone the dev branch, never this one.
const devStateBranch = "einsteinOS/state"

func devStatePlanPath(branch string) string {
	return ".einsteinOS/plans/" + strings.ReplaceAll(branch, "/", "__") + ".json"
}

// storeDevPlan commits plan.json to the branch. A failure is returned, not
// swallowed: a plan that exists only in memory is exactly what this file is
// here to prevent — but the caller may still continue with the in-memory copy.
func storeDevPlan(devRepo, branch string, plan *DevPlan, msg string) error {
	dir, err := devRepoLocalDir(devRepo)
	if err != nil {
		return err
	}
	b, err := plan.Marshal()
	if err != nil {
		return err
	}
	// the dev branch keeps no plan: an older plan.json there is removed once
	if err := gitUseBranchFromRemote(dir, branch, devNewBranchBase(devRepo)); err == nil {
		if _, serr := os.Stat(dir + "/" + devPlanFile); serr == nil {
			if exec.Command("git", "-C", dir, "rm", "-q", "--", devPlanFile).Run() == nil {
				GitCommit(dir, "plan: moved to "+devStateBranch+" (conversations do not read the kernel's state)")
				if perr := devGitPush(dir, devRepo, branch, 20); perr != nil {
					log.Printf("dev_plan: plan.json not removed from %s: %v", branch, perr)
				}
			}
		}
	}
	if err := gitUseBranchFromRemote(dir, devStateBranch, devNewBranchBase(devRepo)); err != nil {
		return err
	}
	p := filepath.Join(dir, devStatePlanPath(branch))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		return err
	}
	GitCommit(dir, msg)
	return devGitPush(dir, devRepo, devStateBranch, 20)
}

// devPlanSave records the plan in memory and (best effort) on the branch.
func devPlanSave(repo, devRepo, branch string, plan *DevPlan, msg string) {
	plan.Holder = thisHolder(time.Now())
	devPlanMu.Lock()
	devPlanMem[devPlanKey(repo, branch)] = plan
	devPlanMu.Unlock()
	if devRepo == "" {
		return
	}
	if err := storeDevPlan(devRepo, branch, plan, msg); err != nil {
		log.Printf("dev_plan: %s plan NOT stored on %s (%s): %v — continuing with the in-memory plan", repo, branch, msg, err)
		devPlanMu.Lock()
		devPlanUnstored[devPlanKey(repo, branch)] = devPlanPending{devRepo, branch, plan, msg}
		devPlanMu.Unlock()
		return
	}
	devPlanMu.Lock()
	delete(devPlanUnstored, devPlanKey(repo, branch))
	devPlanMu.Unlock()
}

type devPlanPending struct {
	devRepo, branch string
	plan            *DevPlan
	msg             string
}

// devPlanUnstored: plans whose last store failed (11/04 09:35:45, 09:56:17), by key.
var devPlanUnstored = map[string]devPlanPending{}

// FlushDevPlans stores every plan whose last store failed, within d. Called when the
// program is interrupted, so a Ctrl+C does not throw away a state only held in memory.
func FlushDevPlans(d time.Duration) int {
	devPlanMu.Lock()
	var todo []devPlanPending
	for _, p := range devPlanUnstored {
		todo = append(todo, p)
	}
	devPlanMu.Unlock()
	done := make(chan int, 1)
	go func() {
		n := 0
		for _, p := range todo {
			if err := storeDevPlan(p.devRepo, p.branch, p.plan, p.msg+" (stored at exit)"); err == nil {
				n++
			} else {
				log.Printf("dev_plan: at exit, plan for %s still NOT stored: %v", p.branch, err)
			}
		}
		done <- n
	}()
	select {
	case n := <-done:
		return n
	case <-time.After(d):
		log.Printf("dev_plan: at exit, storing %d plan(s) did not finish within %s", len(todo), d)
		return 0
	}
}

// ---- getting the plan -----------------------------------------------------------

// dev_get_plan returns the plan for this run. It plans ONCE: a plan found in
// memory or on the branch is reused (and reconciled with the current theory);
// the planner conversation runs only when there is none.
func dev_get_plan(pid int64, repo, refSHA, theory, branch string) *DevPlan {
	sections := dev_extract_file_sections(theory)
	mods := devModulesFromSections(sections)
	maxBytes, maxModules := devUnitBudget()
	size := map[string]int{}
	for _, m := range mods {
		size[m.Name] = m.Bytes
	}
	devRepo := ""
	if drs := GetDevRepos(); len(drs) > 0 {
		devRepo = drs[0]
	}

	var plan *DevPlan
	devPlanMu.Lock()
	plan = devPlanMem[devPlanKey(repo, branch)]
	devPlanMu.Unlock()
	if plan == nil && devRepo != "" {
		p, err := loadDevPlanFromBranch(devRepo, branch)
		if err != nil {
			log.Printf("dev_plan: %s could not read plan.json from %s: %v", repo, branch, err)
		} else if p != nil && p.Ref == repo {
			plan = p
			log.Printf("dev_plan: %s loaded stored plan from %s (%d leaves)", repo, branch, len(p.Leaves()))
		}
	}

	if plan != nil {
		added, changed := plan.Reconcile(refSHA, mods)
		if len(added) > 0 {
			groups, _ := rebalanceGroups([][]string{added}, size, maxBytes, maxModules)
			plan.addGroups(groups, "added after theory changed")
			log.Printf("dev_plan: %s %d module(s) new since the stored plan → %d new unit(s); existing units untouched", repo, len(added), len(groups))
			changed = true
		}
		if changed {
			devPlanSave(repo, devRepo, branch, plan, "plan: reconcile with current theory")
		} else {
			devPlanMu.Lock()
			devPlanMem[devPlanKey(repo, branch)] = plan
			devPlanMu.Unlock()
		}
		log.Printf("dev_plan: %s reusing plan (NOT re-planning)\n%s", repo, plan.Summary())
		return plan
	}

	// no plan anywhere: plan once
	var groups [][]string
	if len(mods) <= maxModules && devTotalBytes(mods) <= maxBytes {
		names := make([]string, 0, len(mods))
		for _, m := range mods {
			names = append(names, m.Name)
		}
		groups = [][]string{names}
		log.Printf("dev_plan: %s %d modules fit one unit", repo, len(mods))
	} else {
		groups = dev_run_planner(pid, repo, mods, branch)
	}
	groups, oversize := rebalanceGroups(groups, size, maxBytes, maxModules)
	plan = newDevPlan(repo, refSHA, mods, groups, "initial plan")
	log.Printf("dev_plan: %s planned %d modules into %d units (%d single module(s) over budget, split below module level when reached)\n%s",
		repo, len(mods), len(groups), len(oversize), plan.Summary())
	devPlanSave(repo, devRepo, branch, plan, "plan: initial")
	return plan
}

func devTotalBytes(mods []DevModule) int {
	t := 0
	for _, m := range mods {
		t += m.Bytes
	}
	return t
}

// inserted into the shell for the planner: %[1]s the branch
const devPlannerWhereFmt = "分支 %[1]s 上的 .einsteinOS/theory.md"

// %[1]d modules, %[2]d bytes of theory
const devPlannerWhatFmt = "理论有 %[1]d 个 module，共 %[2]d bytes"

// the module list and the kernel's contract with the planner, as facts: %[1]d entries,
// %[2]s the list, %[3]d/%[4]d the limits the kernel cuts a unit to
const devPlannerContentFmt = "[MODULES] %[1]d entries, each a ## MODULE section of the theory\n%[2]s" +
	"a unit over %[3]d bytes of theory or %[4]d modules is cut by the kernel; a module the output does not name becomes a unit of its own.\n" +
	"[UNITS] the kernel reads lines 'unit: <module names from the list>', one unit per line.\n"

// dev_run_planner runs the planner conversation on the module list and returns
// groups of canonical module names, with anything unmatched or unclaimed
// appended as extra groups (never dropped, never one giant unit).
func dev_run_planner(pid int64, repo string, mods []DevModule, branch string) [][]string {
	var list strings.Builder
	for i, m := range mods {
		list.WriteString(fmt.Sprintf("  %d. %s (%d bytes)\n", i+1, m.Name, m.Bytes))
	}
	maxBytes, maxModules := devUnitBudget()
	content := fmt.Sprintf(devPlannerContentFmt, len(mods), list.String(), maxBytes, maxModules) + DoneInstruction()
	prompt := Plain(fmt.Sprintf(devPlannerWhereFmt, branch), fmt.Sprintf(devPlannerWhatFmt, len(mods), devTotalBytes(mods)), content)

	out := devPlannerRunner(pid, repo, prompt, "dev_planner")
	log.Printf("dev_plan: %s planner returned %d bytes", repo, len(out))
	groups, unmatched, unclaimed := parseDevPlanOutput(out, mods)
	if len(unmatched) > 0 {
		log.Printf("dev_plan: %s planner named %d module(s) that are not in the theory (ignored): %v", repo, len(unmatched), truncStr(strings.Join(unmatched, ", "), 300))
	}
	if len(groups) == 0 {
		log.Printf("dev_plan: %s planner output unusable, grouping by name order within the budget", repo)
		names := make([]string, 0, len(mods))
		for _, m := range mods {
			names = append(names, m.Name)
		}
		return [][]string{names} // rebalanceGroups cuts it to fit
	}
	if len(unclaimed) > 0 {
		log.Printf("dev_plan: %s %d module(s) the planner did not place → extra unit(s)", repo, len(unclaimed))
		groups = append(groups, unclaimed)
	}
	return groups
}

// ---- splitting a node ---------------------------------------------------------------

var devIdentRe = regexp.MustCompile(`(?m)^\s*(?:private\s+|protected\s+|noncomputable\s+)*(?:theorem|lemma|def|abbrev|structure|inductive|instance|axiom)\s+([A-Za-z0-9_.']+)`)

// devModuleIdents lists the named items (theorems, defs, structures…) of a
// module's theory text, in order. They are the grain a module can be split by.
func devModuleIdents(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range devIdentRe.FindAllStringSubmatch(text, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	return out
}

// dev_node_needs_split is the kernel's trigger — numbers, not a judgement:
// too many bytes or modules for one session, or the unit already used up its
// fix attempts.
func dev_node_needs_split(p *DevPlan, n DevPlanNode) (bool, string) {
	maxBytes, maxModules := devUnitBudget()
	if b := p.UnitTheoryBytes(n); n.Scope == "" && b > maxBytes {
		return true, fmt.Sprintf("theory %d bytes > budget %d", b, maxBytes)
	}
	if len(n.Modules) > maxModules {
		return true, fmt.Sprintf("%d modules > budget %d", len(n.Modules), maxModules)
	}
	if p.FixAttempts[n.ID] >= DevMaxFixAttempts {
		return true, fmt.Sprintf("%d fix attempts used", p.FixAttempts[n.ID])
	}
	return false, ""
}

// dev_split_node splits one node of the plan into children, by asking a planner
// conversation HOW. A node with several modules is regrouped by module; a node
// that is a single module is split below module level, by theorem group. If the
// planner gives nothing usable the kernel bisects deterministically — a node
// that must split is never left whole just because the planner failed.
// Returns the children (nil when the node cannot be split at all).
func dev_split_node(pid int64, p *DevPlan, nodeID, repo, devRepo, branch, theory, reason string) []DevPlanNode {
	n := p.node(nodeID)
	if n == nil {
		return nil
	}
	node := *n
	sections := dev_extract_file_sections(theory)
	text := map[string]string{}
	for _, s := range sections {
		text[strings.TrimSpace(s.path)] = s.content
	}

	var groups [][]string
	var scopes []string

	if len(node.Modules) > 1 {
		mods := make([]DevModule, 0, len(node.Modules))
		for _, m := range node.Modules {
			mods = append(mods, p.Modules[m])
		}
		var list strings.Builder
		for _, m := range mods {
			list.WriteString(fmt.Sprintf("  %s (%d bytes)\n", m.Name, m.Bytes))
		}
		prompt := Plain(fmt.Sprintf(devSplitWhereFmt, node.ID, branch), fmt.Sprintf(devSplitWhatFmt, len(mods), reason), fmt.Sprintf(devSplitContentFmt, list.String())+DoneInstruction())
		out := devPlannerRunner(pid, repo, prompt, "dev_planner")
		g, _, unclaimed := parseDevPlanOutput(out, mods)
		if len(unclaimed) > 0 && len(g) > 0 {
			g = append(g, unclaimed)
		}
		groups = g
		if len(groups) < 2 {
			groups = bisectModules(node.Modules, p)
		}
	} else {
		name := node.Modules[0]
		body := text[name]
		idents := restrictToScope(devModuleIdents(body), node.Scope)
		if len(idents) < 4 {
			log.Printf("dev_plan: %s node %s (%s) has %d named items — too few to split below module level", repo, node.ID, name, len(idents))
			return nil
		}
		prompt := Plain(fmt.Sprintf(devItemSplitWhereFmt, name, branch), fmt.Sprintf(devItemSplitWhatFmt, len(body), len(idents), reason), fmt.Sprintf(devItemSplitContentFmt, "  "+strings.Join(idents, "\n  ")+"\n")+DoneInstruction())
		out := devPlannerRunner(pid, repo, prompt, "dev_planner")
		gs := parseItemGroups(out, idents)
		if len(gs) < 2 {
			gs = bisectIdents(idents)
		}
		for _, g := range gs {
			groups = append(groups, []string{name})
			scopes = append(scopes, "items: "+strings.Join(g, ", "))
		}
	}

	kids := p.Split(nodeID, groups, scopes, reason)
	if kids == nil {
		return nil
	}
	log.Printf("dev_plan: %s node %s split into %d (%s)", repo, nodeID, len(kids), reason)
	devPlanSave(repo, devRepo, branch, p, fmt.Sprintf("plan: split %s (%s)", nodeID, truncStr(reason, 60)))
	return kids
}

// inserted into the shell when a unit is split: %[1]s the unit, %[2]s the branch
const devSplitWhereFmt = "unit %[1]s 在分支 %[2]s 上的理论"

// %[1]d modules, %[2]s why it is split (measured)
const devSplitWhatFmt = "它有 %[1]d 个 module，%[2]s"

// %[1]s the modules; the line the kernel reads, and what it does with what is not named
const devSplitContentFmt = "[MODULES]\n%[1]s[UNITS] the kernel reads lines 'unit: <module names from the list>', one unit per line; a module no line names becomes a unit of its own, and fewer than two units are cut in half by the kernel.\n"

// inserted when one module is split by its items: %[1]s the module, %[2]s the branch
const devItemSplitWhereFmt = "module %[1]s 在分支 %[2]s 上的理论"

// %[1]d bytes of theory, %[2]d items, %[3]s why (measured)
const devItemSplitWhatFmt = "它有 %[1]d bytes 理论、%[2]d 个 item，%[3]s"

// %[1]s the items; the line the kernel reads
const devItemSplitContentFmt = "[ITEMS]\n%[1]s[GROUPS] the kernel reads lines 'group: <item names from the list>', one group per line; fewer than two groups are cut in half by the kernel.\n"

// restrictToScope keeps only the items a scoped node is responsible for, so a
// scoped node that must split again splits ITS items, not the whole module's.
func restrictToScope(idents []string, scope string) []string {
	if !strings.HasPrefix(scope, "items: ") {
		return idents
	}
	in := map[string]bool{}
	for _, f := range strings.Split(strings.TrimPrefix(scope, "items: "), ",") {
		in[strings.TrimSpace(f)] = true
	}
	var out []string
	for _, id := range idents {
		if in[id] {
			out = append(out, id)
		}
	}
	return out
}

// bisectModules cuts a node's modules into two halves by bytes.
func bisectModules(mods []string, p *DevPlan) [][]string {
	total := 0
	for _, m := range mods {
		total += p.Modules[m].Bytes
	}
	var a, b []string
	acc := 0
	for _, m := range mods {
		if acc*2 < total && len(a) < len(mods)-1 {
			a = append(a, m)
			acc += p.Modules[m].Bytes
		} else {
			b = append(b, m)
		}
	}
	return [][]string{a, b}
}

func bisectIdents(ids []string) [][]string {
	h := len(ids) / 2
	return [][]string{append([]string(nil), ids[:h]...), append([]string(nil), ids[h:]...)}
}

// parseItemGroups reads `group: a, b, c` lines, keeping only known items, each
// once; items nobody claimed go to the last group.
func parseItemGroups(out string, idents []string) [][]string {
	known := map[string]bool{}
	for _, id := range idents {
		known[id] = true
	}
	claimed := map[string]bool{}
	var groups [][]string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(strings.ToLower(line), "group:") {
			continue
		}
		var g []string
		for _, f := range strings.Split(line[len("group:"):], ",") {
			f = strings.Trim(strings.TrimSpace(f), "`*")
			if known[f] && !claimed[f] {
				claimed[f] = true
				g = append(g, f)
			}
		}
		if len(g) > 0 {
			groups = append(groups, g)
		}
	}
	if len(groups) == 0 {
		return nil
	}
	var rest []string
	for _, id := range idents {
		if !claimed[id] {
			rest = append(rest, id)
		}
	}
	if len(rest) > 0 {
		last := len(groups) - 1
		groups[last] = append(groups[last], rest...)
	}
	// keep every group's items in theory order
	pos := map[string]int{}
	for i, id := range idents {
		pos[id] = i
	}
	for _, g := range groups {
		sort.SliceStable(g, func(i, j int) bool { return pos[g[i]] < pos[g[j]] })
	}
	return groups
}
