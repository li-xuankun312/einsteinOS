package kernel

// git_route.go — which transport a git network step starts on, remembered across calls.
//
// Each fetch, clone and push used to decide SSH-or-HTTPS on its own: "2 SSH fetches failed,
// using HTTPS for the rest" held for that one call only. On 2026/11/04 between 09:47 and
// 10:05 (a GitHub Git Operations incident) every fetch started on SSH again, failed twice
// (10-20 s), went to HTTPS and got through in about 2 s — then the next call did the same.
// What the last calls measured is the best predictor of the next one, so it is kept here.

import (
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	// gitRouteSSHFailStreak: consecutive SSH failures (any call) before calls start on HTTPS.
	gitRouteSSHFailStreak = 2
	// gitRouteHTTPSFailStreak: consecutive HTTPS failures while preferring HTTPS before SSH
	// is tried first again — HTTPS is not assumed to be better, only measured to be.
	gitRouteHTTPSFailStreak = 3
	// gitRouteRetrySSHAfter: how long calls start on HTTPS before SSH is measured again.
	gitRouteRetrySSHAfter = 10 * time.Minute
)

var gitRouteNow = time.Now // a variable for tests

type gitRouteState struct {
	mu          sync.Mutex
	sshStreak   int // consecutive SSH failures
	httpsStreak int // consecutive HTTPS failures
	httpsUntil  time.Time
}

var gitRoutes = &gitRouteState{}

// gitRouteStartSSH reports whether a git network step should start on SSH. sshAvailable is
// whether a deploy key exists at all.
func gitRouteStartSSH(sshAvailable bool) bool {
	if !sshAvailable {
		return false
	}
	gitRoutes.mu.Lock()
	defer gitRoutes.mu.Unlock()
	return !gitRouteNow().Before(gitRoutes.httpsUntil)
}

// gitRouteSwitch: within one call too, each attempt starts where gitRouteStartSSH says — two SSH
// failures in a row send the next attempts to HTTPS, three HTTPS failures in a row send them back
// to SSH. 12/09 02:45:31 git_clone_or_reuse was at attempt 29/30 on HTTPS, having gone to HTTPS
// "for the rest" of the call after two SSH fetches failed, its HTTPS attempts failing one after
// another through the proxy and directly, while SSH had synced at 02:07:55 and pushed at 02:08:07.

// gitRouteNote records the outcome of one attempt on one transport.
func gitRouteNote(ssh, ok bool) {
	gitRoutes.mu.Lock()
	defer gitRoutes.mu.Unlock()
	now := gitRouteNow()
	switch {
	case ssh && ok:
		if !gitRoutes.httpsUntil.IsZero() {
			log.Printf("git_route: SSH works again — calls start on SSH")
		}
		gitRoutes.sshStreak, gitRoutes.httpsUntil = 0, time.Time{}
	case ssh && !ok:
		gitRoutes.sshStreak++
		if gitRoutes.sshStreak >= gitRouteSSHFailStreak && !now.Before(gitRoutes.httpsUntil) {
			gitRoutes.httpsUntil = now.Add(gitRouteRetrySSHAfter)
			gitRoutes.httpsStreak = 0
			log.Printf("git_route: SSH failed %d times in a row — fetches, clones and pushes start on HTTPS until %s",
				gitRoutes.sshStreak, gitRoutes.httpsUntil.Format("15:04:05"))
		}
	case !ssh && ok:
		gitRoutes.httpsStreak = 0
	case !ssh && !ok:
		defer gitHTTPSFailed()
		gitRoutes.httpsStreak++
		if gitRoutes.httpsStreak >= gitRouteHTTPSFailStreak && now.Before(gitRoutes.httpsUntil) {
			log.Printf("git_route: HTTPS failed %d times in a row too — calls start on SSH again", gitRoutes.httpsStreak)
			gitRoutes.httpsUntil, gitRoutes.sshStreak, gitRoutes.httpsStreak = time.Time{}, 0, 0
		}
	}
}

// gitRouteReset is for tests.
func gitRouteReset() {
	gitRoutes.mu.Lock()
	defer gitRoutes.mu.Unlock()
	gitRoutes.sshStreak, gitRoutes.httpsStreak, gitRoutes.httpsUntil = 0, 0, time.Time{}
}

// ---- "Permission denied (publickey)" for a key that works ---------------------------------
//
// 11/04 09:44-10:16 the log held a dozen five-line "Permission denied (publickey)" blocks for
// the deploy key that pushed at 09:35, 09:52, 10:04 and 10:16: GitHub's key check was failing,
// not the key. A refusal reads the same either way, so the kernel says which it is from what
// it measured: whether this key has been accepted in this run.

