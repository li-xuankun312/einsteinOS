package kernel

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// The integration unit's last verification whose end-to-end run generated the tokens the model's
// implementation generates, and what the unit's files hold now that it did not. 12/09 15:25:16 and
// 15:57:48 generate_cli's 8 tokens were Qwen3_5MoeForCausalLM's at 5.32 and 5.28 tok/s, both held
// by kernel_unported; the attn and moe parts then rewrote src/driver/q35_attn.cu and
// src/kernels/gpu/moe_bf16_layer.cu for the port map's rows and a selftest, and the seven
// verifications of 16:15 to 17:16 all failed to compile, with nothing saying a tree whose tokens
// agreed had come before them.

// e2eAgreedTree: the files of the verification whose tokens agreed, and when it was.
type e2eAgreedTree struct {
	At    time.Time
	Files map[string]string // path → sha256 of its contents, every file of the mirror (wholeTreeOf)
	Rate  float64           // the tok/s the kernel measured for that verification's run
	// RateLife: the seconds Rate was measured over when over its runner's life (EvalBenchRun.RateLife)
	RateLife float64 `json:",omitempty"`
	// Runs: the unit's runs whose tokens agreed, the kept one's and the slower ones, newest last
	Runs []e2eAgreedRun `json:",omitempty"`
}

// e2eAgreedRun: a run whose tokens agreed — when, its rate, and the seconds of its runner's life the
// rate was measured over (0: between token lines). 12/14 the integration unit's runs whose tokens
// agreed measured 3.31 tok/s at 08:36:52 and 2.84 to 3.22 from 15:40 to 18:00, each over its
// runner's life, and none but the fastest was kept.
type e2eAgreedRun struct {
	At   time.Time
	Rate float64
	Life float64 `json:",omitempty"`
	// Tree: the digest of the delta the run's verification built (verifiedTree.digest) — runs of
	// one tree apart by the measure alone, runs of two trees by what they built too
	Tree string `json:",omitempty"`
}

// e2eAgreedRunsKept: how many of a unit's runs whose tokens agreed are kept, the newest.
const e2eAgreedRunsKept = 32

// noteE2EAgreedRun keeps a run whose tokens agreed among the unit's, and the seconds the kept
// tree's rate was measured over when the run is the kept tree's; nothing before a tree is kept.
func noteE2EAgreedRun(unitID string, at time.Time, rate, life float64, tree string) {
	e2eAgreedMu.Lock()
	defer e2eAgreedMu.Unlock()
	e2eAgreedLoadLocked(unitID)
	t, had := e2eAgreedBy[unitID]
	if !had {
		return
	}
	t.Runs = append(t.Runs, e2eAgreedRun{At: at, Rate: rate, Life: life, Tree: tree})
	if n := len(t.Runs); n > e2eAgreedRunsKept {
		t.Runs = append([]e2eAgreedRun(nil), t.Runs[n-e2eAgreedRunsKept:]...)
	}
	if t.At.Equal(at) {
		t.RateLife = life
	}
	e2eAgreedBy[unitID] = t
	e2eAgreedWriteLocked(unitID)
}

var (
	e2eAgreedMu sync.Mutex
	e2eAgreedBy = map[string]e2eAgreedTree{}
)

// wholeTreeOf: every file of the mirror, path → sha256, as the attempt's base held it with the
// verification's delta (deltaFiles: a removed file's digest is "") laid over it. The delta alone is
// measured from the attempt's base: an attempt continuing from the parked tree whose tokens agreed
// has that tree for its base and an empty delta, and each file of the kept delta would be said
// taken out since, the tree not told as the one whose tokens agreed.
func wholeTreeOf(base fileDigest, delta map[string]string) map[string]string {
	out := make(map[string]string, len(base)+len(delta))
	for f, d := range base {
		out[f] = d
	}
	for f, d := range delta {
		if d == "" {
			delete(out, f)
			continue
		}
		out[f] = d
	}
	return out
}

