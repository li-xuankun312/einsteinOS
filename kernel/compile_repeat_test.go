package kernel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 12/14 04:11:29, 04:15:44 and 04:18:28 the same three errors of gdn_vwin_fwd.hpp, the file changed at 04:18:28.
func TestCompileRepeatText(t *testing.T) {
	unit := "uintegrationrepeat01"
	defer compileRepeatReset(unit)
	mirror := t.TempDir()
	hdr := filepath.Join(mirror, "include", "baloon", "gdn_vwin_fwd.hpp")
	os.MkdirAll(filepath.Dir(hdr), 0o755)
	os.WriteFile(hdr, []byte("__global__ void a();\n"), 0o644)
	out := func(tmp string) string {
		return "In file included from /tmp/" + tmp + "/hdr_check.cpp:1:\n" +
			"include/baloon/gdn_vwin_fwd.hpp:9:1: error: unknown type name '__global__'\n" +
			"include/baloon/gdn_vwin_fwd.hpp:11:1: error: unknown type name '__global__'\n" +
			"include/baloon/gdn_vwin_fwd.hpp:13:1: error: unknown type name '__global__'\n3 errors generated.\n"
	}
	day := func(h, m, s int) time.Time { return time.Date(2026, 12, 14, h, m, s, 0, time.UTC) }
	if got := compileRepeatText(unit, mirror, out("a"), day(4, 11, 29)); got != "" {
		t.Fatalf("a first, nothing: %q", got)
	}
	got := compileRepeatText(unit, mirror, out("b"), day(4, 15, 44))
	if !strings.Contains(got, "LAST 1 FAILED COMPILE(S)") || !strings.Contains(got, "the 3 error line(s) of this compile are those of the compiles at 04:11:29; no file they name changed") {
		t.Fatalf("%q", got)
	}
	os.WriteFile(hdr, []byte("__global__ void a(); // moved\n"), 0o644)
	got = compileRepeatText(unit, mirror, out("c"), day(4, 18, 28))
	if !strings.Contains(got, "LAST 2 FAILED COMPILE(S)") || !strings.Contains(got, "at 04:11:29, 04:15:44; the files they name changed since 04:11:29, the errors the same: include/baloon/gdn_vwin_fwd.hpp") {
		t.Fatalf("%q", got)
	}
	if compileRepeatText(unit, mirror, "x.cu:1:1: error: other\n", day(4, 20, 0)) != "" {
		t.Fatal("other errors start again")
	}
	compileRepeatReset(unit)
	if compileRepeatText(unit, mirror, out("d"), day(4, 21, 0)) != "" {
		t.Fatal("after a compile that passed, a first again")
	}
}

// 12/14 08:43:23 to 09:31 a conversation waited for its account's quota: the same errors within the
// wait are not counted as a repeat.
func TestCompileRepeatNotCountedOverAQuotaWait(t *testing.T) {
	quotaWaitMu.Lock()
	keep := quotaWaits
	quotaWaits = nil
	quotaWaitMu.Unlock()
	defer func() { quotaWaitMu.Lock(); quotaWaits = keep; quotaWaitMu.Unlock() }()
	unit := "uintegrationrepeat02"
	defer compileRepeatReset(unit)
	day := func(h, m, s int) time.Time { return time.Date(2026, 12, 14, h, m, s, 0, time.UTC) }
	out := "x.cu:1:1: error: e\n"
	compileRepeatText(unit, "", out, day(9, 10, 52))
	NoteQuotaWait(day(8, 43, 23), 48*time.Minute)
	if got := compileRepeatText(unit, "", out, day(9, 27, 24)); got != "" {
		t.Fatalf("within the wait: %q", got)
	}
	if got := compileRepeatText(unit, "", out, day(9, 45, 0)); !strings.Contains(got, "LAST 1 FAILED COMPILE(S)") || !strings.Contains(got, "at 09:10:52;") {
		t.Fatalf("after the wait, the one before it counts: %q", got)
	}
}
