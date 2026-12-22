package kernel

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// 12/22 05:51:38 the run agreed on its first 29 of 64 tokens; 06:49:45, src/model/qwen35_gdn.cu
// changed since, on 13: that this run agreed on fewer, and the file changed since, are given
func TestARunAgreeingOnFewerTokensIsGivenWhatChangedSinceTheMost(t *testing.T) {
	dir := t.TempDir()
	old := e2eMostDir
	e2eMostDir = func() string { return dir }
	defer func() {
		e2eMostDir = old
		e2eMostMu.Lock()
		delete(e2eMostBy, "uint")
		e2eMostMu.Unlock()
	}()
	tree := map[string]string{"src/model/qwen35_gdn.cu": "a1", "src/model/qwen35_moe.cu": "b1", "src/driver/generate_cli.cpp": "c1"}
	at := time.Date(2026, 12, 22, 5, 51, 38, 0, time.UTC)
	if s, kept := noteE2EMost("uint", tree, at.Add(-20*time.Minute), 13, 64); s != "" || !kept {
		t.Fatalf("the first run judged: %q kept %v", s, kept)
	}
	if s, kept := noteE2EMost("uint", tree, at, 29, 64); s != "" || !kept {
		t.Fatalf("a run agreeing on more: %q kept %v", s, kept)
	}
	// pushed: kept with the tree, and a push of an older tree is not
	noteE2EMostPushed("uint", at, devMostBranch("dev", "uint"), "9e1c")
	noteE2EMostPushed("uint", at.Add(-20*time.Minute), "older", "0000")
	// read back after a restart
	e2eMostMu.Lock()
	delete(e2eMostBy, "uint")
	e2eMostMu.Unlock()
	now := map[string]string{"src/model/qwen35_gdn.cu": "a2", "src/model/qwen35_moe.cu": "b1", "src/driver/generate_cli.cpp": "c1", "src/model/qwen35_router_host.hpp": "d1"}
	got, kept := noteE2EMost("uint", now, at.Add(58*time.Minute), 13, 64)
	want := fmt.Sprintf(e2eMostSinceFmt, 13, 64, "12/22 05:51:38", 29, 64, 2,
		fmt.Sprintf(e2eMostChangedFmt, "src/model/qwen35_gdn.cu")+"\n"+fmt.Sprintf(e2eMostAddedFmt, "src/model/qwen35_router_host.hpp")) +
		fmt.Sprintf(e2eMostOnBranchFmt, "dev-wip-uint-most", "9e1c")
	if got != want || kept {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	// the same count again, and every token agreeing (e2e_agreed_tree.go's): nothing said
	if s, _ := noteE2EMost("uint", now, at.Add(time.Hour), 29, 64); s != "" {
		t.Fatalf("the same count: %q", s)
	}
	if s, _ := noteE2EMost("uint", now, at.Add(time.Hour), 64, 64); s != "" || !strings.Contains(fmt.Sprint(e2eMostBy["uint"].Agreed), "29") {
		t.Fatalf("all agreeing: %q, kept %d", s, e2eMostBy["uint"].Agreed)
	}
}
