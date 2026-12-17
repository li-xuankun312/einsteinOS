package kernel

import (
	"bytes"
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

func resetMirrorUnits() {
	mirrorUnitsMu.Lock()
	mirrorUnits = map[string]*mirrorUnit{}
	mirrorConvs = map[string]string{}
	mirrorUnitsMu.Unlock()
}

// 11/23 16:02:33 and 16:07:27 two conversations each deleted one of the GDN files from the one
// mirror they shared, and the log named a pid, not a conversation: each command of a
// conversation on the mirror is set down with the files it changed and whose it was
func TestEachMirrorWriteIsSetDownAsTheConversations(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	putTree(t, dir, map[string]string{"src/kernels/gpu/gdn_qwen.cu": "a", "src/kernels/gpu/gdn_layer.cu": "b"})
	noteMirrorConv("uint", dir, "92e537ed-0000", "")
	noteMirrorConv("uint", dir, "0ea8884d-0000", "gdn: runs one GDN sub-layer")
	noteMirrorConv("uint", dir, "ffdec91c-0000", "qsa: runs one QSA sub-layer")
	MirrorCommand("0ea8884d-0000", func() string {
		os.WriteFile(filepath.Join(dir, "src/kernels/gpu/gdn_new.cu"), []byte("x"), 0o644)
		return "ok"
	})
	MirrorCommand("ffdec91c-0000", func() string {
		os.Remove(filepath.Join(dir, "src/kernels/gpu/gdn_qwen.cu"))
		os.WriteFile(filepath.Join(dir, "src/kernels/gpu/qsa_layer.cu"), []byte("y"), 0o644)
		return "ok"
	})
	if out := MirrorCommand("nobody", func() string { return "ran" }); out != "ran" {
		t.Fatalf("a conversation of no mirror ran as %q", out)
	}
	u := mirrorUnitOf("0ea8884d-0000")
	var got []string
	for _, w := range u.writes {
		got = append(got, w.File+"|"+shortID(w.Conv)+"|"+map[bool]string{true: "removed", false: "written"}[w.Removed])
	}
	// the removal of gdn_qwen.cu, a file the mirror held, was the qsa part's to make no more:
	// it was undone and is not a write of its
	want := "src/kernels/gpu/gdn_new.cu|0ea8884d|written src/kernels/gpu/qsa_layer.cu|ffdec91c|written"
	if strings.Join(got, " ") != want {
		t.Fatalf("got %v", got)
	}
	o := mirrorOwners("uint")
	if strings.Join(o["gdn"], " ") != "src/kernels/gpu/gdn_new.cu" || strings.Join(o["qsa"], " ") != "src/kernels/gpu/qsa_layer.cu" {
		t.Fatalf("owners %v", o)
	}
}

// the commands of the conversations on one mirror run one at a time on it
func TestMirrorCommandsRunOneAtATime(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	noteMirrorConv("uint", dir, "a", "")
	noteMirrorConv("uint", dir, "b", "p: x")
	var mu sync.Mutex
	in, most := 0, 0
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(c string) {
			defer wg.Done()
			MirrorCommand(c, func() string {
				mu.Lock()
				in++
				if in > most {
					most = in
				}
				mu.Unlock()
				for j := 0; j < 1000; j++ {
					_ = j * j
				}
				mu.Lock()
				in--
				mu.Unlock()
				return ""
			})
		}([]string{"a", "b"}[i%2])
	}
	wg.Wait()
	if most != 1 {
		t.Fatalf("%d commands ran at once on the mirror", most)
	}
}

// 11/23 16:07:27 a conversation deleted gdn_layer.cu, which another had written, and was told
// nothing of it: the command's result says which files of another conversation's — or another
// part's, by the planner's partfile lines — it changed or removed, and the log says so too
func TestACommandTouchingAnothersFileIsToldSo(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	putTree(t, dir, map[string]string{"include/baloon/rt_native.hpp": "x"})
	noteMirrorConv("uint", dir, "0ea8884d", "gdn: runs one GDN sub-layer")
	noteMirrorConv("uint", dir, "ffdec91c", "qsa: runs one QSA sub-layer")
	noteMirrorPartFiles("uint", map[string][]string{"gdn": {"include/baloon/rt_native.hpp"}})
	gdn := filepath.Join(dir, "src/kernels/gpu/gdn_layer.cu")
	os.MkdirAll(filepath.Dir(gdn), 0o755)
	if out := MirrorCommand("0ea8884d", func() string { os.WriteFile(gdn, []byte("a"), 0o644); return "ok" }); out != "ok" {
		t.Fatalf("its own write was noted: %q", out)
	}
	out := MirrorCommand("ffdec91c", func() string {
		os.Remove(gdn)
		os.WriteFile(filepath.Join(dir, "include/baloon/rt_native.hpp"), []byte("yy"), 0o644)
		return "ok"
	})
	for _, w := range []string{"wrote back 2 file(s)", "src/kernels/gpu/gdn_layer.cu (the file of gdn, conversation 0ea8884d, which wrote it first)", "include/baloon/rt_native.hpp (the file the planner gave gdn)"} {
		if !strings.Contains(out, w) {
			t.Fatalf("missing %q in %q", w, out)
		}
	}
	if out := MirrorCommand("0ea8884d", func() string { os.WriteFile(gdn, []byte("b"), 0o644); return "ok" }); strings.Contains(out, "changed or removed") {
		t.Fatalf("a file it was first to write again is its own: %q", out)
	}
}

// 11/23 16:12:48 "exit differs: sandbox 0, here 1" for head gdn_qwen.cu was the one trace that a
// part's sandbox and the mirror had parted: each command's result carries the files the other
// conversations changed in the mirror since the conversation was last told, once
func TestEachCommandIsToldWhatTheOthersChangedSince(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	putTree(t, dir, map[string]string{"src/kernels/gpu/.keep": ""})
	noteMirrorConv("uint", dir, "92e537ed", "")
	noteMirrorConv("uint", dir, "0ea8884d", "gdn: runs one GDN sub-layer")
	MirrorCommand("0ea8884d", func() string {
		os.WriteFile(filepath.Join(dir, "src/kernels/gpu/gdn_qwen.cu"), []byte("a"), 0o644)
		return "ok"
	})
	MirrorCommand("92e537ed", func() string { return "" }) // told of the write
	MirrorCommand("0ea8884d", func() string {
		os.Remove(filepath.Join(dir, "src/kernels/gpu/gdn_qwen.cu"))
		return "ok"
	})
	out := MirrorCommand("92e537ed", func() string { return "head: cannot open" })
	if !strings.Contains(out, "changed 1 file(s) of the mirror, which its sandbox does not have:\n  src/kernels/gpu/gdn_qwen.cu removed by gdn (conversation 0ea8884d)") {
		t.Fatalf("%q", out)
	}
	if out := MirrorCommand("92e537ed", func() string { return "again" }); out != "again" {
		t.Fatalf("told twice: %q", out)
	}
}

// 11/23 15:45:59 the planner gave no partfile line, and the parts started later (visual
// 16:58:59, mtp 17:12:02, the errored ones again) were given no file of theirs or of the
// others': a part is then given the files each part's conversation was first to write
func TestWithoutPartfileLinesThePartsAreGivenTheFilesMeasured(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	noteMirrorConv("uint", dir, "0ea8884d", "gdn: runs one GDN sub-layer")
	noteMirrorConv("uint", dir, "ffdec91c", "qsa: runs one QSA sub-layer")
	if got := partFilesOf("uint", "gdn: x", nil); got != "" {
		t.Fatalf("nothing written yet, given %q", got)
	}
	MirrorCommand("0ea8884d", func() string {
		os.MkdirAll(filepath.Join(dir, "src"), 0o755)
		os.WriteFile(filepath.Join(dir, "src/gdn_layer.cu"), []byte("a"), 0o644)
		return ""
	})
	MirrorCommand("ffdec91c", func() string {
		os.WriteFile(filepath.Join(dir, "src/qsa_layer.cu"), []byte("b"), 0o644)
		return ""
	})
	got := partFilesOf("uint", "qsa: runs one QSA sub-layer", nil)
	for _, w := range []string{"measured: the files its earlier conversation was first to write", "this part wrote these 1 file(s):\n  src/qsa_layer.cu", "src/gdn_layer.cu (gdn)"} {
		if !strings.Contains(got, w) {
			t.Fatalf("missing %q in\n%s", w, got)
		}
	}
	planned := partFilesOf("uint", "qsa: x", map[string][]string{"qsa": {"a.cu"}})
	if !strings.Contains(planned, "the planner named them") || strings.Contains(planned, "measured") {
		t.Fatalf("the planner's files give way: %s", planned)
	}
}

// 11/23 20:27:45 a command of the gdn part read 14 files out of a remote branch the mirror's
// clone did not have and left each of them 0 bytes here, build.sh among them: a file a command
// leaves empty that had bytes is written back and the command is told
func TestAFileACommandLeftEmptyIsWrittenBack(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	build := ".einsteinOS/verify/uint/build.sh"
	putTree(t, dir, map[string]string{build: "#!/bin/bash\nnvcc a.cu\n", "src/empty.cu": ""})
	noteMirrorConv("uint", dir, "25f1be30", "gdn: x")
	noteMirrorConv("uint", dir, "8c680f2c", "")
	out := MirrorCommand("25f1be30", func() string {
		os.WriteFile(filepath.Join(dir, build), nil, 0o644)
		os.WriteFile(filepath.Join(dir, "src/empty.cu"), nil, 0o644)
		return "ok"
	})
	if b, _ := os.ReadFile(filepath.Join(dir, build)); string(b) != "#!/bin/bash\nnvcc a.cu\n" {
		t.Fatalf("not written back: %q", b)
	}
	if !strings.Contains(out, "wrote back 1 file(s)") || !strings.Contains(out, build+" (left empty here, 22 bytes before)") {
		t.Fatalf("%q", out)
	}
	// a file it writes with bytes stays as written, and the next empty-making is undone from it
	MirrorCommand("8c680f2c", func() string { os.WriteFile(filepath.Join(dir, build), []byte("make\n"), 0o644); return "" })
	MirrorCommand("8c680f2c", func() string { os.WriteFile(filepath.Join(dir, build), nil, 0o644); return "" })
	if b, _ := os.ReadFile(filepath.Join(dir, build)); string(b) != "make\n" {
		t.Fatalf("%q", b)
	}
}

// 11/23 21:00-23:05 the moe, embed, loader and qsa parts each rewrote gdn_bf16_layer.cu, the gdn
// part's, and were only told: a part's command that changes or removes another's file is undone
// for it; the unit's own conversation, which puts the parts together, is told and not undone
func TestAPartsCommandOnAnothersFileIsUndone(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	f := "src/kernels/gpu/gdn_bf16_layer.cu"
	putTree(t, dir, map[string]string{"src/kernels/gpu/.keep": ""})
	noteMirrorConv("uint", dir, "8c680f2c", "")
	noteMirrorConv("uint", dir, "25f1be30", "gdn: x")
	noteMirrorConv("uint", dir, "a6d47c28", "moe: y")
	MirrorCommand("25f1be30", func() string { os.WriteFile(filepath.Join(dir, f), []byte("gdn's"), 0o644); return "" })
	out := MirrorCommand("a6d47c28", func() string { os.WriteFile(filepath.Join(dir, f), []byte("moe's"), 0o644); return "" })
	if b, _ := os.ReadFile(filepath.Join(dir, f)); string(b) != "gdn's" || !strings.Contains(out, f+" (the file of gdn, conversation 25f1be30") {
		t.Fatalf("%q %q", b, out)
	}
	// 11/24 04:38:52-04:39:37 three parts each added to moe_parity.cu, the moe part's: lines added
	// to another part's own file are undone too
	if out := MirrorCommand("a6d47c28", func() string {
		os.WriteFile(filepath.Join(dir, f), []byte("gdn's\n// moe's declaration\n"), 0o644)
		return ""
	}); !strings.Contains(out, "wrote back") {
		t.Fatalf("lines added to another part's file stood: %q", out)
	}
	MirrorCommand("a6d47c28", func() string { os.Remove(filepath.Join(dir, f)); return "" })
	if b, _ := os.ReadFile(filepath.Join(dir, f)); string(b) != "gdn's" {
		t.Fatalf("a removal stands: %q", b)
	}
	out = MirrorCommand("8c680f2c", func() string { os.WriteFile(filepath.Join(dir, f), []byte("joined"), 0o644); return "" })
	if b, _ := os.ReadFile(filepath.Join(dir, f)); string(b) != "joined" || !strings.Contains(out, "changed or removed 1 file(s)") {
		t.Fatalf("the unit's conversation: %q %q", b, out)
	}
}