var (
	sshKeyMu       sync.Mutex
	sshKeyAccepted time.Time // last time GitHub accepted the deploy key in this run
)

// gitSSHDenied: the output is GitHub refusing the SSH key.
func gitSSHDenied(out string) bool {
	return strings.Contains(strings.ToLower(out), "permission denied (publickey)")
}

func noteSSHKeyAccepted() {
	sshKeyMu.Lock()
	sshKeyAccepted = gitRouteNow()
	sshKeyMu.Unlock()
}

// sshKeyIgnoredFmt: %[1]s the key's path, %[2]o its mode
const sshKeyIgnoredFmt = "ssh did not offer the deploy key %[1]s: its mode %04[2]o lets others read it, and ssh ignores such a key, so GitHub never saw it (chmod 600 %[1]s)"

// sshKeyIgnored: whether ssh's own output says it left the key out for its permissions.
func sshKeyIgnored(out string) bool {
	return strings.Contains(out, "bad permissions") || strings.Contains(out, "UNPROTECTED PRIVATE KEY FILE")
}

// sshDenialNote is the one line logged for a refusal instead of git's five. A key ssh left out
// for its permissions is said to be that, with the file's mode: 12/08 17:38 to 21:42 fifty lines
// said GitHub refused the key while ~/.ssh/einsteinos_deploy was 0666 and ssh never sent it.
func sshDenialNote(out string) string {
	if sshKeyIgnored(out) {
		key := gitSSHKeyPath()
		var mode os.FileMode
		if fi, err := os.Stat(key); err == nil {
			mode = fi.Mode().Perm()
		}
		return fmt.Sprintf(sshKeyIgnoredFmt, key, mode)
	}
	sshKeyMu.Lock()
	at := sshKeyAccepted
	sshKeyMu.Unlock()
	if at.IsZero() {
		return "GitHub refused the deploy key (not accepted yet in this run: if this persists, check the key is added to the repo with write access)"
	}
	return fmt.Sprintf("GitHub refused the deploy key it accepted at %s — a GitHub-side failure, not the key", at.Format("15:04:05"))
}

// gitHTTPSDirect: whether HTTPS git goes around the environment's proxy now; it turns over after
// each failed HTTPS attempt while a proxy is set, and stays on the route that last worked.
// 11/24 08:39:15 the rebuilt machine's HTTPS fetch of the dev repo hung through its proxy
// (attempt 1/30, no output for 10 s), where at 06:5x the same clone had gone through only
// directly after failing through the proxy — every attempt had taken the proxy.
var gitHTTPS struct {
	sync.Mutex
	direct bool
}

// gitProxySet: whether the environment sends git's HTTP through a proxy.
func gitProxySet() bool {
	for _, k := range []string{"ALL_PROXY", "all_proxy", "HTTPS_PROXY", "https_proxy"} {
		if os.Getenv(k) != "" {
			return true
		}
	}
	return false
}

// gitHTTPSEnv: the command prefix that takes HTTPS git around the proxy ("" through it).
func gitHTTPSEnv() string {
	gitHTTPS.Lock()
	defer gitHTTPS.Unlock()
	if gitHTTPS.direct && gitProxySet() {
		return "env -u ALL_PROXY -u all_proxy -u HTTPS_PROXY -u https_proxy -u HTTP_PROXY -u http_proxy "
	}
	return ""
}

// gitTransport: the transport's name for the log ("SSH", "HTTPS", "HTTPS directly", "HTTPS
// through the proxy").
func gitTransport(ssh bool) string {
	if ssh {
		return "SSH"
	}
	if !gitProxySet() {
		return "HTTPS"
	}
	gitHTTPS.Lock()
	defer gitHTTPS.Unlock()
	if gitHTTPS.direct {
		return "HTTPS directly"
	}
	return "HTTPS through the proxy"
}

// gitHTTPSFailed turns HTTPS git to the other route.
func gitHTTPSFailed() {
	if !gitProxySet() {
		return
	}
	gitHTTPS.Lock()
	gitHTTPS.direct = !gitHTTPS.direct
	d := gitHTTPS.direct
	gitHTTPS.Unlock()
	log.Printf("git_route: an HTTPS attempt failed — the next goes %s", map[bool]string{true: "directly", false: "through the proxy"}[d])
}
