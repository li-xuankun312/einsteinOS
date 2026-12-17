package kernel

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 12/10 10:21:51 the integration unit's tree whose tokens agreed was pushed onto <wip>-best, the
// branch its attempt had continued from, while its parts went on writing the mirror; the push's
// src/kernels/gpu/moe_bf16_layer.cu was taken for another unit's change at 10:21:56 and 11:39:28.
// The unit's own push is not another's change; a file another unit changed still is.
func TestTheUnitsOwnPushOntoItsBaseIsNotMovedUnderIt(t *testing.T) {
	const unit = "uintegration_ownpush_test"
	const best = "einsteinOS/dev-x-wip-" + unit + "-best"
	tip, mirror := t.TempDir(), t.TempDir()
	put := func(dir, p, s string) {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o755)
		os.WriteFile(filepath.Join(dir, p), []byte(s), 0o644)
	}
	moe, other := "src/kernels/gpu/moe_bf16_layer.cu", "src/rt/graph.cpp"
	put(tip, moe, "v1")
	put(tip, other, "g1")
	base, err := snapshotTree(tip)
	if err != nil {
		t.Fatal(err)
	}
	// the verification at 10:21:19: the mirror held v2, and its tokens agreed
	put(mirror, moe, "v2 one launch")
	put(mirror, other, "g1")
	pushed := wholeTreeOf(base, deltaFiles(mirror, []string{moe}, nil))
	if !noteE2EAgreedTree(unit, pushed, time.Now(), 5.48) {
		t.Fatal("the tree whose tokens agreed was not kept")
	}
	// the kernel's push of it onto the branch the attempt was primed from
	put(tip, moe, "v2 one launch")
	noteE2EAgreedPark(unit, best, "682ffe38", time.Now())
	// the parts write on
	put(mirror, moe, "v3 written after the push")

	moved := branchMovedUnder(tip, mirror, base, []string{moe}, nil)
	if len(moved) != 1 {
		t.Fatalf("the push changed %s on the tip: branchMovedUnder = %v", moe, moved)
	}
	if got := movedByOthers(tip, moved, ownPushOn(unit, best)); len(got) != 0 {
		t.Fatalf("the unit's own push onto its base was taken for another unit's change: %v", got)
	}
	// pushed onto a branch that is not this attempt's base: the move is not the attempt's own
	if got := movedByOthers(tip, moved, ownPushOn(unit, "einsteinOS/dev-x-wip-"+unit)); len(got) != 1 {
		t.Fatalf("a push onto another branch made the base's move the attempt's own: %v", got)
	}
	// another unit's commit over a file of the delta is still refused
	put(tip, other, "g2 by another unit")
	put(mirror, other, "g1 edited here")
	moved = branchMovedUnder(tip, mirror, base, []string{moe, other}, nil)
	if got := movedByOthers(tip, moved, ownPushOn(unit, best)); len(got) != 1 || got[0] != other {
		t.Fatalf("another unit's change: got %v, want [%s]", got, other)
	}
}

// A file the unit's own push onto its base changed, which the mirror holds as the base did again,
// is in the delta as the mirror holds it: the tip holds it as the push left it, and the delta
// measured from the base alone would leave it so. A file the push added and the mirror no longer
// holds is removed.
func TestTheUnitsOwnPushFilesTheMirrorPutBackAreInTheDelta(t *testing.T) {
	mirror := t.TempDir()
	put := func(p, s string) {
		os.MkdirAll(filepath.Dir(filepath.Join(mirror, p)), 0o755)
		os.WriteFile(filepath.Join(mirror, p), []byte(s), 0o644)
	}
	put("src/a.cu", "v1")
	put("src/b.cu", "b1")
	base, err := snapshotTree(mirror)
	if err != nil {
		t.Fatal(err)
	}
	put("src/a.cu", "v2")
	put("src/added.cu", "x")
	own := wholeTreeOf(base, deltaFiles(mirror, []string{"src/a.cu", "src/added.cu"}, nil))
	// after the push: a.cu put back as base had it, added.cu taken out, b.cu edited
	put("src/a.cu", "v1")
	os.Remove(filepath.Join(mirror, "src/added.cu"))
	put("src/b.cu", "b2")
	changed, removed, err := treeDelta(mirror, base)
	if err != nil {
		t.Fatal(err)
	}
	changed, removed = withOwnPushFiles(mirror, base, own, changed, removed)
	if want := []string{"src/a.cu", "src/b.cu"}; len(changed) != 2 || changed[0] != want[0] || changed[1] != want[1] {
		t.Fatalf("changed = %v, want %v", changed, want)
	}
	if len(removed) != 1 || removed[0] != "src/added.cu" {
		t.Fatalf("removed = %v, want [src/added.cu]", removed)
	}
}