// 11/23 21:00-23:05 four parts each went to fix the GDN files their own builds failed on: the
// files a failed compile names go back with whose they are
func TestTheFilesACompileErrorNamesGoBackWithWhoseTheyAre(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	noteMirrorConv("uint", dir, "25f1be30", "gdn: x")
	noteMirrorConv("uint", dir, "a6d47c28", "moe: y")
	MirrorCommand("25f1be30", func() string {
		os.MkdirAll(filepath.Join(dir, "src/kernels/gpu"), 0o755)
		os.WriteFile(filepath.Join(dir, "src/kernels/gpu/gdn_bf16_layer.cu"), []byte("x"), 0o644)
		return ""
	})
	out := "/tmp/einsteinos_verify_uint/src/kernels/gpu/gdn_bf16_layer.cu:12:3: error: use of undeclared identifier 'kgc'\n" +
		"/tmp/einsteinos_verify_uint/src/kernels/gpu/gdn_bf16_layer.cu(40): error: x\n/usr/include/stdio.h:3: note\n"
	got := compileErrorOwners("uint", out)
	if !strings.Contains(got, "1 file(s):\n  src/kernels/gpu/gdn_bf16_layer.cu: 2 line(s) named — the file of gdn, conversation 25f1be30") {
		t.Fatalf("%q", got)
	}
	if compileErrorOwners("uint", "ld: undefined reference to foo") != "" {
		t.Fatal("no file named, something said")
	}
}

// 11/23 the port map's 168 rows were cut to one by the layer_norm part, first to touch it in the
// attempt, and at 20:27:45 the gdn part overwrote 14 files the tree had held all along: a file
// the mirror held when the conversations began is no part's own — a part adds lines to it, and
// a part's command taking lines out is undone; the unit's conversation may
func TestAFileTheMirrorHeldIsSharedByTheParts(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	pm := ".einsteinOS/port/uint.tsv"
	putTree(t, dir, map[string]string{pm: "a\tb\tc\td\ne\tf\tg\th\n"})
	noteMirrorConv("uint", dir, "8c680f2c", "")
	noteMirrorConv("uint", dir, "c845b59f", "layer_norm: x")
	noteMirrorConv("uint", dir, "41b9095a", "loader: y")
	MirrorCommand("c845b59f", func() string {
		os.WriteFile(filepath.Join(dir, pm), []byte("a\tb\tc\td\ne\tf\tg\th\nmissing:n\tk\tf\tk\n"), 0o644)
		return ""
	})
	out := MirrorCommand("41b9095a", func() string { os.WriteFile(filepath.Join(dir, pm), []byte("only\n"), 0o644); return "" })
	if b, _ := os.ReadFile(filepath.Join(dir, pm)); !strings.HasSuffix(string(b), "missing:n\tk\tf\tk\n") || !strings.Contains(out, "shared by all its parts") {
		t.Fatalf("%q %q", b, out)
	}
	MirrorCommand("8c680f2c", func() string { os.WriteFile(filepath.Join(dir, pm), []byte("joined\n"), 0o644); return "" })
	if b, _ := os.ReadFile(filepath.Join(dir, pm)); string(b) != "joined\n" {
		t.Fatalf("the unit's conversation: %q", b)
	}
}

// 11/24 03:34:27 the loader part was said to have written elementwise_parity.cu, layer_norm's,
// which the unit's own conversation had changed: only the part's own commands count
func TestAPartIsSaidToHaveWrittenOnlyWhatItsCommandsWrote(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	noteMirrorConv("uint", dir, "fcaad41c", "")
	noteMirrorConv("uint", dir, "826ed16e", "loader: x")
	noteMirrorConv("uint", dir, "c845b59f", "layer_norm: y")
	f := "tests/k39_integration/elementwise_parity.cu"
	files := map[string][]string{"layer_norm": {f}}
	MirrorCommand("fcaad41c", func() string {
		os.MkdirAll(filepath.Join(dir, filepath.Dir(f)), 0o755)
		os.WriteFile(filepath.Join(dir, f), []byte("joined"), 0o644)
		return ""
	})
	if got := partWroteOthersBy("uint", "826ed16e", "loader: x", files); len(got) != 0 {
		t.Fatalf("the unit's conversation's write laid on the loader: %v", got)
	}
	MirrorCommand("826ed16e", func() string {
		os.WriteFile(filepath.Join(dir, f), []byte("joined\nloader's line\n"), 0o644)
		return ""
	})
	if got := partWroteOthersBy("uint", "826ed16e", "loader: x", files); len(got) != 1 || got[0] != f+" (the unit's conversation)" {
		t.Fatalf("%v", got)
	}
}

// 11/24 03:43:56 the qsa part's edit of qsa_layer_parity.cu — a file the tree held, and one the
// planner gave the qsa part — was undone as a shared file's: a file the planner gave a part is
// that part's to change, and another part's to add lines to only
func TestAFileThePlannerGaveAPartIsItsToChange(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	f := "tests/k39_integration/qsa_layer_parity.cu"
	putTree(t, dir, map[string]string{f: "old line\n"})
	noteMirrorConv("uint", dir, "1be9d73f", "qsa: x")
	noteMirrorConv("uint", dir, "46fd9bb0", "moe: y")
	noteMirrorPartFiles("uint", map[string][]string{"qsa": {f}})
	if out := MirrorCommand("1be9d73f", func() string { os.WriteFile(filepath.Join(dir, f), []byte("new line\n"), 0o644); return "" }); strings.Contains(out, "wrote back") {
		t.Fatalf("the qsa part's own file was undone: %q", out)
	}
	out := MirrorCommand("46fd9bb0", func() string { os.WriteFile(filepath.Join(dir, f), []byte("moe's\n"), 0o644); return "" })
	if b, _ := os.ReadFile(filepath.Join(dir, f)); string(b) != "new line\n" || !strings.Contains(out, "the file the planner gave qsa") {
		t.Fatalf("%q %q", b, out)
	}
}

// 11/24 03:34:27 and 03:47:50 the parts refused for the account's concurrency ended with this
// error; it is told apart from a part's own failure
func TestAPartRefusedForConcurrencyIsToldApart(t *testing.T) {
	out := `... [Error] {"type":"error","error":{"type":"rate_limit_error","message":"{\"type\":\"exceeded_limit\",\"representativeClaim\":\"concurrents\"}","details":{"error_code":"concurrent_limit_reached","message":"x"}}}`
	if why := conversationError(out); !strings.Contains(why, concurrentLimitCode) {
		t.Fatalf("%q", why)
	}
}

// 11/24 09:39:46 a replayed `bash build.sh` held the mirror 7 minutes and every other command
// waited: a command waits at most mirrorTurnWait for another's, then runs beside it
func TestALongCommandDoesNotHoldTheMirrorFromTheOthers(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	noteMirrorConv("uint", dir, "117e9977", "")
	noteMirrorConv("uint", dir, "1ea83d67", "moe: x")
	release := make(chan bool)
	started := make(chan bool)
	go MirrorCommand("117e9977", func() string { started <- true; <-release; return "" })
	<-started
	done := make(chan time.Duration)
	go func() {
		t0 := time.Now()
		MirrorCommand("1ea83d67", func() string { return "" })
		done <- time.Since(t0)
	}()
	select {
	case d := <-done:
		if d < mirrorTurnWait-time.Second {
			t.Fatalf("ran beside a running command after %v, before the wait", d)
		}
	case <-time.After(mirrorTurnWait + 5*time.Second):
		t.Fatal("waited past mirrorTurnWait for a command still running")
	}
	close(release)
}

// 11/25 04:23:56 machine_down_during_test held on src/ix_router_top10_wave.cu: the gate goes back
// with whose file each one it holds on is — written first by a part, or given one by the planner
func TestTheFilesAGateHoldsOnGoBackWithWhoseTheyAre(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	noteMirrorConv("uint", dir, "a6d47c28", "moe: y")
	noteMirrorPartFiles("uint", map[string][]string{"router: z": {"src/ix_router_top10_wave.cu"}})
	MirrorCommand("a6d47c28", func() string {
		os.MkdirAll(filepath.Join(dir, "src"), 0o755)
		os.WriteFile(filepath.Join(dir, "src/moe.cu"), []byte("x"), 0o644)
		return ""
	})
	got := gateFileOwners("uint", "machine_down_during_test", []string{"src/ix_router_top10_wave.cu", "src/moe.cu", "src/none.cu"})
	for _, want := range []string{
		"[WHOSE FILES THE GATE machine_down_during_test HOLDS ON",
		"3 file(s):\n",
		"  src/ix_router_top10_wave.cu: the file the planner gave router: z\n",
		"  src/moe.cu: the file of moe, conversation a6d47c28, which wrote it first\n",
		"  src/none.cu: no part's",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("lacks %q:\n%s", want, got)
		}
	}
	if gateFileOwners("uother", "g", []string{"a"}) != "" || gateFileOwners("uint", "g", nil) != "" {
		t.Fatal("no mirror or no file, something said")
	}
}

// 11/25 04:34:25 the linker named tests/k39_integration/e2e_all_check.cu by its base name and a
// section: the one file of the mirror with that name is said, with whose it is
func TestAFileTheLinkerNamesByItsBaseNameGoesBackWithWhoseItIs(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	noteMirrorConv("uint", dir, "8c680f2c", "")
	MirrorCommand("8c680f2c", func() string {
		os.MkdirAll(filepath.Join(dir, "tests/k39_integration"), 0o755)
		os.WriteFile(filepath.Join(dir, "tests/k39_integration/e2e_all_check.cu"), []byte("x"), 0o644)
		os.WriteFile(filepath.Join(dir, "tests/k39_integration/a.cu"), []byte("x"), 0o644)
		os.MkdirAll(filepath.Join(dir, "src"), 0o755)
		os.WriteFile(filepath.Join(dir, "src/a.cu"), []byte("x"), 0o644)
		return ""
	})
	out := "e2e_all_check.cu:(.text+0x58d): undefined reference to `e2e_embed_main()'\na.cu:(.text+0x1): undefined reference to `g()'\n"
	got := compileErrorOwners("uint", out)
	if !strings.Contains(got, "1 file(s):\n  tests/k39_integration/e2e_all_check.cu: 1 line(s) named") {
		t.Fatalf("%q", got)
	}
	if strings.Contains(got, "a.cu: ") && !strings.Contains(got, "e2e_all_check.cu") {
		t.Fatalf("a base name two files have was said: %q", got)
	}
}

// 11/25 06:31-06:48 src/rt/graph.cpp, a file the mirror held when the conversations began, had
// been made `static bool fail` by a command, and the compiler's files were said to be no part's:
// a shared file is said to be shared, with the conversations whose commands changed it
func TestASharedFileTheCompilerNamesSaysWhoChangedIt(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "src/rt"), 0o755)
	os.MkdirAll(filepath.Join(dir, "include/baloon"), 0o755)
	os.WriteFile(filepath.Join(dir, "src/rt/graph.cpp"), []byte("bool fail(const char* m) { return false; }\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "include/baloon/rt_graph.hpp"), []byte("bool fail(const char* msg);\n"), 0o644)
	noteMirrorConv("uint", dir, "8c680f2c", "")
	MirrorCommand("8c680f2c", func() string {
		os.WriteFile(filepath.Join(dir, "src/rt/graph.cpp"), []byte("static bool fail(const char* m) { return false; }\n"), 0o644)
		return ""
	})
	out := "src/rt/graph.cpp:9:13: error: static declaration of 'fail' follows non-static declaration\ninclude/baloon/rt_graph.hpp:56:6: note: previous declaration is here\n"
	got := compileErrorOwners("uint", out)
	for _, want := range []string{
		"  src/rt/graph.cpp: 1 line(s) named — shared — the mirror held it when the conversations began; changed since by the unit's conversation (conversation 8c680f2c) (the last first)",
		"  include/baloon/rt_graph.hpp: 1 line(s) named — shared — the mirror held it when the conversations began, and no command of theirs has changed it",
		"    - bool fail(const char* m) { return false; }\n    + static bool fail(const char* m) { return false; }\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("lacks %q:\n%s", want, got)
		}
	}
	if !strings.Contains(got, "    its lines changed since the conversations began, as the mirror holds it now (") {
		t.Fatalf("not said to be the mirror now:\n%s", got)
	}
	if strings.Contains(got, "rt_graph.hpp: 1 line(s) named — shared — the mirror held it when the conversations began, and no command of theirs has changed it\n    its lines") {
		t.Fatalf("an unchanged file given changed lines:\n%s", got)
	}
}

