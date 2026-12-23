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
