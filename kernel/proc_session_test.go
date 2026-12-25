//go:build linux

package kernel

import (
	"os"
	"strings"
	"testing"
	"time"
)

// 12/15 23:05 to 00:47 "view …" ran here 1h42m in einsteinOS's terminal: what a conversation runs
// here is in a session of its own, with no controlling terminal.
func TestACommandRunsInASessionOfItsOwn(t *testing.T) {
	bootKernel()
	pid, err := ForkExec(`cut -d' ' -f6 /proc/self/stat; cat /dev/tty </dev/null; echo "tty exit $?"`, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cpid, _, err := WaitTimeout(pid, 10*time.Second)
	if err != nil {
		t.Fatalf("a read of the terminal waited: %v", err)
	}
	out := GetResult(cpid)
	// the test's own session: field 6 of its /proc stat
	self, _ := os.ReadFile("/proc/self/stat")
	f := strings.Fields(string(self[strings.LastIndexByte(string(self), ')')+1:]))
	sid := f[3]
	if lines := strings.Fields(out); len(lines) == 0 || lines[0] == sid {
		t.Fatalf("the parent's session: %q (ours %s)", out, sid)
	}
	if !strings.Contains(out, "tty exit 1") {
		t.Fatalf("/dev/tty opened: %q", out)
	}
}
