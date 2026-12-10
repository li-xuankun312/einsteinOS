package kernel

import (
	"strings"
	"testing"
	"time"
)

// 12/09 15:57:48 the run's 8 tokens were the implementation's; the attn and moe parts then rewrote
// their files and the seven verifications of 16:15 to 17:16 failed to compile, with nothing saying
// a tree whose tokens agreed had come before them
func TestWhatDiffersFromTheTreeWhoseTokensAgreedIsSaid(t *testing.T) {
	t.Cleanup(func() { e2eAgreedMu.Lock(); delete(e2eAgreedBy, "uint_ag"); e2eAgreedMu.Unlock() })
	if s := e2eAgreedSince("uint_ag", map[string]string{"a.cu": "x\n"}); s != "" {
		t.Fatalf("no tree whose tokens agreed: %s", s)
	}
	at := time.Date(2026, 12, 9, 15, 57, 48, 0, time.Local)
	noteE2EAgreedTree("uint_ag", map[string]string{
		"src/driver/q35_attn.cu":            "a\nb\nc\n",
		"src/kernels/gpu/moe_bf16_layer.cu": "m1\nm2\n",
		"gone.cu":                           "g\n",
	}, at, 5.28)
	if s := e2eAgreedSince("uint_ag", map[string]string{
		"src/driver/q35_attn.cu":            "a\nb\nc\n",
		"src/kernels/gpu/moe_bf16_layer.cu": "m1\nm2\n",
		"gone.cu":                           "g\n",
	}); s != "" {
		t.Fatalf("the same files: %s", s)
	}
	s := e2eAgreedSince("uint_ag", map[string]string{
		"src/driver/q35_attn.cu":            "a\nb\nc\nd\ne\n",
		"src/kernels/gpu/moe_bf16_layer.cu": "m1\nm2\n",
		"new.cu":                            "n\n",
	})
	if !strings.Contains(s, "the verification at 15:57:48") || !strings.Contains(s, "3 file(s) of the unit differ") {
		t.Fatal(s)
	}
	if !strings.Contains(s, "src/driver/q35_attn.cu: 2 line(s) put in, 0 taken out since") ||
		!strings.Contains(s, "new.cu: written since") || !strings.Contains(s, "gone.cu: taken out since") {
		t.Fatal(s)
	}
	if strings.Contains(s, "moe_bf16_layer.cu") {
		t.Fatalf("a file that did not change is not named: %s", s)
	}
	if in, out := lineDelta("a\nb\nc\n", "a\nc\nd\n"); in != 1 || out != 1 {
		t.Fatal(in, out)
	}
}

// the tree whose tokens agreed is told from a later one by its files, and where it was parked is
// kept, so an attempt continuing the unit starts from it
func TestTheParkedTreeWhoseTokensAgreedIsTheOneToContinueFrom(t *testing.T) {
	e2eAgreedMu.Lock()
	delete(e2eAgreedBy, "up")
	delete(e2eAgreedParkBy, "up")
	e2eAgreedMu.Unlock()
	files := map[string]string{"a.cu": "one\ntwo\n", "b.hpp": "x\n"}
	at := time.Date(2026, 12, 9, 15, 57, 48, 0, time.Local)
	noteE2EAgreedTree("up", files, at, 5.28)
	if !e2eAgreedParks("up", map[string]string{"a.cu": "one\ntwo\n", "b.hpp": "x\n"}) {
		t.Fatal("the same files are the agreeing tree")
	}
	if e2eAgreedParks("up", map[string]string{"a.cu": "one\nthree\n", "b.hpp": "x\n"}) ||
		e2eAgreedParks("up", map[string]string{"a.cu": "one\ntwo\n"}) {
		t.Fatal("a later tree is not")
	}
	if _, had := e2eAgreedParkOf("up"); had {
		t.Fatal("nothing parked yet")
	}
	noteE2EAgreedPark("up", "b-wip-up-cont", "abc1234567", at)
	p, had := e2eAgreedParkOf("up")
	if !had || p.Branch != "b-wip-up-cont" || p.SHA != "abc1234567" {
		t.Fatalf("%+v %v", p, had)
	}
}

// 12/09 15:57:48 the tokens agreed at 5.28 tok/s, 12/10 01:56:26 at 1.88: the faster tree stays, a
// tree as fast or faster replaces it, and where the replaced one was parked is no longer the kept one's
func TestASlowerTreeWhoseTokensAgreeDoesNotReplaceAFasterOne(t *testing.T) {
	e2eAgreedMu.Lock()
	delete(e2eAgreedBy, "us")
	delete(e2eAgreedParkBy, "us")
	e2eAgreedMu.Unlock()
	fast := map[string]string{"moe.cu": "fast\n"}
	at := time.Date(2026, 12, 9, 15, 57, 48, 0, time.Local)
	if !noteE2EAgreedTree("us", fast, at, 5.28) {
		t.Fatal("the first tree whose tokens agree is kept")
	}
	noteE2EAgreedPark("us", "b-wip-us", "aaa", at)
	if noteE2EAgreedTree("us", map[string]string{"moe.cu": "slow\n"}, at.Add(10*time.Hour), 1.88) {
		t.Fatal("a slower tree replaced the faster one")
	}
	if k, _ := e2eAgreedTreeOf("us"); k.Rate != 5.28 || k.Files["moe.cu"] != "fast\n" {
		t.Fatalf("%+v", k)
	}
	if _, had := e2eAgreedParkOf("us"); !had {
		t.Fatal("the kept tree's park stays")
	}
	if !noteE2EAgreedTree("us", map[string]string{"moe.cu": "faster\n"}, at.Add(11*time.Hour), 6.1) {
		t.Fatal("a faster tree is kept")
	}
	if _, had := e2eAgreedParkOf("us"); had {
		t.Fatal("the replaced tree's park is not the new tree's")
	}
}
