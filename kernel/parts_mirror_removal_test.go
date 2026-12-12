package kernel

import "testing"

// 12/04 02:11:22 the part gdn ran "cd /home/claude && rm -rf baloon-uintegration01529aaa82b9 &&
// git clone …": a command removing the mirror the unit's parts share, by its name, a directory
// holding it or a pattern, is known; one removing a file in it, or another directory, is not
func TestACommandRemovingThePartsMirrorIsKnown(t *testing.T) {
	partMirrorMu.Lock()
	old := partMirrorPath
	partMirrorPath = map[string]string{"uint": "/home/claude/baloon-uint"}
	partMirrorMu.Unlock()
	t.Cleanup(func() { partMirrorMu.Lock(); partMirrorPath = old; partMirrorMu.Unlock() })
	for _, c := range []string{
		"cd /home/claude && rm -rf baloon-uint && git clone --branch b https://github.com/x/baloon.git baloon-uint 2>&1 | tail -3",
		"rm -rf /home/claude/baloon-uint/",
		"rm -rf /home/claude",
		"cd /home/claude; rm -fr baloon-*",
		"sudo rm -r /home/claude/baloon-uint",
	} {
		if got := PartsMirrorRemovedBy(c, "/home/claude"); got != "/home/claude/baloon-uint" {
			t.Fatalf("%q: %q", c, got)
		}
	}
	for _, c := range []string{
		"cd /home/claude/baloon-uint && rm -rf build/.obj",
		"rm -rf /tmp/chk && mkdir -p /tmp/chk",
		"cd /home/claude/baloon-uint && git status",
		"rm -f /home/claude/baloon-uint/src/x.cu",
	} {
		if got := PartsMirrorRemovedBy(c, "/home/claude"); got != "" {
			t.Fatalf("%q: %q", c, got)
		}
	}
}
