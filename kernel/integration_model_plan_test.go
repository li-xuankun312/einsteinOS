package kernel

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestThePlannerIsAskedOnceForWhatItIsGiven(t *testing.T) {
	old := devPlannerRunner
	defer func() { devPlannerRunner = old }()
	asked := 0
	var prompt string
	devPlannerRunner = func(_ int64, _, p, _ string) string { asked++; prompt = p; return "op: a u1 k\n" }
	ms := ModelShape{Dir: "/m", Config: map[string]any{"model_type": "x"}, Tensors: []ModelTensor{{Name: "a", Dtype: "BF16", Shape: []int64{2}}}}
	data := integrationModelData(ms, map[string][]string{"u1": {"k"}}, map[string][]string{"u1": {"src/k.cu"}})
	for _, w := range []string{"### u1\nkernels: k\nfrom: src/k.cu", "  model_type=\"x\"", "  a BF16 [2] ×1"} {
		if !strings.Contains(data, w) {
			t.Fatalf("missing %q in\n%s", w, data)
		}
	}
	plan := &DevPlan{}
	direct := func(f func()) { f() }
	out, fresh := askIntegrationModel(0, "r", plan, data, "theory", 1, 1, direct, func(string) bool { return true })
	if out != "op: a u1 k\n" || !fresh || asked != 1 || len(plan.IntegrationModel) != 1 {
		t.Fatalf("first ask: %q %v %d %v", out, fresh, asked, plan.IntegrationModel)
	}
	for _, w := range []string{"[ANSWER] the kernel reads lines", "'unused: <unit id>'", "integration_model.md"} {
		if !strings.Contains(prompt, w) {
			t.Fatalf("missing %q in the planner's prompt", w)
		}
	}
	// the same question again, also after a restart (the plan's store), is not asked again
	integrationModelMu.Lock()
	integrationModelMem = map[string]string{}
	integrationModelMu.Unlock()
	if out, fresh := askIntegrationModel(0, "r", plan, data, "theory", 1, 1, direct, func(string) bool { return true }); out != "op: a u1 k\n" || fresh || asked != 1 {
		t.Fatalf("asked again: %q %v %d", out, fresh, asked)
	}
	if _, _ = askIntegrationModel(0, "r", plan, data+"x", "theory", 1, 1, direct, func(string) bool { return true }); asked != 2 {
		t.Fatalf("other data was not asked: %d", asked)
	}
}

func TestThePlannersLinesAreCheckedAgainstWhatWasMeasured(t *testing.T) {
	ms := ModelShape{Tensors: []ModelTensor{
		{Name: "m.layers.0.linear_attn.in_proj.weight", Dtype: "BF16", Shape: []int64{8, 2}},
		{Name: "m.layers.0.mlp.experts.gate_up_proj", Dtype: "BF16", Shape: []int64{4, 8, 2}},
		{Name: "m.layers.0.self_attn.q_norm.weight", Dtype: "BF16", Shape: []int64{256}},
	}}
	perUnit := map[string][]string{"u_gdn": {"gdn_step_kernel", "gdn_conv_kernel"}, "u_moe": {"moe_combine_kernel"}}
	out := "here is the mapping:\n" +
		"op: m.layers.{i}.linear_attn.in_proj.weight u_gdn gdn_step_kernel\n" +
		"- `op: m.layers.{i}.mlp.experts.gate_up_proj u_moe moe_combine_kernel`\n" +
		"op: m.layers.{i}.mlp.experts.gate_up_proj u_moe not_a_kernel\n" +
		"op: m.layers.{i}.nope.weight u_gdn gdn_step_kernel\n" +
		"op: m.layers.{i}.linear_attn.in_proj.weight u_none gdn_step_kernel\n" +
		"missing: m.layers.{i}.self_attn.q_norm.weight per-head RMSNorm of q before rope\n" +
		"missing: m.layers.{i}.other.weight something\n"
	p := parseIntegrationModel(out, ms, perUnit)
	if len(p.Ops) != 3 {
		t.Fatalf("want 2 ops and 1 missing, got %+v", p.Ops)
	}
	blk := p.Block()
	for _, w := range []string{"2 tensor-group use(s) by a unit's kernel, 1 by none",
		"  m.layers.{i}.linear_attn.in_proj.weight: u_gdn gdn_step_kernel\n",
		"  m.layers.{i}.mlp.experts.gate_up_proj: u_moe moe_combine_kernel\n",
		"  m.layers.{i}.self_attn.q_norm.weight: no unit — per-head RMSNorm of q before rope\n"} {
		if !strings.Contains(blk, w) {
			t.Fatalf("missing %q in\n%s", w, blk)
		}
	}
	if (IntegrationModelPlan{}).Block() != "" {
		t.Fatal("no answer should insert nothing")
	}
}

func TestUnitsTheModelDoesNotUseAreNotAskedOfTheEndToEndRun(t *testing.T) {
	ms := ModelShape{Tensors: []ModelTensor{{Name: "m.layers.0.linear_attn.in_proj.weight", Dtype: "BF16", Shape: []int64{8, 2}}}}
	perUnit := map[string][]string{"u_gdn": {"gdn_step_kernel"}, "u_hc": {"gr_mix_kernel"}, "u_ple": {"ple_kernel"}}
	p := parseIntegrationModel("op: m.layers.{i}.linear_attn.in_proj.weight u_gdn gdn_step_kernel\nunused: u_ple\nunused: u_hc\nunused: u_gdn\nunused: u_nope\n", ms, perUnit)
	if strings.Join(p.Unused, " ") != "u_hc u_ple" {
		t.Fatalf("unused: %v (a unit an op line uses, or one not in the data, is not unused)", p.Unused)
	}
	if !strings.Contains(p.Block(), "2 unit(s) whose kernels this model's forward does not need, so the end-to-end run is not asked to launch them: u_hc u_ple") {
		t.Fatalf("%s", p.Block())
	}
	if all := parseIntegrationModel("unused: u_gdn\nunused: u_hc\nunused: u_ple\n", ms, perUnit); all.Unused != nil {
		t.Fatalf("every unit unused: %v", all.Unused)
	}
	// the end-to-end gates ask only the used units' kernels
	integrationAnswersMu.Lock()
	integrationAnswers["uint_t"] = p
	integrationAnswersMu.Unlock()
	defer func() {
		integrationAnswersMu.Lock()
		delete(integrationAnswers, "uint_t")
		integrationAnswersMu.Unlock()
	}()
	br := EvalBenchRun{Bench: EvalBench{File: "e2e.sh"}, Kernels: []string{"gdn_step_kernel"}}
	full := perUnit
	used := map[string][]string{}
	for u, k := range full {
		if !hasString(p.Unused, u) {
			used[u] = k
		}
	}
	if k, _ := e2ePortGate(br, full); k != "integration_e2e_not_port" {
		t.Fatalf("every unit asked: %q", k)
	}
	if k, txt := e2ePortGate(br, used); k != "" {
		t.Fatalf("the used units' kernels ran: %q %s", k, txt)
	}
}

func TestThePartsOfTheProgramAreGivenWithTheSpawnLimits(t *testing.T) {
	p := parseIntegrationModel("part: loader: maps the safetensors shards and uploads each tensor\npart: : nothing\npart: gdn layers: linear attention with the gdn kernels\n", ModelShape{}, nil)
	if len(p.Parts) != 2 {
		t.Fatalf("%v", p.Parts)
	}
	pol := DefaultSpawnPolicy()
	blk := p.Block()
	for _, w := range []string{fmt.Sprintf("in the planner's 2 part(s) (the conversation commands start at most %d work conversations from this one, %d in its tree)", pol.MaxChildren, pol.MaxTree),
		"  loader: maps the safetensors shards and uploads each tensor\n", "  gdn layers: linear attention with the gdn kernels\n"} {
		if !strings.Contains(blk, w) {
			t.Fatalf("missing %q in\n%s", w, blk)
		}
	}
}

