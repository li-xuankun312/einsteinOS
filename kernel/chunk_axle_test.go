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

// 12/23–24: 23 of 87 files Axle did not accept were stored without the conversation shown its answer
func TestAChunkWhoseFilesAxleDoesNotAcceptIsContinuedWithItsAnswer(t *testing.T) {
	oldV, oldS, oldC, oldF, oldG := leanVerifyFn, sorrySettledFn, sorryContinueFn, sorryFilesFn, sorryForgetFn
	defer func() {
		leanVerifyFn, sorrySettledFn, sorryContinueFn, sorryFilesFn, sorryForgetFn = oldV, oldS, oldC, oldF, oldG
	}()
	leanVerifyFn = func(payload string) string {
		if strings.Contains(payload, "indexOf") {
			return `{"okay": false, "lean_messages": {"errors": ["Invalid field indexOf"]}}`
		}
		return `{"okay": true, "lean_messages": {"errors": []}}`
	}
	fixed := false
	sorryFilesFn = func(string) []chunkFile {
		body := "theorem t : [1].indexOf 1 = 0 := rfl\n"
		if fixed {
			body = "theorem t : [1].idxOf 1 = 0 := rfl\n"
		}
		return []chunkFile{{Name: "LayerComposition.lean", Content: []byte(body)}, {Name: "Ok.lean", Content: []byte("theorem o : 1 = 1 := rfl\n")}}
	}
	sorrySettledFn = func(string) bool { return true }
	sorryForgetFn = func(string) {}
	var sent []string
	sorryContinueFn = func(_, prompt string) { sent = append(sent, prompt); fixed = true }
	chunk_fill_axle("conv", "chunk 4/9")
	if len(sent) != 1 || !strings.Contains(sent[0], "LayerComposition.lean") || !strings.Contains(sent[0], "Invalid field indexOf") ||
		!strings.Contains(sent[0], fmt.Sprintf(chunkAxleWhatFmt, 1, 2, leanCheckEnvironment)) {
		t.Fatalf("%d sent: %q", len(sent), sent)
	}
	// a round that leaves as many is the last
	fixed, sent = false, nil
	sorryContinueFn = func(_, prompt string) { sent = append(sent, prompt) }
	chunk_fill_axle("conv", "chunk 4/9")
	if len(sent) != 1 {
		t.Fatalf("continued %d times with no file fixed", len(sent))
	}
}