// noteE2EAgreedTree keeps the unit's files as a verification whose tokens agreed saw them, with
// the rate its run measured — when no tree whose tokens agreed is kept yet, or its run is at least
// as fast as the kept one's; a slower one leaves the kept tree as it is. Returns whether it was
// kept. 12/10 01:56:26 the tokens agreed at 1.88 tok/s and the tree replaced that of 12/09
// 15:57:48, whose tokens had agreed at 5.28.
func noteE2EAgreedTree(unitID string, files map[string]string, at time.Time, rate float64) bool {
	e2eAgreedMu.Lock()
	defer e2eAgreedMu.Unlock()
	e2eAgreedLoadLocked(unitID)
	if t, had := e2eAgreedBy[unitID]; had && rate < t.Rate {
		return false
	}
	kept := make(map[string]string, len(files))
	for f, c := range files {
		kept[f] = c
	}
	// the runs whose tokens agreed stay with the tree that replaces the kept one
	e2eAgreedBy[unitID] = e2eAgreedTree{At: at, Files: kept, Rate: rate, Runs: e2eAgreedBy[unitID].Runs}
	// where an earlier tree was parked is that tree's, not this one's
	delete(e2eAgreedParkBy, unitID)
	e2eAgreedWriteLocked(unitID)
	return true
}

func e2eAgreedTreeOf(unitID string) (e2eAgreedTree, bool) {
	e2eAgreedMu.Lock()
	defer e2eAgreedMu.Unlock()
	e2eAgreedLoadLocked(unitID)
	t, ok := e2eAgreedBy[unitID]
	return t, ok
}