func TestTheAnswersCountsAreWhatWasTakenAndDropped(t *testing.T) {
	ms := ModelShape{Tensors: []ModelTensor{{Name: "m.0.w", Dtype: "BF16", Shape: []int64{2}}}}
	perUnit := map[string][]string{"u1": {"k1"}, "u2": {"k2"}}
	p := parseIntegrationModel("op: m.{i}.w u1 k1\nop: m.{i}.w u1 nope\nmissing: m.{i}.w x\nmissing: zz y\nunused: u2\nunused: u9\npart: a: b\npart: c\nnot a line\n", ms, perUnit)
	if got := p.counts(); got != "op 1, missing 1, unused 1 (u2), part 1, dropped 4" {
		t.Fatalf("%q", got)
	}
}

// 11/22 the integration conversation started none of the planner's parts: the kernel starts
// them under it, one work conversation each, as far as the spawn policy allows, once
func TestTheKernelStartsThePartsUnderTheIntegrationConversation(t *testing.T) {
	oldFork, oldID, oldWait, oldFinal := spawnForkFn, spawnConvID, spawnWaitFn, spawnFinal
	defer func() { spawnForkFn, spawnConvID, spawnWaitFn, spawnFinal = oldFork, oldID, oldWait, oldFinal }()
	var prompts []string
	next := int64(9000)
	spawnForkFn = func(role, prompt string) (int64, error) {
		if role != "spawn_work" {
			t.Fatalf("role %q", role)
		}
		prompts = append(prompts, prompt)
		next++
		return next, nil
	}
	spawnConvID = func(pid int64) string { return fmt.Sprintf("%08d-0000-0000-0000-000000000000", pid) }
	spawnWaitFn = func(int64) {}
	spawnFinal = func(int64) string { return "" }
	parent := "aaaabbbb-0000-0000-0000-00000000000f"
	RegisterConv(0, parent, "r", "dev_fix_5_uintegration_t", 44)
	parts := []string{"loader: maps the shards", "gdn layers: linear attention", "moe layers: experts"}
	got := startIntegrationParts("uintegration_t", parent, parts, "[MODEL — measured]\n", nil)
	if len(got) != 3 || len(prompts) != 3 {
		t.Fatalf("started %d (%d prompts)", len(got), len(prompts))
	}
	for i, p := range prompts {
		if !strings.Contains(p, "[SCOPE] "+parts[i]) || !strings.Contains(p, "[MODEL — measured]") {
			t.Fatalf("part %d's prompt:\n%s", i, p)
		}
	}
	if again := startIntegrationParts("uintegration_t", parent, parts, "[MODEL — measured]\n", nil); again != nil || len(prompts) != 3 {
		t.Fatalf("the same parts were started again: %v", again)
	}
	if none := startIntegrationParts("uintegration_t", "", []string{"x: y"}, "", nil); none != nil {
		t.Fatal("no parent, and parts started")
	}
}

// 11/22 14:09:43 the planner declined to answer in the kernel's lines, and its text was kept in
// plan.json as the answer and given back on every start
func TestAnAnswerTheKernelReadsNothingOfIsNotKept(t *testing.T) {
	old := devPlannerRunner
	defer func() { devPlannerRunner = old }()
	asked := 0
	refusal := "I can see what's happening here, and I want to be straightforward about it. I won't."
	devPlannerRunner = func(int64, string, string, string) string { asked++; return refusal }
	direct := func(f func()) { f() }
	takes := func(a string) bool { return strings.Contains(a, "op:") }
	plan := &DevPlan{}
	out, fresh := askIntegrationModel(0, "r", plan, "data-untaken", "t", 1, 1, direct, takes)
	if out != refusal || fresh || len(plan.IntegrationModel) != 0 || asked != 1 {
		t.Fatalf("%q fresh=%v plan=%v asked=%d", out, fresh, plan.IntegrationModel, asked)
	}
	// not asked again in this run
	if _, _ = askIntegrationModel(0, "r", plan, "data-untaken", "t", 1, 1, direct, takes); asked != 1 {
		t.Fatalf("asked again after a declined answer: %d", asked)
	}
	// one kept in plan.json before is dropped when read
	integrationModelMu.Lock()
	integrationModelMem = map[string]string{}
	integrationModelMu.Unlock()
	key := integrationModelKey("data-untaken", "t")
	plan.IntegrationModel = map[string]string{key: refusal}
	devPlannerRunner = func(int64, string, string, string) string { asked++; return "op: a u k\n" }
	out, fresh = askIntegrationModel(0, "r", plan, "data-untaken", "t", 1, 1, direct, takes)
	if out != "op: a u k\n" || !fresh || asked != 2 || plan.IntegrationModel[key] != "op: a u k\n" {
		t.Fatalf("the stored refusal was used: %q fresh=%v asked=%d plan=%v", out, fresh, asked, plan.IntegrationModel)
	}
	if got := firstSentence(refusal); got != "I can see what's happening here, and I want to be straightforward about it" {
		t.Fatalf("%q", got)
	}
}

// 11/23 01:53:37 six parts were started at once beside the integration conversation and at
// 02:19:23 the server refused one for the account's concurrency: parts run at most
// integrationPartsAtOnce at once, the next started when one ends, an errored one started again
func TestThePartsRunAFewAtOnceAndAnErroredOneAgain(t *testing.T) {
	oldFork, oldID, oldWait, oldFinal, oldAt, oldPoll := spawnForkFn, spawnConvID, spawnWaitFn, spawnFinal, integrationPartsAtOnce, integrationPartsPoll
	defer func() {
		spawnForkFn, spawnConvID, spawnWaitFn, spawnFinal, integrationPartsAtOnce, integrationPartsPoll = oldFork, oldID, oldWait, oldFinal, oldAt, oldPoll
	}()
	integrationPartsAtOnce = func() int { return 2 }
	integrationPartsPoll = 10 * time.Millisecond
	var mu sync.Mutex
	var started []string
	release := map[int64]chan string{}
	next := int64(9100)
	spawnForkFn = func(role, prompt string) (int64, error) {
		mu.Lock()
		defer mu.Unlock()
		next++
		for _, p := range []string{"embed", "layer", "head"} {
			if strings.Contains(prompt, "[SCOPE] "+p+":") {
				started = append(started, p)
			}
		}
		release[next] = make(chan string, 1)
		return next, nil
	}
	spawnConvID = func(pid int64) string { return fmt.Sprintf("%08d-0000-0000-0000-00000000000a", pid) }
	finals := map[int64]string{}
	spawnWaitFn = func(pid int64) {
		mu.Lock()
		ch := release[pid]
		mu.Unlock()
		out := <-ch
		mu.Lock()
		finals[pid] = out
		mu.Unlock()
	}
	spawnFinal = func(pid int64) string { mu.Lock(); defer mu.Unlock(); return finals[pid] }
	parent := "aaaabbbb-0000-0000-0000-0000000000a1"
	RegisterConv(0, parent, "r", "dev_fix_7_uintegration_q", 44)
	got := startIntegrationParts("uintegration_q", parent, []string{"embed: a", "layer: b", "head: c"}, "body\n", nil)
	if len(got) != 2 {
		t.Fatalf("started at once: %d", len(got))
	}
	snapshot := func() string { mu.Lock(); defer mu.Unlock(); return strings.Join(started, " ") }
	time.Sleep(50 * time.Millisecond)
	if s := snapshot(); s != "embed layer" {
		t.Fatalf("a third part started with two running: %s", s)
	}
	mu.Lock()
	release[9101] <- "[Error] {\"type\":\"error\"}" // embed ended with an error
	mu.Unlock()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && snapshot() != "embed layer head" {
		time.Sleep(10 * time.Millisecond)
	}
	if s := snapshot(); s != "embed layer head" {
		t.Fatalf("the next part was not started when one ended: %s", s)
	}
	mu.Lock()
	release[9102] <- "done" // layer ended
	mu.Unlock()
	for time.Now().Before(deadline) && snapshot() != "embed layer head embed" {
		time.Sleep(10 * time.Millisecond)
	}
	if s := snapshot(); s != "embed layer head embed" {
		t.Fatalf("the errored part was not started again: %s", s)
	}
	mu.Lock()
	for _, ch := range release {
		select {
		case ch <- "done":
		default:
		}
	}
	mu.Unlock()
}

