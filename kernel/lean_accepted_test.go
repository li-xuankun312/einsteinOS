package kernel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 12/15 14:58 Axle checked u08cb27e0ae's Lean with no error; at 15:03 the review said it was
// never verified: the review is told, by each file's content.
func TestTheReviewIsToldWhichLeanAxleAccepted(t *testing.T) {
	mirror := t.TempDir()
	os.MkdirAll(filepath.Join(mirror, "lean", "u08c"), 0o755)
	a := "theorem a : 1 + 1 = 2 := by decide\n"
	os.WriteFile(filepath.Join(mirror, "lean", "u08c", "QsaBlockSelect.lean"), []byte(a), 0o644)
	os.WriteFile(filepath.Join(mirror, "lean", "u08c", "QsaCacheIndexAttend.lean"), []byte("theorem b : True := trivial\n"), 0o644)
	noteLeanAccepted(a, time.Date(2026, 12, 15, 14, 57, 58, 0, time.UTC))
	got := leanAcceptedBlock(mirror, []string{"QsaBlockSelect.lean", "QsaCacheIndexAttend.lean", "x.cu"})
	for _, w := range []string{
		"lean/u08c/QsaBlockSelect.lean: checked by Axle (" + leanCheckEnvironment + ") with no error at 12/15 14:57:58",
		"lean/u08c/QsaCacheIndexAttend.lean: not checked by Axle with no error in this content",
	} {
		if !strings.Contains(got, w) {
			t.Fatalf("lacks %q:\n%s", w, got)
		}
	}
	if leanAcceptedBlock(mirror, []string{"x.cu"}) != "" {
		t.Fatal("no Lean module: nothing")
	}
}
