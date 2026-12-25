package kernel

// git_judge.go — when a unit's attempt waits on a sync of the dev repository and a round of
// attempts of the sync ends without one, a conversation is given what the kernel measured — the
// way to GitHub on each route and stage (git_probe.go), the attempts of the last three days hour
// by hour (git_attempts.go), who waits and what the run holds (git_waiting.go), its own earlier
// answers and what followed each — and its answer says how the attempt goes on: another round
// now, another round at a time it names, or back to the queue as before. The kernel reads the
// answer's last line; no answer, a fork that fails, or a line it cannot read leaves the attempt
// as it was without one (back to the queue).
//
// 12/10 14:10:54 the round of a sync of zeng-bin3123/baloon ended in "no local clone" and
// pcd027bc02f's attempt went back to the queue with the dev step whole, after 30 attempts killed
// at 10 s each, while the run held the integration unit's tree whose tokens agreed at 5.48 tok/s;
// the hours 12/08 11:00–16:00, 12/09 14:00–15:00 and 12/10 12:00–14:00 had each held 61–99 killed
// attempts against 1–35 that synced.

import (
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"
)

// RoleGitJudge: the conversation that answers how an attempt waiting on a sync goes on.
const RoleGitJudge = "git_judge"

// what the kernel does with the attempt after the conversation's answer
const (
	gitJudgeAgain   = "AGAIN"    // another round of attempts of the sync now
	gitJudgeAt      = "AGAIN AT" // another round at HH:MM (UTC)
	gitJudgeRequeue = "REQUEUE"  // the attempt ends, the dev step goes back to the queue whole
)

// gitJudgeAnswerFact: the lines the kernel reads of the answer
const gitJudgeAnswerFact = "[ANSWER] the kernel reads the last line: AGAIN (another round of 30 attempts of the sync now), AGAIN AT HH:MM (another round at that time, UTC; the attempt waits until then), or REQUEUE (the attempt ends and the dev step goes back to the queue whole, as without an answer)\n"

// %[1]s the repository
const gitJudgeWhereFmt = "%[1]s 的同步"

// %[1]s the unit, %[2]s the repository, %[3]d rounds of this attempt, %[4]s the last error
const gitJudgeWhatFmt = "unit %[1]s 的 attempt 等待 %[2]s 的同步；这次 attempt 的第 %[3]d 轮 attempts 结束，没有一次同步成功（%[4]s）"

// %[1]s the measuring's start, %[2]s its steps
const gitJudgeProbeFmt = "[THE WAY TO GITHUB — measured by the kernel from %[1]s UTC, each route and stage]\n%[2]s\n"

// %[1]s the attempts as told
const gitJudgeAttemptsFmt = "[THE ATTEMPTS OF ITS SYNCS — kept by the kernel]\n%[1]s\n"

// %[1]s who waits and what is held
const gitJudgeWaitFmt = "[WHO WAITS, AND WHAT THE RUN HOLDS]\n%[1]s\n"

// %[1]s the earlier answers and what followed each
const gitJudgeEarlierFmt = "[THE EARLIER ANSWERS OF THIS QUESTION, AND WHAT FOLLOWED EACH]\n%[1]s\n"

// gitJudgeAnswer is one answer and what the kernel did after it
type gitJudgeAnswer struct {
	at       time.Time
	unit     string
	answer   string
	followed string // filled when the round it led to ended
}

var (
	gitJudgeMu      sync.Mutex
	gitJudgeAnswers = map[string][]gitJudgeAnswer{} // repository → answers, oldest first
)

func gitJudgeEarlier(repo string) string {
	gitJudgeMu.Lock()
	defer gitJudgeMu.Unlock()
	var b strings.Builder
	for _, a := range gitJudgeAnswers[repo] {
		f := a.followed
		if f == "" {
			f = "(the round it led to has not ended)"
		}
		fmt.Fprintf(&b, "  %s unit %s: %s — %s\n", a.at.UTC().Format("01/02 15:04:05"), a.unit, a.answer, f)
	}
	if b.Len() == 0 {
		return "  none"
	}
	return strings.TrimRight(b.String(), "\n")
}

// gitJudgeFollowed notes what followed the last answer about repo for unit.
func gitJudgeFollowed(repo, unit, what string) {
	gitJudgeMu.Lock()
	defer gitJudgeMu.Unlock()
	as := gitJudgeAnswers[repo]
	for i := len(as) - 1; i >= 0; i-- {
		if as[i].unit == unit && as[i].followed == "" {
			as[i].followed = what
			return
		}
	}
}

