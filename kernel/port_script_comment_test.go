package kernel

import (
	"strings"
	"testing"
)

// 12/12 u8d6745405d's build.sh named .einsteinOS/port/u8d6745405d.tsv on line 4 alone, in its
// heading comment, and port_count_in_script held it until its third attempt failed at 21:37:06.
func TestAPortMapNamedOnlyInACommentIsNotAScriptReadingIt(t *testing.T) {
	ws := t.TempDir()
	const u = "u8d6745405d"
	putTree(t, ws, map[string]string{
		".einsteinOS/verify/" + u + "/build.sh": "#!/usr/bin/env bash\n# unit u8d6745405d: the kernel checks\n# .einsteinOS/port/u8d6745405d.tsv. (1) builds the WHOLE project\nset -e\nbash .einsteinOS/verify/pd9efd3692a/build.sh   # not .einsteinOS/port either\n",
		".einsteinOS/verify/" + u + "/test.sh":  "echo ok\n",
	})
	if got := scriptsReadingPortMap(ws, u); len(got) != 0 {
		t.Fatalf("held for a comment: %v", got)
	}
	putTree(t, ws, map[string]string{".einsteinOS/verify/" + u + "/test.sh": "n=$(wc -l < .einsteinOS/port/u8d6745405d.tsv)  # count rows\n[ \"$n\" = 3 ]\n"})
	got := scriptsReadingPortMap(ws, u)
	if len(got) != 1 || !strings.Contains(got[0], "/test.sh") {
		t.Fatalf("a script reading it: %v", got)
	}
	if l := portMapLines("x=1\ncat .einsteinOS/port/u8d6745405d.tsv\n", u); len(l) != 1 || l[0] != 2 {
		t.Errorf("lines %v", l)
	}
}

// told only "build.sh read the port map", u8d6745405d's conversation grep'd its scripts three
// times: the gate gives each file with the lines that name it.
func TestPortCountInScriptGivesTheLinesThatNameThePortMap(t *testing.T) {
	ws := t.TempDir()
	const u = "u8d6745405d"
	putTree(t, ws, map[string]string{
		".einsteinOS/verify/" + u + "/build.sh": "set -e\n# heading\nmake\n",
		".einsteinOS/verify/" + u + "/test.sh":  "echo a\nn=$(wc -l < .einsteinOS/port/u8d6745405d.tsv)\necho b\ngrep -c x .einsteinOS/port/u8d6745405d.tsv\n",
	})
	got := scriptsReadingPortMap(ws, u)
	if len(got) != 1 || got[0] != ".einsteinOS/verify/u8d6745405d/test.sh (line 2, 4)" {
		t.Fatalf("%q", got)
	}
}