// 11/23 06:29:25 the part 8f60a081 ended with an error and was not started again: its text ends
// with the error, it does not begin with it
func TestAConversationsErrorIsReadFromTheEndOfItsText(t *testing.T) {
	out := "I read the cache's header and the slot arena. Next I…\n[Error] {\"type\":\"error\",\"error\":{\"type\":\"api_error\",\"message\":\"Internal server error\"}}"
	if why := conversationError(out); !strings.HasPrefix(why, "[Error] {\"type\":\"error\"") {
		t.Fatalf("%q", why)
	}
	if why := conversationError("done: the sampler's tests pass"); why != "" {
		t.Fatalf("%q", why)
	}
	if why := conversationError("worked\n[API Error] Post \"…/completion\": status 502"); !strings.HasPrefix(why, "[API Error]") {
		t.Fatalf("%q", why)
	}
	// 12/03 19:03:52 the part 558d3e1d ended moved off its model for a refusal
	if why := conversationError(ModelDowngradeMarker + " the server switched this conversation from claude-opus-5-5 to claude-opus-5"); !strings.HasPrefix(why, ModelDowngradeMarker) {
		t.Fatalf("%q", why)
	}
}

// 11/23 06:29:35 the queued parts were refused "this conversation already started 6 (limit 6)":
// the parts the kernel starts are bounded by how many run at once, not by the six children a
// conversation may start itself
func TestMoreThanSixPartsStartOneAfterAnother(t *testing.T) {
	oldFork, oldID, oldWait, oldFinal, oldAt, oldPoll := spawnForkFn, spawnConvID, spawnWaitFn, spawnFinal, integrationPartsAtOnce, integrationPartsPoll
	defer func() {
		spawnForkFn, spawnConvID, spawnWaitFn, spawnFinal, integrationPartsAtOnce, integrationPartsPoll = oldFork, oldID, oldWait, oldFinal, oldAt, oldPoll
	}()
	integrationPartsAtOnce = func() int { return 6 }
	integrationPartsPoll = 10 * time.Millisecond
	var mu sync.Mutex
	started := 0
	next := int64(9300)
	spawnForkFn = func(role, prompt string) (int64, error) {
		mu.Lock()
		defer mu.Unlock()
		next++
		started++
		return next, nil
	}
	spawnConvID = func(pid int64) string { return fmt.Sprintf("%08d-0000-0000-0000-00000000000b", pid) }
	spawnWaitFn = func(int64) {} // each part ends at once
	spawnFinal = func(int64) string { return "done" }
	parent := "aaaabbbb-0000-0000-0000-0000000000b1"
	RegisterConv(0, parent, "r", "dev_fix_7_uintegration_r", 44)
	var parts []string
	for i := 0; i < 10; i++ {
		parts = append(parts, fmt.Sprintf("p%d: part %d", i, i))
	}
	startIntegrationParts("uintegration_r", parent, parts, "body\n", nil)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := started
		mu.Unlock()
		if n == 10 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	t.Fatalf("%d of 10 parts started", started)
}

// 11/23 the planner was asked once at 01:53; the verifications after it never reached it: its
// data carries the integration unit's last verification and its own previous answer, and the
// answer it gives is the one the next question carries
func TestThePlannerIsToldTheLastVerificationAndItsPreviousAnswer(t *testing.T) {
	fb := integrationFeedback(DevFailure{Kind: "integration_direction_closed", Text: "the processes of e2e.sh are the direction python3.10 pytools/e2e_infer.py [port], closed"}, "op: a u k\npart: loader: reads the shards")
	for _, w := range []string{"## the integration unit's last verification", "gate: integration_direction_closed", "pytools/e2e_infer.py [port], closed", "## the previous answer to this question", "op: a u k"} {
		if !strings.Contains(fb, w) {
			t.Fatalf("missing %q in\n%s", w, fb)
		}
	}
	if integrationFeedback(DevFailure{}, "") != "" {
		t.Fatal("nothing to tell, and something told")
	}
	old := devPlannerRunner
	defer func() { devPlannerRunner = old }()
	devPlannerRunner = func(int64, string, string, string) string { return "op: a u k\n" }
	plan := &DevPlan{}
	direct := func(f func()) { f() }
	takes := func(a string) bool { return strings.Contains(a, "op:") }
	askIntegrationModel(0, "r", plan, "data-feedback-1", "t", 1, 1, direct, takes)
	if plan.IntegrationModelLast == "" || plan.IntegrationModel[plan.IntegrationModelLast] != "op: a u k\n" {
		t.Fatalf("the answer read is not the last: %q %v", plan.IntegrationModelLast, plan.IntegrationModel)
	}
}

// 11/23 the six parts shared one mirror with no file of their own and undid one another's
// edits: the planner names each part's files, the kernel checks them against the tree, and
// each part's conversation is given its own and the others'
func TestEachPartIsGivenItsOwnFilesAndTheOthers(t *testing.T) {
	tree := t.TempDir()
	for _, f := range []string{"src/rt/embed_head.cpp", "include/baloon/rt_native.hpp", "src/kernels/gpu/gdn_layer.cu"} {
		os.MkdirAll(filepath.Join(tree, filepath.Dir(f)), 0o755)
		os.WriteFile(filepath.Join(tree, f), []byte("x"), 0o644)
	}
	files, has := integrationTreeFiles(tree)
	for _, w := range []string{"  include/baloon/rt_native.hpp\n", "  src/kernels/gpu/gdn_layer.cu\n"} {
		if !strings.Contains(files, w) {
			t.Fatalf("missing %q in\n%s", w, files)
		}
	}
	if !has("src/rt/embed_head.cpp") || !has("src/rt/new_file.cpp") || has("nowhere/x.cpp") {
		t.Fatal("a path of the tree, a new file in a directory it has, and a path it does not have")
	}
	out := "part: embed: gathers the rows\npart: gdn: the linear attention\n" +
		"partfile: embed src/rt/embed_head.cpp\n" +
		"partfile: embed include/baloon/rt_native.hpp\n" +
		"partfile: gdn src/kernels/gpu/gdn_layer.cu\n" +
		"partfile: gdn include/baloon/rt_native.hpp\n" + // the last namer keeps it
		"partfile: embed nowhere/x.cpp\n" + // the tree does not have it
		"partfile: head src/rt/embed_head.cpp\n" // no part named head
	p := parseIntegrationModelIn(out, ModelShape{}, nil, has)
	if strings.Join(p.PartFiles["embed"], " ") != "src/rt/embed_head.cpp" {
		t.Fatalf("embed's files: %v", p.PartFiles["embed"])
	}
	if strings.Join(p.PartFiles["gdn"], " ") != "include/baloon/rt_native.hpp src/kernels/gpu/gdn_layer.cu" {
		t.Fatalf("gdn's files: %v", p.PartFiles["gdn"])
	}
	if _, ok := p.PartFiles["head"]; ok {
		t.Fatal("files of a part the answer does not name are no part's")
	}
	if p.Dropped != 2 {
		t.Fatalf("dropped %d", p.Dropped)
	}
	blk := partFilesBlock("gdn: the linear attention", p.PartFiles)
	for _, w := range []string{"this part writes these 2 file(s):\n  include/baloon/rt_native.hpp\n  src/kernels/gpu/gdn_layer.cu\n",
		"the other parts write these 1 file(s), which this part does not write:\n  src/rt/embed_head.cpp (embed)\n"} {
		if !strings.Contains(blk, w) {
			t.Fatalf("missing %q in\n%s", w, blk)
		}
	}
	if partFilesBlock("x: y", nil) != "" {
		t.Fatal("no files named, and a block given")
	}
}

// a part that writes a file of another part is measured from the mirror, not asked of it
func TestAPartWritingAnothersFileIsMeasured(t *testing.T) {
	mirror := t.TempDir()
	put := func(p, s string) {
		os.MkdirAll(filepath.Join(mirror, filepath.Dir(p)), 0o755)
		os.WriteFile(filepath.Join(mirror, p), []byte(s), 0o644)
	}
	put("src/rt/embed_head.cpp", "v1")
	put("src/kernels/gpu/gdn_layer.cu", "v1")
	files := map[string][]string{"embed": {"src/rt/embed_head.cpp"}, "gdn": {"src/kernels/gpu/gdn_layer.cu"}}
	notePartMirrorBase("uint_pf", mirror)
	defer func() {
		partMirrorMu.Lock()
		delete(partMirrorBase, "uint_pf")
		delete(partMirrorPath, "uint_pf")
		partMirrorMu.Unlock()
	}()
	if got := partWroteOthers("uint_pf", "gdn: the linear attention", files); len(got) != 0 {
		t.Fatalf("nothing written, and files reported: %v", got)
	}
	put("src/rt/embed_head.cpp", "v2 written by the gdn part")
	got := partWroteOthers("uint_pf", "gdn: the linear attention", files)
	if len(got) != 1 || got[0] != "src/rt/embed_head.cpp (embed)" {
		t.Fatalf("%v", got)
	}
	if own := partWroteOthers("uint_pf", "embed: gathers the rows", files); len(own) != 0 {
		t.Fatalf("a part's own file was taken for another's: %v", own)
	}
}

