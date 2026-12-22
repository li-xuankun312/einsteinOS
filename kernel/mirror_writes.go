package kernel

// mirror_writes.go — which conversation's command wrote which file of an integration unit's mirror,
// measured.
//
// 11/23 the integration conversation and its parts each ran in a sandbox of its own and each of
// their commands ran here again, on the one mirror they share: what any of them changed reached
// the mirror, and none of them saw what the others had changed. At 16:02:33 one deleted
// gdn_qwen.cu, at 16:07:27 another deleted gdn_layer.cu and at 16:10:45 a third tried to delete
// gdn_layer.cu again; the log said which pid ran each command and not whose command it was. The
// mirror's files are read before and after each command of these conversations, the commands
// run one at a time on it, and each file changed is set down to the conversation that changed it.

import (
	"bytes"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type mirrorStat struct {
	size  int64
	mtime int64
}

// statMirror: the mirror's files by size and modification time (.git and build output left out).
func statMirror(dir string) map[string]mirrorStat {
	out := map[string]mirrorStat{}
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "build", "_build", "__pycache__", "node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		out[filepath.ToSlash(rel)] = mirrorStat{info.Size(), info.ModTime().UnixNano()}
		return nil
	})
	return out
}

// mirrorWrite: a file one command changed, and whose command it was.
type mirrorWrite struct {
	File, Conv string
	Removed    bool
	Seq        int
	At         time.Time
}

// mirrorUnit: the conversations working on one unit's mirror and what their commands wrote.
type mirrorUnit struct {
	mu     sync.Mutex    // the record below
	turn   chan struct{} // one command at a time on the mirror, waited for at most mirrorTurnWait
	busy   string        // the conversation whose command holds the turn
	unit   string
	dir    string
	part   map[string]string // conv -> its part ("" for the unit's own conversation)
	owner  map[string]string // file -> the conversation that first wrote it in this attempt
	named  map[string]string // file -> the part the planner's partfile lines give it
	writes []mirrorWrite
	seq    int
	heard  map[string]int // conv -> the last write it was told of
	// content: each file's bytes as the last command left them (at most mirrorKeepMax each),
	// which a file a command must not have changed is written back from
	content map[string][]byte
	// base: the files the mirror held when its conversations began — shared, no part's own
	base map[string]bool
	// start: each base file's bytes when the conversations began (at most mirrorKeepMax each)
	start map[string][]byte
	// linesBy: per file, each line a command added to it in this attempt and the conversation
	// whose command first added it
	linesBy map[string]map[string]string
	// ended: the parts whose conversations ended for good (noteMirrorPartEnded) — the files the
	// planner gave them are no longer theirs alone
	ended  map[string]bool
	toldAt time.Time
	took   time.Duration
	// answeredBy: per conversation, how long after it was given the text told at toldAt its first
	// round ending since took; answered: the longest of those at the verification before
	answeredBy map[string]time.Duration
	answered   time.Duration
}

// mirrorKeepMax: a file larger than this is not kept and cannot be written back.
const mirrorKeepMax = 4 << 20

// keep reads the files' current bytes into the unit's record (removed ones dropped).
func (u *mirrorUnit) keep(files []string) {
	for _, f := range files {
		p := filepath.Join(u.dir, filepath.FromSlash(f))
		info, err := os.Stat(p)
		if err != nil || !info.Mode().IsRegular() || info.Size() > mirrorKeepMax {
			delete(u.content, f)
			continue
		}
		if b, err := os.ReadFile(p); err == nil {
			u.content[f] = b
		}
	}
}

// writeBack puts a file back as it was kept; false when it was not kept.
func (u *mirrorUnit) writeBack(f string) bool {
	b, ok := u.content[f]
	if !ok {
		return false
	}
	p := filepath.Join(u.dir, filepath.FromSlash(f))
	os.MkdirAll(filepath.Dir(p), 0o755)
	return os.WriteFile(p, b, 0o644) == nil
}

var (
	mirrorUnitsMu sync.Mutex
	mirrorUnits   = map[string]*mirrorUnit{} // unit -> its mirror's record
	mirrorConvs   = map[string]string{}      // conv -> unit
)

// noteMirrorConv: conv works on unit's mirror dir, for part ("" for the unit's own conversation).
func noteMirrorConv(unitID, dir, conv, part string) {
	if unitID == "" || dir == "" || conv == "" {
		return
	}
	mirrorUnitsMu.Lock()
	defer mirrorUnitsMu.Unlock()
	u := mirrorUnits[unitID]
	if u == nil || u.dir != dir {
		u = &mirrorUnit{turn: make(chan struct{}, 1), unit: unitID, dir: dir, part: map[string]string{}, owner: map[string]string{}, named: map[string]string{}, heard: map[string]int{}, content: map[string][]byte{}, base: map[string]bool{}}
		var all []string
		for f := range statMirror(dir) {
			all = append(all, f)
			u.base[f] = true
		}
		u.keep(all)
		u.start = make(map[string][]byte, len(u.content))
		for f, b := range u.content {
			u.start[f] = b
		}
		mirrorUnits[unitID] = u
	}
	u.part[conv] = part
	mirrorConvs[conv] = unitID
}

func mirrorUnitNamed(unitID string) *mirrorUnit {
	mirrorUnitsMu.Lock()
	defer mirrorUnitsMu.Unlock()
	return mirrorUnits[unitID]
}

func noteMirrorTold(unitID string, at time.Time, took time.Duration) {
	if u := mirrorUnitNamed(unitID); u != nil {
		u.mu.Lock()
		var answered time.Duration
		for _, d := range u.answeredBy {
			answered = max(answered, d)
		}
		u.toldAt, u.took, u.answered, u.answeredBy = at, took, answered, nil
		u.mu.Unlock()
	}
}

// noteMirrorRoundEnded: a round of conv ended at at; when conv works on a unit's mirror and was
// given the text told at the unit's last verification, the first such round sets how long after
// it was given that text it ended.
func noteMirrorRoundEnded(conv string, at time.Time) {
	u := mirrorUnitOf(conv)
	if u == nil {
		return
	}
	heard := mirrorHeardAt(u.unit, conv)
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.toldAt.IsZero() || heard.IsZero() || heard.Before(u.toldAt) || !at.After(heard) {
		return
	}
	if _, ok := u.answeredBy[conv]; ok {
		return
	}
	if u.answeredBy == nil {
		u.answeredBy = map[string]time.Duration{}
	}
	u.answeredBy[conv] = at.Sub(heard)
}

// mirrorSettleBounds: how long the unit's last verification took, and the longest a part took at
// the verification before it to end a round on the text it was given.
func mirrorSettleBounds(unitID string) (took, answered time.Duration) {
	if u := mirrorUnitNamed(unitID); u != nil {
		u.mu.Lock()
		defer u.mu.Unlock()
		return u.took, u.answered
	}
	return 0, 0
}

func wakeMirrorSettle() {
	convRoundMu.Lock()
	convRoundMu.Unlock()
	convRoundCond.Broadcast()
}

func convRunning(conv string) bool {
	convRegistryMu.Lock()
	defer convRegistryMu.Unlock()
	rec, ok := mergedConvLocked(conv)
	return !ok || rec.Status == "" || rec.Status == "running"
}

func (u *mirrorUnit) unanswered(told time.Time) []string {
	u.mu.Lock()
	parts := map[string]string{}
	for conv, part := range u.part {
		if part != "" && !u.ended[partName(part)] {
			parts[conv] = part
		}
	}
	u.mu.Unlock()
	var out []string
	for conv, part := range parts {
		if !convRunning(conv) {
			continue
		}
		heard := mirrorHeardAt(u.unit, conv)
		if !heard.IsZero() && !heard.Before(told) && convRoundEnd[conv].After(heard) {
			continue
		}
		out = append(out, shortID(conv)+" ("+partName(part)+")")
	}
	sort.Strings(out)
	return out
}

func mirrorSettle(unitID string) (waited time.Duration, unanswered []string) {
	u := mirrorUnitNamed(unitID)
	if u == nil {
		return 0, nil
	}
	u.mu.Lock()
	told, took := u.toldAt, max(u.took, u.answered)
	u.mu.Unlock()
	start := time.Now()
	deadline := told.Add(took)
	if told.IsZero() || !start.Before(deadline) {
		return 0, nil
	}
	timer := time.AfterFunc(time.Until(deadline), wakeMirrorSettle)
	defer timer.Stop()
	convRoundMu.Lock()
	defer convRoundMu.Unlock()
	for {
		unanswered = u.unanswered(told)
		if len(unanswered) == 0 || !time.Now().Before(deadline) {
			return time.Since(start), unanswered
		}
		convRoundCond.Wait()
	}
}

func mirrorUnitOf(conv string) *mirrorUnit {
	mirrorUnitsMu.Lock()
	defer mirrorUnitsMu.Unlock()
	if unit, ok := mirrorConvs[conv]; ok {
		return mirrorUnits[unit]
	}
	return nil
}

// %[1]s the conversation, %[2]s its part, %[3]d files changed, %[4]s them
const mirrorWroteFmt = "mirror: a command of %[1]s (%[2]s) changed %[3]d file(s) of the unit's mirror: %[4]s"

// MirrorCommand runs one tool call of conv; when conv works on an integration unit's shared
// mirror the call runs alone on it, and the files it changed are set down as conv's.
func MirrorCommand(conv string, run func() string) string {
	u := mirrorUnitOf(conv)
	if u == nil {
		return run()
	}
	// one command at a time, but none waits on another longer than mirrorTurnWait: 11/24 09:39:46
	// a conversation's replayed `bash build.sh` held the mirror 7 minutes and every other
	// conversation's command waited behind it
	held := false
	select {
	case u.turn <- struct{}{}:
		held = true
	case <-time.After(mirrorTurnWait):
		u.mu.Lock()
		other := u.busy
		u.mu.Unlock()
		log.Printf(mirrorTurnFmt, shortID(conv), mirrorTurnWait, shortID(other))
	}
	if held {
		u.mu.Lock()
		u.busy = conv
		u.mu.Unlock()
		defer func() { <-u.turn }()
	}
	before := statMirror(u.dir)
	out := run()
	after := statMirror(u.dir)
	u.mu.Lock()
	defer u.mu.Unlock()
	// what the command must not have done is undone first, and told
	back := u.undo(conv, before, after)
	undone := map[string]bool{}
	for _, b := range back {
		f, _, _ := strings.Cut(b, " (")
		undone[f] = true
	}
	if len(back) > 0 {
		log.Printf(mirrorUndoneLogFmt, shortID(conv), partName(u.part[conv]), len(back), strings.Join(back, "; "))
		out += fmt.Sprintf(mirrorUndoneFmt, len(back), "  "+strings.Join(back, "\n  ")+"\n")
		after = statMirror(u.dir)
	}
	// rows no gate counts are not kept: 12/01 02:42:40 port_extra named 34 rows and
	// port_ref_file_unknown the rows whose column 1 was tests/k39_integration/gdn_parity.cu
	if rows := u.takeOutUncountedRows(before, after, undone); len(rows) > 0 {
		log.Printf(mirrorUncountedLogFmt, shortID(conv), partName(u.part[conv]), len(rows), PortMapPath(u.unit))
		out += fmt.Sprintf(mirrorUncountedFmt, len(rows), PortMapPath(u.unit), "  "+strings.Join(rows, "\n  ")+"\n")
		after = statMirror(u.dir)
	}
	var others []string
	for _, o := range u.othersTouched(conv, before, after) {
		if f, _, _ := strings.Cut(o, " "); !undone[f] {
			others = append(others, o) // a file written back is told once, as written back
		}
	}
	var said []string
	var kept []string
	for _, w := range mirrorDiff(before, after) {
		if undone[w.File] {
			continue // written back: not this command's
		}
		kept = append(kept, w.File)
		u.seq++
		w.Conv, w.Seq, w.At = conv, u.seq, time.Now()
		u.writes = append(u.writes, w)
		if _, ok := u.owner[w.File]; !ok && !w.Removed && !u.base[w.File] && !buildOutput(w.File) {
			u.owner[w.File] = conv
		}
		if w.Removed {
			said = append(said, w.File+" (removed)")
		} else {
			said = append(said, w.File)
		}
	}
	u.noteAddedLines(conv, kept)             // before keep: what the mirror held is still u.content
	setBack := u.setBackToBranch(conv, said) // before keep: what the mirror held is still u.content
	u.keep(kept)
	if len(said) > 0 {
		log.Printf(mirrorWroteFmt, shortID(conv), partName(u.part[conv]), len(said), strings.Join(said, " "))
		var wrote, built []string
		for _, f := range said {
			if buildOutput(strings.TrimSuffix(f, " (removed)")) {
				built = append(built, f) // no verification takes it: it starts none
				continue
			}
			wrote = append(wrote, fmt.Sprintf("%s by %s (conversation %s)", f, partName(u.part[conv]), shortID(conv)))
		}
		if len(wrote) > 0 {
			mirrorChanged(u.unit, wrote...)
		}
		if len(built) > 0 {
			log.Printf(mirrorBuiltLogFmt, shortID(conv), partName(u.part[conv]), len(built), mirrorBuiltExts(built))
			out += fmt.Sprintf(mirrorBuiltFmt, len(built), mirrorBuiltExts(built), truncList(mirrorBuiltDirs(built), mirrorBulkMax))
		}
		out += setBack
		for _, f := range kept {
			if f == PortMapPath(u.unit) {
				out += portCheckNow(u.unit)
				break
			}
		}
	}
	if part := u.part[conv]; part != "" {
		out += mirrorVerifyPartNews(u.unit, conv, append(u.partFiles(conv), u.sharedChangedBy(conv)...), u.compileFile)
	} else {
		out += mirrorVerifyNews(u.unit, conv)
	}
	out += u.sinceHeard(conv)
	if len(others) > 0 {
		log.Printf(mirrorOthersLogFmt, shortID(conv), partName(u.part[conv]), len(others), strings.Join(others, "; "))
		out += fmt.Sprintf(mirrorOthersFmt, len(others), "  "+strings.Join(others, "\n  ")+"\n")
	}
	return out
}

