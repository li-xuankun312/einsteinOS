package kernel

// git_probe.go — what the kernel measures of the way to GitHub when every attempt of a round of a
// git command has failed: each route (SSH, HTTPS directly, HTTPS through the proxy), several
// times, each stage of it — the name lookup, the connection, ssh's authentication or the TLS
// handshake, the first packet and the whole of the list of branches, the list for one branch, an
// archive of the default branch — written to the log as measured.
//
// 12/10 14:06:04–14:10:54 the 30 attempts of a fetch of zeng-bin3123/baloon were killed with no
// output after 10 s each and the round ended in "no local clone"; the log held nothing of where
// the time went. By hand that evening, the same list of branches took 13.8 s, a connection 4 to
// 14 s, and an archive of the dev branch broke off in the TLS handshake after 120 s.

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
)

const (
	// gitProbeRepeat: how many times each route's steps are measured
	gitProbeRepeat = 3
	// gitProbeStepMax: how long one step may take before it is ended and its output logged
	gitProbeStepMax = 150 * time.Second
)

// gitProbeStep is one measuring command, named for the log.
type gitProbeStep struct {
	route, name, cmd string
}

// gitProbeTimed: cmd, each line of its output given the milliseconds since it started.
func gitProbeTimed(cmd string) string {
	return `t0=$(date +%s%N); { ` + cmd + `; } 2>&1 | while IFS= read -r l; do echo "+$((($(date +%s%N)-t0)/1000000))ms $l"; done; echo "+$((($(date +%s%N)-t0)/1000000))ms end"`
}

// gitProbeCurlFmt: the stages curl times, %[1]s its options, %[2]s the URL
const gitProbeCurlFmt = `curl -sS -o /dev/null --max-time 120 %[1]s -w 'dns=%%{time_namelookup}s tcp=%%{time_connect}s tls=%%{time_appconnect}s first_byte=%%{time_starttransfer}s total=%%{time_total}s code=%%{http_code} bytes=%%{size_download}\n' %[2]q`

// gitProbeTraceFmt: a git command whose packets are timed from its start — the first packet,
// the last and how many, %[1]s the command's environment, %[2]s the command
const gitProbeTraceFmt = `f=$(mktemp); t0=$(date +%%s%%N); GIT_TRACE_PACKET=$f %[1]s %[2]s >/dev/null 2>&1; rc=$?; t1=$(date +%%s%%N); ` +
	`echo "exit=$rc total=$(((t1-t0)/1000000))ms packets=$(grep -c 'packet:' $f)"; ` +
	`awk -v t0=$t0 '/packet:/ {split($1,a,":"); s=a[1]*3600+a[2]*60+a[3]; if (!n++) f=s; l=s} END {d=int(t0/1e9)%%86400 + (t0%%1e9)/1e9; if (n) printf "first_packet=+%%dms last_packet=+%%dms\n", (f-d)*1000, (l-d)*1000}' $f; rm -f $f`

// gitProbeSteps: the commands that measure the way to ownerRepo on each route.
func gitProbeSteps(ownerRepo string) []gitProbeStep {
	httpsURL := "https://github.com/" + ownerRepo + ".git"
	direct := "env -u ALL_PROXY -u all_proxy -u HTTPS_PROXY -u https_proxy -u HTTP_PROXY -u http_proxy"
	steps := []gitProbeStep{
		{"dns", "lookup", gitProbeTimed("for h in github.com api.github.com codeload.github.com; do getent hosts $h || echo \"$h: no address\"; done")},
		{"SSH", "connect and authenticate", gitProbeTimed(fmt.Sprintf("ssh -v -T -i %q -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new -o ConnectTimeout=60 git@github.com; echo \"exit=$?\"", gitSSHKeyPath()))},
		{"SSH", "list of every branch", fmt.Sprintf(gitProbeTraceFmt, fmt.Sprintf("GIT_SSH_COMMAND=%q", gitSSHCommand()), fmt.Sprintf("git ls-remote --heads %q", sshRemoteURL(ownerRepo)))},
		{"SSH", "list for refs/heads/main", fmt.Sprintf(gitProbeTraceFmt, fmt.Sprintf("GIT_SSH_COMMAND=%q", gitSSHCommand()), fmt.Sprintf("git ls-remote %q refs/heads/main", sshRemoteURL(ownerRepo)))},
	}
	routes := []struct{ name, env, curl string }{{"HTTPS directly", direct, "--noproxy '*'"}}
	if gitProxySet() {
		routes = append(routes, struct{ name, env, curl string }{"HTTPS through the proxy", "", ""})
	}
	for _, r := range routes {
		steps = append(steps,
			gitProbeStep{r.name, "connect, TLS and the list of every branch (smart HTTP)", fmt.Sprintf(gitProbeCurlFmt, r.curl, httpsURL+"/info/refs?service=git-upload-pack")},
			gitProbeStep{r.name, "list of every branch", fmt.Sprintf(gitProbeTraceFmt, r.env, fmt.Sprintf("git ls-remote --heads %q", httpsURL))},
			gitProbeStep{r.name, "list for refs/heads/main", fmt.Sprintf(gitProbeTraceFmt, r.env, fmt.Sprintf("git ls-remote %q refs/heads/main", httpsURL))},
			gitProbeStep{r.name, "archive of the default branch (codeload)", fmt.Sprintf(gitProbeCurlFmt, r.curl, "https://codeload.github.com/"+ownerRepo+"/tar.gz/HEAD")},
		)
	}
	return steps
}

