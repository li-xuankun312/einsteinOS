package kernel

// quota_wait.go — when a conversation of this process waited for its account's quota.
//
// 12/14 08:43:23 to 09:31 a conversation of uintegration6801c77ff6f7 waited for its account's
// quota ("rate limit wait, 47m39s remaining"); the verifications of 09:10:52 and 09:27:24 gave the
// same smoke failure on the same tree, and nothing the kernel wrote set the wait beside them.

import (
	"fmt"
	"sort"
	"sync"
	"time"
)

// quotaWait: a wait for an account's quota, from when until when.
type quotaWait struct{ From, Until time.Time }

var (
	quotaWaitMu sync.Mutex
	quotaWaits  []quotaWait
)

// quotaWaitsKept: how many waits are kept, the newest.
const quotaWaitsKept = 64

// NoteQuotaWait: a conversation begins waiting d for its account's quota at from (claudeweb).
func NoteQuotaWait(from time.Time, d time.Duration) {
	if d <= 0 {
		return
	}
	quotaWaitMu.Lock()
	defer quotaWaitMu.Unlock()
	quotaWaits = append(quotaWaits, quotaWait{from, from.Add(d)})
	if n := len(quotaWaits); n > quotaWaitsKept {
		quotaWaits = append([]quotaWait(nil), quotaWaits[n-quotaWaitsKept:]...)
	}
}

// quotaWaitOver: the waits, joined where they meet, that cover the whole of [from, to] — the
// joined wait, and whether one does.
func quotaWaitOver(from, to time.Time) (quotaWait, bool) {
	quotaWaitMu.Lock()
	ws := append([]quotaWait(nil), quotaWaits...)
	quotaWaitMu.Unlock()
	sort.Slice(ws, func(i, j int) bool { return ws[i].From.Before(ws[j].From) })
	var cur quotaWait
	for i, w := range ws {
		if i == 0 || w.From.After(cur.Until) {
			if !cur.From.IsZero() && !cur.From.After(from) && !cur.Until.Before(to) {
				return cur, true
			}
			cur = w
			continue
		}
		if w.Until.After(cur.Until) {
			cur.Until = w.Until
		}
	}
	if !cur.From.IsZero() && !cur.From.After(from) && !cur.Until.Before(to) {
		return cur, true
	}
	return quotaWait{}, false
}

const (
	// %[1]s when the last verification started, %[2]s its verdict, %[3]s when the wait began,
	// %[4]s when it ends
	quotaSameVerdictFmt = "\n[THIS VERIFICATION'S VERDICT IS THE LAST ONE'S, A QUOTA WAIT BETWEEN THEM — measured]\nthe verification that started at %[1]s gave the same verdict (%[2]s); from %[3]s until %[4]s a conversation of this process waited for its account's quota, the whole time from that verification's end to this one's start\n"
	// %[1]s the repo, %[2]s the unit, %[3]s the text
	quotaSameVerdictLogFmt = "dev_preverify: %[1]s unit %[2]s: %[3]s"
)

// verdictOf: a verification's compile, smoke and gate.
func verdictOf(o UnitVerifyOutcome) string {
	return fmt.Sprintf("compile=%s smoke=%s gate=%q", o.Result.Compile, o.Result.Smoke, o.Result.Gate)
}

// quotaSameVerdict: when this verification (o, started at startedAt) gives the verdict of the last
// one (prev), which ended at prev.ended, and a quota wait covers the whole time between that end and
// this start, the two set beside the wait ("" otherwise). 12/14 the verifications of 09:10:52 and
// 09:27:24 gave compile=pass smoke=fail on the same tree, a conversation of the unit waiting for its
// account's quota from 08:43:23 until 09:31: the second was no answer of theirs.
func quotaSameVerdict(prev *preVerifyResult, o UnitVerifyOutcome, startedAt time.Time) string {
	if prev == nil || prev.ended.IsZero() || prev.ok || verdictOf(prev.out) != verdictOf(o) {
		return ""
	}
	w, ok := quotaWaitOver(prev.ended, startedAt)
	if !ok {
		return ""
	}
	return fmt.Sprintf(quotaSameVerdictFmt, prev.at.Format("15:04:05"), verdictOf(o), w.From.Format("15:04:05"), w.Until.Format("15:04:05"))
}

// %[1]s when the text was written, %[2]s when the wait began, %[3]s when it ends
const quotaWrittenInWaitFmt = "\n[THIS TEXT WAS WRITTEN WHILE A CONVERSATION OF THIS PROCESS WAITED FOR ITS ACCOUNT'S QUOTA — measured]\nwritten at %[1]s, in the wait from %[2]s until %[3]s\n"

// quotaWrittenInWait: when a quota wait runs at now, the time the text was written and the wait
// ("" otherwise) — the conversation reads it once the wait is over. 12/14 09:27:24 the
// verification's text was written with a conversation of uintegration6801c77ff6f7 waiting for its
// account's quota until 09:31, and nothing in it said when it had been written.
func quotaWrittenInWait(now time.Time) string {
	w, ok := quotaWaitOver(now, now)
	if !ok {
		return ""
	}
	return fmt.Sprintf(quotaWrittenInWaitFmt, now.Format("15:04:05"), w.From.Format("15:04:05"), w.Until.Format("15:04:05"))
}