// 11/25 07:53:13 tests/gpu_unit7/test_ilu_qsa.cu and tests/k14gpu_mmvq/test_mmvq.cu were given
// among the compiler's files for their -Wformat warnings: only an error line and the two after it
// name a file — the 'note: previous declaration' line among them
func TestAWarningAloneNamesNoFile(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	for _, f := range []string{"src/rt/layout_check.cpp", "include/baloon/rt_layout.hpp", "tests/k14gpu_mmvq/test_mmvq.cu"} {
		os.MkdirAll(filepath.Join(dir, filepath.Dir(f)), 0o755)
		os.WriteFile(filepath.Join(dir, f), []byte("x\n"), 0o644)
	}
	noteMirrorConv("uint", dir, "3289499f", "")
	out := "tests/k14gpu_mmvq/test_mmvq.cu:120:91: warning: format specifies type 'float' [-Wformat]\n  x\n  y\n" +
		"src/rt/layout_check.cpp:9:13: error: static declaration of 'fail' follows non-static declaration\n" +
		"static bool fail(std::string* why, const std::string& msg) {}\n" +
		"include/baloon/rt_layout.hpp:32:6: note: previous declaration is here\n"
	got := compileErrorOwners("uint", out)
	if strings.Contains(got, "test_mmvq.cu") || !strings.Contains(got, "2 file(s):") || !strings.Contains(got, "src/rt/layout_check.cpp: 1 line(s)") || !strings.Contains(got, "include/baloon/rt_layout.hpp: 1 line(s)") {
		t.Fatalf("%s", got)
	}
}