// gitJudgePrompt: the conversation's prompt, the measurings put in it as they are.
func gitJudgePrompt(repo, unit string, round int, lastErr string, now time.Time) string {
	var c strings.Builder
	if p, ok := gitProbeLatest(repo); ok {
		fmt.Fprintf(&c, gitJudgeProbeFmt, p.at.UTC().Format("01/02 15:04:05"), p.text)
	}
	fmt.Fprintf(&c, gitJudgeAttemptsFmt, gitAttemptsTold(repo, now))
	fmt.Fprintf(&c, gitJudgeWaitFmt, gitWaitTold(repo, now))
	fmt.Fprintf(&c, gitJudgeEarlierFmt, gitJudgeEarlier(repo))
	c.WriteString(gitJudgeAnswerFact + DoneInstruction())
	return Plain(fmt.Sprintf(gitJudgeWhereFmt, repo), fmt.Sprintf(gitJudgeWhatFmt, unit, repo, round, lastErr), c.String())
}

var gitJudgeLineRe = regexp.MustCompile(`^(AGAIN AT ([01]?\d|2[0-3]):([0-5]\d)|AGAIN|REQUEUE)\s*$`)

// gitJudgeRead: the answer's last line the kernel reads, and for AGAIN AT the time it names
// (the next such time after now, UTC); REQUEUE for anything else.
func gitJudgeRead(result string, now time.Time) (string, time.Time) {
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(result, DoneMarker, "")), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.Trim(strings.TrimSpace(lines[i]), "*`")
		if l == "" {
			continue
		}
		m := gitJudgeLineRe.FindStringSubmatch(l)
		if m == nil {
			return gitJudgeRequeue, time.Time{}
		}
		if strings.HasPrefix(m[1], gitJudgeAt) {
			var h, mi int
			fmt.Sscanf(m[2]+" "+m[3], "%d %d", &h, &mi)
			u := now.UTC()
			at := time.Date(u.Year(), u.Month(), u.Day(), h, mi, 0, 0, time.UTC)
			if !at.After(u) {
				at = at.Add(24 * time.Hour)
			}
			return gitJudgeAt, at
		}
		return m[1], time.Time{}
	}
	return gitJudgeRequeue, time.Time{}
}

// gitJudgeFn asks the conversation; a variable so the tests ask none.
var gitJudgeFn = func(prompt string) string {
	term := WithDoneMarker(OrConditions(&ConsecutiveTextRounds{Threshold: 2}, &MaxRounds{Limit: 20}))
	child, err := ForkWithTermination(prompt, ".", RoleGitJudge, term)
	if err != nil {
		return ""
	}
	Wait(child)
	return GetResult(child)
}

// %[1]s the repository, %[2]s the unit, %[3]d the round, %[4]s the answer, %[5]s what the kernel does
const gitJudgeLogFmt = "git_judge: %[1]s unit %[2]s, round %[3]d of its attempt without a sync: the conversation answered %[4]s — %[5]s"

// gitJudge asks how unit's attempt waiting on a sync of repo goes on after its round-th round
// ended without one: true when another round is to be run (after waiting until the time the
// answer named), false when the attempt goes back to the queue.
func gitJudge(repo, unit string, round int, lastErr error) bool {
	now := time.Now()
	result := gitJudgeFn(gitJudgePrompt(repo, unit, round, fmt.Sprint(lastErr), now))
	answer, at := gitJudgeRead(result, time.Now())
	shown := answer
	if answer == gitJudgeAt {
		shown = fmt.Sprintf("%s %s", gitJudgeAt, at.Format("15:04"))
	}
	gitJudgeMu.Lock()
	gitJudgeAnswers[repo] = append(gitJudgeAnswers[repo], gitJudgeAnswer{at: now, unit: unit, answer: shown})
	gitJudgeMu.Unlock()
	switch answer {
	case gitJudgeAgain:
		log.Printf(gitJudgeLogFmt, repo, unit, round, shown, "another round of attempts of the sync starts now")
		return true
	case gitJudgeAt:
		log.Printf(gitJudgeLogFmt, repo, unit, round, shown, fmt.Sprintf("the attempt waits %s, then another round starts", time.Until(at).Round(time.Second)))
		time.Sleep(time.Until(at))
		return true
	}
	if strings.TrimSpace(result) == "" {
		shown = "nothing (no answer: the attempt goes back to the queue, as without a conversation)"
	}
	log.Printf(gitJudgeLogFmt, repo, unit, round, shown, "the attempt ends and the dev step goes back to the queue whole")
	return false
}