// 11/28 05:37:46 the integration's planner was told of the machine that mirrors tool calls, its
// services and Axle, could verify none of it from its sandbox and answered no line: it is asked
// under a role told nothing of the machine, whose tools run in its sandbox only
func TestTheIntegrationPlannerIsAskedAsAConversationThatReadsItsFiles(t *testing.T) {
	old := devPlannerRunner
	defer func() { devPlannerRunner = old }()
	var role string
	devPlannerRunner = func(_ int64, _, _, r string) string { role = r; return "op: a u1 k\n" }
	direct := func(f func()) { f() }
	askIntegrationModel(0, "r-role", &DevPlan{}, "data-role", "theory", 1, 1, direct, func(string) bool { return true })
	if role != RoleIntegrationPlanner || !RoleReadsItsFiles(role) || RoleReadsItsFiles("dev_planner") {
		t.Fatalf("%q", role)
	}
	if convKindForRole(role) != "plan" {
		t.Fatalf("%q", convKindForRole(role))
	}
}

// 11/28 05:39:14 the standing answer gave pytools/e2e_infer.py, the one program of a direction
// closed at 11/22 18:11, to the part embed: such a file is not given to its part, and said
func TestAPartfileThatIsAClosedDirectionsProgramIsNotGiven(t *testing.T) {
	book := &DirectionBook{Dirs: map[string]*DirectionStat{
		"python3.10 pytools/e2e_infer.py [port]":                                {ClosedAt: time.Date(2026, 11, 22, 18, 11, 0, 0, time.UTC)},
		"build/e2e_all_check [port] + python3.10 pytools/e2e_weights.py [port]": {ClosedAt: time.Date(2026, 11, 22, 7, 55, 0, 0, time.UTC)},
		"python3.10 pytools/e2e_port_check.py [port]":                           {},
	}}
	p := IntegrationModelPlan{PartFiles: map[string][]string{
		"embed":  {"pytools/e2e_infer.py", "tests/k39_integration/embed_parity.cu"},
		"runner": {"pytools/e2e_infer.py"},
		"loader": {"tests/k39_integration/e2e_all_check.cu", "pytools/e2e_port_check.py"},
	}}
	said := closedProgramPartFiles(&p, book)
	if len(said) != 2 || said[0] != "embed pytools/e2e_infer.py — the one program of the direction python3.10 pytools/e2e_infer.py [port], closed at 11/22 18:11" {
		t.Fatalf("%q", said)
	}
	if strings.Join(p.PartFiles["embed"], " ") != "tests/k39_integration/embed_parity.cu" || p.PartFiles["runner"] != nil || len(p.PartFiles["loader"]) != 2 {
		t.Fatalf("%v", p.PartFiles)
	}
}

// 11/28 13:04:43 none of the planner's 54 partfile lines was e2e.sh or tests/k39_integration/
// e2e_all_check.cu, the source of the program e2e.sh runs on the model: that is said, and a part
// given one of them leaves nothing to say
func TestNoPartWritingTheRunsFilesIsSaid(t *testing.T) {
	ws := t.TempDir()
	e2e := devE2EScript("uint")
	putTree(t, ws, map[string]string{
		e2e:                                      "# \"$BUILD/old_runner\" \"$MODEL_REAL\"\n\"$BUILD/gr_parity\"\n\"$BUILD/e2e_all_check\" \"$MODEL_REAL\" || true\n",
		"tests/k39_integration/e2e_all_check.cu": "int main() {}\n",
		"tests/k39_integration/gr_parity.cu":     "int main() {}\n",
		"tests/k39_integration/old_runner.cu":    "int main() {}\n",
	})
	files := map[string][]string{"gdn": {"src/ix_gdn.cu"}, "moe": {"tests/k39_integration/gr_parity.cu"}}
	want := "no part's files are " + e2e + " or the sources of the programs it runs on the model (tests/k39_integration/e2e_all_check.cu)"
	if got := runFilesNoPartWrites(ws, "uint", files); got != want {
		t.Fatalf("%q", got)
	}
	files["runner"] = []string{"tests/k39_integration/e2e_all_check.cu"}
	if got := runFilesNoPartWrites(ws, "uint", files); got != "" {
		t.Fatalf("%q", got)
	}
}

// 11/28 13:04:43 the planner gave src/ix_gdn.cu to gdn, every kernel of it a copy of
// pcd027bc02f's: such a file is said with its copies, one with a kernel of its own is not
func TestAPartFileOfCopiesIsSaid(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/pcd027bc02f.tsv": "src/kernels/cuda/gdn.cu\tgdn_step_kernel\tsrc/kernels/gpu/gdn_core.cu\tgdn_step_kernel\n",
		"src/kernels/gpu/gdn_core.cu":      "__global__ void gdn_step_kernel(float* s, int n) {}\n",
		"src/ix_gdn.cu":                    "__global__ void gdn_step_kernel(float* state, int cols) {}\n",
		"src/ix_mixed.cu":                  "__global__ void gdn_step_kernel(float* state, int cols) {}\n__global__ void own_kernel(int x) {}\n",
	})
	got := copiedPartFiles(ws, "uint", map[string][]string{"gdn": {"src/ix_gdn.cu", "src/ix_mixed.cu"}})
	if len(got) != 1 || got[0] != "gdn src/ix_gdn.cu: every __global__ kernel it defines has the name and the parameter types of a kernel another unit's port map ports into another file — src/ix_gdn.cu gdn_step_kernel — pcd027bc02f ports it into src/kernels/gpu/gdn_core.cu, both taking (float*, int)" {
		t.Fatalf("%q", got)
	}
	p := IntegrationModelPlan{Parts: []string{"gdn: x"}, Facts: got}
	if b := p.Block(); !strings.Contains(b, "### the parts' files, measured from the tree\n  gdn src/ix_gdn.cu") {
		t.Fatalf("%s", b)
	}
}

// 11/28 13:36:45 the unit's conversation took the call of rms_norm_bf16w_inplace, the launcher of
// pcd027bc02f's rms_norm_bf16w_inplace_kernel, out of e2e_all_check.cu: a name of a unit's kernel
// or launcher the program run on the model no longer has is said; other names are not
func TestACallTheProgramRunOnTheModelNoLongerMakesIsSaid(t *testing.T) {
	tip, mirror := t.TempDir(), t.TempDir()
	src := "tests/k39_integration/e2e_all_check.cu"
	e2e := devE2EScript("uint")
	putTree(t, tip, map[string]string{src: "int main() {\n  rms_norm_bf16w_inplace(x, w, 1, 2048, 1e-6f);\n  gdn_step_kernel<<<1,1>>>(s);\n  helper_thing();\n}\n"})
	putTree(t, mirror, map[string]string{
		src:                                "int main() {\n  // rms_norm_bf16w_inplace dropped\n  gdn_step_kernel<<<1,1>>>(s);\n}\n",
		e2e:                                "\"$BUILD/e2e_all_check\" \"$MODEL_REAL\"\n",
		".einsteinOS/port/pcd027bc02f.tsv": "src/kernels/cuda/elementwise.cu\trms_norm_bf16w_inplace_kernel\tsrc/kernels/gpu/ew_ops.cu\trms_norm_bf16w_inplace_kernel\nsrc/kernels/cuda/gdn.cu\tgdn_step_kernel\tsrc/kernels/gpu/gdn_core.cu\tgdn_step_kernel\n",
	})
	got := runCallsRemoved(tip, mirror, "uint")
	want := "\n[NAMES THE PROGRAMS E2E.SH RUNS ON THE MODEL NO LONGER CALL — measured against the tree the unit started from]\n" +
		src + " no longer names rms_norm_bf16w_inplace; pcd027bc02f ports rms_norm_bf16w_inplace_kernel\n"
	if got != want {
		t.Fatalf("%q", got)
	}
}

