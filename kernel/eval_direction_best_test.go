package kernel

import (
	"fmt"
	"testing"
	"time"
)

// 12/22 src/driver/generate_cli.cpp [port]: 29 tokens at 05:51, closed at 14:02 with the unit's
// -most branch holding a tree whose run agreed on 27
func TestAClosedDirectionSaysWhenItsMostTokensWereReachedAndWhatABranchHolds(t *testing.T) {
	dir := t.TempDir()
	old := e2eMostDir
	e2eMostDir = func() string { return dir }
	defer func() {
		e2eMostDir = old
		e2eMostMu.Lock()
		delete(e2eMostBy, "uint")
		e2eMostMu.Unlock()
	}()
	b := &DirectionBook{Unit: "uint", Dirs: map[string]*DirectionStat{}}
	at := time.Date(2026, 12, 22, 5, 51, 38, 0, time.UTC)
	b.noteDirection("gen", "integration_wrong_tokens", at.Add(-time.Hour), DirectionMeasure{Tokens: 13})
	d, _ := b.noteDirection("gen", "integration_wrong_tokens", at, DirectionMeasure{Tokens: 29})
	b.noteDirection("gen", "integration_wrong_tokens", at.Add(time.Hour), DirectionMeasure{Tokens: 27})
	if !d.BestTokensAt.Equal(at) {
		t.Fatalf("best at %v", d.BestTokensAt)
	}
	want := fmt.Sprintf(directionBestAtFmt, 29, "12/22 05:51:38") + directionBestUnkeptFmt
	if got := directionBestText("uint", d); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	kept := time.Date(2026, 12, 22, 11, 1, 57, 0, time.UTC)
	noteE2EMost("uint", map[string]string{"a": "1"}, kept, 27, 64)
	noteE2EMostPushed("uint", kept, "dev-wip-uint-most", "3118185f")
	want = fmt.Sprintf(directionBestAtFmt, 29, "12/22 05:51:38") + fmt.Sprintf(directionBestKeptFmt, 27, "dev-wip-uint-most", "3118185f", "12/22 11:01:57")
	if got := directionBestText("uint", d); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

// 12/22 14:02 closed at 29, reached by a tree no branch holds; -most holds 27: measured from 27,
// given the verifications again, and a run at 27 nearer the implementation's token is progress
func TestADirectionWhoseMostTokensNoBranchHoldsIsMeasuredFromTheKeptTree(t *testing.T) {
	dir := t.TempDir()
	old := e2eMostDir
	e2eMostDir = func() string { return dir }
	defer func() {
		e2eMostDir = old
		e2eMostMu.Lock()
		delete(e2eMostBy, "uint")
		e2eMostMu.Unlock()
	}()
	b := &DirectionBook{Unit: "uint", Dirs: map[string]*DirectionStat{}}
	at := time.Date(2026, 12, 22, 5, 51, 38, 0, time.UTC)
	b.noteDirection("gen", "integration_wrong_tokens", at.Add(-time.Hour), DirectionMeasure{Tokens: 13})
	b.noteDirection("gen", "integration_wrong_tokens", at, DirectionMeasure{Tokens: 29, PortRank: 3, PortGap: 0.375})
	var d *DirectionStat
	for i := 0; i < 2*directionLength(); i++ {
		d, _ = b.noteDirection("gen", "integration_wrong_tokens", at.Add(time.Duration(i+1)*time.Minute), DirectionMeasure{Tokens: 27, PortRank: 2, PortGap: 0.125})
	}
	if !d.Closed() {
		t.Fatalf("not closed: %d of %d", d.Verifications, d.Budget)
	}
	// no tree kept on a branch: nothing changes
	if d.measureFromKept("uint", "gen") || d.BestTokens != 29 {
		t.Fatalf("measured from nothing kept: %d", d.BestTokens)
	}
	kept := time.Date(2026, 12, 22, 11, 1, 57, 0, time.UTC)
	noteE2EMost("uint", map[string]string{"a": "1"}, kept, 27, 64)
	noteE2EMostPushed("uint", kept, "dev-wip-uint-most", "3118185f")
	if !d.measureFromKept("uint", "gen") || d.Closed() || d.BestTokens != 27 || d.Budget != d.Verifications+directionLength() {
		t.Fatalf("closed %v, best %d, budget %d of %d", d.Closed(), d.BestTokens, d.Budget, d.Verifications)
	}
	if d.measureFromKept("uint", "gen") {
		t.Fatalf("measured from the kept tree twice")
	}
	if _, p := b.noteDirection("gen", "integration_wrong_tokens", kept.Add(4*time.Hour), DirectionMeasure{Tokens: 27, PortRank: 2, PortGap: 0.125}); p {
		t.Fatalf("the first run measured from 27 is progress")
	}
	if _, p := b.noteDirection("gen", "integration_wrong_tokens", kept.Add(5*time.Hour), DirectionMeasure{Tokens: 27, PortRank: 1, PortGap: 0.05}); !p {
		t.Fatalf("the implementation's token ranked first at 27 is no progress")
	}
}