const (
	// %[1]s the conversation, %[2]s its part, %[3]d files, %[4]s them with whose they were
	mirrorOthersLogFmt = "mirror: a command of %[1]s (%[2]s) changed or removed %[3]d file(s) another conversation of the unit wrote: %[4]s"
	// %[1]d files, %[2]s them with whose they were
	mirrorOthersFmt = "\n[THE UNIT'S MIRROR — measured on this machine]\nthis command changed or removed %[1]d file(s) that another conversation of the unit wrote or the planner gave another part:\n%[2]s"
)

const (
	mirrorBulkMin = 50 // files changed at once before the command is measured against the branch
	mirrorBulkMax = 12 // files named at most
	// %[1]d files changed, %[2]d of them set back, %[3]s some of those
	mirrorSetBackFmt = "\n[THE UNIT'S MIRROR — measured on this machine]\nthis one command changed %[1]d file(s) of the mirror, and %[2]d of them now hold what the branch the unit started from holds, the work of this attempt gone from them: %[3]s\nthe mirror is the unit's tree on this machine, and a git command that writes the working tree writes it.\n"
	// %[1]s the conversation, %[2]d changed, %[3]d set back
	mirrorSetBackLogFmt = "mirror: a command of %[1]s changed %[2]d file(s) at once and set %[3]d of them back to what the branch the unit started from holds"
)

// setBackToBranch: what a command that changed many files at once set back to the branch the
// unit started from. 11/25 23:24:24 a command of the loader part changed 699 files of the
// mirror — theory.md, every port map, every verify script, the whole tree — and was told only
// of the 90 written back and the 1 file of another conversation. Called with u.mu held.
func (u *mirrorUnit) setBackToBranch(conv string, said []string) string {
	if len(said) < mirrorBulkMin {
		return ""
	}
	var back []string
	for _, f := range said {
		if strings.HasSuffix(f, " (removed)") {
			continue
		}
		b, has, _, known := mirrorBranchFile(u.unit, f)
		if !known || !has {
			continue
		}
		now, err := os.ReadFile(filepath.Join(u.dir, filepath.FromSlash(f)))
		if err != nil || !bytes.Equal(now, b) {
			continue
		}
		if was, ok := u.content[f]; ok && bytes.Equal(was, b) {
			continue // it already held the branch's before this command
		}
		back = append(back, f)
	}
	if len(back) == 0 {
		return ""
	}
	sort.Strings(back)
	log.Printf(mirrorSetBackLogFmt, shortID(conv), len(said), len(back))
	return fmt.Sprintf(mirrorSetBackFmt, len(said), len(back), shortList(back, mirrorBulkMax))
}

// mirrorTurnWait: the longest a command waits for another's turn on the mirror.
const mirrorTurnWait = 20 * time.Second

// %[1]s the conversation, %[2]v the wait, %[3]s the one whose command runs
const mirrorTurnFmt = "mirror: a command of %[1]s waited %[2]v for one of %[3]s still running and runs beside it — what either changes meanwhile is set down to the one that saw it change"

const (
	// %[1]s the conversation, %[2]s its part, %[3]d files, %[4]s them and why
	mirrorUndoneLogFmt = "mirror: a command of %[1]s (%[2]s) was undone for %[3]d file(s), written back as they were: %[4]s"
	// %[1]d files, %[2]s them and why
	mirrorUndoneFmt = "\n[THE UNIT'S MIRROR — measured on this machine]\nthe kernel wrote back %[1]d file(s) this command changed, as they were before it:\n%[2]s"
	// %[1]d the bytes it had
	mirrorEmptiedFmt = "left empty here, %[1]d bytes before"
)

