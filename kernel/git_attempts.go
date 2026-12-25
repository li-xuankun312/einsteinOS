package kernel

// git_attempts.go — each attempt of a git sync, as it ended, kept where it outlives the run, and
// what the kept attempts say when the way to GitHub is measured (git_probe.go): each hour of the
// last three days, its attempts that ended with the repository synced and those that did not;
// the attempts that have not since the last that did, and since when; each route's last.
//
// 12/10 that table was had by hand from the run's log (awk over run.log): the hours 12/08
// 11:00–16:00, 12/09 14:00–15:00 and 12/10 12:00–14:00 held 61–99 killed attempts each against
// 1–35 that synced; the kernel, which wrote that log through a pipe it does not know of, had no
// record of its own.

import (
	"bufio"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// gitAttemptsPath: where the attempts are kept — the crash directory, which outlives the
// machine, else ~/.einsteinos. A variable for tests.
var gitAttemptsPath = func() string {
	if d := crashDir(); d != "" {
		return filepath.Join(d, "git_attempts.tsv")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".einsteinos", "git_attempts.tsv")
}

var gitAttemptsMu sync.Mutex

// gitAttemptNote keeps one attempt: when it ended, the repository, the route, whether it synced
// ("ok") and, if not, how it ended ("killed", "timed out", "failed").
func gitAttemptNote(ownerRepo, route, outcome string) {
	gitAttemptsMu.Lock()
	defer gitAttemptsMu.Unlock()
	p := gitAttemptsPath()
	os.MkdirAll(filepath.Dir(p), 0o755)
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s\t%s\t%s\t%s\n", time.Now().UTC().Format(time.RFC3339), ownerRepo, route, outcome)
}

type gitAttempt struct {
	at                   time.Time
	repo, route, outcome string
}

func gitAttemptsRead() []gitAttempt {
	gitAttemptsMu.Lock()
	defer gitAttemptsMu.Unlock()
	f, err := os.Open(gitAttemptsPath())
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []gitAttempt
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fs := strings.Split(sc.Text(), "\t")
		if len(fs) != 4 {
			continue
		}
		t, err := time.Parse(time.RFC3339, fs[0])
		if err != nil {
			continue
		}
		out = append(out, gitAttempt{t, fs[1], fs[2], fs[3]})
	}
	return out
}

// gitAttemptsSpan: how far back the kept attempts are told
const gitAttemptsSpan = 72 * time.Hour

// gitAttemptsTold: the kept attempts of ownerRepo as told when the way to GitHub is measured —
// each hour (UTC) of the last gitAttemptsSpan with an attempt, its counts by how they ended; the
// attempts since the last that synced, and when the first of them ended; each route's last
// attempt that synced.
func gitAttemptsTold(ownerRepo string, now time.Time) string {
	var hours []string
	byHour := map[string]map[string]int{}
	lastOK := map[string]time.Time{}
	streak, streakSince := 0, time.Time{}
	for _, a := range gitAttemptsRead() {
		if a.repo != ownerRepo {
			continue
		}
		if a.outcome == "ok" {
			lastOK[a.route] = a.at
			streak, streakSince = 0, time.Time{}
		} else {
			if streak == 0 {
				streakSince = a.at
			}
			streak++
		}
		if now.Sub(a.at) > gitAttemptsSpan {
			continue
		}
		h := a.at.UTC().Format("01/02 15:00")
		if byHour[h] == nil {
			byHour[h] = map[string]int{}
			hours = append(hours, h)
		}
		byHour[h][a.outcome]++
	}
	var b strings.Builder
	fmt.Fprintf(&b, "attempts kept at %s, hour by hour (UTC) of the last %s:\n", gitAttemptsPath(), gitAttemptsSpan)
	for _, h := range hours {
		var parts []string
		for _, o := range []string{"ok", "killed", "timed out", "failed"} {
			parts = append(parts, fmt.Sprintf("%s=%d", strings.ReplaceAll(o, " ", "_"), byHour[h][o]))
		}
		fmt.Fprintf(&b, "  %s %s\n", h, strings.Join(parts, " "))
	}
	if streak > 0 {
		fmt.Fprintf(&b, "attempts since the last that synced: %d, the first of them at %s (%s ago)\n", streak, streakSince.UTC().Format("01/02 15:04:05"), now.Sub(streakSince).Round(time.Second))
	} else {
		b.WriteString("attempts since the last that synced: 0\n")
	}
	var routes []string
	for r := range lastOK {
		routes = append(routes, r)
	}
	sort.Strings(routes)
	for _, r := range routes {
		fmt.Fprintf(&b, "last attempt that synced on %s: %s (%s ago)\n", r, lastOK[r].UTC().Format("01/02 15:04:05"), now.Sub(lastOK[r]).Round(time.Second))
	}
	return strings.TrimRight(b.String(), "\n")
}

// %[1]s the repository, %[2]s the kept attempts as told
const gitAttemptsToldFmt = "git_probe: %[1]s, the attempts of its syncs:\n%[2]s"

func gitAttemptsLog(ownerRepo string) {
	log.Printf(gitAttemptsToldFmt, ownerRepo, gitAttemptsTold(ownerRepo, time.Now()))
}