// 11/28 17:35:47 the call of rms_norm_bf16w_inplace had left e2e_all_check.cu in an earlier
// attempt, so the tree this one started from lacked it too: the names are measured against the
// last tree of the branch whose run reached the evaluation on the model
func TestACallGoneSinceTheLastEvaluatedTreeIsSaid(t *testing.T) {
	clone, mirror := t.TempDir(), t.TempDir()
	src := "tests/k39_integration/e2e_all_check.cu"
	git := func(args ...string) {
		if out, err := exec.Command("git", append([]string{"-C", clone, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	putTree(t, clone, map[string]string{src: "int main() { rms_norm_bf16w_inplace(x, w, 1, 2, 1e-6f); }\n"})
	git("init", "-q")
	git("add", "-A")
	git("commit", "-qm", "unit u: rejected at a done line, parked [compile=pass smoke=pass gate=integration_direction_closed]")
	putTree(t, clone, map[string]string{src: "int main() { }\n"})
	git("commit", "-qam", "unit u: rejected at a done line, parked [compile=pass smoke=pass gate=kernel_unported]")
	git("update-ref", "refs/remotes/origin/wip", "HEAD")
	putTree(t, mirror, map[string]string{
		src:                                "int main() { }\n",
		devE2EScript("uint"):               "\"$BUILD/e2e_all_check\" \"$MODEL_REAL\"\n",
		".einsteinOS/port/pcd027bc02f.tsv": "src/kernels/cuda/elementwise.cu\trms_norm_bf16w_inplace_kernel\tsrc/kernels/gpu/ew_ops.cu\trms_norm_bf16w_inplace_kernel\n",
	})
	if got := runCallsRemoved(clone, mirror, "uint"); got != "" {
		t.Fatalf("against the tree started from: %q", got)
	}
	got := runCallsRemovedSince(clone, mirror, "uint", "wip")
	if !strings.Contains(got, "measured against the last tree of the branch the unit started from whose run reached the evaluation on the model, ") ||
		!strings.Contains(got, "gate=integration_direction_closed)]\n"+src+" no longer names rms_norm_bf16w_inplace; pcd027bc02f ports rms_norm_bf16w_inplace_kernel\n") {
		t.Fatalf("%q", got)
	}
}

// 11/28 17:15:23 none of the parts' files was src/driver/generate_cli.cpp, the port's counterpart
// of the reference's src/program/generate.cpp main, which prints the reference's tok/s: said, and
// a program no port map has a counterpart of is said as that
func TestTheCounterpartOfTheReferencesRateProgramNoPartWritesIsSaid(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/ub25e8eba7f.tsv": "src/program/generate.cpp\tmain\tsrc/driver/generate_cli.cpp\tmain\n",
		".einsteinOS/port/u32f71e85a9.tsv": "src/program/generate.cpp\tmain\tsrc/driver/generate_cli.cpp\tmain\n",
	})
	progs := []RateProgram{{Target: "generate_driver", Sources: []string{"src/program/generate.cpp"}}, {Target: "device_runtime", Sources: []string{"src/core/concurrent_main.cpp"}}}
	got := rateCounterpartFacts(ws, progs, map[string][]string{"gdn": {"src/ix_gdn.cu"}})
	want := []string{
		"no part's files are src/driver/generate_cli.cpp, in the port the counterpart of the program of the theory's module generate_driver, which prints the rate it generates tokens at",
		"no port map gives a counterpart of the program of the theory's module device_runtime, which prints the rate it generates tokens at",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("%q", got)
	}
	if got := rateCounterpartFacts(ws, progs[:1], map[string][]string{"runner": {"src/driver/generate_cli.cpp"}}); len(got) != 0 {
		t.Fatalf("%q", got)
	}
}

// 11/29 12:05:31 the planner gave the previous answer's 8 parts and 54 partfile lines again,
// "read from the data": the previous answer it is given has no part or partfile line
func TestThePreviousAnswerIsGivenWithoutItsParts(t *testing.T) {
	prev := "op: a u1 k\nmissing: b x\npart: loader: reads\npartfile: loader src/x.cu\n  partfile: gdn src/ix_gdn.cu\nunused: u9\nEINSTEINOS_DONE"
	got := integrationFeedback(DevFailure{}, prev)
	if strings.Contains(got, "part:") || strings.Contains(got, "partfile") || !strings.Contains(got, "op: a u1 k\nmissing: b x\nunused: u9") {
		t.Fatalf("%s", got)
	}
	if integrationFeedback(DevFailure{}, "part: a: b\npartfile: a x") != "" {
		t.Fatal("an answer of parts alone was given")
	}
}

// 11/29 12:05:53 none of the parts' files was the counterpart of the reference's tok/s program and
// the plan was taken: such an answer is asked again once, with that measured, and the second
// answer is taken when the kernel reads it
func TestAnAnswerNoPartOfWhichWritesTheRateCounterpartIsAskedAgain(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/ub25e8eba7f.tsv": "src/program/generate.cpp\tmain\tsrc/driver/generate_cli.cpp\tmain\n",
		"src/driver/generate_cli.cpp":      "int main() {}\n",
	})
	progs := []RateProgram{{Target: "generate_driver", Sources: []string{"src/program/generate.cpp"}}}
	got := rateCounterpartAbsent(ws, progs, map[string][]string{"gdn": {"src/ix_gdn.cu"}})
	if len(got) != 1 || !strings.HasPrefix(got[0], "no part's files are src/driver/generate_cli.cpp") {
		t.Fatalf("%q", got)
	}
	if got := rateCounterpartAbsent(ws, progs, map[string][]string{"runner": {"src/driver/generate_cli.cpp"}}); got != nil {
		t.Fatalf("%q", got)
	}
	if got := rateCounterpartAbsent(ws, nil, map[string][]string{"gdn": {"x"}}); got != nil {
		t.Fatalf("%q", got)
	}
}

