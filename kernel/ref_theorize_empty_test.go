package kernel

import (
	"fmt"
	"testing"
)

// 12/15 22:52:55 cd99adeb2963's six heavy files were theorized by a conversation that answered
// nothing, and the listing of its light files was stored as its theory.
func TestHeavyFilesThatAnsweredNothingAreNoTheory(t *testing.T) {
	if !heavyAnsweredNothing(6, "") || !heavyAnsweredNothing(6, " \n") {
		t.Fatal("six heavy files, nothing back: no theory")
	}
	if heavyAnsweredNothing(6, "## MODULE: CDRMessageCreator\ntheorem …") {
		t.Fatal("a theory came back")
	}
	if heavyAnsweredNothing(0, "") {
		t.Fatal("no heavy file: the light listing is the theory")
	}
	got := fmt.Sprintf(refBindEmptyTheoryFmt, "eProsima", "Fast-DDS", "cd99adeb2963", 2)
	if got != "eProsima/Fast-DDS cd99adeb2963 (index 2): its theory came back empty — not theorized, the cursor not moved" {
		t.Fatalf("%q", got)
	}
}
