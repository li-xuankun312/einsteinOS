package kernel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 11/04 10:13-10:16: 14 SSH attempts while HTTPS answered in 2 s. After
// gitPushSwitchAfter failures on SSH the push goes over HTTPS, and the next push starts
// there because the route was measured.
func TestAPushThatKeepsFailingOnSSHGoesOverHTTPS(t *testing.T) {
	gitRouteReset()
	defer gitRouteReset()
	oldGuard, oldSSH, oldTok := gitGuardFn, gitSSHFn, gitTokenFn
	defer func() { gitGuardFn, gitSSHFn, gitTokenFn = oldGuard, oldSSH, oldTok }()
	gitSSHFn = func() bool { return true }
	gitTokenFn = func() string { return "tok" }
	var cmds []string
	gitGuardFn = func(cmd, dir string, a, b, c time.Duration, tick func(time.Duration, string)) gitGuardResult {
		cmds = append(cmds, cmd)
		if strings.Contains(cmd, "GIT_SSH_COMMAND") {
			return gitGuardResult{Started: false}
		}
		return gitGuardResult{Started: true, Out: "To github.com:o/r.git\n   a..b  br -> br\n"}
	}
	if err := GitPushRetry(t.TempDir(), "o/r", "br", 20); err != nil {
		t.Fatal(err)
	}
	if len(cmds) != gitPushSwitchAfter+1 {
		t.Fatalf("%d SSH failures then HTTPS: %d commands", gitPushSwitchAfter, len(cmds))
	}
	if strings.Contains(cmds[len(cmds)-1], "GIT_SSH_COMMAND") {
		t.Fatal("the successful attempt must have gone over HTTPS")
	}

	cmds = nil
	if err := GitPushRetry(t.TempDir(), "o/r", "br", 20); err != nil {
		t.Fatal(err)
	}
	if len(cmds) != 1 || strings.Contains(cmds[0], "GIT_SSH_COMMAND") {
		t.Fatalf("the next push starts on the transport that worked: %v", cmds)
	}
}

// without a token there is no other transport: SSH keeps being tried
func TestWithoutATokenThePushStaysOnSSH(t *testing.T) {
	gitRouteReset()
	defer gitRouteReset()
	oldGuard, oldSSH, oldTok := gitGuardFn, gitSSHFn, gitTokenFn
	defer func() { gitGuardFn, gitSSHFn, gitTokenFn = oldGuard, oldSSH, oldTok }()
	gitSSHFn = func() bool { return true }
	gitTokenFn = func() string { return "" }
	n := 0
	gitGuardFn = func(cmd, dir string, a, b, c time.Duration, tick func(time.Duration, string)) gitGuardResult {
		n++
		if !strings.Contains(cmd, "GIT_SSH_COMMAND") {
			t.Fatalf("no token: never HTTPS: %s", cmd)
		}
		if n < 5 {
			return gitGuardResult{Started: false}
		}
		return gitGuardResult{Started: true, Out: "   a..b  br -> br\n"}
	}
	if err := GitPushRetry(t.TempDir(), "o/r", "br", 20); err != nil {
		t.Fatal(err)
	}
}

// a refusal of a key GitHub accepted earlier in this run is said to be GitHub-side
func TestARefusalOfAnAcceptedKeyIsReportedAsGitHubSide(t *testing.T) {
	sshKeyMu.Lock()
	sshKeyAccepted = time.Time{}
	sshKeyMu.Unlock()
	if !gitSSHDenied("git@github.com: Permission denied (publickey).\nfatal: Could not read from remote repository.") {
		t.Fatal("must recognise the refusal")
	}
	if n := sshDenialNote(""); !strings.Contains(n, "not accepted yet") {
		t.Fatalf("never accepted: say so: %s", n)
	}
	noteSSHKeyAccepted()
	if n := sshDenialNote(""); !strings.Contains(n, "GitHub-side") {
		t.Fatalf("accepted before: GitHub-side: %s", n)
	}
}

// a key ssh left out for its permissions is said to be that, with its mode, not a refusal by GitHub
func TestAKeySSHLeftOutForItsPermissionsIsSaidToBeThat(t *testing.T) {
	key := filepath.Join(t.TempDir(), "einsteinos_deploy")
	if err := os.WriteFile(key, []byte("k"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(key, 0o666); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EINSTEIN_GIT_SSH_KEY", key)
	out := "@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@\n@         WARNING: UNPROTECTED PRIVATE KEY FILE!          @\n" +
		"Permissions 0666 for '" + key + "' are too open.\nThis private key will be ignored.\nLoad key \"" + key + "\": bad permissions\n" +
		"git@ssh.github.com: Permission denied (publickey).\nfatal: Could not read from remote repository.\n"
	if !gitSSHDenied(out) {
		t.Fatal("must recognise the refusal")
	}
	n := sshDenialNote(out)
	if !strings.Contains(n, "0666") || !strings.Contains(n, "chmod 600 "+key) || strings.Contains(n, "GitHub refused") {
		t.Fatalf("the key's mode and that ssh left it out: %s", n)
	}
}

// 12/09 02:45:31 git_clone_or_reuse was at attempt 29/30 on HTTPS, "for the rest" of the call after
// two SSH fetches failed: within one call the attempts go back to SSH after three HTTPS failures
func TestAFetchThatKeepsFailingOnHTTPSGoesBackToSSHWithinTheCall(t *testing.T) {
	gitRouteReset()
	defer gitRouteReset()
	key := filepath.Join(t.TempDir(), "einsteinos_deploy")
	os.WriteFile(key, []byte("k"), 0o600)
	t.Setenv("EINSTEIN_GIT_SSH_KEY", key)
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
	old := gitGuardFn
	defer func() { gitGuardFn = old }()
	var seq []string
	gitGuardFn = func(cmd, d string, start, max, stall time.Duration, progress func(time.Duration, string)) gitGuardResult {
		ssh := strings.Contains(cmd, "GIT_SSH_COMMAND")
		if ssh {
			seq = append(seq, "S")
		} else {
			seq = append(seq, "H")
		}
		if ssh && len(seq) > 5 {
			return gitGuardResult{Started: true, Code: 0}
		}
		return gitGuardResult{Started: false}
	}
	if err := GitCloneOrReuse("o/r", dir); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(seq, ""); got != "SSHHHS" {
		t.Fatalf("attempts %s, want SSHHHS", got)
	}
}