// 11/25 07:05 a run started again: the mirror began at the parked tree, src/rt/graph.cpp already
// `static bool fail` from the run before, and nothing it changed was seen. The lines are compared
// with the branch the unit started from, where it was `bool fail`.
func TestAFilesLinesAreComparedWithTheBranchTheUnitStartedFrom(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	defer func() {
		mirrorBranchMu.Lock()
		delete(mirrorBranch, "uint")
		delete(mirrorBranchAt, "uint")
		mirrorBranchMu.Unlock()
	}()
	clone := t.TempDir()
	git := func(args ...string) {
		if out, err := exec.Command("git", append([]string{"-C", clone}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q", "-b", "dev")
	os.MkdirAll(filepath.Join(clone, "src/rt"), 0o755)
	os.WriteFile(filepath.Join(clone, "src/rt/graph.cpp"), []byte("bool fail(const char* m) { return false; }\n"), 0o644)
	git("add", ".")
	git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "dev")
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "src/rt"), 0o755)
	os.WriteFile(filepath.Join(dir, "src/rt/graph.cpp"), []byte("static bool fail(const char* m) { return false; }\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "src/rt/new.cpp"), []byte("int x;\n"), 0o644)
	noteMirrorBranch("uint", clone, "dev")
	noteMirrorConv("uint", dir, "3289499f", "")
	out := "src/rt/graph.cpp:9:13: error: static declaration of 'fail' follows non-static declaration\nsrc/rt/new.cpp:1:1: error: y\n"
	got := compileErrorOwners("uint", out)
	if !strings.Contains(got, "    its lines changed since dev, the branch the unit started from, as the mirror holds it now (") ||
		!strings.Contains(got, "    - bool fail(const char* m) { return false; }\n    + static bool fail(const char* m) { return false; }\n") {
		t.Fatalf("%s", got)
	}
	if strings.Count(got, "its lines changed") != 1 {
		t.Fatalf("a file the branch has not given lines:\n%s", got)
	}
	// 12/04 05:22 to 06:39 every compile failed on gdn_layer_parity.cu, not on the branch, said held
	// when the conversations began and changed by none of them: a file the branch has not is said so
	if !strings.Contains(got, "  src/rt/new.cpp: 1 line(s) named — ") ||
		!strings.Contains(got, "    not on dev, the branch the unit started from: the mirror held it when the conversations began, a run of the unit before this one having put it in\n") {
		t.Fatalf("%s", got)
	}
}

// 11/25 12:48:22 tests/k39_integration/embed_parity.cu was not on the dev branch the unit
// started from: its lines are compared with what the mirror held as the conversations began,
// and that the branch has no such file is said
func TestAFileTheBranchHasNotIsComparedWithTheMirrorsStart(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	defer func() {
		mirrorBranchMu.Lock()
		delete(mirrorBranch, "uint")
		delete(mirrorBranchAt, "uint")
		mirrorBranchMu.Unlock()
	}()
	clone := t.TempDir()
	git := func(args ...string) {
		if out, err := exec.Command("git", append([]string{"-C", clone}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q", "-b", "dev")
	os.WriteFile(filepath.Join(clone, "README"), []byte("x\n"), 0o644)
	git("add", ".")
	git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "dev")
	dir := t.TempDir()
	f := "tests/k39_integration/embed_parity.cu"
	os.MkdirAll(filepath.Join(dir, filepath.Dir(f)), 0o755)
	os.WriteFile(filepath.Join(dir, f), []byte("int main() { return 0; }\n"), 0o644)
	noteMirrorBranch("uint", clone, "dev")
	noteMirrorConv("uint", dir, "b10706e5", "")
	os.WriteFile(filepath.Join(dir, f), []byte("int e2e_embed_main() { return 0; }\nint main() { return 0; }\n"), 0o644)
	mirrorUnitsMu.Lock()
	u := mirrorUnits["uint"]
	mirrorUnitsMu.Unlock()
	u.mu.Lock()
	u.content[f] = []byte("int e2e_embed_main() { return 0; }\nint main() { return 0; }\n")
	got := u.changedSinceStart(f)
	u.mu.Unlock()
	if !strings.Contains(got, "its lines changed since the conversations began (dev, the branch the unit started from, has no such file)") ||
		!strings.Contains(got, "    + int e2e_embed_main() { return 0; }\n") {
		t.Fatalf("%q", got)
	}
}

// 11/25 12:11:52 the embed part took the port map's duplicate rows out and made graph.cpp's
// fail static, both written back: a part starting is given the shared files written so far,
// the port map among them, and why it takes no line out of them
func TestAPartStartsKnowingTheFilesItShares(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	putTree(t, dir, map[string]string{
		PortMapPath("uint"): "a\tb\tc\n",
		"src/rt/graph.cpp":  "bool fail(const char* m) { return false; }\n",
		"src/other.cpp":     "int x;\n",
	})
	noteMirrorConv("uint", dir, "a3e69c50", "")
	MirrorCommand("a3e69c50", func() string {
		os.WriteFile(filepath.Join(dir, "src/rt/graph.cpp"), []byte("bool fail(const char* m) { return false; }\nint y;\n"), 0o644)
		os.WriteFile(filepath.Join(dir, "src/new.cu"), []byte("int z;\n"), 0o644)
		return ""
	})
	got := partSharedBlock("uint")
	for _, want := range []string{
		"each is " + mirrorSharedFmt + ";",
		"2 of them written in this attempt so far:\n  " + PortMapPath("uint") + "\n  src/rt/graph.cpp\n",
		"all 3 file(s) the mirror held as the conversations began are shared alike",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "src/new.cu") || strings.Contains(got, "src/other.cpp") {
		t.Fatalf("a file of no one's, or not written, named:\n%s", got)
	}
	if partSharedBlock("nounit") != "" {
		t.Fatal("a unit with no mirror given a block")
	}
}

// 11/25 16:03:11 and 16:22:14 the compile failed on embed_parity.cu:133, the e2e_embed_main the
// embed part had added: a part takes out a line the attempt put in a shared file, and is
// written back only for a line the branch the unit started from holds
func TestAPartTakesOutWhatTheAttemptPutInASharedFile(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	defer func() {
		mirrorBranchMu.Lock()
		delete(mirrorBranch, "uint")
		delete(mirrorBranchAt, "uint")
		mirrorBranchMu.Unlock()
	}()
	clone := t.TempDir()
	git := func(args ...string) {
		if out, err := exec.Command("git", append([]string{"-C", clone}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q", "-b", "dev")
	putTree(t, clone, map[string]string{"src/rt/graph.cpp": "bool fail(const char* m) { return false; }\nint g;\n"})
	git("add", ".")
	git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "dev")
	dir := t.TempDir()
	embed := "tests/k39_integration/embed_parity.cu"
	putTree(t, dir, map[string]string{
		embed:              "int e2e_embed_main() {\n  return 0;\n}\nint main() { return 1; }\n",
		"src/rt/graph.cpp": "bool fail(const char* m) { return false; }\nint g;\nint added_by_a_part;\n",
	})
	noteMirrorBranch("uint", clone, "dev")
	noteMirrorConv("uint", dir, "a3e69c50", "")
	noteMirrorConv("uint", dir, "0e57c6bd", "loader: the safetensors loader")
	read := func(f string) string { b, _ := os.ReadFile(filepath.Join(dir, f)); return string(b) }
	// a file the branch has not: every line of it the attempt's
	MirrorCommand("0e57c6bd", func() string {
		os.WriteFile(filepath.Join(dir, embed), []byte("int main() { return 1; }\n"), 0o644)
		return ""
	})
	if got := read(embed); got != "int main() { return 1; }\n" {
		t.Fatalf("the attempt's lines of a file the branch has not were written back: %q", got)
	}
	// a line the attempt put in a file the branch has: taken out
	MirrorCommand("0e57c6bd", func() string {
		os.WriteFile(filepath.Join(dir, "src/rt/graph.cpp"), []byte("bool fail(const char* m) { return false; }\nint g;\n"), 0o644)
		return ""
	})
	if got := read("src/rt/graph.cpp"); strings.Contains(got, "added_by_a_part") {
		t.Fatalf("a line the attempt put in was written back: %q", got)
	}
	// a line the branch holds: written back
	MirrorCommand("0e57c6bd", func() string {
		os.WriteFile(filepath.Join(dir, "src/rt/graph.cpp"), []byte("static bool fail(const char* m) { return false; }\nint g;\n"), 0o644)
		return ""
	})
	if got := read("src/rt/graph.cpp"); !strings.HasPrefix(got, "bool fail(") {
		t.Fatalf("a line of the branch changed and kept: %q", got)
	}
}

// 11/25 23:24:24 a command of the loader part changed 699 files of the mirror at once — the
// whole tree — and was told only of the 90 written back: a command that changes many files is
// measured against the branch the unit started from, and what it set back is given
func TestACommandThatSetsManyFilesBackToTheBranchIsTold(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	defer func() {
		mirrorBranchMu.Lock()
		delete(mirrorBranch, "uint")
		delete(mirrorBranchAt, "uint")
		mirrorBranchMu.Unlock()
	}()
	clone, dir := t.TempDir(), t.TempDir()
	files := map[string]string{}
	for i := 0; i < mirrorBulkMin+5; i++ {
		files[fmt.Sprintf("src/f%03d.cu", i)] = fmt.Sprintf("branch %d\n", i)
	}
	putTree(t, clone, files)
	putTree(t, dir, files)
	for _, args := range [][]string{{"init", "-q", "-b", "dev"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "dev"}} {
		if out, err := exec.Command("git", append([]string{"-C", clone}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	noteMirrorBranch("uint", clone, "dev")
	noteMirrorConv("uint", dir, "e3bf792a", "loader: the safetensors loader")
	// the attempt's work: every file carries a line of its own
	MirrorCommand("e3bf792a", func() string {
		for f, c := range files {
			os.WriteFile(filepath.Join(dir, f), []byte(c+"the attempt's line\n"), 0o644)
		}
		return ""
	})
	// a git command writing the working tree: every file back to the branch's
	got := MirrorCommand("e3bf792a", func() string {
		for f, c := range files {
			os.WriteFile(filepath.Join(dir, f), []byte(c), 0o644)
		}
		return "ok"
	})
	if !strings.Contains(got, fmt.Sprintf("this one command changed %d file(s) of the mirror, and %d of them now hold what the branch the unit started from holds", len(files), len(files))) ||
		!strings.Contains(got, "src/f000.cu") {
		t.Fatalf("%q", got)
	}
	// one file changed: nothing of the kind said
	if got := MirrorCommand("e3bf792a", func() string {
		os.WriteFile(filepath.Join(dir, "src/f000.cu"), []byte("branch 0\nx\n"), 0o644)
		return ""
	}); strings.Contains(got, "now hold what the branch") {
		t.Fatalf("%q", got)
	}
}

// 11/25 23:20:44 44 of the 45 files written back were .bc a build had written: what a compiler
// writes is no conversation's, and another's build is not written back over it
func TestABuildsOutputIsNoConversationsFile(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	noteMirrorConv("uint", dir, "029bd60e", "qsa: the QSA sub-layer")
	noteMirrorConv("uint", dir, "e3bf792a", "loader: the safetensors loader")
	putTree(t, dir, map[string]string{"src/x.cu": "// src\n"})
	MirrorCommand("029bd60e", func() string {
		os.WriteFile(filepath.Join(dir, "src/ix_gdn.bc"), []byte("qsa's build\n"), 0o644)
		os.WriteFile(filepath.Join(dir, "src/ilu_qsa.cu"), []byte("// qsa's source\n"), 0o644)
		return ""
	})
	got := MirrorCommand("e3bf792a", func() string {
		os.WriteFile(filepath.Join(dir, "src/ix_gdn.bc"), []byte("loader's build\n"), 0o644)
		os.WriteFile(filepath.Join(dir, "src/ilu_qsa.cu"), []byte("// loader's\n"), 0o644)
		return ""
	})
	bc, _ := os.ReadFile(filepath.Join(dir, "src/ix_gdn.bc"))
	if string(bc) != "loader's build\n" {
		t.Fatalf("a build's output written back: %q", bc)
	}
	if strings.Contains(got, "ix_gdn.bc") {
		t.Fatalf("a build's output said to be another's: %s", got)
	}
	if !strings.Contains(got, "src/ilu_qsa.cu") {
		t.Fatalf("a source another conversation wrote not said: %s", got)
	}
}

// 11/25 23:20:44 a command of the loader part was undone for 45 file(s), 44 of them .bc the qsa
// part's build had written first: what a build writes is no conversation's, and a build of one
// conversation does not put back another's stale output
func TestWhatABuildWritesIsNoConversationsFile(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	putTree(t, dir, map[string]string{"src/a.cu": "v1\n"})
	noteMirrorConv("uint", dir, "029bd60e", "qsa: the QSA layer")
	noteMirrorConv("uint", dir, "e3bf792a", "loader: the safetensors loader")
	MirrorCommand("029bd60e", func() string {
		os.WriteFile(filepath.Join(dir, "src/a.bc"), []byte("qsa's build\n"), 0o644)
		os.WriteFile(filepath.Join(dir, "src/qsa_only.cu"), []byte("qsa's source\n"), 0o644)
		return ""
	})
	got := MirrorCommand("e3bf792a", func() string {
		os.WriteFile(filepath.Join(dir, "src/a.bc"), []byte("loader's build\n"), 0o644)
		os.WriteFile(filepath.Join(dir, "src/qsa_only.cu"), []byte("loader's edit\n"), 0o644)
		return ""
	})
	if b, _ := os.ReadFile(filepath.Join(dir, "src/a.bc")); string(b) != "loader's build\n" {
		t.Fatalf("a build's output put back: %q", b)
	}
	if strings.Contains(got, "src/a.bc") {
		t.Fatalf("a build's output said to be another's: %q", got)
	}
	if !strings.Contains(got, "src/qsa_only.cu (the file of qsa, conversation 029bd60e, which wrote it first)") {
		t.Fatalf("a source of another conversation not said: %q", got)
	}
}

// 11/26 15:00 to 15:44 the qsa, gdn, layer_norm and embed parts each wrote the port map over as
// their sandboxes held it, each taking out the rows the others had put in: a part takes out of a
// shared file the lines it put in itself, and a line another conversation put in is written back
func TestAPartTakesOutOfASharedFileOnlyTheLinesItPutIn(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	defer func() {
		mirrorBranchMu.Lock()
		delete(mirrorBranch, "uint")
		delete(mirrorBranchAt, "uint")
		mirrorBranchMu.Unlock()
	}()
	clone := t.TempDir()
	git := func(args ...string) {
		if out, err := exec.Command("git", append([]string{"-C", clone}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	pm := ".einsteinOS/port/uint.tsv"
	git("init", "-q", "-b", "dev")
	putTree(t, clone, map[string]string{pm: "kept\trow\tsrc/a.cu\tk\n"})
	git("add", ".")
	git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "dev")
	dir := t.TempDir()
	putTree(t, dir, map[string]string{pm: "kept\trow\tsrc/a.cu\tk\n"})
	noteMirrorBranch("uint", clone, "dev")
	noteMirrorConv("uint", dir, "unitconv1", "")
	noteMirrorConv("uint", dir, "qsaconv01", "qsa: the attention sub-layer")
	noteMirrorConv("uint", dir, "embedconv", "embed: the embedding")
	read := func() string { b, _ := os.ReadFile(filepath.Join(dir, pm)); return string(b) }
	write := func(conv, s string) {
		MirrorCommand(conv, func() string { os.WriteFile(filepath.Join(dir, pm), []byte(s), 0o644); return "" })
	}
	write("qsaconv01", "kept\trow\tsrc/a.cu\tk\nsrc/kernels/x_parity.cpp\tcheck\tsrc/kernels/x_parity.cpp\tcheck\n")
	write("embedconv", "kept\trow\tsrc/a.cu\tk\nembed\trow\tsrc/e.cu\te\n")
	if got := read(); !strings.Contains(got, "x_parity.cpp\tcheck") {
		t.Fatalf("a part took out a row another part put in: %q", got)
	}
	// the part that put a row in takes it out
	write("qsaconv01", "kept\trow\tsrc/a.cu\tk\n")
	if got := read(); strings.Contains(got, "x_parity.cpp") {
		t.Fatalf("a part could not take out its own row: %q", got)
	}
}

// 11/27 the branch the unit started from had no port map, and a part could take any row out of
// it: at 08:09, 08:52 and 09:02 the map held none of the 168 rows port_incomplete counts, the gdn
// part's command of 09:12:27 put them back and the qsa part's of 09:31:45 took them out again. A
// part's command that leaves a reference definition with no row is written back; the rows it puts
// in, and those mapping no reference definition, it may take out
func TestAPartLeavesTheRowsOfTheReferenceDefinitions(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	defer registerPortSymbols("uint", nil)
	defer func() {
		mirrorBranchMu.Lock()
		delete(mirrorBranch, "uint")
		delete(mirrorBranchAt, "uint")
		mirrorBranchMu.Unlock()
	}()
	clone := t.TempDir()
	git := func(args ...string) {
		if out, err := exec.Command("git", append([]string{"-C", clone}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q", "-b", "dev")
	putTree(t, clone, map[string]string{"README": "x\n"})
	git("add", ".")
	git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "dev")
	dir := t.TempDir()
	pm := ".einsteinOS/port/uint.tsv"
	ref1 := "src/kernels/gdn_parity.cpp\tcheck\ttests/k39_integration/gdn_parity.cu\tcheck"
	ref2 := "src/core/device_main.cpp\tmain\tsrc/rt/device_main.cpp\tmain"
	vis := "missing:model.visual.pos_embed.weight\tgate_kernel\tsrc/ilu_gdn_prep.cu\tgate_kernel"
	putTree(t, dir, map[string]string{pm: ref1 + "\n" + ref2 + "\n" + vis + "\n"})
	noteMirrorBranch("uint", clone, "dev")
	registerPortSymbols("uint", []RefSymbol{{File: "src/kernels/gdn_parity.cpp", Name: "check"}, {File: "src/core/device_main.cpp", Name: "main"}})
	noteMirrorConv("uint", dir, "35f20970", "")
	noteMirrorConv("uint", dir, "ad448056", "qsa: runs one QSA sub-layer")
	read := func() string { b, _ := os.ReadFile(filepath.Join(dir, pm)); return string(b) }
	write := func(conv, s string) {
		MirrorCommand(conv, func() string { os.WriteFile(filepath.Join(dir, pm), []byte(s), 0o644); return "" })
	}
	// the qsa part writes the map over without ref2's row: written back
	said := MirrorCommand("ad448056", func() string {
		os.WriteFile(filepath.Join(dir, pm), []byte(ref1+"\n"+vis+"\nsrc/kernels/cuda/gdn.cu\tgdn_step_kernel\tsrc/ix_gdn.cu\tgdn_step_kernel\n"), 0o644)
		return ""
	})
	if !strings.Contains(said, "its command left src/core/device_main.cpp main with none") || strings.Contains(said, "none the branch the unit started from holds") {
		t.Fatalf("the part was told: %q", said)
	}
	if got := read(); !strings.Contains(got, ref2) || strings.Contains(got, "gdn_step_kernel") {
		t.Fatalf("a reference definition's row taken out and kept: %q", got)
	}
	// it takes out a row mapping no reference definition, and keeps ref2 mapped by another row
	write("ad448056", ref1+"\nsrc/core/device_main.cpp\tmain\tsrc/core/device_main.cpp\tmain\n")
	if got := read(); strings.Contains(got, "missing:model.visual") || strings.Contains(got, ref2) {
		t.Fatalf("a row of no reference definition, or a definition mapped again, written back: %q", got)
	}
	// the unit's own conversation is no part
	write("35f20970", vis+"\n")
	if got := read(); got != vis+"\n" {
		t.Fatalf("the unit's conversation was written back: %q", got)
	}
}

// 11/30 07:55:30 to 08:29:48 port_extra went from 16 to 52 second rows for a definition another
// row maps, and no part's command could take out one the branch held or another part put in: a
// part takes out of the unit's port map a row whose definition another row still maps
func TestAPartTakesOutASecondRowForADefinitionAnotherRowMaps(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	defer func() {
		mirrorBranchMu.Lock()
		delete(mirrorBranch, "uint")
		delete(mirrorBranchAt, "uint")
		mirrorBranchMu.Unlock()
	}()
	clone := t.TempDir()
	git := func(args ...string) {
		if out, err := exec.Command("git", append([]string{"-C", clone}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	pm := ".einsteinOS/port/uint.tsv"
	two := "src/k.cpp\tc\ttests/k.cpp\tc\nsrc/k.cpp\tc\ttests/k.cpp\tmain\n"
	git("init", "-q", "-b", "dev")
	putTree(t, clone, map[string]string{pm: two})
	git("add", ".")
	git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "dev")
	dir := t.TempDir()
	putTree(t, dir, map[string]string{pm: two})
	noteMirrorBranch("uint", clone, "dev")
	noteMirrorConv("uint", dir, "unitconv1", "")
	noteMirrorConv("uint", dir, "specconv1", "spec: the controller")
	read := func() string { b, _ := os.ReadFile(filepath.Join(dir, pm)); return string(b) }
	write := func(conv, s string) {
		MirrorCommand(conv, func() string { os.WriteFile(filepath.Join(dir, pm), []byte(s), 0o644); return "" })
	}
	write("specconv1", "src/k.cpp\tc\ttests/k.cpp\tc\n")
	if got := read(); strings.Contains(got, "\tmain") {
		t.Fatalf("a second row the branch holds stood: %q", got)
	}
	write("specconv1", "")
	if got := read(); !strings.Contains(got, "tests/k.cpp\tc") {
		t.Fatalf("the definition's last row was taken out: %q", got)
	}
}

// a part keeps the first row of a definition: taking it out and leaving the second, which
// port_extra names, is written back
func TestAPartDoesNotTakeOutTheFirstRowForADefinition(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	defer func() {
		mirrorBranchMu.Lock()
		delete(mirrorBranch, "uint")
		delete(mirrorBranchAt, "uint")
		mirrorBranchMu.Unlock()
	}()
	clone := t.TempDir()
	git := func(args ...string) {
		if out, err := exec.Command("git", append([]string{"-C", clone}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	pm := ".einsteinOS/port/uint.tsv"
	two := "src/k.cpp\tc\ttests/k.cpp\tc\nsrc/k.cpp\tc\ttests/k.cpp\tmain\n"
	git("init", "-q", "-b", "dev")
	putTree(t, clone, map[string]string{pm: two})
	git("add", ".")
	git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "dev")
	dir := t.TempDir()
	putTree(t, dir, map[string]string{pm: two})
	noteMirrorBranch("uint", clone, "dev")
	noteMirrorConv("uint", dir, "unitconv1", "")
	noteMirrorConv("uint", dir, "specconv1", "spec: the controller")
	MirrorCommand("specconv1", func() string {
		os.WriteFile(filepath.Join(dir, pm), []byte("src/k.cpp\tc\ttests/k.cpp\tmain\n"), 0o644)
		return ""
	})
	if b, _ := os.ReadFile(filepath.Join(dir, pm)); !strings.Contains(string(b), "tests/k.cpp\tc\n") {
		t.Fatalf("the first row was taken out: %q", b)
	}
}

// 11/30 08:22:41 to 08:22:46 generate_driver's commands on three files the planner gave
// layer_compose were undone while no conversation ran for layer_compose: the files of a part
// whose conversation ended are the attempt's
func TestTheFilesOfAPartThatEndedAreNoLongerItsAlone(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	f := "include/baloon/core_layer.hpp"
	putTree(t, dir, map[string]string{f: "old\n"})
	noteMirrorConv("uint", dir, "composec", "layer_compose: x")
	noteMirrorConv("uint", dir, "generate", "generate_driver: y")
	noteMirrorPartFiles("uint", map[string][]string{"layer_compose": {f}})
	if out := MirrorCommand("generate", func() string { os.WriteFile(filepath.Join(dir, f), []byte("old\nnew\n"), 0o644); return "" }); !strings.Contains(out, "the file the planner gave layer_compose") {
		t.Fatalf("a running part's file was not kept: %q", out)
	}
	// ended, its file is one the mirror held: shared by the parts, which add lines to it
	noteMirrorPartEnded("uint", "layer_compose: x")
	MirrorCommand("generate", func() string { os.WriteFile(filepath.Join(dir, f), []byte("old\nnew\n"), 0o644); return "" })
	if b, _ := os.ReadFile(filepath.Join(dir, f)); string(b) != "old\nnew\n" {
		t.Fatalf("lines added to an ended part's file were written back: %q", b)
	}
}

// 12/01 02:42:40 port_incomplete failed again: src/kernels/shared_expert_parity.cpp check, mapped
// to itself, had been given src/ix_shared_expert.cu swiglu_kernel, and src/kernels/gr_parity.cpp
// check src/ix_mmvq_wave.cu mmvq_wave_kernel. A command of any conversation of the unit that
// renames a row keeping the reference's name has the map written back; a row given the
// reference's name, or one mapping no reference definition, it may change
func TestNoConversationRenamesARowKeepingTheReferencesName(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	defer registerPortSymbols("uint", nil)
	dir := t.TempDir()
	pm := ".einsteinOS/port/uint.tsv"
	self := "src/kernels/shared_expert_parity.cpp\tcheck\tsrc/kernels/shared_expert_parity.cpp\tcheck"
	gr := "src/kernels/gr_parity.cpp\tto_bf16\tsrc/ix_mmvq_wave.cu\tmmvq_wave_kernel" // never kept the name
	putTree(t, dir, map[string]string{pm: self + "\n" + gr + "\n"})
	registerPortSymbols("uint", []RefSymbol{{File: "src/kernels/shared_expert_parity.cpp", Name: "check"}, {File: "src/kernels/gr_parity.cpp", Name: "to_bf16"}})
	noteMirrorConv("uint", dir, "b286db96", "")
	noteMirrorConv("uint", dir, "ddd35f33", "generate_driver: runs the model")
	read := func() string { b, _ := os.ReadFile(filepath.Join(dir, pm)); return string(b) }
	for _, conv := range []string{"b286db96", "ddd35f33"} {
		said := MirrorCommand(conv, func() string {
			os.WriteFile(filepath.Join(dir, pm), []byte("src/kernels/shared_expert_parity.cpp\tcheck\tsrc/ix_shared_expert.cu\tswiglu_kernel\n"+gr+"\n"), 0o644)
			return ""
		})
		if read() != self+"\n"+gr+"\n" || !strings.Contains(said, "its command renamed src/kernels/shared_expert_parity.cpp check → src/ix_shared_expert.cu swiglu_kernel") {
			t.Fatalf("%s: %q\n%s", conv, read(), said)
		}
	}
	// the row that never kept the reference's name is given it: kept
	fixed := "src/kernels/gr_parity.cpp\tto_bf16\tsrc/kernels/gr_parity.cpp\tto_bf16"
	MirrorCommand("b286db96", func() string {
		os.WriteFile(filepath.Join(dir, pm), []byte(self+"\n"+fixed+"\n"), 0o644)
		return ""
	})
	if read() != self+"\n"+fixed+"\n" {
		t.Fatalf("%q", read())
	}
}

// 12/01 02:35:06 the unit's conversation put moe_combine_kernel — the name and parameter types of
// the kernel pcd027bc02f ports into src/kernels/gpu/shared_expert_k.cu — into src/ix_moe_combine.cu,
// and kernel_copied held 16 kernels at 02:42:40. A command defining a kernel kernel_copied holds
// that the file did not define has the file written back; a kernel moved between files is kept
func TestNoConversationPutsInAKernelAnotherUnitPorted(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	ported := "__global__ void moe_combine_kernel(float* out, const float* a, int n) {}\n"
	putTree(t, dir, map[string]string{
		".einsteinOS/port/pcd027bc02f.tsv":   "src/kernels/cuda/moe.cu\tmoe_combine_kernel\tsrc/kernels/gpu/shared_expert_k.cu\tmoe_combine_kernel\n",
		"src/kernels/gpu/shared_expert_k.cu": ported,
		"src/ix_moe_combine.cu":              "// combine\n",
		"src/kernels/gpu/ew_ops.cu":          "__global__ void moe_combine_kernel(float* out, const float* a, int n) {}\n__global__ void own_kernel(float* x) {}\n",
	})
	noteMirrorConv("uintegration01529aaa82b9", dir, "b286db96", "")
	read := func(f string) string { b, _ := os.ReadFile(filepath.Join(dir, f)); return string(b) }
	said := MirrorCommand("b286db96", func() string {
		os.WriteFile(filepath.Join(dir, "src/ix_moe_combine.cu"), []byte("// combine\n"+ported), 0o644)
		os.WriteFile(filepath.Join(dir, "src/new_copy.cu"), []byte(ported), 0o644)
		return ""
	})
	if read("src/ix_moe_combine.cu") != "// combine\n" || !strings.Contains(said, "src/ix_moe_combine.cu (a kernel kernel_copied holds that the file did not define before") {
		t.Fatalf("%q\n%s", read("src/ix_moe_combine.cu"), said)
	}
	if _, err := os.Stat(filepath.Join(dir, "src/new_copy.cu")); err == nil {
		t.Fatal("a file the command made with a copy was kept")
	}
	// the copy ew_ops.cu already held, moved into a header of its own: kept
	MirrorCommand("b286db96", func() string {
		os.WriteFile(filepath.Join(dir, "src/kernels/gpu/ew_ops.cu"), []byte("#include \"ew_detail.cuh\"\n__global__ void own_kernel(float* x) {}\n"), 0o644)
		os.WriteFile(filepath.Join(dir, "src/kernels/gpu/ew_detail.cuh"), []byte(ported), 0o644)
		return ""
	})
	if read("src/kernels/gpu/ew_detail.cuh") != ported {
		t.Fatalf("a kernel moved between files was undone: %q", read("src/kernels/gpu/ew_detail.cuh"))
	}
}

// 12/01 02:42:40 port_extra named 34 rows of the integration unit's map and port_ref_file_unknown
// those whose column 1 was tests/k39_integration/gdn_parity.cu: the rows a command puts in that no
// gate counts are taken out again, the rows a gate counts kept
func TestRowsNoGateCountsAreNotKept(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	defer registerPortSymbols("uint", nil)
	defer delete(integrationAnswers, "uint")
	integrationAnswers["uint"] = IntegrationModelPlan{Ops: []IntegrationOp{{Group: "model.language_model.embed_tokens.weight", What: "embedding"}}}
	dir := t.TempDir()
	pm := ".einsteinOS/port/uint.tsv"
	own := "src/kernels/gdn_parity.cpp\tcheck\tsrc/kernels/gdn_parity.cpp\tcheck"
	putTree(t, dir, map[string]string{
		pm:                                 own + "\n",
		".einsteinOS/port/pcd027bc02f.tsv": "src/kernels/cuda/gdn.cu\tgdn_step_kernel\tsrc/kernels/gpu/gdn_core.cu\tgdn_step_kernel\n",
		"src/kernels/gpu/gdn_core.cu":      "__global__ void gdn_step_kernel(float* s) {}\n",
	})
	registerPortSymbols("uint", []RefSymbol{{File: "src/kernels/gdn_parity.cpp", Name: "check"}})
	noteMirrorConv("uint", dir, "b286db96", "")
	counted := []string{
		"src/kernels/cuda/gdn.cu\tgdn_step_kernel\tsrc/ix_gdn.cu\tgdn_step_kernel",
		"missing:model.language_model.embed_tokens.weight\tembed\tsrc/ix_embed.cu\tembed_rows_kernel",
	}
	foreign := []string{
		"tests/k39_integration/gdn_parity.cu\ttest_ix_gdn_step\tsrc/ix_gdn.cu\tgdn_step_kernel",
		"src/kernels/gdn_parity.cpp\tbeta_sigmoid\tsrc/ilu_gdn_prep.cu\tbeta_sigmoid_kernel",
	}
	said := MirrorCommand("b286db96", func() string {
		os.WriteFile(filepath.Join(dir, pm), []byte(own+"\n"+strings.Join(append(append([]string{}, counted...), foreign...), "\n")+"\n"), 0o644)
		return ""
	})
	got, _ := os.ReadFile(filepath.Join(dir, pm))
	if string(got) != own+"\n"+strings.Join(counted, "\n")+"\n" {
		t.Fatalf("%q", got)
	}
	if !strings.Contains(said, "the kernel took out again 2 row(s)") || !strings.Contains(said, "tests/k39_integration/gdn_parity.cu test_ix_gdn_step src/ix_gdn.cu gdn_step_kernel") {
		t.Fatal(said)
	}
}

// 12/01 04:09:24 the attempt continued from the tree parked at 02:42:44 failed port_extra on the
// same 34 rows and port_ref_file_unknown on the same rows: at the start of an attempt the rows of
// the map no gate counts are taken out, the rows a gate counts kept
func TestAnAttemptStartsWithNoRowNoGateCounts(t *testing.T) {
	defer registerPortSymbols("uint", nil)
	defer delete(integrationAnswers, "uint")
	integrationAnswers["uint"] = IntegrationModelPlan{Ops: []IntegrationOp{{Group: "model.language_model.embed_tokens.weight", What: "embedding"}}}
	dir := t.TempDir()
	pm := ".einsteinOS/port/uint.tsv"
	own := "src/kernels/gdn_parity.cpp\tcheck\tsrc/kernels/gdn_parity.cpp\tcheck"
	ported := "src/kernels/cuda/gdn.cu\tgdn_step_kernel\tsrc/ix_gdn.cu\tgdn_step_kernel"
	missing := "missing:model.language_model.embed_tokens.weight\tembed\tsrc/ix_embed.cu\tembed_rows_kernel"
	byName := "src/kernels/gdn_parity.cpp\tgdn_step_kernel\tsrc/ix_gdn.cu\tgdn_step_kernel"                                                 // kernel_unported counted it by column 2 (06:04:38); not since 12/02 13:50:12
	badMissing := "missing:model.language_model.layers.{i}.linear_attn.in_proj_qkv.weight\tgdn_step_kernel\tsrc/ix_gdn.cu\tgdn_step_kernel" // kernel_unported does not (10:49:35)
	putTree(t, dir, map[string]string{
		pm: own + "\n" + ported + "\n" + missing + "\n" + byName + "\n" + badMissing + "\n" +
			"tests/k39_integration/gdn_parity.cu\ttest_ix_gdn_step\tsrc/ix_gdn.cu\tgdn_step_kernel\n" +
			"src/kernels/gdn_parity.cpp\tbeta_sigmoid\tsrc/ilu_gdn_prep.cu\tbeta_sigmoid_kernel\n",
		".einsteinOS/port/pcd027bc02f.tsv": "src/kernels/cuda/gdn.cu\tgdn_step_kernel\tsrc/kernels/gpu/gdn_core.cu\tgdn_step_kernel\n",
		"src/kernels/gpu/gdn_core.cu":      "__global__ void gdn_step_kernel(float* s) {}\n",
	})
	registerPortSymbols("uint", []RefSymbol{{File: "src/kernels/gdn_parity.cpp", Name: "check"}})
	gone := startMapRowsNoGateCounts(dir, "uint")
	got, _ := os.ReadFile(filepath.Join(dir, pm))
	if string(got) != own+"\n"+ported+"\n"+missing+"\n" || len(gone) != 4 || !strings.Contains(strings.Join(gone, ";"), "src/kernels/gdn_parity.cpp gdn_step_kernel") {
		t.Fatalf("%q %q", got, gone)
	}
}

// 12/01 08:36:54 port_extra named the map's rows 184-189 — src/kernels/kv_q8_parity.cpp ck given
// qsa_bf16_layer.cu qsa_bf16_qk_norm_kernel among them — whose definitions rows 44 and on map each
// to itself, and port_incomplete failed on them: at an attempt's start a later row for a
// definition an earlier row maps is taken out where port_incomplete counts the earlier and not
// the later; a later row it counts, or one alone, is kept
func TestAnAttemptStartsWithNoLaterRowPortIncompleteDoesNotCount(t *testing.T) {
	defer delete(integrationAnswers, "uint")
	integrationAnswers["uint"] = IntegrationModelPlan{Ops: []IntegrationOp{{Group: "model.language_model.embed_tokens.weight"}}}
	dir := t.TempDir()
	pm := ".einsteinOS/port/uint.tsv"
	self := "src/kernels/kv_q8_parity.cpp\tck\tsrc/kernels/kv_q8_parity.cpp\tck"
	later := "src/kernels/kv_q8_parity.cpp\tck\tsrc/kernels/gpu/qsa_bf16_layer.cu\tqsa_bf16_qk_norm_kernel"
	alone := "src/kernels/kv_q8_parity.cpp\tdalloc\tsrc/kernels/gpu/qsa_bf16_layer.cu\tqsa_mrope_step_kernel"
	putTree(t, dir, map[string]string{
		pm:                                  self + "\n" + alone + "\n" + later + "\n",
		"src/kernels/kv_q8_parity.cpp":      "static bool ck(int r) { return r == 0; }\nvoid* dalloc(int n) { return nullptr; }\nint main() { return ck(0) ? 0 : 1; }\n",
		"src/kernels/gpu/qsa_bf16_layer.cu": "__global__ void qsa_mrope_step_kernel(float* q) {}\n",
	})
	syms := []RefSymbol{{File: "src/kernels/kv_q8_parity.cpp", Name: "ck", Kind: "func"}, {File: "src/kernels/kv_q8_parity.cpp", Name: "dalloc", Kind: "func"}}
	gone := startMapDuplicateRows(dir, "uint", syms)
	got, _ := os.ReadFile(filepath.Join(dir, pm))
	if string(got) != self+"\n"+alone+"\n" || len(gone) != 1 || !strings.Contains(gone[0], "qsa_bf16_qk_norm_kernel") {
		t.Fatalf("%q %q", got, gone)
	}
}

// 12/02 11:18:24 to 11:39:50 rows writing into the copies kernel_copied held were kept for their
// column 2, and port_extra and port_ref_file_unknown named them in turn: a row writing into a kernel
// kernel_copied held at the last verification counts for no gate, whatever its columns 1 and 2
func TestARowIntoAKernelKernelCopiedHeldCountsForNoGate(t *testing.T) {
	defer registerPortSymbols("uint", nil)
	defer delete(integrationAnswers, "uint")
	defer noteCopiedHeld("uint", nil)
	integrationAnswers["uint"] = IntegrationModelPlan{Ops: []IntegrationOp{{Group: "model.language_model.embed_tokens.weight", What: "embedding"}}}
	dir := t.TempDir()
	pm := ".einsteinOS/port/uint.tsv"
	own := "src/kernels/gdn_parity.cpp\tcheck\tsrc/kernels/gdn_parity.cpp\tcheck"
	intoCopy := "src/kernels/cuda/gdn.cu\tgdn_step_kernel\tsrc/ix_gdn.cu\tgdn_step_kernel"
	intoOther := "src/kernels/cuda/gdn.cu\tgdn_step_kernel\tsrc/ix_gdn_bf16.cu\tgdn_step_bf16_kernel"
	missingIntoCopy := "missing:model.language_model.embed_tokens.weight\tembed\tsrc/ix_gdn.cu\tgdn_step_kernel"
	putTree(t, dir, map[string]string{
		pm:                                 own + "\n" + intoCopy + "\n" + intoOther + "\n" + missingIntoCopy + "\n",
		".einsteinOS/port/pcd027bc02f.tsv": "src/kernels/cuda/gdn.cu\tgdn_step_kernel\tsrc/kernels/gpu/gdn_core.cu\tgdn_step_kernel\n",
		"src/kernels/gpu/gdn_core.cu":      "__global__ void gdn_step_kernel(float* s) {}\n",
	})
	registerPortSymbols("uint", []RefSymbol{{File: "src/kernels/gdn_parity.cpp", Name: "check"}})
	noteCopiedHeld("uint", []string{"  src/ix_gdn.cu gdn_step_kernel — pcd027bc02f ports it into src/kernels/gpu/gdn_core.cu, both taking (float*)"})
	gone := startMapRowsNoGateCounts(dir, "uint")
	got, _ := os.ReadFile(filepath.Join(dir, pm))
	if string(got) != own+"\n"+intoOther+"\n" || len(gone) != 2 {
		t.Fatalf("%q %q", got, gone)
	}
}

// 12/02 10:46:09 to 11:47 the copies kernel_copied held stood in files the mirror held when the
// conversations began, which a part could only add lines to: a part takes out of such a file the
// definition, a declaration and the launches of a kernel kernel_copied held at the last
// verification, and calls the ported kernel; any other line it takes out is written back
func TestAPartTakesOutACopyKernelCopiedHeld(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	defer noteCopiedHeld("uint", nil)
	dir := t.TempDir()
	f := "src/ix_gdn.cu"
	was := "#include \"kg_kernels.hpp\"\n" +
		"__global__ void gdn_step_kernel(float* s, const float* q,\n" +
		"                                int n) {\n" +
		"  if (threadIdx.x < n) { s[threadIdx.x] += q[threadIdx.x]; }\n" +
		"}\n" +
		"void ix_gdn_step(float* s, const float* q, int n) {\n" +
		"  gdn_step_kernel<<<1, 128>>>(s, q,\n" +
		"                              n);\n" +
		"  keep_this();\n" +
		"}\n"
	putTree(t, dir, map[string]string{f: was})
	noteMirrorConv("uint", dir, "fec2ca52", "")
	noteMirrorConv("uint", dir, "5a4cab30", "prefill_kernels: x")
	noteCopiedHeld("uint", []string{"  src/ix_gdn.cu gdn_step_kernel — pcd027bc02f ports it into src/kernels/gpu/gdn_core.cu, both taking (float*, const float*, int)"})
	called := "#include \"kg_kernels.hpp\"\n" +
		"void ix_gdn_step(float* s, const float* q, int n) {\n" +
		"  gdn_step(s, q, n);\n" +
		"  keep_this();\n" +
		"}\n"
	out := MirrorCommand("5a4cab30", func() string { os.WriteFile(filepath.Join(dir, f), []byte(called), 0o644); return "" })
	if b, _ := os.ReadFile(filepath.Join(dir, f)); string(b) != called {
		t.Fatalf("the copy taken out was written back: %q\n%s", b, out)
	}
	out = MirrorCommand("5a4cab30", func() string {
		os.WriteFile(filepath.Join(dir, f), []byte(strings.Replace(called, "  keep_this();\n", "", 1)), 0o644)
		return ""
	})
	if b, _ := os.ReadFile(filepath.Join(dir, f)); string(b) != called || !strings.Contains(out, "shared by all its parts") {
		t.Fatalf("a line of no copy taken out was kept: %q\n%s", b, out)
	}
}

func TestCopiedKernelLinesAreItsDefinitionDeclarationAndLaunches(t *testing.T) {
	text := "template <int B>\n__global__ void k(float* x) {\n  x[0] = 1;\n}\n__global__ void k(float* x);\n__global__ void other(float* x) {}\nvoid f() {\n  k<<<1,1>>>(x);\n  other<<<1,1>>>(x);\n}\n"
	got := copiedKernelLines(text, "a.cu", map[string]bool{"a.cu\tk": true, "b.cu\tother": true})
	for _, l := range []string{"template <int B>", "__global__ void k(float* x) {", "  x[0] = 1;", "}", "__global__ void k(float* x);", "  k<<<1,1>>>(x);"} {
		if !got[l] {
			t.Fatalf("%q not taken: %v", l, got)
		}
	}
	for _, l := range []string{"__global__ void other(float* x) {}", "  other<<<1,1>>>(x);", "void f() {"} {
		if got[l] {
			t.Fatalf("%q taken: %v", l, got)
		}
	}
}

// 12/02 10:46:09, the attempt's first verification, came after its conversations had begun on the
// tree parked with its 8 copies: the copies are measured from the mirror at the attempt's start
func TestTheCopiesAreMeasuredAtTheAttemptsStart(t *testing.T) {
	clone := t.TempDir()
	body := "__global__ void gdn_step_kernel(float* s, const float* q, int n) {\n  int i = blockIdx.x * blockDim.x + threadIdx.x;\n  if (i < n) { s[i] = s[i] * 0.5f + q[i] * q[i] - 1.0f; }\n}\n"
	branch := map[string]string{
		".einsteinOS/port/pcd027bc02f.tsv": "src/kernels/cuda/gdn.cu\tgdn_step_kernel\tsrc/kernels/gpu/gdn_core.cu\tgdn_step_kernel\n",
		"src/kernels/gpu/gdn_core.cu":      body,
	}
	putTree(t, clone, branch)
	for _, c := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "b"}} {
		if out, err := exec.Command("git", append([]string{"-C", clone}, c...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	mirror := t.TempDir()
	putTree(t, mirror, branch)
	putTree(t, mirror, map[string]string{"src/ix_gdn.cu": strings.Replace(body, "gdn_step_kernel", "ix_step_kernel", 1)})
	if got := startCopiedKernels(mirror, "uint"); len(got) != 0 {
		t.Fatalf("no branch known: %q", got)
	}
	noteMirrorBranch("uint", clone, "main")
	defer func() { mirrorBranchMu.Lock(); delete(mirrorBranch, "uint"); mirrorBranchMu.Unlock() }()
	got := startCopiedKernels(mirror, "uint")
	if len(got) != 1 || !strings.Contains(got[0], "src/ix_gdn.cu ix_step_kernel — pcd027bc02f ports it into src/kernels/gpu/gdn_core.cu") {
		t.Fatalf("%q", got)
	}
}

// 12/02 12:27:48 to 13:03:14 the parts started told that a line taken out of a shared file is
// written back, and none changed the files of the 8 copies: a part starts knowing the copies it
// may take out, where each is launched and what to call instead
func TestAPartStartsKnowingTheCopiesItMayTakeOut(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	defer noteCopiedHeld("uint", nil)
	dir := t.TempDir()
	putTree(t, dir, map[string]string{
		PortMapPath("uint"):           "a\tb\tc\n",
		"src/ix_gdn.cu":               "__global__ void gdn_step_kernel(float* s, int n) {}\nvoid ix_gdn_step(float* s, int n) {\n  gdn_step_kernel<<<1, 1>>>(s, n);\n}\n",
		"src/kernels/gpu/gdn_core.cu": "__global__ void gdn_step_kernel(float* s, int n) {}\nvoid gdn_step(float* s, int n) {\n  gdn_step_kernel<<<1, 1>>>(s, n);\n}\n",
	})
	noteMirrorConv("uint", dir, "a3e69c50", "")
	if got := partSharedBlock("uint"); strings.Contains(got, "kernel_copied holds") {
		t.Fatalf("no copy held, yet:\n%s", got)
	}
	noteCopiedHeld("uint", []string{"  src/ix_gdn.cu gdn_step_kernel — pcd027bc02f ports it into src/kernels/gpu/gdn_core.cu, both taking (float*, int)"})
	got := partSharedBlock("uint")
	for _, want := range []string{
		"the lines of the 1 kernel(s) kernel_copied holds",
		"src/ix_gdn.cu gdn_step_kernel: launched at src/ix_gdn.cu:3 (in ix_gdn_step); pcd027bc02f's gdn_step_kernel in src/kernels/gpu/gdn_core.cu is launched by gdn_step",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("lacks %q:\n%s", want, got)
		}
	}
}

// 12/04 03:21:33 build.sh stopped linking on undefined references from
// build/.obj/shared_expert_parity.o: the object's source, the one file of the mirror with its base
// name, is among the files the compile names
func TestTheSourceOfAnObjectTheLinkerNamesGoesBackWithWhoseItIs(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	noteMirrorConv("uint", dir, "a6d47c28", "moe: y")
	MirrorCommand("a6d47c28", func() string {
		os.MkdirAll(filepath.Join(dir, "src/kernels"), 0o755)
		os.WriteFile(filepath.Join(dir, "src/kernels/shared_expert_parity.cpp"), []byte("x"), 0o644)
		os.WriteFile(filepath.Join(dir, "src/kernels/shared_expert_parity.hpp"), []byte("x"), 0o644)
		return ""
	})
	out := "/usr/bin/ld: /tmp/einsteinos_verify_uint/build/.obj/shared_expert_parity.o: in function `baloon::kg::shared_expert_multi(float const*)':\n" +
		"(.text+0xd86): undefined reference to `baloon::kg::bf16_gemv_fp32_mmvf(unsigned short const*)'\n" +
		"clang-16: error: linker command failed with exit code 1 (use -v to see invocation)\n"
	got := compileErrorOwners("uint", out)
	if !strings.Contains(got, "1 file(s):\n  src/kernels/shared_expert_parity.cpp: 1 line(s) named — the file of moe, conversation a6d47c28") {
		t.Fatalf("%q", got)
	}
}

// 12/04 03:44:25 build.sh stopped linking on bf16_gemv_split, which src/ix_bf16_gemv.cu defined
// when the conversations began and dense-ops' rewrite of it took out: the function, the file that
// defined it and who changed the file are said; one still defined somewhere, and main, are not
func TestWhereALinkersUndefinedFunctionWasDefinedIsSaid(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	noteMirrorConv("uint", dir, "27a888e1", "dense-ops: x")
	os.MkdirAll(filepath.Join(dir, "src/rt"), 0o755)
	old := "namespace baloon {\nnamespace kg {\ncudaError_t bf16_gemv_split(const uint16_t* a, int n, cudaStream_t s) {\n  return cudaSuccess;\n}\n}  // namespace kg\n}  // namespace baloon\n"
	os.WriteFile(filepath.Join(dir, "src/ix_bf16_gemv.cu"), []byte(old), 0o644)
	os.WriteFile(filepath.Join(dir, "src/rt/device.cu"), []byte("namespace baloon {\nnamespace rt {\nint device_count() {\n  return 1;\n}\n}  // namespace rt\n}  // namespace baloon\n"), 0o644)
	u := mirrorUnits["uint"]
	u.mu.Lock()
	if u.start == nil {
		u.start = map[string][]byte{}
	}
	if u.base == nil {
		u.base = map[string]bool{}
	}
	u.start["src/ix_bf16_gemv.cu"], u.base["src/ix_bf16_gemv.cu"] = []byte(old), true
	u.mu.Unlock()
	MirrorCommand("27a888e1", func() string {
		os.WriteFile(filepath.Join(dir, "src/ix_bf16_gemv.cu"), []byte("// the warp kernel only\n"), 0o644)
		return ""
	})
	out := "/usr/bin/ld: build/.obj/shared_expert_parity.o: in function `baloon::kg::shared_expert_multi(float const*)':\n" +
		"(.text+0x400): undefined reference to `baloon::kg::bf16_gemv_split(unsigned short const*, int, CUstream_st*)'\n" +
		"concurrent_main.cpp:(.text+0x17): undefined reference to `baloon::rt::device_count()'\n" +
		"(.text+0x24): undefined reference to `main'\n"
	got := linkLostDefinitions("uint", out)
	if !strings.Contains(got, "1 function(s) defined then and in no file of the mirror now:\n  bf16_gemv_split: defined in src/ix_bf16_gemv.cu when the conversations began — ") ||
		!strings.Contains(got, "dense-ops") || strings.Contains(got, "device_count") || strings.Contains(got, "main:") {
		t.Fatalf("%q", got)
	}
	if linkLostDefinitions("uint", "clang: error: linker command failed\n") != "" {
		t.Fatal("no undefined reference, something said")
	}
}

// 12/04 03:52:40 the link of shared_expert_parity failed on bf16_gemv_split, which
// src/kernels/gpu/gemv_bf16.cu defined: a function the mirror's sources define, the failed link
// naming no object of that source, is said; one whose object the link names, or defined only in a
// header, is not
func TestAnUndefinedFunctionTheMirrorDefinesOutsideTheLinkIsSaid(t *testing.T) {
	dir := t.TempDir()
	putTree(t, dir, map[string]string{
		"src/kernels/gpu/gemv_bf16.cu":      "namespace baloon {\nnamespace kg {\ncudaError_t bf16_gemv_split(const uint16_t* a, int n, cudaStream_t s) {\n  return cudaSuccess;\n}\n}  // namespace kg\n}  // namespace baloon\n",
		"src/kernels/gpu/gdn_native_pre.cu": "namespace baloon {\nnamespace kg {\ncudaError_t native_gdn_beta_gate(float* b, int n, cudaStream_t s) {\n  return cudaSuccess;\n}\n}  // namespace kg\n}  // namespace baloon\n",
		"include/baloon/inl.hpp":            "namespace baloon {\nnamespace kg {\ninline int only_inline(int x) {\n  return x;\n}\n}  // namespace kg\n}  // namespace baloon\n",
	})
	out := "[link] /tmp/v/build/shared_expert_parity\n" +
		"/usr/bin/ld: /tmp/v/build/.obj/shared_expert_parity.o: in function `baloon::kg::run(float const*)':\n" +
		"(.text+0x400): undefined reference to `baloon::kg::bf16_gemv_split(unsigned short const*, int, CUstream_st*)'\n" +
		"/usr/bin/ld: (.text+0x413): undefined reference to `baloon::kg::native_gdn_beta_gate(float*, int, CUstream_st*)'\n" +
		"/usr/bin/ld: (.text+0x420): undefined reference to `baloon::kg::only_inline(int)'\n" +
		"clang-16: error: linker command failed with exit code 1 (use -v to see invocation)\n"
	build := ProcTrace{Cmdlines: []string{
		"/usr/local/corex/bin/clang++ -x cuda -c src/kernels/gpu/gemv_bf16.cu -o /tmp/v/build/.obj/src__kernels__gpu__gemv_bf16.cu.o",
		"/usr/local/corex/bin/clang++ /tmp/v/build/.obj/shared_expert_parity.o /tmp/v/build/.obj/src__kernels__gpu__gdn_native_pre.cu.o -o /tmp/v/build/shared_expert_parity -L/usr/local/corex/lib64 -lcudart",
	}}
	got := linkNotTakenIn(dir, out, build)
	want := "1 function(s) the linker found undefined that a source of the mirror defines, its link taking in no object of that source:\n" +
		"  bf16_gemv_split: defined in src/kernels/gpu/gemv_bf16.cu — the link of /tmp/v/build/shared_expert_parity, which failed in shared_expert_parity.o, names no object of it\n"
	if !strings.Contains(got, want) || strings.Contains(got, "native_gdn_beta_gate") || strings.Contains(got, "only_inline") {
		t.Fatalf("%q", got)
	}
	if linkNotTakenIn(dir, "clang: error: linker command failed\n", build) != "" {
		t.Fatal("no undefined reference, something said")
	}
}

// 12/04 04:05:21 the redefinition of THREADS in gemv_bf16.cu came through an include of that .cu
// the unit's conversation had put in shared_expert_k.cu: the line an error was included through is
// given as the mirror holds it, with the conversation that put it in
func TestTheLineAnErrorWasIncludedThroughIsSaidWithWhoPutItIn(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	putTree(t, dir, map[string]string{
		"src/kernels/gpu/shared_expert_k.cu": "constexpr int THREADS = 256;\n__global__ void k() {}\n",
		"src/kernels/gpu/gemv_bf16.cu":       "constexpr int THREADS = 256;\n",
	})
	noteMirrorConv("uint", dir, "36b6d31a", "")
	u := mirrorUnits["uint"]
	u.mu.Lock()
	u.keep([]string{"src/kernels/gpu/shared_expert_k.cu", "src/kernels/gpu/gemv_bf16.cu"})
	u.mu.Unlock()
	MirrorCommand("36b6d31a", func() string {
		f, _ := os.OpenFile(filepath.Join(dir, "src/kernels/gpu/shared_expert_k.cu"), os.O_APPEND|os.O_WRONLY, 0o644)
		f.WriteString("#include \"gemv_bf16.cu\"\n")
		f.Close()
		return ""
	})
	out := "[cuda] src/kernels/gpu/shared_expert_k.cu\n" +
		"In file included from src/kernels/gpu/shared_expert_k.cu:3:\n" +
		"src/kernels/gpu/gemv_bf16.cu:1:15: error: redefinition of 'THREADS'\n" +
		"constexpr int THREADS = 256;\n"
	got := includeLinesOf("uint", out)
	if !strings.Contains(got, "1 line(s):\n  src/kernels/gpu/shared_expert_k.cu:3: #include \"gemv_bf16.cu\" — put in by the unit's conversation (conversation 36b6d31a)\n") {
		t.Fatalf("%q", got)
	}
	if includeLinesOf("uint", "In file included from src/kernels/gpu/shared_expert_k.cu:1:\nsrc/x.h:2:1: warning: w\n") != "" {
		t.Fatal("an include leading to a warning, said")
	}
}

// 12/04 05:22:28 build.sh stopped compiling gdn_layer_parity.cu, and the functions said undefined
// were load_main's, a link built || true before it: the linker's undefined functions are read from
// the command the output ends on only
func TestTheUndefinedFunctionsSaidAreThoseOfTheCommandTheBuildStoppedOn(t *testing.T) {
	dir := t.TempDir()
	putTree(t, dir, map[string]string{
		"src/rt/device.cu": "namespace baloon {\nnamespace rt {\nint device_count() {\n  return 1;\n}\n}  // namespace rt\n}  // namespace baloon\n",
	})
	tolerated := "[host] load_main\n/usr/bin/ld: /tmp/load_main-3a02f7.o: in function `main':\n" +
		"load_main.cpp:(.text+0x3f5): undefined reference to `baloon::rt::device_count()'\n" +
		"clang-16: error: linker command failed with exit code 1 (use -v to see invocation)\n"
	stopped := "[cuda] tests/k39_integration/gdn_layer_parity.cu\n" +
		"tests/k39_integration/gdn_layer_parity.cu:223:20: error: use of undeclared identifier 'mv'\n" +
		"1 error generated when compiling for ivcore10.\n"
	build := ProcTrace{Cmdlines: []string{"clang++ /tmp/load_main-3a02f7.o -o /tmp/v/build/load_main"}}
	if got := linkNotTakenIn(dir, tolerated+stopped, build); got != "" {
		t.Fatalf("a link built before the command the build stopped on, said: %q", got)
	}
	// 12/04 06:33:43 the build compiled every test and its output ended on load_main's link after
	// gdn_layer_parity.cu's compile errors: with a compiler's error, no link is said
	if got := linkNotTakenIn(dir, stopped+tolerated, build); got != "" {
		t.Fatalf("a link said beside a compiler's error: %q", got)
	}
	if got := linkNotTakenIn(dir, tolerated, build); !strings.Contains(got, "device_count: defined in src/rt/device.cu") {
		t.Fatalf("a link failing with no compiler's error, not said: %q", got)
	}
}

// 12/04 05:22 to 06:39 gdn_layer_parity.cu, given to no part, failed every compile, build.sh
// compiling it from its test loop at line 84 and at line 264: the lines of the unit's build.sh
// naming a file the compiler names are given, with whose build.sh is
func TestTheBuildLinesNamingAFileTheCompilerNamesAreGiven(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	putTree(t, dir, map[string]string{
		"tests/k39_integration/gdn_layer_parity.cu":       "int main() { return mv(); }\n",
		".einsteinOS/verify/uint/build.sh":                "set -e\nfor n in gdn_parity gdn_layer_parity moe_parity; do\n  echo $n\ndone\ncuobj $T/gdn_layer_parity.cu o\ncuobj $T/gdn_layer_parity_extra.cu o\n",
		"tests/k39_integration/gdn_layer_parity_extra.cu": "x\n",
	})
	noteMirrorConv("uint", dir, "1be7449e", "driver: y")
	out := "tests/k39_integration/gdn_layer_parity.cu:1:21: error: use of undeclared identifier 'mv'\n"
	got := compileErrorOwners("uint", out)
	if !strings.Contains(got, "    .einsteinOS/verify/uint/build.sh names it at line(s) 2, 5 — ") {
		t.Fatalf("%s", got)
	}
}

func TestAVerificationRightAfterAResultWaitsForEachPartToAnswerIt(t *testing.T) {
	unit := "usettle"
	dir := t.TempDir()
	registerMirrorVerify(unit, func() (bool, string) { return false, "" })
	t.Cleanup(func() { registerMirrorVerify(unit, nil) })
	own, driver, gdn := "b54c6bed-fd2e-4f1d", "21f8be9f-1aaa-48d2", "a17f575e-0000-0000"
	noteMirrorConv(unit, dir, own, "")
	noteMirrorConv(unit, dir, driver, "driver")
	noteMirrorConv(unit, dir, gdn, "gdn")
	if w, _ := mirrorSettle(unit); w != 0 {
		t.Fatalf("no text told yet, waited %v", w)
	}
	noteMirrorTold(unit, time.Now(), 3*time.Second)
	mirrorVerifyShare(unit, "integration_wrong_tokens: generated token 1: the port 13, the implementation 17")
	go func() {
		time.Sleep(100 * time.Millisecond)
		mirrorVerifyNews(unit, driver)
		time.Sleep(100 * time.Millisecond)
		noteConvRoundEnded(driver, time.Now())
		time.Sleep(100 * time.Millisecond)
		mirrorVerifyNews(unit, gdn)
		time.Sleep(50 * time.Millisecond)
		noteMirrorPartEnded(unit, "gdn")
	}()
	w, un := mirrorSettle(unit)
	if w < 300*time.Millisecond || w > 2*time.Second || len(un) != 0 {
		t.Fatalf("the driver part's round ended and the gdn part ended: waited %v, unanswered %v", w, un)
	}
	noteMirrorTold(unit, time.Now(), 400*time.Millisecond)
	mirrorVerifyShare(unit, "integration_wrong_tokens: …")
	w, un = mirrorSettle(unit)
	if w < 350*time.Millisecond || w > 2*time.Second || strings.Join(un, ",") != shortID(driver)+" (driver)" {
		t.Fatalf("the driver part not given the next text: waited %v, unanswered %v", w, un)
	}
	noteMirrorTold(unit, time.Now().Add(-time.Second), 500*time.Millisecond)
	if w, _ := mirrorSettle(unit); w != 0 {
		t.Fatalf("a text told longer ago than its verification took: waited %v", w)
	}
}

func TestAVerificationSaysWhyItTookTheMirrorWhenItDid(t *testing.T) {
	unit := "usettlelog"
	dir := t.TempDir()
	registerMirrorVerify(unit, func() (bool, string) { return false, "" })
	t.Cleanup(func() { registerMirrorVerify(unit, nil) })
	driver := "21f8be9f-1aaa-48d2"
	noteMirrorConv(unit, dir, "b54c6bed-fd2e-4f1d", "")
	noteMirrorConv(unit, dir, driver, "driver")
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	noteMirrorTold(unit, time.Now(), 1200*time.Millisecond)
	mirrorVerifyShare(unit, "integration_wrong_tokens: …")
	preVerifySettle("Niko1221/Strata", unit)
	if !strings.Contains(buf.String(), "dev_preverify: Niko1221/Strata unit usettlelog: the mirror was taken 1s later, as long after the last verification's text as that verification took; without a round ended since it: "+shortID(driver)+" (driver)") {
		t.Fatalf("log: %s", buf.String())
	}
	buf.Reset()
	noteMirrorTold(unit, time.Now(), 5*time.Second)
	mirrorVerifyShare(unit, "integration_wrong_tokens: …")
	go func() {
		time.Sleep(600 * time.Millisecond)
		mirrorVerifyNews(unit, driver)
		time.Sleep(500 * time.Millisecond)
		noteConvRoundEnded(driver, time.Now())
	}()
	preVerifySettle("Niko1221/Strata", unit)
	if !strings.Contains(buf.String(), "the mirror was taken 1s later, once each part given the last verification's text had ended a round since") {
		t.Fatalf("log: %s", buf.String())
	}
}

// 12/08 08:51:26 each part given the 08:48 text had ended a round 2m39s after it; the build then
// took 20s and at 09:16:58 the mirror was taken 1s later, model and moe without a round ended
func TestAVerificationWaitsAsLongAsThePartsTookToAnswerTheTextBefore(t *testing.T) {
	unit := "usettleanswered"
	dir := t.TempDir()
	registerMirrorVerify(unit, func() (bool, string) { return false, "" })
	t.Cleanup(func() { registerMirrorVerify(unit, nil) })
	model, moe := "ac1db2ad-0000-0000", "edc3e71e-0000-0000"
	noteMirrorConv(unit, dir, model, "model")
	noteMirrorConv(unit, dir, moe, "moe")
	noteMirrorTold(unit, time.Now(), 200*time.Millisecond)
	mirrorVerifyShare(unit, "compile=fail: …")
	mirrorVerifyNews(unit, model)
	mirrorVerifyNews(unit, moe)
	heard := time.Now()
	noteConvRoundEnded(model, heard.Add(400*time.Millisecond))
	noteConvRoundEnded(moe, heard.Add(900*time.Millisecond))
	noteConvRoundEnded(moe, heard.Add(5*time.Second)) // a later round does not count
	if took, answered := mirrorSettleBounds(unit); took != 200*time.Millisecond || answered != 0 {
		t.Fatalf("before the next verification: %v %v", took, answered)
	}
	noteMirrorTold(unit, time.Now(), 200*time.Millisecond)
	if _, answered := mirrorSettleBounds(unit); answered < 850*time.Millisecond || answered > 950*time.Millisecond {
		t.Fatalf("the parts took up to 900ms to answer: %v", answered)
	}
	mirrorVerifyShare(unit, "compile=fail: …")
	w, un := mirrorSettle(unit)
	if w < 800*time.Millisecond || w > 2*time.Second || len(un) != 2 {
		t.Fatalf("waited %v, not the 200ms the verification took; unanswered %v", w, un)
	}
	noteMirrorTold(unit, time.Now(), 200*time.Millisecond)
	if _, answered := mirrorSettleBounds(unit); answered != 0 {
		t.Fatalf("no part answered the last text: %v", answered)
	}
}

// 12/08 07:54 to 09:25 the link of build/generate_cli failed five times on
// baloon::pfexp::expert_gu_bf16_launch, src/prefill/expert_bf16.cu's object not in it, and the
// parts changed q35_attn.cu and q35_moe.cu, not build.sh, where that link is written
func TestWhereBuildShWritesTheLinkThatTookNoObjectOfTheDefiningSourceIsSaid(t *testing.T) {
	unit := "ulinkline"
	dir := t.TempDir()
	putTree(t, dir, map[string]string{
		"src/prefill/expert_bf16.cu": "namespace baloon {\nnamespace pfexp {\ncudaError_t expert_gu_bf16_launch(const uint16_t* w, int n, cudaStream_t s) {\n  return cudaSuccess;\n}\n}  // namespace pfexp\n}  // namespace baloon\n",
		".einsteinOS/verify/ulinkline/build.sh": "set -e\ncuobj src/prefill/expert_bf16.cu \"$OBJ/pic_expert_bf16.o\"\n" +
			"link \"$OUT/generate_cli\" $OBJ/generate_cli.o $OBJ/q35_moe.o\n# generate_cli is the runner\n" +
			"for h in q35_moe.hpp generate_cli.hpp; do echo $h; done\ncuobj src/driver/generate_cli.cpp \"$OBJ/generate_cli.o\"\n",
	})
	noteMirrorConv(unit, dir, "8d03ed76-0000-0000", "moe: src/driver/q35_moe.cu")
	out := "[link] /tmp/v/build/generate_cli\n" +
		"/usr/bin/ld: /tmp/v/build/.obj/q35_moe.o: in function `baloon::q35::moe_prompt(int)':\n" +
		"q35_moe.cu:(.text+0x4ce): undefined reference to `baloon::pfexp::expert_gu_bf16_launch(unsigned short const*, int, CUstream_st*)'\n" +
		"clang-16: error: linker command failed with exit code 1 (use -v to see invocation)\n"
	build := ProcTrace{Cmdlines: []string{
		"/usr/local/corex/bin/clang++ -x cuda -c src/prefill/expert_bf16.cu -o /tmp/v/build/.obj/pic_expert_bf16.o",
		"/usr/local/corex/bin/clang++ /tmp/v/build/.obj/generate_cli.o /tmp/v/build/.obj/q35_moe.o -o /tmp/v/build/generate_cli -lcudart",
	}}
	got := linkNotTakenIn(dir, out, build, unit)
	want := "  expert_gu_bf16_launch: defined in src/prefill/expert_bf16.cu — the link of /tmp/v/build/generate_cli, which failed in q35_moe.o, names no object of it\n" +
		"    .einsteinOS/verify/ulinkline/build.sh names it at line(s) 3, 4 — "
	if !strings.Contains(got, want) || strings.Contains(got, "3, 4, 5") {
		t.Fatalf("lacks %q:\n%s", want, got)
	}
	if got := linkNotTakenIn(dir, out, build); strings.Contains(got, "names it at line(s)") {
		t.Fatalf("no unit, a build.sh read:\n%s", got)
	}
}

// 12/08 11:33:11 the attention part's conversation ended with an error and waited behind gdn
// until 13:13; at 12:14:10 the driver part's command on src/driver/q35_attn.cu was undone as
// attention's. A part waiting to be started again holds its files as an ended part does, and
// holds them again once a conversation of it starts
func TestTheFilesOfAPartWaitingToStartAgainAreNotItsAloneUntilItStarts(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	f := "src/driver/q35_attn.cu"
	putTree(t, dir, map[string]string{f: "#include \"qsa_decode_attn.cu\"\n"})
	noteMirrorConv("uint", dir, "87e0fa1d", "")
	noteMirrorConv("uint", dir, "ffc44ce5", "driver: y")
	noteMirrorPartFiles("uint", map[string][]string{"attention": {f}})
	noteMirrorPartEnded("uint", "attention: the 10 full_attention layers")
	MirrorCommand("ffc44ce5", func() string {
		os.WriteFile(filepath.Join(dir, f), []byte("#include \"qsa_decode_attn.cu\"\n// driver\n"), 0o644)
		return ""
	})
	if b, _ := os.ReadFile(filepath.Join(dir, f)); string(b) != "#include \"qsa_decode_attn.cu\"\n// driver\n" {
		t.Fatalf("waiting to start again, its file was written back: %q", b)
	}
	noteMirrorConv("uint", dir, "c377f44b", "attention: the 10 full_attention layers")
	noteMirrorPartStarted("uint", "attention: the 10 full_attention layers")
	if out := MirrorCommand("ffc44ce5", func() string {
		os.WriteFile(filepath.Join(dir, f), []byte("#include \"qsa_decode_attn.cu\"\n// driver\n// again\n"), 0o644)
		return ""
	}); !strings.Contains(out, "the file the planner gave attention") {
		t.Fatalf("started again, its file was not kept: %q", out)
	}
}

// 12/14 04:11:29 to 04:18:28 the errors of include/baloon/gdn_vwin_fwd.hpp came through hdr_check.cpp,
// a file build.sh wrote outside the workspace and compiled: the include is given with build.sh's
// lines naming it
func TestAnIncludeThroughAFileBuildShWroteIsSaidWithBuildShLines(t *testing.T) {
	resetMirrorUnits()
	defer resetMirrorUnits()
	dir := t.TempDir()
	putTree(t, dir, map[string]string{
		"include/baloon/gdn_vwin_fwd.hpp":  "#pragma once\n__global__ void gdn_ab_multi_kernel();\n",
		".einsteinOS/verify/uint/build.sh": "set -e\nfor h in include/baloon/*.hpp; do echo \"#include \\\"$h\\\"\" > $W/hdr_check.cpp\n  clang++ -std=c++17 -Iinclude -c $W/hdr_check.cpp -o /dev/null\ndone\n",
	})
	noteMirrorConv("uint", dir, "9721adb9", "")
	out := "[header] include/baloon/gdn_vwin_fwd.hpp\n" +
		"In file included from /tmp/einsteinos_tmp_uint/baloon_integration_whole/hdr_check.cpp:1:\n" +
		"include/baloon/gdn_vwin_fwd.hpp:2:1: error: unknown type name '__global__'\n" +
		"__global__ void gdn_ab_multi_kernel();\n"
	got := includeLinesOf("uint", out)
	if !strings.Contains(got, "  /tmp/einsteinos_tmp_uint/baloon_integration_whole/hdr_check.cpp:1 — not a file of the unit's mirror\n") {
		t.Fatalf("%q", got)
	}
	if !strings.Contains(got, ".einsteinOS/verify/uint/build.sh") || !strings.Contains(got, "2, 3") {
		t.Fatalf("build.sh's lines 2 and 3 name hdr_check: %q", got)
	}
}
