package kernel

import (
	"fmt"
	"testing"
	"time"
)

// 12/22 08:33:56 test.sh passed; 09:19:07, src/model/qwen35_gdn.cu changed since, it failed on
// gdn_parity: when it passed and the file changed since are given
func TestATestShFailingWhereItPassedIsGivenWhatChangedSince(t *testing.T) {
	dir := t.TempDir()
	old := smokePassedDir
	smokePassedDir = func() string { return dir }
	defer func() {
		smokePassedDir = old
		smokePassedMu.Lock()
		delete(smokePassedBy, "uint")
		smokePassedMu.Unlock()
	}()
	at := time.Date(2026, 12, 22, 8, 33, 56, 0, time.UTC)
	tree := map[string]string{"src/model/qwen35_gdn.cu": "a1", "tests/k60_integration/gdn_parity.cu": "t1"}
	if s := noteSmoke("uint", tree, at.Add(-time.Hour), "fail"); s != "" {
		t.Fatalf("a fail with no pass before: %q", s)
	}
	if s := noteSmoke("uint", tree, at, "pass"); s != "" {
		t.Fatalf("a pass: %q", s)
	}
	// read back after a restart
	smokePassedMu.Lock()
	delete(smokePassedBy, "uint")
	smokePassedMu.Unlock()
	now := map[string]string{"src/model/qwen35_gdn.cu": "a2", "tests/k60_integration/gdn_parity.cu": "t1"}
	got := noteSmoke("uint", now, at.Add(45*time.Minute), "fail")
	want := fmt.Sprintf(smokeSinceFmt, "12/22 08:33:56", 1, fmt.Sprintf(smokeSinceChangedFmt, "src/model/qwen35_gdn.cu"))
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	// skipped (the compile failed): nothing said, nothing kept
	if s := noteSmoke("uint", now, at.Add(time.Hour), "skipped"); s != "" {
		t.Fatalf("skipped: %q", s)
	}
	if smokePassedBy["uint"].At != at {
		t.Fatalf("the pass kept moved: %v", smokePassedBy["uint"].At)
	}
}
