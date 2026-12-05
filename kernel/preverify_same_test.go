package kernel

import (
	"fmt"
	"strings"
	"testing"
)

// A done line on the files of the last rejected verification gets that result back; changed
// files, or a passing last result, are measured again.
func TestARejectedVerificationIsNotRerunOnTheSameFiles(t *testing.T) {
	var none *preVerifyResult
	if none.sameRejected("d1") {
		t.Fatal("nothing verified yet")
	}
	p := &preVerifyResult{ok: false, digest: "d1"}
	if !p.sameRejected("d1") || p.sameRejected("d2") {
		t.Fatal("same files reuse, changed files re-measure")
	}
	if (&preVerifyResult{ok: true, digest: "d1"}).sameRejected("d1") {
		t.Fatal("a pass is not a rejection")
	}
}

// A conversation that writes its done line on an unchanged rejected tree three times in a row
// is let go, and the kernel judges the tree. 11/15 17:47–19:53 dev_unit_33 did it 13 times
// over two hours (smoke_fail), each time getting the same report back, until MaxRounds(20).
func TestAConversationThatChangesNothingIsLetGo(t *testing.T) {
	p := &preVerifyResult{digest: "d1"}
	for n, want := range map[int]bool{1: false, 2: false, 3: true, 4: true, 13: true} {
		if p.unchangedEnd(n) != want {
			t.Errorf("%d: %v", n, p.unchangedEnd(n))
		}
	}
	for n, want := range map[string]string{"1": "st", "2": "nd", "3": "rd", "4": "th", "11": "th", "12": "th", "13": "th", "21": "st", "102": "nd"} {
		var i int
		fmt.Sscan(n, &i)
		if ordinalSuffix(i) != want {
			t.Errorf("%s: %s", n, ordinalSuffix(i))
		}
	}
}

// From the second done line in a row on an unchanged rejected tree, the conversation is told
// that nothing changed and where the kernel reads, not the same report again. 11/15
// dev_unit_33 got the same 1706 characters back eight times, with no tool result and nothing
// new in them, and answered EINSTEINOS_DONE to each.
func TestAnUnchangedTreeIsSaidToBeUnchanged(t *testing.T) {
	r := UnchangedReport("/home/claude/baloon", 2)
	for _, want := range []string{
		"nothing has changed since the verification above",
		"went somewhere the kernel does not read",
		"/home/claude/baloon",
		"This is time 2 of 3",
	} {
		if !strings.Contains(r, want) {
			t.Errorf("missing %q in:\n%s", want, r)
		}
	}
	if strings.Contains(r, "mutant") || strings.Contains(r, "build.sh exit") {
		t.Error("the rejected verification is repeated instead")
	}
}

// 12/04 03:10:12 a fix was written in the second a verification started: the tree a verification
// is said to have rejected is the one taken before it ran, so the fix written after is not among
// its files and the mirror holding it is not the rejected verification's
func TestAChangeWrittenWhileTheBuildRunsIsNotTakenAsVerified(t *testing.T) {
	mirror := t.TempDir()
	putTree(t, mirror, map[string]string{"tests/q.cpp": "QP(ql::kQDim);\n", "include/g.hpp": "// geometry\n"})
	base := fileDigest{}
	tree := verifiedTreeOf(mirror, base)
	putTree(t, mirror, map[string]string{"tests/q.cpp": "#include <vector>\nQP(ql::kQDim);\n"})
	pre := &preVerifyResult{ok: false, digest: tree.digest}
	changed, removed, err := treeDelta(mirror, base)
	if err != nil {
		t.Fatal(err)
	}
	if pre.sameRejected(deltaDigest(mirror, changed, removed)) {
		t.Fatalf("the fix written after the verification began was taken as verified")
	}
	if now := deltaFiles(mirror, changed, removed); tree.files["tests/q.cpp"] == "" || tree.files["tests/q.cpp"] == now["tests/q.cpp"] {
		t.Fatalf("the verified files hold the fix: %q %q", tree.files["tests/q.cpp"], now["tests/q.cpp"])
	}
	if !pre.sameRejected(tree.digest) {
		t.Fatalf("the verified tree itself is not the rejected one")
	}
}