// undo writes back the files conv's command must not have changed: a file it left empty that
// had bytes — 11/23 20:27:45 a command of the gdn part read 14 files out of a remote branch
// this machine's clone does not have (git show $CONT:path > path) and left each of them 0 bytes
// here, build.sh among them, and every verification after it ran an empty build.sh. Called with
// u.mu held; it returns each file written back and why.
func (u *mirrorUnit) undo(conv string, before, after map[string]mirrorStat) []string {
	var out []string
	for f, a := range after {
		b, had := before[f]
		if !had || b.size == 0 || a.size != 0 {
			continue
		}
		if u.writeBack(f) {
			out = append(out, f+" ("+fmt.Sprintf(mirrorEmptiedFmt, b.size)+")")
		}
	}
	// no conversation of the unit changes another unit's port map: 11/29 the unit's conversation
	// and the generate_driver, prefill_kernels and spec_controller parts changed
	// .einsteinOS/port/pcd027bc02f.tsv 24 times between 20:14 and 23:10, 99 lines put in that the
	// verification, reading that map as the dev branch holds it, never counted
	for _, w := range mirrorDiff(before, after) {
		if hasPrefixAny(out, w.File+" (") || !otherUnitsMap(u.unit, w.File) {
			continue
		}
		if _, had := before[w.File]; !had {
			if os.Remove(filepath.Join(u.dir, filepath.FromSlash(w.File))) == nil {
				out = append(out, w.File+" ("+mirrorOtherMapFmt+")")
			}
			continue
		}
		if u.writeBack(w.File) {
			out = append(out, w.File+" ("+mirrorOtherMapFmt+")")
		}
	}
	// no conversation of the unit, its own or a part's, renames a reference definition's row that
	// keeps the reference's name: port_incomplete counts a counterpart of the integration unit only
	// under the reference's name, and 12/01 02:42:40 it failed on the rows that had replaced src/
	// kernels/shared_expert_parity.cpp check, q8_0_host and s2_weight (each mapped to itself) with
	// swiglu_kernel, scalar_gate_kernel and scale_kernel of src/ix_shared_expert.cu, and src/kernels/
	// gr_parity.cpp check, reference and to_bf16 with src/ix_mmvq_wave.cu mmvq_wave_kernel
	if f := PortMapPath(u.unit); !hasPrefixAny(out, f+" (") {
		for _, w := range mirrorDiff(before, after) {
			if w.File != f || w.Removed {
				continue
			}
			if d := u.portRefRenamed(f); d != "" && u.writeBack(f) {
				out = append(out, f+" ("+fmt.Sprintf(mirrorPortRefRenamedFmt, d)+")")
			}
			break
		}
	}
	// no conversation of the unit defines a kernel kernel_copied holds that the file did not define
	// before, unless the same command took it out of another file (a kernel moved): 12/01
	// 02:35:06 the unit's conversation put moe_combine_kernel into src/ix_moe_combine.cu, the
	// name and parameter types of a kernel another unit ports, and kernel_copied held 16 kernels at
	// 02:42:40, 5 at 11/30 04:54:00
	out = append(out, u.undoNewCopies(before, after, out)...)
	// no conversation of the unit defines in a file a kernel of a name and parameter types the
	// file already defines: 12/03 01:50:44 weight_loader appended to src/ilu_gdn_prep.cu, a shared
	// file it could only add to, _ilu_beta_sigmoid, _ilu_l2_norm and four more kernels the file
	// defined with the same parameters, and the compiles of 01:52:37 and 01:57:49 failed on six
	// redefinitions
	for _, w := range mirrorDiff(before, after) {
		if w.Removed || hasPrefixAny(out, w.File+" (") || !isCudaOrCxx(w.File) {
			continue
		}
		was, ok := u.content[w.File]
		if !ok {
			continue
		}
		now, err := os.ReadFile(filepath.Join(u.dir, filepath.FromSlash(w.File)))
		if err != nil {
			continue
		}
		then, after := kernelDefinitionKeys(string(was)), kernelDefinitionKeys(string(now))
		var again []string
		for k, n := range after {
			if n > 1 && n > then[k] {
				again = append(again, k)
			}
		}
		// and the variables defined at file or namespace scope: 12/03 04:14:07 the compile failed
		// on src/core/weights.cpp defining _pkc_wl_gdn_a_log, _pkc_wl_gdn_conv1d and five more
		// static constexpr names a second time
		thenV, afterV := fileScopeVarKeys(string(was)), fileScopeVarKeys(string(now))
		for k, n := range afterV {
			if n > 1 && n > thenV[k] {
				again = append(again, strings.TrimPrefix(k, "::"))
			}
		}
		if len(again) == 0 {
			continue
		}
		sort.Strings(again)
		if u.writeBack(w.File) {
			out = append(out, w.File+" ("+fmt.Sprintf(mirrorRedefinedFmt, len(again), strings.Join(again, "; "))+")")
		}
	}
	// a part's conversation does not change another part's file at all, and adds lines only to a
	// shared one (a declaration in a shared header, a row of the port map): 11/24 04:38:52-04:39:37
	// the gdn, layer_norm and loader parts each added to moe_parity.cu, the file the planner gave
	// the moe part, to mend its call of test_ix_moe_combine while the moe part waited for a place;
	// 11/23 21:00-23:05 the moe, embed,
	// loader and qsa parts each rewrote gdn_bf16_layer.cu, the gdn part's, and were only told
	if mine := u.part[conv]; mine != "" {
		for _, w := range mirrorDiff(before, after) {
			if hasPrefixAny(out, w.File+" (") {
				continue
			}
			whose := ""
			named, isNamed := u.named[w.File]
			if isNamed && u.ended[named] {
				isNamed = false // its part ended: what the planner gave it is the attempt's
			}
			if isNamed && named == partName(mine) {
				continue // the planner gave this part the file: its own to change
			}
			if u.base[w.File] && !isNamed {
				whose = mirrorSharedFmt
			} else if o, ok := u.owner[w.File]; ok && o != conv && u.part[o] == "" && !isNamed {
				whose = mirrorUnitsOwnFmt // the unit's own conversation's file: the parts' to add to
			} else if o, ok := u.owner[w.File]; ok && o != conv {
				whose = fmt.Sprintf(mirrorOwnedByFmt, partName(u.part[o]), shortID(o))
			} else if isNamed && named != partName(mine) {
				whose = fmt.Sprintf(mirrorNamedForFmt, named)
			}
			if whose == "" {
				continue
			}
			if (whose == mirrorSharedFmt || whose == mirrorUnitsOwnFmt) && !w.Removed && (u.onlyAdded(w.File) || u.takesOutOnlyAttemptLines(w.File, conv)) {
				continue // lines added to a shared file, or lines the attempt put in taken out again
			}
			if d := u.portRefTakenOut(w.File); d != "" {
				whose = fmt.Sprintf(mirrorPortRefFmt, d) // the branch holding no port map, it is not why
			}
			if w.Removed || before[w.File].size > 0 {
				if u.writeBack(w.File) {
					out = append(out, w.File+" ("+whose+")")
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

// %[1]d how many, %[2]s each kernel's name and parameter types
const mirrorRedefinedFmt = "it would define %[1]d kernel(s) or file-scope variable(s) the file already defines — a kernel with the same parameter types, a variable with the same name in the same namespace — which does not compile: %[2]s"

// isCudaOrCxx: a CUDA or C++ source or header.
func isCudaOrCxx(f string) bool {
	switch strings.ToLower(filepath.Ext(f)) {
	case ".cu", ".cuh", ".cpp", ".cc", ".cxx", ".h", ".hpp", ".hh", ".inl", ".inc":
		return true
	}
	return false
}

// mirrorOtherMapFmt: why no conversation of the integration unit changes another unit's port map.
const mirrorOtherMapFmt = "a port map of another unit, which the verification reads as the dev branch holds it, where that unit was verified"

// otherUnitsMap: f is the port map of a unit other than unitID.
func otherUnitsMap(unitID, f string) bool {
	return strings.HasPrefix(f, ".einsteinOS/port/") && strings.HasSuffix(f, ".tsv") && !strings.Contains(strings.TrimPrefix(f, ".einsteinOS/port/"), "/") && f != PortMapPath(unitID)
}

// mirrorSharedFmt: why a part does not take lines out of a file the mirror held when the unit's
// conversations began. 11/23 the port map (168 rows the units had written) was first touched in
// the attempt by the layer_norm part, which made it its own and cut it to one row, and at
// 20:27:45 the gdn part overwrote 14 files the tree had held all along.
const mirrorUnitsOwnFmt = "a file the unit's own conversation wrote, shared by all its parts: a part adds lines to it and takes out none the branch the unit started from holds"

const mirrorSharedFmt = "a file the mirror held when the unit's conversations began, shared by all its parts: a part adds lines to it and takes out none the branch the unit started from holds"

const (
	// %[1]s the part, %[2]s its conversation
	mirrorOwnedByFmt = "the file of %[1]s, conversation %[2]s, which wrote it first"
	// %[1]s the part
	mirrorNamedForFmt = "the file the planner gave %[1]s"
)

// onlyAdded: whether the file as it is now holds every line of the kept one, in order — lines
// were added to it (a declaration in a shared header, a row in the port map) and none of its own
// removed or changed.
func (u *mirrorUnit) onlyAdded(f string) bool {
	was, ok := u.content[f]
	if !ok {
		return false
	}
	now, err := os.ReadFile(filepath.Join(u.dir, filepath.FromSlash(f)))
	if err != nil {
		return false
	}
	nl := strings.Split(string(now), "\n")
	j := 0
	for _, l := range strings.Split(string(was), "\n") {
		for j < len(nl) && nl[j] != l {
			j++
		}
		if j == len(nl) {
			return false
		}
		j++
	}
	return true
}

func hasPrefixAny(l []string, p string) bool {
	for _, s := range l {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// othersTouched: the files conv's command changed or removed that are another's — another
// conversation was first to write them in this attempt, or the planner gave them to another
// part — each with whose it was. Called with u.mu held.
func (u *mirrorUnit) othersTouched(conv string, before, after map[string]mirrorStat) []string {
	mine := partName(u.part[conv])
	var out []string
	for _, w := range mirrorDiff(before, after) {
		whose := ""
		if o, ok := u.owner[w.File]; ok && o != conv {
			whose = fmt.Sprintf("written by %s, conversation %s", partName(u.part[o]), shortID(o))
		} else if p, ok := u.named[w.File]; ok && p != mine {
			whose = "the planner gave it to " + p
		}
		if whose == "" {
			continue
		}
		what := "changed"
		if w.Removed {
			what = "removed"
		}
		out = append(out, fmt.Sprintf("%s %s (%s)", w.File, what, whose))
	}
	return out
}

const (
	// %[1]d files, %[2]s them
	mirrorSinceFmt = "\n[THE UNIT'S MIRROR — measured on this machine]\nsince this conversation was last told, the other conversations of the unit changed %[1]d file(s) of the mirror, which its sandbox does not have:\n%[2]s"
	// mirrorSinceMax: how many of them are named
	mirrorSinceMax = 40
)

// sinceHeard: the files the other conversations of the unit changed in the mirror since conv
// was last told — each file once, as it last stands — and conv is marked told of them. Called
// with u.mu held. 11/23 each part's sandbox kept the tree it had cloned while the mirror took
// every part's commands, and "exit differs: sandbox 0, here 1" (16:12:48, head gdn_qwen.cu) was
// the only trace that the two had parted.
func (u *mirrorUnit) sinceHeard(conv string) string {
	last := map[string]mirrorWrite{}
	var order []string
	for _, w := range u.writes {
		if w.Seq <= u.heard[conv] || w.Conv == conv || buildOutput(w.File) {
			continue // what a build writes is no conversation's news
		}
		if _, ok := last[w.File]; !ok {
			order = append(order, w.File)
		}
		last[w.File] = w
	}
	u.heard[conv] = u.seq
	if len(order) == 0 {
		return ""
	}
	sort.Strings(order)
	var ls []string
	for i, f := range order {
		if i == mirrorSinceMax {
			ls = append(ls, fmt.Sprintf("… and %d more", len(order)-mirrorSinceMax))
			break
		}
		w := last[f]
		what := "written"
		if w.Removed {
			what = "removed"
		}
		ls = append(ls, fmt.Sprintf("%s %s by %s (conversation %s)", f, what, partName(u.part[w.Conv]), shortID(w.Conv)))
	}
	return fmt.Sprintf(mirrorSinceFmt, len(order), "  "+strings.Join(ls, "\n  ")+"\n")
}

// noteMirrorPartFiles: the files the planner's partfile lines give each part of unit.
// partFiles: the files of conv's part — those the planner's partfile lines give its part and
// those conv was first to write in this attempt — sorted; the caller holds u.mu.
func (u *mirrorUnit) partFiles(conv string) []string {
	mine := partName(u.part[conv])
	var out []string
	for f, p := range u.named {
		if p == mine {
			out = append(out, f)
		}
	}
	for f, c := range u.owner {
		if c == conv && u.named[f] == "" {
			out = append(out, f)
		}
	}
	sort.Strings(out)
	return out
}

// sharedChangedBy: the shared files — those the mirror held when the conversations began — a
// command of conv changed in this attempt and was not undone. A failed compile or a gate naming
// one of them is the part's as much as one naming a file the planner gave it — a removal too, as
// 11/24 the GDN files three parts removed one after another were: 12/07 09:31:07 the
// compile failed on 20 lines of src/driver/q35_gdn.cu, shared, which the gdn part's
// conversations 5b1ff658 and 629e63a0 had rewritten (250 lines taken out, 108 put in), and gdn
// was given only that the errors named a shared file; at 09:47:40 it failed again on
// `constexpr int GDN_AB = 2 * GDN_HV;`, a line gdn had put into include/baloon/q35_gdn.hpp,
// shared too, with no source writing GDN_HV. Called with u.mu held.
func (u *mirrorUnit) sharedChangedBy(conv string) []string {
	seen := map[string]bool{}
	var out []string
	for _, w := range u.writes {
		if w.Conv != conv || !u.base[w.File] || seen[w.File] {
			continue
		}
		seen[w.File] = true
		out = append(out, w.File)
	}
	sort.Strings(out)
	return out
}

// noteMirrorPartEnded: part's conversation ended for good — done, or not started again — and
// the files the planner gave it may be written by the unit's other conversations. 11/30 08:22:41
// to 08:22:46 generate_driver's commands on core_layer.hpp, gdn_qsa_layer_buffers.hpp and
// LayerComposition.lean were undone as layer_compose's, a part no conversation was running for.
func noteMirrorPartEnded(unitID, part string) {
	mirrorUnitsMu.Lock()
	u := mirrorUnits[unitID]
	mirrorUnitsMu.Unlock()
	if u == nil || part == "" {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ended == nil {
		u.ended = map[string]bool{}
	}
	u.ended[partName(part)] = true
	go wakeMirrorSettle()
}

// noteMirrorPartStarted: a conversation of part started; the files the planner gave it are its
// own again (noteMirrorPartEnded is called for a part while it waits in the queue).
func noteMirrorPartStarted(unitID, part string) {
	mirrorUnitsMu.Lock()
	u := mirrorUnits[unitID]
	mirrorUnitsMu.Unlock()
	if u == nil || part == "" {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.ended, partName(part))
}

func noteMirrorPartFiles(unitID string, files map[string][]string) {
	mirrorUnitsMu.Lock()
	u := mirrorUnits[unitID]
	mirrorUnitsMu.Unlock()
	if u == nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	for part, fs := range files {
		for _, f := range fs {
			u.named[f] = part
		}
	}
}

// mirrorDiff: the files changed, created or removed between two readings of a mirror.
func mirrorDiff(before, after map[string]mirrorStat) []mirrorWrite {
	var out []mirrorWrite
	for f, a := range after {
		if b, ok := before[f]; !ok || b != a {
			out = append(out, mirrorWrite{File: f})
		}
	}
	for f := range before {
		if _, ok := after[f]; !ok {
			out = append(out, mirrorWrite{File: f, Removed: true})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].File < out[j].File })
	return out
}

// partName: a part's name ("the unit's conversation" for its own).
func partName(part string) string {
	if part == "" {
		return "the unit's conversation"
	}
	name, _, _ := strings.Cut(part, ":")
	return strings.TrimSpace(name)
}

// mirrorOwners: per part name, the files its conversation was first to write in the unit's
// mirror in this process.
func mirrorOwners(unitID string) map[string][]string {
	mirrorUnitsMu.Lock()
	u := mirrorUnits[unitID]
	mirrorUnitsMu.Unlock()
	if u == nil {
		return nil
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	out := map[string][]string{}
	for f, conv := range u.owner {
		p := u.part[conv]
		if p == "" {
			continue
		}
		out[partName(p)] = append(out[partName(p)], f)
	}
	for k := range out {
		sort.Strings(out[k])
	}
	return out
}

// compileErrPathRe: a source file and line a compiler names in an error.
// The linker names the source of an object by its base name and a section — 11/25 04:34:25
// "e2e_all_check.cu:(.text+0x58d): undefined reference to `e2e_embed_main()'".
var compileErrPathRe = regexp.MustCompile(`([A-Za-z0-9_./+-]+\.(?:cu|cuh|cpp|cc|c|hpp|h))(?:[:(](\d+)|:\(\.)`)

// compileErrObjectRe: an object file the linker names in an error — "…/.obj/shared_expert_parity.o:
// in function …" — whose name is its source's base name without the source's extension.
var compileErrObjectRe = regexp.MustCompile(`([A-Za-z0-9_+-][A-Za-z0-9_.+-]*)\.o: in function`)

// objectSourceExts: the extensions of the sources an object is compiled from.
var objectSourceExts = []string{".cu", ".cpp", ".cc", ".c"}

const (
	// %[1]d files, %[2]s them with whose they are
	compileOwnersFmt = "[WHOSE FILES THE COMPILER NAMED — measured from its output and the unit's mirror]\n%[1]d file(s):\n%[2]s"
	// %[1]s the file, %[2]d errors, %[3]s whose
	compileOwnerLineFmt = "  %[1]s: %[2]d line(s) named — %[3]s\n"
)

// compileErrorOwners: the files a failed compile's output names, each with the part whose file it
// is in the unit's mirror (first written by its conversation, or given it by the planner). 11/23
// 21:00-23:05 four parts each went to fix the GDN files, which were the gdn part's, as each
// part's own build failed on them.
func compileErrorOwners(unitID, out string) string {
	mirrorUnitsMu.Lock()
	u := mirrorUnits[unitID]
	mirrorUnitsMu.Unlock()
	if u == nil || out == "" {
		return ""
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	count := map[string]int{}
	var order []string
	// the files of its error lines and the two after each ('note:' lines among them), not of its
	// warnings: 11/25 07:53:13 two test files were given for their -Wformat warnings alone
	for _, m := range compileErrPathRe.FindAllStringSubmatch(compileErrorLines(out, compileErrorLinesMax), -1) {
		p := filepath.ToSlash(m[1])
		var file string
		for f := range u.content {
			if p == f || strings.HasSuffix(p, "/"+f) {
				file = f
				break
			}
		}
		if file == "" && !strings.Contains(p, "/") {
			// a base name alone: the one file of the mirror that has it
			var same []string
			for f := range u.content {
				if path.Base(f) == p {
					same = append(same, f)
				}
			}
			if len(same) == 1 {
				file = same[0]
			}
		}
		if file == "" {
			continue
		}
		if count[file] == 0 {
			order = append(order, file)
		}
		count[file]++
	}
	// the source of an object the linker names, the one file of the mirror with its base name: 12/04
	// 03:21:33 build.sh stopped linking on undefined references from build/.obj/shared_expert_parity.o,
	// and the files named were only the three mains built || true before it
	// read from the whole output: the object's line comes before the error it is the caller of
	ls := strings.Split(out, "\n")
	for i, l := range ls {
		m := compileErrObjectRe.FindStringSubmatch(l)
		if m == nil || i+1 >= len(ls) || !(strings.Contains(ls[i+1], "undefined reference") || strings.Contains(ls[i+1], "multiple definition of")) {
			continue
		}
		stem := m[1]
		if compileErrPathRe.MatchString(stem + ":1") {
			continue // named after its source (ilu__ilu_gdn_prep.cu.o): read above
		}
		var same []string
		for f := range u.content {
			base := path.Base(f)
			for _, ext := range objectSourceExts {
				if base == stem+ext {
					same = append(same, f)
				}
			}
		}
		if len(same) != 1 {
			continue
		}
		if count[same[0]] == 0 {
			order = append(order, same[0])
		}
		count[same[0]]++
	}
	if len(order) == 0 {
		return ""
	}
	sort.Strings(order)
	var b strings.Builder
	for _, f := range order {
		b.WriteString(fmt.Sprintf(compileOwnerLineFmt, f, count[f], u.whose(f)))
		since := u.changedSinceStart(f)
		if since == "" {
			since = u.notOnBranch(f)
		}
		b.WriteString(since)
		b.WriteString(u.buildLinesNaming(f))
	}
	return fmt.Sprintf(compileOwnersFmt, len(order), b.String())
}

// partWroteOthersBy: the files of other parts that conv's own commands changed in the unit's
// mirror (what mirror_writes.go set down as its), each with whose it is — and, where the unit
// has no record of its conversations' commands, what changed since the parts started
// (partWroteOthers). 11/24 03:34:27 the loader part was said to have written elementwise_parity.cu
// of layer_norm, which the unit's own conversation had changed at 03:25.
func partWroteOthersBy(unitID, conv, part string, files map[string][]string) []string {
	mirrorUnitsMu.Lock()
	u := mirrorUnits[unitID]
	mirrorUnitsMu.Unlock()
	if u == nil {
		return partWroteOthers(unitID, part, files)
	}
	mine := partName(part)
	whose := map[string]string{}
	for p, fs := range files {
		for _, f := range fs {
			whose[f] = p
		}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	seen := map[string]bool{}
	var out []string
	for _, w := range u.writes {
		if w.Conv != conv || seen[w.File] {
			continue
		}
		p := whose[w.File]
		if o, ok := u.owner[w.File]; ok && o != conv {
			p = partName(u.part[o])
		}
		if p == "" || p == mine {
			continue
		}
		seen[w.File] = true
		out = append(out, fmt.Sprintf("%s (%s)", w.File, p))
	}
	sort.Strings(out)
	return out
}

// changedBy: the conversations whose commands changed f in this attempt, the last first, each
// with its part; "no command" when none did. Called with u.mu held.
func (u *mirrorUnit) changedBy(f string) string {
	var by []string
	seen := map[string]bool{}
	for i := len(u.writes) - 1; i >= 0; i-- {
		w := u.writes[i]
		if w.File != f || seen[w.Conv] {
			continue
		}
		seen[w.Conv] = true
		by = append(by, fmt.Sprintf(mirrorChangedByFmt, partName(u.part[w.Conv]), shortID(w.Conv)))
	}
	if len(by) == 0 {
		return "no command of the unit's conversations"
	}
	return strings.Join(by, ", ")
}

// whose: the part whose file f is in the unit's mirror — first written by its conversation, or
// given it by the planner. Called with u.mu held.
func (u *mirrorUnit) whose(f string) string {
	if u.base[f] {
		// shared: who changed it this attempt, not "no conversation has written it" — 11/25
		// 06:31-06:48 src/rt/graph.cpp, which a command had made `static bool fail`, was said to be
		// no part's three times
		var by []string
		seen := map[string]bool{}
		for i := len(u.writes) - 1; i >= 0; i-- {
			w := u.writes[i]
			if w.File != f || seen[w.Conv] {
				continue
			}
			seen[w.Conv] = true
			by = append(by, fmt.Sprintf(mirrorChangedByFmt, partName(u.part[w.Conv]), shortID(w.Conv)))
		}
		if len(by) == 0 {
			return mirrorSharedUnchangedFmt
		}
		return fmt.Sprintf(mirrorSharedChangedFmt, strings.Join(by, ", "))
	}
	if o, ok := u.owner[f]; ok {
		return fmt.Sprintf(mirrorOwnedByFmt, partName(u.part[o]), shortID(o))
	}
	if p, ok := u.named[f]; ok {
		return fmt.Sprintf(mirrorNamedForFmt, p)
	}
	return "no part's (no conversation of the unit has written it)"
}

const (
	// a file the mirror held when the conversations began that no command of theirs changed
	mirrorSharedUnchangedFmt = "shared — the mirror held it when the conversations began, and no command of theirs has changed it"
	// %[1]s the conversations that changed it, the last first
	mirrorSharedChangedFmt = "shared — the mirror held it when the conversations began; changed since by %[1]s (the last first)"
	// %[1]s the part, %[2]s the conversation
	mirrorChangedByFmt = "%[1]s (conversation %[2]s)"
)

const (
	// %[1]s the gate, %[2]d files, %[3]s them with whose they are
	gateOwnersFmt = "[WHOSE FILES THE GATE %[1]s HOLDS ON — measured from the unit's mirror]\n%[2]d file(s):\n%[3]s"
	// %[1]s the file, %[2]s whose
	gateOwnerLineFmt = "  %[1]s: %[2]s\n"
	// %[1]s the unit, %[2]s the gate, %[3]s the files with whose they are
	gateOwnersLogFmt = "dev_preverify: unit %[1]s: the files %[2]s holds on: %[3]s"
)

// gateFileOwners: the files a gate holds on — 11/25 04:23:56 machine_down_during_test held on
// src/ix_router_top10_wave.cu — each with the part whose file it is in the unit's mirror, as
// compileErrorOwners gives the files a failed compile names.
func gateFileOwners(unitID, gate string, files []string) string {
	mirrorUnitsMu.Lock()
	u := mirrorUnits[unitID]
	mirrorUnitsMu.Unlock()
	if u == nil || len(files) == 0 {
		return ""
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	var b strings.Builder
	var said []string
	for _, f := range files {
		w := u.whose(f)
		b.WriteString(fmt.Sprintf(gateOwnerLineFmt, f, w))
		said = append(said, f+": "+w)
	}
	log.Printf(gateOwnersLogFmt, unitID, gate, strings.Join(said, "; "))
	return fmt.Sprintf(gateOwnersFmt, gate, len(files), b.String())
}

const (
	// %[1]d lines taken out, %[2]d put in
	// the mirror as it is when the report is made, which a command may have changed since the
	// verification began — 11/25 07:53:13 it showed the fix of the line 07:52:47 had failed on
	mirrorSinceStartFmt = "    its lines changed since %[4]s, as the mirror holds it now (%[3]s): %[1]d taken out, %[2]d put in\n"
	// what the lines are compared with
	mirrorSinceBeganText = "the conversations began"
	// %[1]s the branch
	mirrorSinceBranchFmt = "%[1]s, the branch the unit started from"
	// %[1]s the branch
	mirrorSinceNoBranchFmt = "the conversations began (%[1]s, the branch the unit started from, has no such file)"
	// %[1]s the line
	mirrorLineOutFmt = "    - %[1]s\n"
	mirrorLineInFmt  = "    + %[1]s\n"
	// %[1]d more lines
	mirrorLinesMoreFmt  = "    … %[1]d more\n"
	mirrorSinceLinesMax = 8 // lines of each kind given at most
)

// changedSinceStart: a file the mirror held when the conversations began, changed since — its
// lines taken out and put in, as the compiler's files are given. 11/25 06:31-06:48 three compiles
// failed on `static bool fail` in src/rt/graph.cpp, the branch's line being `bool fail`, and the
// conversations were given the compiler's line and not that a command of theirs had changed it.
// Called with u.mu held.
func (u *mirrorUnit) changedSinceStart(f string) string {
	old, ok := u.start[f]
	since := mirrorSinceBeganText
	// the branch the unit started from, when known: the mirror of a run started again begins
	// at the tree an earlier run parked, with that run's changes in it — 11/25 07:05 the mirror
	// began with src/rt/graph.cpp's `static bool fail`, a command of the run before had written
	if b, has, ref, known := mirrorBranchFile(u.unit, f); known {
		if has {
			old, ok, since = b, true, fmt.Sprintf(mirrorSinceBranchFmt, ref)
		} else {
			// a file the branch has not: compared with what the mirror held as the conversations
			// began — 11/25 12:48:22 tests/k39_integration/embed_parity.cu, not on the dev branch,
			// was said changed by embed (b10706e5) and none of the 19 lines it put in were given
			since = fmt.Sprintf(mirrorSinceNoBranchFmt, ref)
		}
	}
	now, ok2 := u.content[f]
	if !ok || !ok2 || bytes.Equal(old, now) {
		return ""
	}
	out, in := lineChanges(string(old), string(now))
	if len(out) == 0 && len(in) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf(mirrorSinceStartFmt, len(out), len(in), time.Now().UTC().Format("15:04:05"), since))
	for i, l := range out {
		if i == mirrorSinceLinesMax {
			b.WriteString(fmt.Sprintf(mirrorLinesMoreFmt, len(out)-i))
			break
		}
		b.WriteString(fmt.Sprintf(mirrorLineOutFmt, l))
	}
	for i, l := range in {
		if i == mirrorSinceLinesMax {
			b.WriteString(fmt.Sprintf(mirrorLinesMoreFmt, len(in)-i))
			break
		}
		b.WriteString(fmt.Sprintf(mirrorLineInFmt, l))
	}
	return b.String()
}

// lineChanges: the lines of old not in now and of now not in old, each counted as many times as
// it differs, in file order.
func lineChanges(old, now string) (out, in []string) {
	o, n := strings.Split(old, "\n"), strings.Split(now, "\n")
	left := map[string]int{}
	for _, l := range n {
		left[l]++
	}
	for _, l := range o {
		if left[l] > 0 {
			left[l]--
		} else {
			out = append(out, l)
		}
	}
	left = map[string]int{}
	for _, l := range o {
		left[l]++
	}
	for _, l := range n {
		if left[l] > 0 {
			left[l]--
		} else {
			in = append(in, l)
		}
	}
	return out, in
}

// mirrorBranch: per unit, the clone and the ref of the branch the unit started from.
var (
	mirrorBranchMu sync.Mutex
	mirrorBranch   = map[string][2]string{}          // unit -> {clone dir, ref}
	mirrorBranchAt = map[string]map[string]*[]byte{} // unit -> file -> its bytes on the ref (nil: not on it)
)

// noteMirrorBranch: the unit's mirror is compared with ref, read from the clone at dir.
func noteMirrorBranch(unitID, dir, ref string) {
	mirrorBranchMu.Lock()
	defer mirrorBranchMu.Unlock()
	mirrorBranch[unitID] = [2]string{dir, ref}
	mirrorBranchAt[unitID] = map[string]*[]byte{}
}

// mirrorBranchFile: f as the branch the unit started from holds it — its bytes, whether the
// branch has it, the ref — and whether a branch is known for the unit at all.
func mirrorBranchFile(unitID, f string) ([]byte, bool, string, bool) {
	mirrorBranchMu.Lock()
	defer mirrorBranchMu.Unlock()
	br, ok := mirrorBranch[unitID]
	if !ok {
		return nil, false, "", false
	}
	if c, ok := mirrorBranchAt[unitID][f]; ok {
		if c == nil {
			return nil, false, br[1], true
		}
		return *c, true, br[1], true
	}
	b, err := exec.Command("git", "-C", br[0], "show", br[1]+":"+f).Output()
	if err != nil {
		mirrorBranchAt[unitID][f] = nil
		return nil, false, br[1], true
	}
	mirrorBranchAt[unitID][f] = &b
	return b, true, br[1], true
}

const (
	// %[1]s why a part takes no line out of them, %[2]d the shared files written so far, %[3]s
	// them, %[4]d all the files the mirror held as the conversations began
	partSharedFmt = "[THE FILES THIS PART SHARES WITH THE UNIT'S OTHER CONVERSATIONS — measured from the unit's mirror]\neach is %[1]s; a command taking a line out of one, or changing one, has it written back as it was.\n%[2]d of them written in this attempt so far:\n%[3]sall %[4]d file(s) the mirror held as the conversations began are shared alike\n%[5]s"
	// %[1]d the copies, %[2]s where each is launched and what launches the kernel it copies
	partSharedCopiesFmt = "the lines of the %[1]d kernel(s) kernel_copied holds — each one's definition, its declarations, the statements launching it — are taken out of these files as out of the part's own:\n%[2]s\n"
	partSharedMax       = 24 // shared files named at most
)

// partSharedBlock: the files a part's conversation shares with the unit's others, as it starts.
// 11/25 12:11:52 the embed part (b10706e5) took the port map's 5 duplicate rows out and made
// src/rt/graph.cpp's fail static, both files the mirror held as the conversations began; the
// two were written back, and the part learned why with its next command's result, its round spent.
func partSharedBlock(unitID string) string {
	mirrorUnitsMu.Lock()
	u := mirrorUnits[unitID]
	mirrorUnitsMu.Unlock()
	if u == nil {
		return ""
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.base) == 0 {
		return ""
	}
	seen := map[string]bool{}
	var files []string
	add := func(f string) {
		if u.base[f] && !seen[f] {
			seen[f] = true
			files = append(files, f)
		}
	}
	add(PortMapPath(unitID))
	for _, w := range u.writes {
		add(w.File)
	}
	sort.Strings(files)
	var b strings.Builder
	for i, f := range files {
		if i == partSharedMax {
			b.WriteString(fmt.Sprintf(mirrorLinesMoreFmt, len(files)-i))
			break
		}
		b.WriteString("  " + f + "\n")
	}
	// the copies a part may take out of the shared files (takesOutOnlyAttemptLines): 12/02
	// 12:27:48 to 13:03:14 the five parts started with this block saying a line taken out of a
	// shared file is written back, and none changed src/ix_gdn.cu, src/ix_bf16_gemv.cu,
	// src/ix_shared_expert.cu or src/ilu_gdn_prep.cu, where kernel_copied held its 8 copies at the
	// verifications of 12:44:35, 12:52:52 and 13:03:33
	copies := ""
	if held := copiedHeldLinesOf(unitID); len(held) > 0 {
		if calls := kernelCopiedCalls(u.dir, held); len(calls) > 0 {
			copies = fmt.Sprintf(partSharedCopiesFmt, len(held), strings.Join(calls, "\n"))
		}
	}
	return fmt.Sprintf(partSharedFmt, mirrorSharedFmt, len(files), b.String(), len(u.base), copies)
}

// %[1]s the reference definition whose row was taken out
const mirrorPortRefFmt = "the port map, shared by all the unit's parts: a part takes out no row of a reference definition of the unit's, port_incomplete's, while no other row maps it — its command left %[1]s with none"

const (
	// %[1]s the conversation, %[2]s its part, %[3]d rows, %[4]s the map
	mirrorUncountedLogFmt = "mirror: a command of %[1]s (%[2]s) put %[3]d row(s) into %[4]s that no gate counts — taken out again"
	// %[1]d rows, %[2]s the map, %[3]s them
	mirrorUncountedFmt = "\n[THE UNIT'S PORT MAP — measured on this machine]\nthe kernel took out again %[1]d row(s) this command put into %[2]s, rows no gate counts: column 1 and 2 are neither a definition of the unit's reference files, nor missing:<group> of a group the planner's missing lines give, nor a reference kernel another unit's port map ports, or column 3 and 4 name a kernel kernel_copied held at the last verification:\n%[3]s"
)

// takeOutUncountedRows: the rows a command put into the integration unit's port map whose
// column 1 and 2 are none of what a gate counts — a definition of the unit's reference files
// (port_incomplete's), missing:<group> of a group the planner's missing lines give
// (kernel_unported's), a reference kernel another unit's map ports (kernel_unported's) — taken out
// of the map again, the rest of the command's change kept; port_extra and port_ref_file_unknown
// name such rows. done: files already written back. Called with u.mu held.
func (u *mirrorUnit) takeOutUncountedRows(before, after map[string]mirrorStat, done map[string]bool) []string {
	f := PortMapPath(u.unit)
	refs := portMapRefSymbols(u.unit)
	if done[f] || len(refs) == 0 || len(integrationAnswerOf(u.unit).Ops) == 0 {
		return nil
	}
	changed := false
	for _, w := range mirrorDiff(before, after) {
		if w.File == f && !w.Removed {
			changed = true
		}
	}
	was, ok := u.content[f]
	if !changed || !ok {
		return nil
	}
	p := filepath.Join(u.dir, filepath.FromSlash(f))
	now, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	held := map[string]bool{}
	for _, l := range strings.Split(string(was), "\n") {
		held[l] = true
	}
	keep, out := rowsNoGateCounts(u.dir, u.unit, refs, string(now), held)
	if len(out) == 0 || os.WriteFile(p, []byte(keep), 0o644) != nil {
		return nil
	}
	return out
}

// rowsNoGateCounts: the integration unit's map text with its rows no gate counts taken out —
// column 1 and 2 neither one of refs (the unit's reference definitions), nor missing:<group> of
// a group the planner's missing lines give, nor in column 2 the name of a reference kernel another
// unit's map in ws ports (kernel_unported's count) — and those rows, each as "<col1> <col2> <col3> <col4>"; a line of held is kept as it is.
func rowsNoGateCounts(ws, unitID string, refs map[string]bool, text string, held map[string]bool) (string, []string) {
	ported := integrationPortedRefs(ws, unitID)
	copies := copiedHeldOf(unitID)
	// kernel_unported counts a row by its columns 1 and 2 — a reference kernel another unit's map
	// ports, by its file and name (integrationPortRows); 12/01 06:04:38 it counted column 2 alone,
	// and the rows src/kernels/gdn_parity.cpp beta_sigmoid → src/ilu_gdn_prep.cu beta_sigmoid_kernel
	// and 13 like them were kept for it, which port_extra named — 30 such rows at 12/02 13:50:12
	var keep, out []string
	for _, l := range strings.Split(text, "\n") {
		k := portRowKey(l)
		if k == "" || held[l] {
			keep = append(keep, l)
			continue
		}
		col1, _, _ := strings.Cut(k, "\t")
		// a missing:<group> row kernel_unported reads as such alone, whatever column 2 names:
		// 12/01 10:49:35 missing:…linear_attn.in_proj_qkv.weight gate_kernel → src/ilu_gdn_prep.cu
		// gate_kernel, a group no missing line of the planner's names, was kept for its column 2,
		// and port_ref_file_unknown and port_extra named it and two rows like it
		_, byName := ported[k]
		byName = byName && !strings.HasPrefix(col1, integrationMissingPrefix)
		// a row writing into a kernel kernel_copied held at the last verification counts for no
		// gate, kernel_unported asking none for it: 12/02 11:18:24 to 11:39:50 the rows
		// src/kernels/gdn_parity.cpp beta_sigmoid → src/ilu_gdn_prep.cu beta_sigmoid,
		// …linear_attn.A_log gdn_step_kernel → src/ix_gdn.cu gdn_step_kernel and 24 like them
		// were kept for column 2, and port_extra and port_ref_file_unknown named them in turn
		if c := strings.Split(strings.TrimRight(l, "\r"), "\t"); !refs[k] && len(c) >= 4 && copies[strings.TrimSpace(c[2])+"\t"+symbolBase(strings.TrimSpace(c[3]))] {
			out = append(out, strings.ReplaceAll(strings.TrimRight(l, "\r"), "\t", " "))
			continue
		}
		if refs[k] || byName || plannerMissingRow(unitID, col1) {
			keep = append(keep, l)
			continue
		}
		out = append(out, strings.ReplaceAll(strings.TrimRight(l, "\r"), "\t", " "))
	}
	return strings.Join(keep, "\n"), out
}

// %[1]s the repository, %[2]s the unit, %[3]d rows, %[4]s the map, %[5]s them
const startMapRowsLogFmt = "dev_run: %[1]s integration unit %[2]s: at the start of its attempt %[3]d row(s) of %[4]s that no gate counts were taken out of the mirror's map: %[5]s"

// startMapRowsNoGateCounts: at the start of the integration unit's attempt, the rows of its port
// map in the mirror that no gate counts, taken out — the map the attempt continues from holds
// rows conversations of earlier attempts put in, which a command of this one would not be let
// keep (takeOutUncountedRows). 12/01 04:09:24 the attempt continued from the tree parked at
// 02:42:44 failed port_extra on the same 34 rows and port_ref_file_unknown on the same
// tests/k39_integration/gdn_parity.cu rows. It returns the rows taken out.
func startMapRowsNoGateCounts(mirror, unitID string) []string {
	refs := portMapRefSymbols(unitID)
	if len(refs) == 0 || len(integrationAnswerOf(unitID).Ops) == 0 {
		return nil
	}
	p := filepath.Join(mirror, filepath.FromSlash(PortMapPath(unitID)))
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	keep, out := rowsNoGateCounts(mirror, unitID, refs, string(b), nil)
	if len(out) == 0 || os.WriteFile(p, []byte(keep), 0o644) != nil {
		return nil
	}
	return out
}

// %[1]s the repository, %[2]s the unit, %[3]d rows, %[4]s the map, %[5]s them
const startMapDuplicatesLogFmt = "dev_run: %[1]s integration unit %[2]s: at the start of its attempt %[3]d later row(s) of %[4]s for a reference definition an earlier row maps were taken out of the mirror's map, port_incomplete counting the earlier row and not the later: %[5]s"

// startMapDuplicateRows: at the start of the integration unit's attempt, the later rows of its
// port map in the mirror for a reference definition of syms that an earlier row maps, taken out
// where port_incomplete (portMissing) counts the definition with the earlier row and not with the
// later one, which the map's reading takes (readPortMap keeps the last); port_extra names such a
// row "a second line for a definition line N already maps". 12/01 08:36:54 port_extra named the 6
// rows 184-189 of the map — src/kernels/kv_q8_parity.cpp ck, dalloc, g_fail given
// qsa_bf16_layer.cu's kernels, src/kernels/gr_parity.cpp check, reference, to_bf16 given
// src/ix_mmvq_wave.cu mmvq_wave_kernel — whose rows 36, 38, 43-46 map each to itself, and
// port_incomplete failed on them, two verifications in a row. It returns the rows taken out.
func startMapDuplicateRows(mirror, unitID string, syms []RefSymbol) []string {
	if len(syms) == 0 || len(integrationAnswerOf(unitID).Ops) == 0 {
		return nil
	}
	p := filepath.Join(mirror, filepath.FromSlash(PortMapPath(unitID)))
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	sym := map[string]RefSymbol{}
	for _, s := range syms {
		sym[s.File+"\t"+s.Name] = s
	}
	lines := strings.Split(string(b), "\n")
	seen := map[string]int{}
	dup := map[string]bool{}
	for _, l := range lines {
		if k := portRowKey(l); k != "" {
			if _, own := sym[k]; own {
				seen[k]++
				if seen[k] > 1 {
					dup[k] = true
				}
			}
		}
	}
	if len(dup) == 0 {
		return nil
	}
	firstOnly := func(take map[string]bool) []string {
		var keep []string
		had := map[string]bool{}
		for _, l := range lines {
			k := portRowKey(l)
			if take[k] && had[k] {
				continue
			}
			had[k] = true
			keep = append(keep, l)
		}
		return keep
	}
	counts := func(text string) map[string]bool {
		if os.WriteFile(p, []byte(text), 0o644) != nil {
			return nil
		}
		ok := map[string]bool{}
		for k := range dup {
			ok[k] = len(portMissing(mirror, unitID, []RefSymbol{sym[k]})) == 0
		}
		return ok
	}
	withFirst := counts(strings.Join(firstOnly(dup), "\n"))
	withLast := counts(string(b))
	take := map[string]bool{}
	for k := range dup {
		if withFirst[k] && !withLast[k] {
			take[k] = true
		}
	}
	if len(take) == 0 {
		return nil
	}
	keep := firstOnly(take)
	var out []string
	had := map[string]bool{}
	for _, l := range lines {
		k := portRowKey(l)
		if take[k] && had[k] {
			out = append(out, strings.ReplaceAll(strings.TrimRight(l, "\r"), "\t", " "))
		}
		had[k] = true
	}
	if os.WriteFile(p, []byte(strings.Join(keep, "\n")), 0o644) != nil {
		return nil
	}
	return out
}

// %[1]s kernel_copied's lines for the kernels the command put in
const mirrorNewCopyFmt = "a kernel kernel_copied holds that the file did not define before — the kernel another unit ported is the one to call: %[1]s"

// undoNewCopies: the files a command made define a kernel kernel_copied holds — the name and the
// parameter types of a kernel another unit's port map ports into another file — that the file did
// not define before, and that the command took out of no other file, each written back as it was
// (removed when the command made it). done: files already written back. Called with u.mu held.
func (u *mirrorUnit) undoNewCopies(before, after map[string]mirrorStat, done []string) []string {
	var changed []string
	for _, w := range mirrorDiff(before, after) {
		if !w.Removed && !hasPrefixAny(done, w.File+" (") {
			changed = append(changed, w.File)
		}
	}
	now := unitKernels(u.dir, changed)
	if len(now) == 0 {
		return nil
	}
	was := func(f string) map[string]bool {
		m := map[string]bool{}
		b, ok := u.content[f]
		if !ok {
			b, ok = u.start[f]
		}
		if ok {
			for _, k := range kernelNamesIn(string(b)) {
				m[k] = true
			}
		}
		return m
	}
	moved := map[string]bool{} // kernels the command took out of a file that defined them
	for _, f := range changed {
		has := map[string]bool{}
		for _, k := range now[f] {
			has[k] = true
		}
		for k := range was(f) {
			if !has[k] {
				moved[k] = true
			}
		}
	}
	lines := map[string][]string{}
	for _, l := range integrationCopiedKernels(u.dir, u.unit, now) {
		fs := strings.Fields(l)
		if len(fs) < 2 || moved[fs[1]] || was(fs[0])[fs[1]] {
			continue
		}
		lines[fs[0]] = append(lines[fs[0]], strings.TrimSpace(l))
	}
	var out []string
	for f, ls := range lines {
		why := f + " (" + fmt.Sprintf(mirrorNewCopyFmt, strings.Join(ls, "; ")) + ")"
		if _, had := before[f]; !had {
			if os.Remove(filepath.Join(u.dir, filepath.FromSlash(f))) == nil {
				out = append(out, why)
			}
		} else if u.writeBack(f) {
			out = append(out, why)
		}
	}
	sort.Strings(out)
	return out
}

// %[1]s the reference definitions and the rows that renamed them
const mirrorPortRefRenamedFmt = "the port map: a row of a reference definition of the unit's that keeps the reference's name is not given another name, port_incomplete counting the integration unit's counterpart only under the reference's — its command renamed %[1]s"

// portRefRenamed: for the unit's port map, each reference definition whose row in the kept map
// keeps the reference's name and whose row in the map as it is now gives another, with that row
// ("" when none, or for another file). Called with u.mu held.
func (u *mirrorUnit) portRefRenamed(f string) string {
	if f != PortMapPath(u.unit) {
		return ""
	}
	was, ok := u.content[f]
	if !ok {
		return ""
	}
	now, _ := os.ReadFile(filepath.Join(u.dir, filepath.FromSlash(f)))
	return refRowRenamed(portMapRefSymbols(u.unit), string(was), string(now))
}

// refRowRenamed: refRowTakenOut's sibling — each reference definition of refs that was's row
// maps under the reference's own name and now's row maps under another, as
// "<file> <name> → <file> <name>", joined by "; " ("" when none).
func refRowRenamed(refs map[string]bool, was, now string) string {
	last := func(text string) map[string][2]string {
		m := map[string][2]string{}
		for _, l := range strings.Split(text, "\n") {
			f := strings.Split(strings.TrimRight(l, "\r"), "\t")
			if len(f) < 4 {
				continue
			}
			m[strings.TrimSpace(f[0])+"\t"+strings.TrimSpace(f[1])] = [2]string{strings.TrimSpace(f[2]), strings.TrimSpace(f[3])}
		}
		return m
	}
	w, n := last(was), last(now)
	var out []string
	for k, r := range w {
		if !refs[k] {
			continue
		}
		_, name, _ := strings.Cut(k, "\t")
		if symbolBase(r[1]) != symbolBase(name) {
			continue // it did not keep the reference's name
		}
		if m, ok := n[k]; ok && symbolBase(m[1]) != symbolBase(name) {
			out = append(out, strings.Replace(k, "\t", " ", 1)+" → "+m[0]+" "+m[1])
		}
	}
	sort.Strings(out)
	return strings.Join(out, "; ")
}

// portRefTakenOut: for the unit's port map, a reference definition a row of the kept map maps and
// no row of the map as it is now does ("" when none, or for another file). Called with u.mu held.
func (u *mirrorUnit) portRefTakenOut(f string) string {
	if f != PortMapPath(u.unit) {
		return ""
	}
	was, ok := u.content[f]
	if !ok {
		return ""
	}
	now, _ := os.ReadFile(filepath.Join(u.dir, filepath.FromSlash(f)))
	d, _ := refRowTakenOut(portMapRefSymbols(u.unit), string(was), string(now))
	return d
}

// takesOutOnlyAttemptLines: whether every line the file as it is now lacks of the kept one is a
// line the attempt put in — not one of the branch the unit started from (or, that branch not
// known, of the mirror as its conversations began). 11/25 16:03:11 and 16:22:14 the compile
// failed on embed_parity.cu:133, the e2e_embed_main the embed part had added at 12:2x: a part
// could add a line to a shared file and no part take it out again, and the file is not on
// einsteinOS/dev-c880662efd at all. Called with u.mu held.
func (u *mirrorUnit) takesOutOnlyAttemptLines(f, conv string) bool {
	was, ok := u.content[f]
	if !ok {
		return false
	}
	now, err := os.ReadFile(filepath.Join(u.dir, filepath.FromSlash(f)))
	if err != nil {
		return false
	}
	// the rows of the port map that map the unit's reference definitions, whether or not the
	// branch holds the map (port_check_now.go)
	if u.portRefTakenOut(f) != "" {
		return false
	}
	var base []byte
	if b, has, _, known := mirrorBranchFile(u.unit, f); known {
		if !has {
			return true // no line of it is the branch's
		}
		base = b
	} else if s, ok := u.start[f]; ok {
		base = s
	} else {
		return false
	}
	count := func(b []byte) map[string]int {
		m := map[string]int{}
		for _, l := range strings.Split(string(b), "\n") {
			m[l]++
		}
		return m
	}
	baseN, nowN := count(base), count(now)
	// in the unit's port map a row whose definition another row still maps is a second row for
	// it, whoever put it in and whether or not the branch holds it: taking it out leaves the
	// definition mapped. 11/30 07:55:30 to 08:29:48 port_extra went from 16 to 52 such rows, the
	// parts' commands could take out none the branch held nor any another part had put in, and
	// the rows only grew
	// The row a definition's first is the one port_extra keeps ("a second line for a definition
	// line N already maps"): only a later one is a second row, so a part cannot keep a row whose
	// counterpart port_incomplete refuses in place of the first.
	still := map[string]bool{}
	first := map[string]string{}
	if f == PortMapPath(u.unit) {
		for _, l := range strings.Split(string(now), "\n") {
			if k := portRowKey(l); k != "" {
				still[k] = true
			}
		}
		for _, l := range strings.Split(string(was), "\n") {
			if k := portRowKey(l); k != "" && first[k] == "" {
				first[k] = l
			}
		}
	}
	out, _ := lineChanges(string(was), string(now))
	copyLines := copiedKernelLines(string(was), f, copiedHeldOf(u.unit))
	for _, l := range out {
		if k := portRowKey(l); k != "" && still[k] && first[k] != l {
			continue
		}
		// a line of a kernel kernel_copied held at the last verification — its definition, a
		// declaration of it, a launch of it — taken out: the copy taken out and the ported kernel
		// called in its place. 12/02 10:46:09 to 11:47 the copies stood in src/ix_gdn.cu,
		// src/ix_bf16_gemv.cu, src/ix_shared_expert.cu and src/ilu_gdn_prep.cu, files the
		// mirror held when the conversations began, which a part could only add lines to: the
		// parts appended to them and wrote rows of the port map
		if copyLines[l] {
			continue
		}
		if nowN[l] < baseN[l] {
			return false // a line the branch holds taken out
		}
		// a line another conversation of the attempt put in: 11/26 15:00 to 15:44 the qsa,
		// gdn, layer_norm and embed parts each wrote the port map over as their sandboxes held
		// it, each taking out the rows the others had put in — the embed part's of 15:44:12 left
		// 74 of the 181, and port_incomplete went to 168 of 168
		if by := u.linesBy[f][l]; by != "" && by != conv && nowN[l] == 0 {
			return false
		}
	}
	return true
}

// noteAddedLines records, for each file a command of conv changed, the lines it added that no
// command of the attempt had added before. Called with u.mu held, before keep.
func (u *mirrorUnit) noteAddedLines(conv string, files []string) {
	for _, f := range files {
		now, err := os.ReadFile(filepath.Join(u.dir, filepath.FromSlash(f)))
		if err != nil {
			continue
		}
		_, in := lineChanges(string(u.content[f]), string(now))
		for _, l := range in {
			if l == "" {
				continue
			}
			if u.linesBy == nil {
				u.linesBy = map[string]map[string]string{}
			}
			if u.linesBy[f] == nil {
				u.linesBy[f] = map[string]string{}
			}
			if _, had := u.linesBy[f][l]; !had {
				u.linesBy[f][l] = conv
			}
		}
	}
}

// A build a command runs on this machine writes its outputs into the mirror. 12/22 05:39:08 and
// 05:45:47 a command of the integration's conversation and one of the forward part each changed
// 44 files of the mirror, every one of them a .bc a compile leaves beside its source
// (src/ilu_gdn_prep.bc, tests/test_router.bc, ...): each was set down as the mirror changing,
// what starts a verification of it or marks the running one stale, and no verification takes a
// file with a NUL byte (snapshotTree) — nor was the command told that.
const (
	// %[1]s the conversation, %[2]s its part, %[3]d the files, %[4]s their kinds
	mirrorBuiltLogFmt = "mirror: a command of %[1]s (%[2]s) wrote %[3]d build output(s) into the unit's mirror (%[4]s) — no verification takes them, and none was started for them"
	// %[1]d the files, %[2]s their kinds, %[3]s the directories they are in — their names are not
	// given, a file named in a command's result being read as one it must answer for
	// (TestABuildsOutputIsNoConversationsFile)
	mirrorBuiltFmt = "\n[THE UNIT'S MIRROR — measured on this machine]\nthis command wrote %[1]d file(s) a compiler or a linker writes (%[2]s) into the mirror, in %[3]s\nno verification takes them and none is parked with the unit's tree: a verification builds the mirror's sources itself.\n"
)

// mirrorBuiltDirs: the directories files are in, each once, in order, "src/", "." for the top.
func mirrorBuiltDirs(files []string) []string {
	seen := map[string]bool{}
	var dirs []string
	for _, f := range files {
		d := filepath.ToSlash(filepath.Dir(strings.TrimSuffix(f, " (removed)")))
		if d != "." {
			d += "/"
		}
		if !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	sort.Strings(dirs)
	return dirs
}

// mirrorBuiltExts: the extensions of files, each with how many, "12 .bc, 3 .o".
func mirrorBuiltExts(files []string) string {
	n := map[string]int{}
	for _, f := range files {
		n[strings.ToLower(filepath.Ext(strings.TrimSuffix(f, " (removed)")))]++
	}
	var exts []string
	for e := range n {
		exts = append(exts, e)
	}
	sort.Slice(exts, func(i, j int) bool {
		if n[exts[i]] != n[exts[j]] {
			return n[exts[i]] > n[exts[j]]
		}
		return exts[i] < exts[j]
	})
	var out []string
	for _, e := range exts {
		out = append(out, fmt.Sprintf("%d %s", n[e], e))
	}
	return strings.Join(out, ", ")
}

// buildOutputExts: what a compiler or a linker writes, not what a conversation ports.
var buildOutputExts = map[string]bool{".bc": true, ".o": true, ".a": true, ".so": true, ".d": true, ".obj": true, ".ll": true, ".fatbin": true, ".cubin": true, ".pyc": true}

// buildOutput: whether a file of the mirror is a build's output. 11/25 23:20:44 a command of
// the loader part was written back for 45 file(s), 44 of them .bc the qsa part's build had
// written first: a build of one conversation made them the owner's, and every other
// conversation's build had its own output written back, stale, under the next build's feet.
func buildOutput(f string) bool {
	return buildOutputExts[strings.ToLower(filepath.Ext(f))]
}

// mirrorWritesSince: what the commands of unitID's conversations changed in its mirror from t on,
// "<time> <conversation> (<part>) <file>", in order.
func mirrorWritesSince(unitID string, t time.Time) []string {
	mirrorUnitsMu.Lock()
	u := mirrorUnits[unitID]
	mirrorUnitsMu.Unlock()
	if u == nil {
		return nil
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	var out []string
	for _, w := range u.writes {
		if w.At.Before(t) {
			continue
		}
		f := w.File
		if w.Removed {
			f += " (removed)"
		}
		out = append(out, fmt.Sprintf("%s %s (%s) %s", w.At.Format("15:04:05"), shortID(w.Conv), partName(u.part[w.Conv]), f))
	}
	return out
}

// copiedKernelLines: the lines of text, the file f, that belong to a kernel copies holds for f
// ("<file>\t<name>", copiedKernelSet) — its definition from the line of __global__ (and a
// template line above it) to its closing brace, a declaration of it, and each statement launching
// it (<name><<<…>>>(…);) to its semicolon.
func copiedKernelLines(text, f string, copies map[string]bool) map[string]bool {
	out := map[string]bool{}
	if len(copies) == 0 || text == "" {
		return out
	}
	lineStart := func(i int) int { return strings.LastIndex(text[:i], "\n") + 1 }
	lineEnd := func(i int) int {
		if j := strings.Index(text[i:], "\n"); j >= 0 {
			return i + j
		}
		return len(text)
	}
	take := func(from, to int) {
		for _, l := range strings.Split(text[lineStart(from):lineEnd(to)], "\n") {
			if strings.TrimSpace(l) != "" {
				out[l] = true
			}
		}
	}
	for k := range copies {
		file, name, _ := strings.Cut(k, "\t")
		if file != f || name == "" {
			continue
		}
		q := regexp.QuoteMeta(name)
		for _, m := range regexp.MustCompile(`__global__[^{;]*?\b`+q+`\s*\(`).FindAllStringIndex(text, -1) {
			from := m[0]
			if ls := lineStart(from); ls > 0 {
				if prev := text[lineStart(ls-1) : ls-1]; strings.HasPrefix(strings.TrimSpace(prev), "template") {
					from = ls - 1
				}
			}
			pc := matchParen(text, m[1]-1)
			if pc < 0 {
				continue
			}
			rest := strings.TrimLeft(text[pc+1:], " \t\r\n")
			end := len(text) - len(rest)
			switch {
			case strings.HasPrefix(rest, ";"):
			case strings.HasPrefix(rest, "{"):
				d := 0
				for i := end; i < len(text); i++ {
					if text[i] == '{' {
						d++
					} else if text[i] == '}' {
						if d--; d == 0 {
							end = i
							break
						}
					}
				}
			default:
				continue
			}
			take(from, end)
		}
		for _, m := range regexp.MustCompile(`\b`+q+`\s*<<<`).FindAllStringIndex(text, -1) {
			end := m[1]
			d := 0
			for i := m[1]; i < len(text); i++ {
				switch text[i] {
				case '(':
					d++
				case ')':
					d--
				}
				if text[i] == ';' && d <= 0 {
					end = i
					break
				}
			}
			take(m[0], end)
		}
	}
	return out
}

// %[1]s the repository, %[2]s the unit, %[3]d the copies
const startCopiedLogFmt = "dev_run: %[1]s integration unit %[2]s: at the start of its attempt kernel_copied holds %[3]d kernel(s) of the mirror"

// startCopiedKernels: the lines of kernel_copied for the mirror at the start of the integration
// unit's attempt — the kernels of its files that differ from the branch the unit started from —
// for its rows and its parts' commands to go by before a verification measures them (copiedHeld):
// 12/02 10:46:09, the first verification of the attempt, came 10 minutes and more after its
// conversations began on the tree parked with its 8 copies. Nothing where the branch is unknown.
func startCopiedKernels(mirror, unitID string) []string {
	if _, _, _, known := mirrorBranchFile(unitID, ""); !known {
		return nil
	}
	var changed []string
	filepath.WalkDir(mirror, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(mirror, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") && rel != "." {
				return filepath.SkipDir
			}
			return nil
		}
		switch filepath.Ext(p) {
		case ".cu", ".cuh", ".cpp", ".cc", ".h", ".hpp":
		default:
			return nil
		}
		now, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		if b, has, _, _ := mirrorBranchFile(unitID, rel); !has || !bytes.Equal(b, now) {
			changed = append(changed, rel)
		}
		return nil
	})
	return integrationCopiedKernels(mirror, unitID, unitKernels(mirror, changed))
}

// linkUndefinedRe: a function the linker found no definition of — "undefined reference to
// `baloon::kg::bf16_gemv_split(unsigned short const*, …)'".
var linkUndefinedRe = regexp.MustCompile("undefined reference to `([^`']+)'")

const (
	// %[1]d functions, %[2]s them
	linkLostDefsFmt = "\n[WHERE THE LINKER'S UNDEFINED FUNCTIONS WERE DEFINED — measured from the unit's mirror when its conversations began and now]\n%[1]d function(s) defined then and in no file of the mirror now:\n%[2]s"
	// %[1]s the function, %[2]s the file that defined it, %[3]s whose the file is
	linkLostDefLineFmt = "  %[1]s: defined in %[2]s when the conversations began — %[3]s\n"
)

// linkLostDefinitions: each function the failed build's linker found undefined that a file of the
// mirror defined when the unit's conversations began and no file defines now, with that file and
// who has changed it. 12/04 03:21:33 and 03:44:25 build.sh stopped linking shared_expert_parity on
// bf16_gemv_split, bf16_gemv_fp32_mmvf and native_gdn_beta_gate, and from 03:41 to 03:47 the
// conversations grepped the tree for them a dozen times.
func linkLostDefinitions(unitID, out string) string {
	mirrorUnitsMu.Lock()
	u := mirrorUnits[unitID]
	mirrorUnitsMu.Unlock()
	if u == nil || out == "" {
		return ""
	}
	want := map[string]bool{}
	for _, m := range linkUndefinedRe.FindAllStringSubmatch(lastCommandOut(out), -1) {
		name := m[1]
		if i := strings.Index(name, "("); i >= 0 {
			name = name[:i]
		}
		if name = lastName(strings.TrimSpace(name)); name != "" && name != "main" {
			want[name] = true
		}
	}
	if len(want) == 0 {
		return ""
	}
	now := map[string]bool{}
	for _, s := range treeFuncSites(u.dir) {
		if s.Def {
			now[lastName(s.Name)] = true
		}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	then := map[string]string{} // function -> the file defining it when the conversations began
	files := make([]string, 0, len(u.start))
	for f := range u.start {
		files = append(files, f)
	}
	sort.Strings(files)
	for _, f := range files {
		if !portSourceExts[strings.ToLower(filepath.Ext(f))] {
			continue
		}
		for _, s := range scanFuncSites(f, string(u.start[f])) {
			n := lastName(s.Name)
			if s.Def && want[n] && !now[n] && then[n] == "" {
				then[n] = f
			}
		}
	}
	if len(then) == 0 {
		return ""
	}
	names := make([]string, 0, len(then))
	for n := range then {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		b.WriteString(fmt.Sprintf(linkLostDefLineFmt, n, then[n], u.whose(then[n])))
	}
	return fmt.Sprintf(linkLostDefsFmt, len(names), b.String())
}

const (
	// %[1]d functions, %[2]s them
	linkNotTakenFmt = "\n[UNDEFINED FUNCTIONS THE MIRROR DEFINES — measured from the mirror and build.sh's link commands]\n%[1]d function(s) the linker found undefined that a source of the mirror defines, its link taking in no object of that source:\n%[2]s"
	// %[1]s the function, %[2]s the source defining it, %[3]s the link's output, %[4]s the object it failed in
	linkNotTakenLineFmt = "  %[1]s: defined in %[2]s — the link of %[3]s, which failed in %[4]s.o, names no object of it\n"
)

// linkNotTakenIn: each function the failed build's linker found undefined that a source of the
// mirror defines now, when the link command that failed — the one taking in the object the
// linker failed in — names no object of that source. 12/04 03:52:40 and 04:00:13 the link of
// shared_expert_parity failed on bf16_gemv_split and native_gdn_beta_gate, which
// src/kernels/gpu/gemv_bf16.cu and gdn_native_pre.cu defined, and the conversations grepped
// build.sh for shared_expert_parity's line four times.
func linkNotTakenIn(mirror, out string, build ProcTrace, unitID ...string) string {
	if mirror == "" || out == "" {
		return ""
	}
	want := map[string]string{} // function -> the object the linker failed in
	ls := strings.Split(lastCommandOut(out), "\n")
	obj := ""
	for _, l := range ls {
		if m := compileErrObjectRe.FindStringSubmatch(l); m != nil {
			obj = m[1]
			continue
		}
		m := linkUndefinedRe.FindStringSubmatch(l)
		if m == nil || obj == "" || compileErrPathRe.MatchString(obj+":1") {
			if m == nil && !strings.HasPrefix(strings.TrimSpace(l), "/usr/bin/ld:") && !strings.HasPrefix(l, "(.text") {
				obj = "" // the object's errors end where the linker's lines do
			}
			continue
		}
		name := m[1]
		if i := strings.Index(name, "("); i >= 0 {
			name = name[:i]
		}
		if name = lastName(strings.TrimSpace(name)); name != "" && name != "main" && want[name] == "" {
			want[name] = obj
		}
	}
	if len(want) == 0 {
		return ""
	}
	defs := map[string][]string{} // function -> the sources defining it
	for _, s := range treeFuncSites(mirror) {
		n := lastName(s.Name)
		if !s.Def || want[n] == "" || headerExts[strings.ToLower(filepath.Ext(s.File))] {
			continue
		}
		defs[n] = append(defs[n], s.File)
	}
	names := make([]string, 0, len(defs))
	for n := range defs {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	count := 0
	for _, n := range names {
		link, target := "", ""
		for _, cl := range buildCmdlines(build) {
			if !strings.Contains(cl, want[n]+".o") {
				continue
			}
			for _, m := range outputArgRe.FindAllStringSubmatch(cl, -1) {
				if !strings.HasSuffix(m[1], ".o") {
					link, target = cl, m[1]
				}
			}
			if link != "" {
				break
			}
		}
		if link == "" {
			continue
		}
		for _, f := range defs[n] {
			stem := strings.TrimSuffix(path.Base(f), path.Ext(f))
			if strings.Contains(link, stem) {
				continue
			}
			b.WriteString(fmt.Sprintf(linkNotTakenLineFmt, n, f, target, want[n]))
			if len(unitID) > 0 {
				b.WriteString(buildLinesNamingOf(unitID[0], target))
			}
			count++
			break
		}
	}
	if count == 0 {
		return ""
	}
	return fmt.Sprintf(linkNotTakenFmt, count, b.String())
}

// includedFromRe: a line of the include chain a compiler gives before an error — clang's "In file
// included from src/kernels/gpu/shared_expert_k.cu:211:", gcc's "                 from x.h:5,".
var includedFromRe = regexp.MustCompile(`^(?:In file included from|\s+from) ([A-Za-z0-9_./+-]+):(\d+)[:,]`)

const (
	// %[1]d lines, %[2]s them
	includeLinesFmt = "\n[THE INCLUDES THE COMPILER'S ERRORS CAME THROUGH — measured from its output and the unit's mirror]\n%[1]d line(s):\n%[2]s"
	// %[1]s the file, %[2]s the line number, %[3]s the line, %[4]s who put it in
	includeLineFmt = "  %[1]s:%[2]s: %[3]s — %[4]s\n"
	// the line held by the mirror when the unit's conversations began
	includeLineHeldFmt = "the mirror held it when the conversations began"
	// %[1]s the conversation that put it in
	includeLinePutInFmt = "put in by %[1]s"
	// %[1]s the file as the compiler named it, %[2]s the line number: 12/14 04:11:29 to 04:18:28
	// the errors of include/baloon/gdn_vwin_fwd.hpp came through
	// /tmp/einsteinos_tmp_uintegration6801c77ff6f7/baloon_integration_whole/hdr_check.cpp:1, a file
	// build.sh wrote and compiled, and the includes given were none
	includeLineOutsideFmt = "  %[1]s:%[2]s — not a file of the unit's mirror\n"
)

// includeLinesOf: each line of a file of the unit's mirror through which an error the failed
// build's output gives was included — the line as the mirror holds it now, and the conversation
// that put it in. 12/04 04:05:21 the redefinition of THREADS in gemv_bf16.cu came through line
// 211 of shared_expert_k.cu, an include of that .cu the unit's conversation had put in at
// 03:55:20, and the file's changed lines given beside the error stopped 88 lines before it.
func includeLinesOf(unitID, out string) string {
	mirrorUnitsMu.Lock()
	u := mirrorUnits[unitID]
	mirrorUnitsMu.Unlock()
	if u == nil || out == "" {
		return ""
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	ls := strings.Split(out, "\n")
	seen := map[string]bool{}
	var b strings.Builder
	n := 0
	for i := 0; i < len(ls); i++ {
		var chain [][]string
		j := i
		for ; j < len(ls); j++ {
			m := includedFromRe.FindStringSubmatch(ls[j])
			if m == nil {
				break
			}
			chain = append(chain, m[1:])
		}
		if len(chain) == 0 {
			continue
		}
		i = j
		if j >= len(ls) || !strings.Contains(ls[j], "error:") {
			continue
		}
		for _, c := range chain {
			file := u.mirrorFileOf(filepath.ToSlash(c[0]))
			if file == "" {
				// a file build.sh made outside the workspace, with the lines of build.sh naming it
				key := path.Base(c[0]) + ":" + c[1]
				if seen[key] {
					continue
				}
				seen[key] = true
				b.WriteString(fmt.Sprintf(includeLineOutsideFmt, filepath.ToSlash(c[0]), c[1]))
				b.WriteString(u.buildLinesNaming(path.Base(c[0])))
				n++
				continue
			}
			key := file + ":" + c[1]
			if seen[key] {
				continue
			}
			seen[key] = true
			no, _ := strconv.Atoi(c[1])
			b2, err := os.ReadFile(filepath.Join(u.dir, filepath.FromSlash(file)))
			if err != nil || no < 1 {
				continue
			}
			fl := strings.Split(string(b2), "\n")
			if no > len(fl) {
				continue
			}
			line := fl[no-1]
			who := includeLineHeldFmt
			if by := u.linesBy[file][line]; by != "" {
				who = fmt.Sprintf(includeLinePutInFmt, fmt.Sprintf(mirrorChangedByFmt, partName(u.part[by]), shortID(by)))
			}
			b.WriteString(fmt.Sprintf(includeLineFmt, file, c[1], strings.TrimSpace(line), who))
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf(includeLinesFmt, n, b.String())
}

// mirrorFileOf: the file of the mirror a compiler's path names — the path itself, a path ending in
// it, or a base name alone that one file of the mirror has; "" when none. The caller holds u.mu.
func (u *mirrorUnit) mirrorFileOf(p string) string {
	for f := range u.content {
		if p == f || strings.HasSuffix(p, "/"+f) {
			return f
		}
	}
	if strings.Contains(p, "/") {
		return ""
	}
	var same []string
	for f := range u.content {
		if path.Base(f) == p {
			same = append(same, f)
		}
	}
	if len(same) == 1 {
		return same[0]
	}
	return ""
}

// lastCommandOut: the lines of a failed build's output from the command it ended on — after the
// line that ended the command before it (commandEndRe), as lastCommandFirst reads them; the whole
// output when no command ended before it. 12/04 05:22:28 build.sh stopped compiling
// gdn_layer_parity.cu, and the functions said undefined were load_main's, a link built || true
// before it.
func lastCommandOut(out string) string {
	// a compiler's error in the output: no link is the build's failure to be said. 12/04 06:33:43
	// build.sh compiled every test before it ended, its output ending on load_main's link built
	// || true after gdn_layer_parity.cu's compile errors, and the functions said undefined were
	// load_main's again
	if compilerErrorRe.MatchString(out) {
		return ""
	}
	ls := strings.Split(out, "\n")
	last := -1
	for i, l := range ls {
		if strings.Contains(l, "error:") || strings.Contains(l, "undefined reference") || strings.Contains(l, "multiple definition of") {
			last = i
		}
	}
	if last < 0 {
		return out
	}
	from := 0
	for j := last - 1; j >= 0; j-- {
		if commandEndRe.MatchString(ls[j]) {
			from = j + 1
			break
		}
	}
	return strings.Join(ls[from:], "\n")
}

// %[1]s the branch the unit started from
const mirrorNotOnBranchFmt = "    not on %[1]s, the branch the unit started from: the mirror held it when the conversations began, a run of the unit before this one having put it in\n"

// notOnBranch: of a file the mirror held when the conversations began, that the branch the unit
// started from has not — the tree a run before this one parked put it in, the mirror of a run
// started again beginning there. 12/04 05:22 to 06:39 every compile failed on
// tests/k39_integration/gdn_layer_parity.cu, not on einsteinOS/dev-c880662efd, and it was said
// held when the conversations began and changed by none of them, the planner having given it to
// no part. Called with u.mu held.
func (u *mirrorUnit) notOnBranch(f string) string {
	if !u.base[f] {
		return ""
	}
	if _, has, ref, known := mirrorBranchFile(u.unit, f); known && !has {
		return fmt.Sprintf(mirrorNotOnBranchFmt, ref)
	}
	return ""
}

const (
	// %[1]s the build script, %[2]s its line numbers, %[3]s whose it is
	mirrorBuildNamesFmt = "    %[1]s names it at line(s) %[2]s — %[3]s\n"
	mirrorBuildNamesMax = 8 // line numbers given at most
)

// buildLinesNaming: the lines of the unit's build.sh naming a file the compiler names — its base
// name, the extension left off, as a word — with whose build.sh is: what compiles the file. 12/04
// 05:22 to 06:39 gdn_layer_parity.cu, given to no part, failed every compile, build.sh — the file
// the planner gave the part driver — compiling it from its test loop at line 84 and at line 264.
// Called with u.mu held.
func (u *mirrorUnit) buildLinesNaming(f string) string {
	return u.buildLinesNamingAs(f, false)
}

// buildLinesNamingAs: buildLinesNaming; for a program, the lines naming it and not a file of its
// name with an extension — 12/08 10:32:37 the lines given as build.sh's naming build/generate_cli
// began with line 81, `for h in … generate_cli.hpp …`, and the 8 given held no link of it.
func (u *mirrorUnit) buildLinesNamingAs(f string, program bool) string {
	build, _ := devVerifyScripts(u.unit)
	stem := strings.TrimSuffix(path.Base(f), path.Ext(f))
	if f == build || len(stem) < 4 {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(u.dir, filepath.FromSlash(build)))
	if err != nil {
		return ""
	}
	after := `($|[^A-Za-z0-9_])`
	if program {
		stem = path.Base(f)
		after = `($|[^A-Za-z0-9_.])`
	}
	re := regexp.MustCompile(`(^|[^A-Za-z0-9_])` + regexp.QuoteMeta(stem) + after)
	var nos []string
	for i, l := range strings.Split(string(b), "\n") {
		if re.MatchString(l) {
			nos = append(nos, strconv.Itoa(i+1))
		}
	}
	if len(nos) == 0 {
		return ""
	}
	if len(nos) > mirrorBuildNamesMax {
		nos = append(nos[:mirrorBuildNamesMax], "…")
	}
	return fmt.Sprintf(mirrorBuildNamesFmt, build, strings.Join(nos, ", "), u.whose(build))
}

// buildLinesNamingOf: the lines of unitID's build.sh naming f (buildLinesNaming), with whose
// build.sh is. 12/08 07:54 to 09:25 the link of build/generate_cli failed five times on
// baloon::pfexp::expert_gu_bf16_launch, src/prefill/expert_bf16.cu's object not in it; the attn
// part put #include "qsa_decode_attn.cu" into q35_attn.cu and the moe part took
// #include "prefill/expert_bf16.cu" out of q35_moe.cu, and build.sh, where generate_cli's link is
// written, no command of theirs changed.
func buildLinesNamingOf(unitID, f string) string {
	u := mirrorUnitNamed(unitID)
	if u == nil {
		return ""
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.buildLinesNamingAs(f, true)
}

func (u *mirrorUnit) compileFile(p string) (file, owner string) {
	p = filepath.ToSlash(p)
	for f := range u.content {
		if p == f || strings.HasSuffix(p, "/"+f) {
			file = f
			break
		}
	}
	if file == "" && !strings.Contains(p, "/") {
		var same []string
		for f := range u.content {
			if path.Base(f) == p {
				same = append(same, f)
			}
		}
		if len(same) == 1 {
			file = same[0]
		}
	}
	switch {
	case file == "":
		return "", ""
	case u.named[file] != "":
		return file, partName(u.named[file])
	}
	if c, ok := u.owner[file]; ok {
		if p := partName(u.part[c]); p != "" {
			return file, p
		}
	}
	return file, mirrorVerifyCompileShared
}