// %[1]s the repository, %[2]s what failed, %[3]d steps, %[4]d times each
const gitProbeStartFmt = "git_probe: %[1]s: %[2]s — measuring the way to GitHub, %[3]d step(s), %[4]d time(s) each"

// %[1]s the repository, %[2]s the route, %[3]s the step, %[4]d which time, %[5]s how long, %[6]s its output
const gitProbeStepFmt = "git_probe: %[1]s %[2]s, %[3]s (#%[4]d, %[5]s):\n%[6]s"

// gitProbe measures the way to ownerRepo after what failed (a round of attempts) and writes each
// step's output to the log as it was measured. Every step runs to its end or gitProbeStepMax.
func gitProbe(ownerRepo, what string) {
	steps := gitProbeSteps(ownerRepo)
	log.Printf(gitProbeStartFmt, ownerRepo, what, len(steps), gitProbeRepeat)
	gitAttemptsLog(ownerRepo)
	started := time.Now()
	var all strings.Builder
	for i := 1; i <= gitProbeRepeat; i++ {
		for _, s := range steps {
			start := time.Now()
			r := gitGuard(s.cmd, "/tmp", gitProbeStepMax, gitProbeStepMax, 0, nil)
			out := strings.TrimRight(r.Out, "\n")
			if !r.Started || r.TimedOut {
				out += fmt.Sprintf("\n(ended after %s)", gitProbeStepMax)
			}
			line := fmt.Sprintf(gitProbeStepFmt, ownerRepo, s.route, s.name, i, time.Since(start).Round(time.Millisecond), out)
			log.Print(line)
			fmt.Fprintf(&all, "%s %s\n", start.UTC().Format("15:04:05"), line)
		}
	}
	gitProbeMu.Lock()
	gitProbeLast[ownerRepo] = gitProbeResult{at: started, text: strings.TrimRight(all.String(), "\n")}
	gitProbeMu.Unlock()
}

// gitProbeResult: a measuring of the way to a repository, when it started and its steps as logged
type gitProbeResult struct {
	at   time.Time
	text string
}

// gitProbeLatest: the last measuring of the way to ownerRepo, waited for while one runs.
func gitProbeLatest(ownerRepo string) (gitProbeResult, bool) {
	gitProbeMu.Lock()
	done := gitProbeDone[ownerRepo]
	gitProbeMu.Unlock()
	if done != nil {
		<-done
	}
	gitProbeMu.Lock()
	defer gitProbeMu.Unlock()
	r, ok := gitProbeLast[ownerRepo]
	return r, ok
}

var (
	// gitProbeFn is gitProbe; a variable so the tests do not measure the network
	gitProbeFn      = gitProbe
	gitProbeMu      sync.Mutex
	gitProbeRunning = map[string]time.Time{}     // repository → when its measuring started
	gitProbeDone    = map[string]chan struct{}{} // repository → closed when its measuring ends
	gitProbeLast    = map[string]gitProbeResult{}
)

// %[1]s the repository, %[2]s what failed, %[3]s when the measuring running started
const gitProbeRunningFmt = "git_probe: %[1]s: %[2]s — the way to GitHub is being measured already, since %[3]s"

// gitProbeAsync measures the way to ownerRepo beside the caller, which goes on as it did without
// it; a measuring of the same repository already running is not started twice — units side by
// side end their rounds of attempts in the same minutes.
func gitProbeAsync(ownerRepo, what string) {
	log.Printf(gitWaitToldFmt, ownerRepo, what, gitWaitTold(ownerRepo, time.Now()))
	gitProbeMu.Lock()
	if since, ok := gitProbeRunning[ownerRepo]; ok {
		gitProbeMu.Unlock()
		log.Printf(gitProbeRunningFmt, ownerRepo, what, since.Format("15:04:05"))
		return
	}
	gitProbeRunning[ownerRepo] = time.Now()
	done := make(chan struct{})
	gitProbeDone[ownerRepo] = done
	gitProbeMu.Unlock()
	go func() {
		defer func() {
			gitProbeMu.Lock()
			delete(gitProbeRunning, ownerRepo)
			delete(gitProbeDone, ownerRepo)
			gitProbeMu.Unlock()
			close(done)
		}()
		gitProbeFn(ownerRepo, what)
	}()
}
