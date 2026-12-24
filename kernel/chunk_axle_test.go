package kernel

import (
	"fmt"
	"strings"
	"testing"
)

// 12/23 theorize_chunk_4: 10 files stored with no Axle answer asked for
func TestATheoryChunksFilesAreCheckedByAxleBeforeTheyAreStored(t *testing.T) {
	old := leanVerifyFn
	defer func() { leanVerifyFn = old }()
	leanVerifyFn = func(payload string) string {
		if strings.Contains(payload, "badLemma") {
			return `{"okay": false, "lean_messages": {"errors": ["unknown identifier 'Nat.foo'"]}}`
		}
		return `{"okay": true, "lean_messages": {"errors": []}}`
	}
	files := []chunkFile{
		{Name: "RopeNeoxPartial.lean", Content: []byte("theorem good : 1 = 1 := rfl\n")},
		{Name: "SamplerChain.lean", Content: []byte("theorem badLemma : 1 = 1 := Nat.foo\n")},
		{Name: "notes.md", Content: []byte("x")},
	}
	got := chunkAxleCheck("chunk 4/6", files)
	if !strings.Contains(got, "SamplerChain.lean") || strings.Contains(got, "RopeNeoxPartial.lean") ||
		!strings.Contains(got, "unknown identifier") {
		t.Fatalf("%s", got)
	}
	all := chunkAxleCheck("chunk 4/6", files[:1])
	if all != fmt.Sprintf(chunkAxleSectionFmt, leanCheckEnvironment, fmt.Sprintf(chunkAxleAllFmt, 1)) {
		t.Fatalf("%q", all)
	}
	if chunkAxleCheck("chunk 4/6", files[2:]) != "" {
		t.Fatalf("no .lean file")
	}
}

// 12/24 00:06–00:28: Axle not answering one file cost every later file six attempts of its own
func TestFilesAfterOneAxleGaveNoAnswerOnAreCheckedOnceTheRestAre(t *testing.T) {
	old := leanVerifyFn
	defer func() { leanVerifyFn = old }()
	var asked []string
	down := true
	leanVerifyFn = func(payload string) string {
		for _, n := range []string{"aFirst", "bSilent", "cAfter"} {
			if strings.Contains(payload, n) {
				asked = append(asked, n)
				if n == "bSilent" && down {
					down = false
					return ""
				}
			}
		}
		return `{"okay": true, "lean_messages": {"errors": []}}`
	}
	files := []chunkFile{
		{Name: "A.lean", Content: []byte("theorem aFirst : 1 = 1 := rfl\n")},
		{Name: "B.lean", Content: []byte("theorem bSilent : 1 = 1 := rfl\n")},
		{Name: "C.lean", Content: []byte("theorem cAfter : 1 = 1 := rfl\n")},
	}
	got := chunkAxleCheck("chunk 9/9", files)
	if want := fmt.Sprintf(chunkAxleSectionFmt, leanCheckEnvironment, fmt.Sprintf(chunkAxleAllFmt, 3)); got != want {
		t.Fatalf("%q", got)
	}
	if strings.Join(asked, " ") != "aFirst bSilent bSilent cAfter" {
		t.Fatalf("asked in order %v", asked)
	}
}
