package claudeweb

import (
	"testing"

	"google.golang.org/adk/v2/kernel"
)

// 12/23 theorize_chunk_4: rounds of sandbox-only tool calls ending with EINSTEINOS_DONE were continued
func TestADoneLineOnARoundWhoseToolsGaveNothingBackEndsTheConversation(t *testing.T) {
	term := kernel.WithDoneMarker(nil)
	text := "1–m10 全部 0 error\n\nEINSTEINOS_DONE"
	if !doneOnSandboxRound("theorize_chunk_4", term, 11, 0, text) {
		t.Fatalf("not ended: term %s", term)
	}
	for name, ok := range map[string]bool{
		"results written back": doneOnSandboxRound("theorize_chunk_4", term, 11, 1, text),
		"no tools":             doneOnSandboxRound("theorize_chunk_4", term, 0, 0, text),
		"dev role":             doneOnSandboxRound("dev_fix_2", term, 11, 0, text),
		"no done line":         doneOnSandboxRound("theorize_chunk_4", term, 11, 0, "还在改"),
		"no done condition":    doneOnSandboxRound("theorize_chunk_4", nil, 11, 0, text),
	} {
		if ok {
			t.Fatalf("%s: ended", name)
		}
	}
}