// e2eAgreedDir: where the unit's tree whose tokens agreed, and where it was parked, are kept across
// a restart — the crash directory when one is set, else ~/.einsteinos/e2e_agreed. 12/09 15:57:48
// the tokens agreed at 5.28 tok/s and what was kept of that tree was the process's own: the
// restart of 12/10 01:41 began with none.
var e2eAgreedDir = func() string {
	if d := crashDir(); d != "" {
		return filepath.Join(d, "e2e_agreed")
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(h, ".einsteinos", "e2e_agreed")
}

// e2eAgreedKept: what e2eAgreedDir holds for a unit.
type e2eAgreedKept struct {
	Tree e2eAgreedTree
	Park e2eAgreedPark
}

// e2eAgreedLoaded: the units whose file was read (or found missing) in this process.
var e2eAgreedLoaded = map[string]bool{}

// e2eAgreedLoadLocked reads the unit's kept tree and park back from e2eAgreedDir, once a process.
func e2eAgreedLoadLocked(unitID string) {
	if e2eAgreedLoaded[unitID] {
		return
	}
	e2eAgreedLoaded[unitID] = true
	if _, had := e2eAgreedBy[unitID]; had {
		return
	}
	var b []byte
	if d := e2eAgreedDir(); d != "" {
		b, _ = os.ReadFile(filepath.Join(d, unitID+".json"))
	}
	if len(b) == 0 {
		b = readE2EAgreedState(e2eAgreedStateDir(), unitID)
	}
	if len(b) == 0 {
		return
	}
	var k e2eAgreedKept
	if json.Unmarshal(b, &k) != nil || len(k.Tree.Files) == 0 {
		return
	}
	e2eAgreedBy[unitID] = k.Tree
	if k.Park.Branch != "" {
		e2eAgreedParkBy[unitID] = k.Park
	}
}

// e2eAgreedWriteLocked writes the unit's kept tree and park to e2eAgreedDir.
func e2eAgreedWriteLocked(unitID string) {
	t, had := e2eAgreedBy[unitID]
	d := e2eAgreedDir()
	if !had || d == "" || os.MkdirAll(d, 0o755) != nil {
		return
	}
	if b, err := json.Marshal(e2eAgreedKept{Tree: t, Park: e2eAgreedParkBy[unitID]}); err == nil {
		_ = os.WriteFile(filepath.Join(d, unitID+".json"), b, 0o644)
	}
}

const (
	// %[1]s when that verification was, %[2]d the files apart, %[3]s them
	e2eAgreedSinceFmt = "\n[THE UNIT'S LAST TREE WHOSE TOKENS WERE THE IMPLEMENTATION'S, AND WHAT DIFFERS FROM IT NOW — measured from the mirror]\nthe end-to-end run of the verification at %[1]s generated the tokens Qwen3_5MoeForCausalLM generates%[4]s; %[2]d file(s) of the unit differ from the tree it ran on:\n%[3]s\n%[5]s"
	// %[1].2f the kept tree's rate
	e2eAgreedRateFmt = " at %.2[1]f tok/s, the fastest whose tokens agreed"
	// %[1].2f this verification's rate, %[2].2f the kept tree's
	e2eAgreedRateNowFmt = "this verification's end-to-end run: %.2[1]f tok/s, the tree above's %.2[2]f\n"
	// %[1]s the file, %[2]d lines in, %[3]d lines out
	e2eAgreedFileFmt = "  %[1]s: %[2]d line(s) put in, %[3]d taken out since"
	// %[1]s the file, its lines not counted: the kept tree's text of it was not to be read
	e2eAgreedFileUncountedFmt = "  %[1]s: differs from it"
	// %[1]s the file
	e2eAgreedAddedFmt   = "  %[1]s: written since, the tree whose tokens agreed had no such file"
	e2eAgreedRemovedFmt = "  %[1]s: taken out since, the tree whose tokens agreed held it"
	e2eAgreedShownMax   = 12
)

// e2eAgreedSince: what the unit's files hold now that the last tree whose tokens agreed did not
// ("" when no such tree, or the files are its own). The lines are counted, not shown: the files
// are the unit's own and the conversation can read them. now holds each file's sha256; its text
// is read by nowText, and the kept tree's by thenText (the commit it was pushed as): counted from
// the digests, every file differing was one line put in and one taken out.
// rateNow: the tok/s this verification's run measured, 0 when it measured none — said beside the
// kept tree's. 12/10 01:56:26 the tokens agreed at 1.88 tok/s, and nothing the verification sent
// back said a tree whose tokens agreed had run at 5.28.
func e2eAgreedSince(unitID string, now map[string]string, thenText, nowText func(string) (string, bool), rateNow float64) string {
	t, ok := e2eAgreedTreeOf(unitID)
	if !ok {
		return ""
	}
	var apart []string
	for f, c := range now {
		was, had := t.Files[f]
		switch {
		case !had:
			apart = append(apart, fmt.Sprintf(e2eAgreedAddedFmt, f))
		case was != c:
			a, okA := thenText(f)
			b, okB := nowText(f)
			if !okA || !okB {
				apart = append(apart, fmt.Sprintf(e2eAgreedFileUncountedFmt, f))
				continue
			}
			in, out := lineDelta(a, b)
			apart = append(apart, fmt.Sprintf(e2eAgreedFileFmt, f, in, out))
		}
	}
	for f := range t.Files {
		if _, has := now[f]; !has {
			apart = append(apart, fmt.Sprintf(e2eAgreedRemovedFmt, f))
		}
	}
	if len(apart) == 0 {
		return ""
	}
	sort.Strings(apart)
	shown := apart
	if len(shown) > e2eAgreedShownMax {
		shown = append(append([]string(nil), shown[:e2eAgreedShownMax]...), fmt.Sprintf("  (+%d more)", len(apart)-e2eAgreedShownMax))
	}
	rate, beside := "", ""
	if t.Rate > 0 {
		rate = fmt.Sprintf(e2eAgreedRateFmt, t.Rate)
		if rateNow > 0 {
			beside = fmt.Sprintf(e2eAgreedRateNowFmt, rateNow, t.Rate)
		}
	}
	return fmt.Sprintf(e2eAgreedSinceFmt, t.At.Format("15:04:05"), len(apart), strings.Join(shown, "\n"), rate, beside)
}

// %[1]s the branch, %[2]s when its tokens agreed
// %[1]s the repo, %[2]s the unit, %[3].2f this run's rate, %[4]s when the kept tree's run was,
// %[5].2f its rate
const e2eAgreedSlowerLogFmt = "dev_preverify: %[1]s unit %[2]s: the tokens of this verification's run agree at %.2[3]f tok/s; the tree kept is the one whose run at %[4]s agreed at %.2[5]f tok/s"

// e2eAgreedTextIn: a file's text in the commit the unit's tree whose tokens agreed was pushed as,
// read from cloneDir, which made that commit or fetched it with the branch.
func e2eAgreedTextIn(cloneDir, unitID string) func(string) (string, bool) {
	return func(f string) (string, bool) {
		p, ok := e2eAgreedParkOf(unitID)
		if !ok || p.SHA == "" {
			return "", false
		}
		out, err := exec.Command("git", "-C", cloneDir, "show", p.SHA+":"+f).Output()
		if err != nil {
			return "", false
		}
		return string(out), true
	}
}

// mirrorText: a file's text in the mirror.
func mirrorText(mirror string) func(string) (string, bool) {
	return func(f string) (string, bool) {
		b, err := os.ReadFile(filepath.Join(mirror, filepath.FromSlash(f)))
		return string(b), err == nil
	}
}

// %[1]s when the verification was, %[2]s its rate (e2eAgreedRateFmt) or ""
const e2eAgreedSameFmt = "\n[THE UNIT'S LAST TREE WHOSE TOKENS WERE THE IMPLEMENTATION'S — measured from the mirror]\nthe unit's files are those of the tree the end-to-end run of the verification at %[1]s ran on, generating the tokens the model's implementation generates%[2]s\n"

// e2eAgreedPartBlock: what a part's conversation is given, as it starts, of the unit's tree whose
// tokens agreed — that the mirror's files are that tree's, or which of them differ from it now
// ("" when the unit has none). 12/09 15:36:13 the moe part's conversation 119be29f started, eleven
// minutes after the run of 15:25:16 generated the implementation's tokens at 5.32 tok/s, with its
// scope and no word of that run, and at 16:04:42 to 16:05:34 rewrote the router's input and the
// combine of src/kernels/gpu/moe_bf16_layer.cu for that scope; the verifications of 16:15 to
// 17:16 failed to compile.
func e2eAgreedPartBlock(unitID, mirror string) string {
	t, ok := e2eAgreedTreeOf(unitID)
	if !ok || mirror == "" {
		return ""
	}
	now, err := snapshotTree(mirror)
	if err != nil {
		return ""
	}
	none := func(string) (string, bool) { return "", false }
	if s := e2eAgreedSince(unitID, now, none, mirrorText(mirror), 0); s != "" {
		return s
	}
	rate := ""
	if t.Rate > 0 {
		rate = fmt.Sprintf(e2eAgreedRateFmt, t.Rate)
	}
	return fmt.Sprintf(e2eAgreedSameFmt, t.At.Format("15:04:05"), rate)
}

// noteBestInProgress: the plan's tree a stopped attempt of the unit continues from is the commit the
// tree whose tokens agreed was just pushed as, on the unit's best branch. Kept in memory alone, the
// plan's commit for that branch is an earlier one, and the push is set back as not the kernel's at
// the next start (keepKernelWip): 12/10 05:50:36 the tree whose run of 05:13:44 agreed at 5.29 tok/s
// was pushed to the best branch as 748d4b50, the plan still held ec355e3d, and at 06:05:47 the
// branch was set back to ec355e3d.
func noteBestInProgress(plan *DevPlan, unitID string, res VerifyResult, best, sha string) {
	if plan == nil || sha == "" {
		return
	}
	plan.NoteInProgress(unitID, parkedTreeFailure(res, best, sha))
}

// keepVerifiedDelta copies the files of the delta a verification is about to build (deltaFiles: a
// removed file's digest is "") out of the mirror, so the tree pushed when its tokens agree is the
// one its run built, not the mirror as the conversations went on writing it while the build ran.
// Returns the directory (the caller removes it), the changed and the removed paths.
func keepVerifiedDelta(mirror string, delta map[string]string) (string, []string, []string) {
	dir, err := os.MkdirTemp("", "einsteinos-verified-")
	if err != nil {
		return "", nil, nil
	}
	var changed, removed []string
	for f, d := range delta {
		if d == "" {
			removed = append(removed, f)
			continue
		}
		src := filepath.Join(mirror, filepath.FromSlash(f))
		info, err := os.Stat(src)
		if err != nil || copyOne(src, filepath.Join(dir, filepath.FromSlash(f)), info.Mode()) != nil {
			os.RemoveAll(dir)
			return "", nil, nil
		}
		changed = append(changed, f)
	}
	sort.Strings(changed)
	sort.Strings(removed)
	return dir, changed, removed
}

// %[1]s the unit, %[2].2f the rate, %[3]s when it was verified
const e2eAgreedBestMsgFmt = "unit %[1]s: the tree whose tokens agreed at %.2[2]f tok/s, the fastest so far [verified at %[3]s]"

// %[1]s the repo, %[2]s the unit, %[3]s the branch, %[4]v why
const e2eAgreedBestFailedLogFmt = "dev_preverify: %[1]s unit %[2]s: the tree whose tokens agreed was not pushed to %[3]s: %[4]v"

const e2eAgreedParkFmt = "dev_preverify: %[3]s unit %[4]s: the tree whose tokens are the implementation's is parked on %[1]s, measured at %[2]s — a run stopped before this attempt ends continues from it, not from a later tree"

// e2eAgreedParks: whether this verification's tree, which a park is about to put on wip, is the
// one whose tokens agreed — the park then says so, and a run continuing the unit starts from it.
// 12/09 15:57:48 the tree whose tokens agreed was parked like any other and the seven trees that
// failed to compile after it were parked over it, each the one a restart would have continued from.
func e2eAgreedParks(unitID string, files map[string]string) bool {
	t, ok := e2eAgreedTreeOf(unitID)
	if !ok || len(t.Files) != len(files) {
		return false
	}
	for f, c := range files {
		if was, had := t.Files[f]; !had || was != c {
			return false
		}
	}
	return true
}

// e2eAgreedParked: the unit's parked tree whose tokens agreed, as a later attempt resumes from it.
type e2eAgreedPark struct {
	Branch, SHA string
	At          time.Time
}

var e2eAgreedParkBy = map[string]e2eAgreedPark{}

// noteE2EAgreedPark keeps where the tree whose tokens agreed was parked.
func noteE2EAgreedPark(unitID, branch, sha string, at time.Time) {
	e2eAgreedMu.Lock()
	e2eAgreedLoadLocked(unitID)
	e2eAgreedParkBy[unitID] = e2eAgreedPark{Branch: branch, SHA: sha, At: at}
	e2eAgreedWriteLocked(unitID)
	e2eAgreedMu.Unlock()
}

// e2eAgreedParkOf: where the unit's tree whose tokens agreed is parked, when one was parked in
// this run and nothing has agreed since the files there.
func e2eAgreedParkOf(unitID string) (e2eAgreedPark, bool) {
	e2eAgreedMu.Lock()
	defer e2eAgreedMu.Unlock()
	e2eAgreedLoadLocked(unitID)
	p, ok := e2eAgreedParkBy[unitID]
	return p, ok && p.Branch != ""
}

// noteE2EAgreedMerged: the unit's tree whose tokens agreed went into the dev branch with the unit,
// its best branch deleted — the park keeps its commit and names the dev branch. 12/11 08:35:56
// einsteinOS/dev-c880662efd-wip-uintegration01529aaa82b9-best was deleted, the unit merged into
// einsteinOS/dev-c880662efd, and what was kept of the park named the deleted branch.
func noteE2EAgreedMerged(unitID, branch string) {
	e2eAgreedMu.Lock()
	defer e2eAgreedMu.Unlock()
	e2eAgreedLoadLocked(unitID)
	p, ok := e2eAgreedParkBy[unitID]
	if !ok || p.Branch == "" {
		return
	}
	p.Branch = branch
	e2eAgreedParkBy[unitID] = p
	e2eAgreedWriteLocked(unitID)
}

// e2eAgreedStatePath: where the state branch keeps a unit's tree whose tokens agreed and its park.
func e2eAgreedStatePath(unitID string) string {
	return filepath.Join(".einsteinOS", "eval", "e2e_agreed", unitID+".json")
}

// storeE2EAgreed commits what e2eAgreedDir holds for the unit onto the state branch and pushes it:
// the crash directory is the machine's. 12/14 03:26 on a2c4a1f8 /root/shared-storage held no
// e2e_agreed directory, uintegration01529aaa82b9's tree whose tokens agreed having been kept on
// 58e31738's on 12/11, and the state branch held its directions alone.
func storeE2EAgreed(devRepo, unitID string) error {
	e2eAgreedMu.Lock()
	e2eAgreedLoadLocked(unitID)
	t, had := e2eAgreedBy[unitID]
	k := e2eAgreedKept{Tree: t, Park: e2eAgreedParkBy[unitID]}
	e2eAgreedMu.Unlock()
	if !had {
		return nil
	}
	b, err := json.Marshal(k)
	if err != nil {
		return err
	}
	dir, err := evalStateDir(devRepo)
	if err != nil {
		return err
	}
	if err := writeE2EAgreedState(dir, unitID, b); err != nil {
		return err
	}
	GitCommit(dir, fmt.Sprintf("eval: tree whose tokens agreed of %s", unitID))
	return devGitPush(dir, devRepo, devStateBranch, 20)
}

// %[1]s the unit, %[2]v why
const e2eAgreedStoreFailedLogFmt = "dev_preverify: unit %[1]s: the tree whose tokens agreed was not stored on the state branch: %[2]v"

// writeE2EAgreedState writes the unit's kept record into the state branch's directory.
func writeE2EAgreedState(dir, unitID string, b []byte) error {
	p := filepath.Join(dir, e2eAgreedStatePath(unitID))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o644)
}

// e2eAgreedStateDir: the directory the state branch was last checked out in (evalStateDir), where
// a unit's record is read from when the crash directory holds none — a machine other than the
// one the tokens agreed on. 12/14 a2c4a1f8 began with no e2e_agreed directory.
var e2eAgreedStateDir = func() string {
	e2eStateDirMu.Lock()
	defer e2eStateDirMu.Unlock()
	return e2eStateDirLast
}

var (
	e2eStateDirMu   sync.Mutex
	e2eStateDirLast string
)

func noteE2EStateDir(dir string) {
	e2eStateDirMu.Lock()
	e2eStateDirLast = dir
	e2eStateDirMu.Unlock()
}

// readE2EAgreedState: the unit's record as the state branch holds it in dir, read from the branch
// and not the files checked out — the directory is checked out on other branches too.
func readE2EAgreedState(dir, unitID string) []byte {
	if dir == "" {
		return nil
	}
	out, err := exec.Command("git", "-C", dir, "show", devStateBranch+":"+filepath.ToSlash(e2eAgreedStatePath(unitID))).Output()
	if err != nil {
		return nil
	}
	return out
}