// 11/29 e2e.sh ran pytools/e2e_gen.py on the model and no longer build/e2e_all_check, which the
// last tree evaluated on the model ran: said, with what it runs now
func TestWhatE2EShNoLongerRunsOnTheModelIsSaid(t *testing.T) {
	clone, mirror := t.TempDir(), t.TempDir()
	e2e := devE2EScript("uint")
	git := func(args ...string) {
		if out, err := exec.Command("git", append([]string{"-C", clone, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	putTree(t, clone, map[string]string{e2e: "\"$BUILD/e2e_all_check\" \"$MODEL_REAL\" || true\npython3.10 \"$ROOT/pytools/e2e_infer.py\" \"$MODEL_REAL\"\n\"$BUILD/gr_parity\"\n"})
	git("init", "-q")
	git("add", "-A")
	git("commit", "-qm", "parked [compile=pass smoke=pass gate=integration_direction_closed]")
	git("update-ref", "refs/remotes/origin/wip", "HEAD")
	putTree(t, mirror, map[string]string{e2e: "# \"$BUILD/e2e_all_check\" \"$MODEL_REAL\"\npython3.10 \"$ROOT/pytools/e2e_gen.py\" \"$MODEL_REAL\" || true\n"})
	got := e2eModelRunsDropped(clone, mirror, "uint", "wip")
	if !strings.Contains(got, "gate=integration_direction_closed), the last tree") ||
		!strings.Contains(got, "it ran build/e2e_all_check pytools/e2e_infer.py and runs none of them now; it runs on the model now: pytools/e2e_gen.py\n") {
		t.Fatalf("%q", got)
	}
	if e2eModelRunsDropped(clone, mirror, "uint", "") != "" {
		t.Fatal("said without a branch")
	}
}

// 11/29 the theory's program modules bound layers by 48 and the model here has 40, and neither
// the planner nor the integration unit was given the one beside the other: both sides are given,
// a kernel module's and a numeral-only bound are not
func TestTheTheorysConstantsAreGivenBesideTheModelsConfig(t *testing.T) {
	theory := "## FILE: /o/SessionGraphs.lean\n/-!\n# MODULE: session_graphs\nSOURCES: src/core/session.cpp\n-/\ndef SLOTS : Nat := 4096\ntheorem gdnIndex_lt : ∀ l, l < 48 → l % 4 ≠ 3 → gdnIndex l < 36 := by\ntheorem x : 2560 < 2561 := by\n" +
		"## FILE: /o/Gdn.lean\n/-!\n# MODULE: gdn_recurrence\nSOURCES: src/kernels/cuda/gdn.cu\n-/\ntheorem y : ∀ h, h < 32 := by\n"
	ms := ModelShape{Config: map[string]any{"text_config": map[string]any{"num_hidden_layers": float64(40), "hidden_size": float64(2048), "rope_theta": float64(1e7)}}, Tensors: []ModelTensor{{Dtype: "BF16"}}}
	got := theoryModelConstants(theory, ms)
	want := "## the reference's model as the theory's program modules state it, beside this machine's model as its config.json says\n" +
		"  session_graphs: SLOTS = 4096; l < 48; gdnIndex l < 36\n" +
		"  this machine's model, config.json: hidden_size 2048, num_hidden_layers 40, dtypes BF16 ×1\n"
	if got != want {
		t.Fatalf("%q", got)
	}
}

// 11/29 the planner gave the BF16 expert tensors to u12d8dd5102's down_grouped_kernel, which takes
// 2-bit blobs: an op line whose 16-bit group goes to a kernel taking 8-bit data and no 16-bit data
// is said with its types; a BF16 kernel is not
func TestAnOpGivingA16BitGroupToAKernelOf8BitDataIsSaid(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/u12.tsv": "src/kernels/cuda/s2.cu\tdown_grouped_kernel\tsrc/cu/s2.cu\tdown_grouped_kernel\n",
		".einsteinOS/port/pcd.tsv": "src/kernels/cuda/bf16.cu\tbf16_gemv_warp_kernel\tsrc/gpu/bf16.cu\tbf16_gemv_warp_kernel\n",
		"src/cu/s2.cu":             "__global__ void down_grouped_kernel(const uint8_t* __restrict__ blobs, uint64_t stride, float* out) {}\n",
		"src/gpu/bf16.cu":          "__global__ void bf16_gemv_warp_kernel(const uint16_t* w, const uint8_t* mask, float* y) {}\n",
	})
	ms := ModelShape{Tensors: []ModelTensor{{Name: "m.layers.0.experts.down_proj", Dtype: "BF16"}, {Name: "m.layers.0.q_proj.weight", Dtype: "BF16"}, {Name: "m.layers.0.scales", Dtype: "U8"}}}
	ops := []IntegrationOp{{Group: "m.layers.{i}.experts.down_proj", Unit: "u12", Kernel: "down_grouped_kernel"}, {Group: "m.layers.{i}.q_proj.weight", Unit: "pcd", Kernel: "bf16_gemv_warp_kernel"}, {Group: "m.layers.{i}.scales", Unit: "u12", Kernel: "down_grouped_kernel"}}
	got := opWeightFormatFacts(ws, ms, ops)
	if len(got) != 1 || got[0] != "op m.layers.{i}.experts.down_proj (BF16) u12 down_grouped_kernel: src/cu/s2.cu down_grouped_kernel takes (const uint8_t*, uint64_t, float*) — a pointer to 8-bit data and none to 16-bit" {
		t.Fatalf("%q", got)
	}
}

// 11/29 the dev stage read the reference's source for these facts; now it reads the theory's program
// facts alone: the rate module's counterpart is found through its SOURCES and the port maps, and a
// reads fact is given with both modules' counterparts, no reference path or line in either
func TestTheDevStageReadsTheProgramFactsFromTheTheory(t *testing.T) {
	theory, _ := insertTheoryFacts(factsTheory, "c0", []string{"generate_driver"}, [][2]string{{"weight_loader", "canonical_quant_pack"}})
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/ub25e8eba7f.tsv": "src/program/generate.cpp\tmain\tsrc/driver/generate_cli.cpp\tmain\n",
		".einsteinOS/port/uf7.tsv":         "src/core/weights.cpp\tload\tsrc/core/weights.cpp\tload\n",
		".einsteinOS/port/p17.tsv":         "tools/ref_pack.py\tmain\tpytools/ref_packer.py\tmain\n",
	})
	progs := theoryRatePrograms(theory)
	if len(progs) != 1 || progs[0].Target != "generate_driver" {
		t.Fatalf("%+v", progs)
	}
	if got := rateCounterpartFacts(ws, progs, map[string][]string{"gdn": {"x"}}); len(got) != 1 || !strings.Contains(got[0], "src/driver/generate_cli.cpp, in the port the counterpart of the program of the theory's module generate_driver") {
		t.Fatalf("%q", got)
	}
	got := moduleReadsFacts(ws, theory)
	want := "the theory's module weight_loader reads the model from files the programs of module canonical_quant_pack write; in the port, weight_loader is src/core/weights.cpp and canonical_quant_pack is pytools/ref_packer.py"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("%q", got)
	}
	if theoryRatePrograms(factsTheory) != nil || moduleReadsFacts(ws, factsTheory) != nil {
		t.Fatal("facts said of a theory that holds none")
	}
}

// 11/29 20:14:29 the BF16 expert groups on the text path went to kernels taking 8-bit blobs and
// every missing group was off the text path; from 15:45 to 00:48 kernel_unported held 22
// verifications: such an op line is read as a missing line of the integration unit, one off the
// text path stays an op line, and a 16-bit kernel's op line is kept
func TestAnOpOnTheTextPathWhoseKernelCannotRead16BitIsAMissingLine(t *testing.T) {
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/u12.tsv": "src/kernels/cuda/s2.cu\tdown_grouped_kernel\tsrc/cu/s2.cu\tdown_grouped_kernel\n",
		".einsteinOS/port/pcd.tsv": "src/kernels/cuda/bf16.cu\tbf16_gemv_warp_kernel\tsrc/gpu/bf16.cu\tbf16_gemv_warp_kernel\n",
		"src/cu/s2.cu":             "__global__ void down_grouped_kernel(const uint8_t* __restrict__ blobs, uint64_t stride, float* out) {}\n",
		"src/gpu/bf16.cu":          "__global__ void bf16_gemv_warp_kernel(const uint16_t* w, const uint8_t* mask, float* y) {}\n",
	})
	ms := ModelShape{Config: map[string]any{"text_config": map[string]any{"num_hidden_layers": float64(2)}}, Tensors: []ModelTensor{
		{Name: "lm.layers.0.experts.down_proj", Dtype: "BF16"}, {Name: "lm.layers.1.experts.down_proj", Dtype: "BF16"},
		{Name: "lm.layers.0.q_proj.weight", Dtype: "BF16"}, {Name: "lm.layers.1.q_proj.weight", Dtype: "BF16"},
		{Name: "mtp.layers.0.experts.down_proj", Dtype: "BF16"},
	}}
	ops := []IntegrationOp{
		{Group: "lm.layers.{i}.experts.down_proj", Unit: "u12", Kernel: "down_grouped_kernel"},
		{Group: "lm.layers.{i}.q_proj.weight", Unit: "pcd", Kernel: "bf16_gemv_warp_kernel"},
		{Group: "mtp.layers.{i}.experts.down_proj", Unit: "u12", Kernel: "down_grouped_kernel"},
	}
	got, moved := opUnreadableAsMissing(ws, ms, ops)
	want := []IntegrationOp{
		{Group: "lm.layers.{i}.experts.down_proj", What: "the op line's u12 down_grouped_kernel (src/cu/s2.cu) takes (const uint8_t*, uint64_t, float*) — a pointer to 8-bit data and none to 16-bit"},
		ops[1], ops[2],
	}
	if len(moved) != 1 || moved[0].i != 0 || !reflect.DeepEqual(got, want) {
		t.Fatalf("%q %v", got, moved)
	}
	if ops[0].Unit != "u12" {
		t.Fatalf("the planner's ops were changed in place: %q", ops)
	}
}

