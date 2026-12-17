package kernel

import (
	"strings"
	"testing"
	"time"
)

// 12/14 08:43:23 a wait of 47m39s; the verifications of 09:10:52 and 09:27:24 fell within it.
func TestQuotaWaitOver(t *testing.T) {
	quotaWaitMu.Lock()
	keep := quotaWaits
	quotaWaits = nil
	quotaWaitMu.Unlock()
	defer func() { quotaWaitMu.Lock(); quotaWaits = keep; quotaWaitMu.Unlock() }()
	at := func(h, m, s int) time.Time { return time.Date(2026, 12, 14, h, m, s, 0, time.UTC) }
	NoteQuotaWait(at(8, 43, 23), 30*time.Minute)
	NoteQuotaWait(at(9, 10, 0), 21*time.Minute) // meets the first: joined until 09:31
	w, ok := quotaWaitOver(at(9, 10, 52), at(9, 20, 58))
	if !ok || !w.From.Equal(at(8, 43, 23)) || !w.Until.Equal(at(9, 31, 0)) {
		t.Fatalf("%+v %v", w, ok)
	}
	if _, ok := quotaWaitOver(at(9, 20, 0), at(9, 40, 0)); ok {
		t.Fatal("past the wait's end: not covered")
	}
	NoteQuotaWait(at(10, 0, 0), 0)
	if _, ok := quotaWaitOver(at(10, 0, 0), at(10, 0, 1)); ok {
		t.Fatal("a wait of nothing is none")
	}
}

// 12/14 09:10:52 and 09:27:24 compile=pass smoke=fail on the same tree, a quota wait from 08:43:23 to 09:31.
func TestTheSameVerdictOverAQuotaWaitIsSaid(t *testing.T) {
	quotaWaitMu.Lock()
	keep := quotaWaits
	quotaWaits = nil
	quotaWaitMu.Unlock()
	defer func() { quotaWaitMu.Lock(); quotaWaits = keep; quotaWaitMu.Unlock() }()
	at := func(h, m, s int) time.Time { return time.Date(2026, 12, 14, h, m, s, 0, time.UTC) }
	o := UnitVerifyOutcome{}
	o.Result.Compile, o.Result.Smoke = "pass", "fail"
	prev := &preVerifyResult{out: o, at: at(9, 4, 27), ended: at(9, 10, 52)}
	if quotaSameVerdict(prev, o, at(9, 20, 58)) != "" {
		t.Fatal("no wait noted: nothing")
	}
	NoteQuotaWait(at(8, 43, 23), 47*time.Minute+37*time.Second)
	got := quotaSameVerdict(prev, o, at(9, 20, 58))
	for _, w := range []string{"started at 09:04:27 gave the same verdict (compile=pass smoke=fail gate=\"\")", "from 08:43:23 until 09:31:00"} {
		if !strings.Contains(got, w) {
			t.Fatalf("lacks %q: %q", w, got)
		}
	}
	other := o
	other.Result.Smoke = "pass"
	if quotaSameVerdict(prev, other, at(9, 20, 58)) != "" {
		t.Fatal("another verdict: nothing")
	}
	if quotaSameVerdict(prev, o, at(9, 40, 0)) != "" {
		t.Fatal("the wait over before this start: nothing")
	}
}

// 12/14 09:27:24 the text was written in a wait until 09:31.
func TestATextWrittenInAQuotaWaitSaysSo(t *testing.T) {
	quotaWaitMu.Lock()
	keep := quotaWaits
	quotaWaits = nil
	quotaWaitMu.Unlock()
	defer func() { quotaWaitMu.Lock(); quotaWaits = keep; quotaWaitMu.Unlock() }()
	at := func(h, m, s int) time.Time { return time.Date(2026, 12, 14, h, m, s, 0, time.UTC) }
	if quotaWrittenInWait(at(9, 27, 24)) != "" {
		t.Fatal("no wait: nothing")
	}
	NoteQuotaWait(at(8, 43, 23), 47*time.Minute+37*time.Second)
	if got := quotaWrittenInWait(at(9, 27, 24)); !strings.Contains(got, "written at 09:27:24, in the wait from 08:43:23 until 09:31:00") {
		t.Fatalf("%q", got)
	}
	if quotaWrittenInWait(at(9, 31, 1)) != "" {
		t.Fatal("after the wait: nothing")
	}
}
