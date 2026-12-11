package kernel

import (
	"strings"
	"testing"
	"time"
)

// 12/11 the gates of 30346539 and 4e0a81ca reached the run by a restart; a unit resumed from its
// record after such a restart is reviewed on gates the new build did not measure.
func TestTheReviewOfAUnitResumedFromItsRecordIsToldWhenAnotherBuildMeasuredItsGates(t *testing.T) {
	at := time.Date(2026, 12, 11, 13, 20, 22, 0, time.UTC)
	d := DevPassedPush{Pushed: "b", SHA: "s", Kernel: "executable aaaaaaaaaaaa", At: at}
	if facts, text := passedPushReviewFacts(d, "executable aaaaaaaaaaaa"); text != "" || facts != nil {
		t.Fatalf("the same build: %v %q", facts, text)
	}
	facts, text := passedPushReviewFacts(d, "executable bbbbbbbbbbbb")
	got := facts["gates_measured_by"]
	if got == "" || got != text {
		t.Fatalf("another build: %v %q", facts, text)
	}
	for _, w := range []string{"12/11 13:20:22", "executable aaaaaaaaaaaa", "executable bbbbbbbbbbbb"} {
		if !strings.Contains(got, w) {
			t.Errorf("%q not in %q", w, got)
		}
	}
	if _, text := passedPushReviewFacts(DevPassedPush{At: at}, "executable bbbbbbbbbbbb"); !strings.Contains(text, passedPushKernelUnrecorded) {
		t.Errorf("unrecorded build: %q", text)
	}
	if kernelBuild() == "" || kernelBuild() != kernelBuild() {
		t.Errorf("this build: %q", kernelBuild())
	}
}