// the same day's deadlock, through the gate: once the BF16 expert group's op line is read as a
// missing line, the unit's missing:<group> row for the kernel it wrote to read that group counts
func TestAMissingRowCountsForAGroupWhoseOpKernelCannotRead16Bit(t *testing.T) {
	e2eMeasuredForTest(t, "uint", true, []string{"moe_down_bf16_kernel"}, nil, nil, nil)
	ws := t.TempDir()
	putTree(t, ws, map[string]string{
		".einsteinOS/port/u12.tsv":  "src/kernels/cuda/s2.cu\tdown_grouped_kernel\tsrc/cu/s2.cu\tdown_grouped_kernel\n",
		"src/cu/s2.cu":              "__global__ void down_grouped_kernel(const uint8_t* blobs, uint64_t stride, float* out) {}\n",
		".einsteinOS/port/uint.tsv": "missing:lm.layers.{i}.experts.down_proj\tmoe\tsrc/kernels/gpu/moe_native.cu\tmoe_down_bf16_kernel\n",
	})
	ms := ModelShape{Config: map[string]any{"num_hidden_layers": float64(2)}, Tensors: []ModelTensor{{Name: "lm.layers.0.experts.down_proj", Dtype: "BF16"}, {Name: "lm.layers.1.experts.down_proj", Dtype: "BF16"}, {Name: "vis.blocks.0.qkv.weight", Dtype: "BF16"}}}
	ops := []IntegrationOp{{Group: "lm.layers.{i}.experts.down_proj", Unit: "u12", Kernel: "down_grouped_kernel"}, {Group: "vis.blocks.{i}.qkv.weight", What: "vit"}}
	before := IntegrationModelPlan{Ops: ops, GroupsOff: []string{"vis.blocks.{i}.qkv.weight"}}
	integrationAnswers["uint"] = before
	t.Cleanup(func() { delete(integrationAnswers, "uint") })
	if files, _ := integrationPortFiles(ws, "uint", readPortMap(ws, "uint")); files["src/kernels/gpu/moe_native.cu"] {
		t.Fatalf("counted before: %v", files)
	}
	after := before
	after.Ops, _ = opUnreadableAsMissing(ws, ms, ops)
	integrationAnswers["uint"] = after
	files, refused := integrationPortFiles(ws, "uint", readPortMap(ws, "uint"))
	if !files["src/kernels/gpu/moe_native.cu"] || len(refused) != 0 {
		t.Fatalf("%v %q", files, refused)
	}
}

// 11/30 08:10:27 layer_compose was refused for the account's concurrency and queued behind the
// four parts never started; the places freed at 08:20:27 and 08:24:42 went to them: a part
// refused for the account's concurrency is the next started
func TestAPartRefusedForConcurrencyIsStartedBeforeTheQueuedOnes(t *testing.T) {
	oldFork, oldID, oldWait, oldFinal, oldAt, oldPoll := spawnForkFn, spawnConvID, spawnWaitFn, spawnFinal, integrationPartsAtOnce, integrationPartsPoll
	defer func() {
		spawnForkFn, spawnConvID, spawnWaitFn, spawnFinal, integrationPartsAtOnce, integrationPartsPoll = oldFork, oldID, oldWait, oldFinal, oldAt, oldPoll
	}()
	integrationPartsAtOnce = func() int { return 1 }
	integrationPartsPoll = 10 * time.Millisecond
	var mu sync.Mutex
	var started []string
	next := int64(9400)
	spawnForkFn = func(role, prompt string) (int64, error) {
		mu.Lock()
		defer mu.Unlock()
		next++
		for _, p := range []string{"compose", "gdn", "attn"} {
			if strings.Contains(prompt, "[SCOPE] "+p+":") {
				started = append(started, p)
			}
		}
		return next, nil
	}
	spawnConvID = func(pid int64) string { return fmt.Sprintf("%08d-0000-0000-0000-00000000000c", pid) }
	spawnWaitFn = func(int64) {}
	spawnFinal = func(pid int64) string {
		if pid == 9401 {
			return "[Error] {\"type\":\"error\",\"error\":{\"type\":\"rate_limit_error\",\"code\":\"concurrent_limit_reached\"}}"
		}
		return "done"
	}
	parent := "aaaabbbb-0000-0000-0000-0000000000c1"
	RegisterConv(0, parent, "r", "dev_fix_13_uintegration_s", 44)
	startIntegrationParts("uintegration_s", parent, []string{"compose: a", "gdn: b", "attn: c"}, "body\n", nil)
	snapshot := func() string { mu.Lock(); defer mu.Unlock(); return strings.Join(started, " ") }
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && len(strings.Fields(snapshot())) < 4 {
		time.Sleep(10 * time.Millisecond)
	}
	if s := snapshot(); s != "compose compose gdn attn" {
		t.Fatalf("the refused part was not the next started: %s", s)
	}
}

// 11/30 07:43:51 six parts were started beside the integration conversation with no room
// measured, and at 08:10:27 the server refused one with seven running: the parts leave the
// integration conversation its place when no refusal has measured the room
func TestThePartsLeaveTheIntegrationConversationItsPlaceWithNoRoomMeasured(t *testing.T) {
	convRoomMu.Lock()
	oldRoom := convRoom
	convRoom = 0
	convRoomMu.Unlock()
	oldLoad := convRoomLoaded
	convRoomLoaded = true
	defer func() {
		convRoomMu.Lock()
		convRoom = oldRoom
		convRoomLoaded = oldLoad
		convRoomMu.Unlock()
	}()
	if got, want := integrationPartsAtOnce(), DefaultSpawnPolicy().MaxChildren-1; got != want {
		t.Fatalf("parts at once with no room measured: %d, want %d", got, want)
	}
}

// 11/30 08:20:27 the room widened while the parts ran, and the parts kept the number read when
// they were first started: how many run at once is read again each time one is started
func TestHowManyPartsRunAtOnceIsReadAgainAtEachStart(t *testing.T) {
	oldFork, oldID, oldWait, oldFinal, oldAt, oldPoll := spawnForkFn, spawnConvID, spawnWaitFn, spawnFinal, integrationPartsAtOnce, integrationPartsPoll
	defer func() {
		spawnForkFn, spawnConvID, spawnWaitFn, spawnFinal, integrationPartsAtOnce, integrationPartsPoll = oldFork, oldID, oldWait, oldFinal, oldAt, oldPoll
	}()
	var mu sync.Mutex
	room := 1
	integrationPartsAtOnce = func() int { mu.Lock(); defer mu.Unlock(); return room }
	integrationPartsPoll = 10 * time.Millisecond
	started := 0
	release := map[int64]chan struct{}{}
	next := int64(9500)
	spawnForkFn = func(role, prompt string) (int64, error) {
		mu.Lock()
		defer mu.Unlock()
		next++
		started++
		release[next] = make(chan struct{}, 1)
		return next, nil
	}
	spawnConvID = func(pid int64) string { return fmt.Sprintf("%08d-0000-0000-0000-00000000000d", pid) }
	spawnWaitFn = func(pid int64) { mu.Lock(); ch := release[pid]; mu.Unlock(); <-ch }
	spawnFinal = func(int64) string { return "done" }
	parent := "aaaabbbb-0000-0000-0000-0000000000d1"
	RegisterConv(0, parent, "r", "dev_fix_13_uintegration_t", 44)
	startIntegrationParts("uintegration_t", parent, []string{"a: 1", "b: 2", "c: 3"}, "body\n", nil)
	mu.Lock()
	room = 2
	release[9501] <- struct{}{}
	mu.Unlock()
	count := func() int { mu.Lock(); defer mu.Unlock(); return started }
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && count() < 3 {
		time.Sleep(10 * time.Millisecond)
	}
	if n := count(); n != 3 {
		t.Fatalf("the widened room was not used: %d started", n)
	}
	mu.Lock()
	for _, ch := range release {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	mu.Unlock()
}

// 11/30 07:43:51 gdn_recurrence, given src/ix_gdn.cu whose kernels kernel_copied held, was
// queued behind six parts: a part given a file of copies is started first
func TestAPartGivenAFileOfCopiesIsStartedFirst(t *testing.T) {
	files := map[string][]string{"gdn_recurrence": {"src/ix_gdn.cu"}, "session_graphs": {"src/core/session.cpp"}}
	facts := []string{fmt.Sprintf(copiedPartFileFmt, "gdn_recurrence", "src/ix_gdn.cu", "src/ix_gdn.cu gdn_l2_kernel — pcd027bc02f ports it into src/kernels/gpu/gdn_core.cu")}
	got := partsCopiesFirst([]string{"session_graphs: a", "weight_loader: b", "gdn_recurrence: c"}, files, facts)
	if strings.Join(got, "|") != "gdn_recurrence: c|session_graphs: a|weight_loader: b" {
		t.Fatalf("%q", got)
	}
}

// 11/30 10:08:49 the integration unit's conversation ended with its five parts running, and what
// guarded the mirror was unregistered with it: what is to be done when it ends waits for its parts
func TestWhatTheUnitsConversationLeavesWaitsForItsParts(t *testing.T) {
	done := 0
	partLive("uint_after", 1)
	partLive("uint_after", 1)
	afterIntegrationParts("uint_after", func() { done++ })
	partLive("uint_after", -1)
	if done != 0 {
		t.Fatal("done with a part running")
	}
	partLive("uint_after", -1)
	if done != 1 {
		t.Fatalf("not done once the parts ended: %d", done)
	}
	afterIntegrationParts("uint_after", func() { done++ })
	if done != 2 {
		t.Fatal("not done at once with no part running")
	}
	partLive("uint_after", 1)
	afterIntegrationParts("uint_after", func() { done++ })
	cancelAfterIntegrationParts("uint_after") // the unit's next conversation registered its own
	partLive("uint_after", -1)
	if done != 2 {
		t.Fatal("done after a new conversation registered")
	}
}

// 12/01 03:43:26 the planner's seven parts named none of the 27 groups of the model's text path,
// the answer before them leaving 5 named by none: an answer whose started parts leave more
// groups named by none than the last answer's is not taken
func TestAnAnswerNamingFewerGroupsThanTheLastIsNotTaken(t *testing.T) {
	ms := qwen36Shape()
	none := func(string) bool { return false }
	last := "part: layer_compose: input_layernorm → linear_attn or self_attn → post_attention_layernorm → shared_expert and experts\n" +
		"part: generate_driver: embed_tokens → 40 layers → norm → lm_head → sample\n"
	vague := "part: session_graphs: builds and runs the per-token 40-layer forward graph (GDN linear attention, full QSA, MoE with shared expert, gated residual, head)\n" +
		"part: generate_driver: autoregressive decode loop (embed→layers→head→sample)\n"
	more, now, was := moreUnclaimed(ms, nil, none, vague, last)
	if !more || now <= was {
		t.Fatalf("%v %d %d", more, now, was)
	}
	if more, _, _ := moreUnclaimed(ms, nil, none, last, vague); more {
		t.Fatal("an answer naming more groups was not taken")
	}
	if more, _, _ := moreUnclaimed(ms, nil, none, vague, ""); more {
		t.Fatal("judged with no last answer")
	}
	// 12/02 00:40:09 an answer of no part was taken over the last one's nine
	if more, now, was := moreUnclaimed(ms, nil, none, "op: lm_head.weight pcd bf16_f32_mmvf_kernel\n", last); !more || now <= was {
		t.Fatalf("an answer of no part was taken: %v %d %d", more, now, was)
	}
}

// 12/02 00:40:09 and 03:23:36 the planner wrote "part session_graphs: …" and "partfile
// session_graphs src/core/session.cpp", no colon after the word, and the kernel read part 0
func TestAPartLineWithoutItsColonIsRead(t *testing.T) {
	for in, want := range map[string]string{
		"part session_graphs: runs one token through all 40 layers": "part: session_graphs: runs one token through all 40 layers",
		"partfile session_graphs src/core/session.cpp":              "partfile: session_graphs src/core/session.cpp",
		"part: gdn: the GDN block":                                  "part: gdn: the GDN block",
		"part of the answer says nothing":                           "part of the answer says nothing",
		"partfile: gdn src/ix_gdn.cu":                               "partfile: gdn src/ix_gdn.cu",
	} {
		if got := partLineColon(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

// 12/04 00:21:03 the part given e2e.sh, the last of seven, was queued behind five started: it is
// started first, the others after in their order; with no part given e2e.sh the order stays
func TestThePartGivenE2EShIsStartedFirst(t *testing.T) {
	parts := []string{"weights: a", "dense-ops: b", "gdn: c", "attention: d", "moe: e", "prefill: f", "generate: g"}
	files := map[string][]string{
		"weights":  {"include/baloon/safetensors_loader.hpp"},
		"generate": {"src/driver/generate_cli.cpp", ".einsteinOS/verify/uint/build.sh", ".einsteinOS/verify/uint/e2e.sh"},
	}
	got := strings.Join(partsE2EFirst("uint", parts, files), "|")
	if got != "generate: g|weights: a|dense-ops: b|gdn: c|attention: d|moe: e|prefill: f" {
		t.Fatalf("%s", got)
	}
	if got := strings.Join(partsE2EFirst("other", parts, files), "|"); got != strings.Join(parts, "|") {
		t.Fatalf("%s", got)
	}
	if parts[0] != "weights: a" {
		t.Fatalf("the planner's list changed: %v", parts)
	}
}

// 12/09 11:46:26 the runner launched bf16_moe_swiglu_kernel for mlp.experts.gate_up_proj, a missing
// line, and was not the run's runner for not launching the op line's native_swiglu_kernel: a group a
// missing line gives the integration unit is not asked of the runner
func TestAGroupAMissingLineGivesIsNotAskedOfTheRunner(t *testing.T) {
	a := IntegrationModelPlan{Ops: []IntegrationOp{
		{Group: "model.language_model.layers.{i}.mlp.experts.gate_up_proj", Unit: "pcd027bc02f", Kernel: "native_swiglu_kernel"},
		{Group: "model.language_model.layers.{i}.mlp.experts.gate_up_proj", What: "the reference's kernel takes 8-bit data"},
		{Group: "model.language_model.layers.{i}.mlp.gate.weight", Unit: "pcd027bc02f", Kernel: "router_top10_kernel"},
	}}
	g := a.opGroups(map[string][]string{"pcd027bc02f": {"native_swiglu_kernel", "router_top10_kernel"}})
	if _, ok := g["model.language_model.layers.{i}.mlp.experts.gate_up_proj"]; ok || len(g["model.language_model.layers.{i}.mlp.gate.weight"]) != 1 {
		t.Fatal(g)
	}
}

// 12/09 13:59:40 to 14:10:54 the attn part ended twice for its accounts' spent quota, another
// account having quota each time, and was not started a third time: a part ended for its
// account's quota is started again with its one retry kept, until the times allowed so
func TestAPartEndedForItsAccountsQuotaKeepsItsRetry(t *testing.T) {
	oldFork, oldID, oldWait, oldFinal, oldAt, oldPoll := spawnForkFn, spawnConvID, spawnWaitFn, spawnFinal, integrationPartsAtOnce, integrationPartsPoll
	defer func() {
		spawnForkFn, spawnConvID, spawnWaitFn, spawnFinal, integrationPartsAtOnce, integrationPartsPoll = oldFork, oldID, oldWait, oldFinal, oldAt, oldPoll
	}()
	integrationPartsAtOnce = func() int { return 1 }
	integrationPartsPoll = 5 * time.Millisecond
	var mu sync.Mutex
	starts := 0
	next := int64(9500)
	spawnForkFn = func(role, prompt string) (int64, error) {
		mu.Lock()
		defer mu.Unlock()
		next++
		if strings.Contains(prompt, "[SCOPE] attn:") {
			starts++
		}
		return next, nil
	}
	spawnConvID = func(pid int64) string { return fmt.Sprintf("%08d-0000-0000-0000-00000000000d", pid) }
	spawnWaitFn = func(int64) {}
	spawnFinal = func(pid int64) string {
		return "[API Error] account 7fa6a584 quota spent for 1h19m54s, another account has quota: {\"error\":{}}"
	}
	parent := "aaaabbbb-0000-0000-0000-0000000000d1"
	RegisterConv(0, parent, "r", "dev_fix_48_uintegration_q", 44)
	startIntegrationParts("uintegration_q", parent, []string{"attn: c"}, "body\n", nil)
	want := 1 + integrationPartQuotaRestarts + 1 // the first start, the quota restarts, and its own retry
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := starts
		mu.Unlock()
		if n >= want {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if starts != want {
		t.Fatalf("attn started %d times, want %d", starts, want)
	}
}
