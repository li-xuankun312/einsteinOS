package kernel

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// git_ops.go — Go-native git operations for einsteinOS kernel.
//
// replaces bash heredoc string manipulation in ref_store_chunk and pr_exec
// with typed Go functions. retry logic lives in Go, not in bash scripts.
// ---------------------------------------------------------------------------

// GetGHToken reads the GitHub token from /tmp/.gh_token (written at startup).
func GetGHToken() string {
	data, err := os.ReadFile("/tmp/.gh_token")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// CloneURL builds https://TOKEN@github.com/owner/repo.git
func CloneURL(ownerRepo string) string {
	token := GetGHToken()
	if token != "" {
		return fmt.Sprintf("https://%s@github.com/%s.git", token, ownerRepo)
	}
	return fmt.Sprintf("https://github.com/%s.git", ownerRepo)
}

// sshRemoteURL is the SCP-style form git/ssh expects: git@github.com:owner/repo.git.
func sshRemoteURL(ownerRepo string) string {
	return fmt.Sprintf("git@github.com:%s.git", ownerRepo)
}

// gitSSHKeyPath: EINSTEIN_GIT_SSH_KEY overrides it; default is the deploy key
// this project's push problem was actually solved with (see GitPushRetry) —
// ~/.ssh/einsteinos_deploy, scoped with write access to the dev repo only,
// not a general account key.
func gitSSHKeyPath() string {
	if v := strings.TrimSpace(os.Getenv("EINSTEIN_GIT_SSH_KEY")); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home + "/.ssh/einsteinos_deploy"
}

// gitSSHAvailable reports whether the configured deploy key exists, i.e.
// whether GitPushRetry can use SSH at all.
func gitSSHAvailable() bool {
	key := gitSSHKeyPath()
	if key == "" {
		return false
	}
	_, err := os.Stat(key)
	return err == nil
}

// gitSSHCommand is what GIT_SSH_COMMAND must be set to so git's ssh uses this
// one deploy key instead of whatever keys/agent the account running the
// process happens to have — IdentitiesOnly makes that exclusive, not just
// preferred. AcceptNew (not "no") still verifies a HOST key it has already
// seen; it only skips the interactive prompt for one it has never seen, so a
// fresh known_hosts does not hang this waiting for a y/n that nothing can
// answer.
func gitSSHCommand() string {
	return fmt.Sprintf("ssh -v -E \"${%s:-/dev/null}\" -i %q -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new -o ConnectTimeout=15", gitTraceEnv, gitSSHKeyPath())
}

// gitGuardFn is gitGuard; a variable so the fetch/fallback logic can be tested.
var gitGuardFn = gitGuard

// gitFetchCmd is the command that brings dir's remote-tracking branches up to date.
//
// Over SSH with the deploy key when it can: every push in the 2026/11/02 logs used it and
// succeeded on the first attempt (about 5 s), while the HTTPS `fetch origin` of the same
// repository from the same machine hung (no output for 10 s) on most calls, one to five
// times each. The URL is given explicitly instead of changing `origin`: other fetches in
// this clone (gitUseBranchFromRemote) run without GIT_SSH_COMMAND and would use the
// account's default ssh identity against an SSH origin, and fail.
//
// --progress, as the clone, the push and gitFetchRefs ask for: git prints nothing at all
// while it works when its output is not a terminal, and the guard that kills a step with no
// output for gitStartWindow kills a fetch that is working. 11/19 between 14:54 and 15:12
// this machine's fetches of the dev repo were killed at exactly 10 s, fifteen times in a row,
// on both transports, while the same fetch by hand went through — the machine reaches GitHub
// at about 158 KB/s, so a fetch of this repo needs longer than the window.
func gitFetchCmd(dir, ownerRepo string, ssh bool) string {
	if ssh {
		return fmt.Sprintf("GIT_SSH_COMMAND=%q git -C %q fetch --progress %q '+refs/heads/*:refs/remotes/origin/*'",
			gitSSHCommand(), dir, sshRemoteURL(ownerRepo))
	}
	return fmt.Sprintf("%sgit -C %q fetch --progress origin", gitHTTPSEnv(), dir)
}

// gitSSHFetchFailuresBeforeHTTPS: consecutive SSH fetch failures before the next attempts start on
// HTTPS — the route's own measure (gitRouteSSHFailStreak), which also sends them back to SSH.
const gitSSHFetchFailuresBeforeHTTPS = gitRouteSSHFailStreak

// GitCloneOrReuse ensures dir is a usable clone of ownerRepo, synced to remote HEAD.
// If .git exists → fetch + reset. If .git is missing or corrupt → remove residue,
// clone fresh. Every network step runs under gitGuard: a process with no sign of life
// after 10 s is killed and a new one started (see git_guard.go), up to
// gitNetAttempts() times. Success is the process's exit code, not whether it printed
// anything: an up-to-date `git fetch` prints nothing.
func GitCloneOrReuse(ownerRepo, dir string) error {
	attempts := gitNetAttempts()
	var lastErr error
	sshHere := gitSSHAvailable()
	useSSH := gitRouteStartSSH(sshHere)
	// a failed attempt is noted on the route, which says where the next one starts
	sshFailed := func() { gitRouteNote(useSSH, false) }
	for attempt := 1; attempt <= attempts; attempt++ {
		// each attempt starts where the route's measure says, not on HTTPS for the rest of the
		// call once two SSH fetches failed (gitRouteSwitch)
		useSSH = gitRouteStartSSH(sshHere)
		if _, err := os.Stat(dir + "/.git"); err == nil {
			// .git exists — fetch, then reset locally.
			// do NOT rm -rf: the local repo is valid, only the network failed.
			transport := gitTransport(useSSH)
			r := gitGuardFn(gitFetchCmd(dir, ownerRepo, useSSH), dir, gitStartWindow, gitMaxRun, 0, nil)
			switch {
			case !r.Started:
				log.Printf("git_clone_or_reuse: %s attempt %d/%d fetch (%s) hung (no output for %s), killed", ownerRepo, attempt, attempts, transport, gitStartWindow)
				gitAttemptNote(ownerRepo, transport, "killed")
				lastErr = fmt.Errorf("fetch hung")
				sshFailed()
				continue
			case r.TimedOut:
				log.Printf("git_clone_or_reuse: %s attempt %d/%d fetch (%s) still running after %s, killed", ownerRepo, attempt, attempts, transport, gitMaxRun)
				gitAttemptNote(ownerRepo, transport, "timed out")
				lastErr = fmt.Errorf("fetch timed out")
				sshFailed()
				continue
			case r.Code != 0:
				lastErr = fmt.Errorf("fetch exit %d: %s", r.Code, truncStr(r.Out, 200))
				gitAttemptNote(ownerRepo, transport, "failed")
				if useSSH && gitSSHDenied(r.Out) {
					log.Printf("git_clone_or_reuse: %s attempt %d/%d fetch (SSH): %s", ownerRepo, attempt, attempts, sshDenialNote(r.Out))
				} else {
					log.Printf("git_clone_or_reuse: %s attempt %d/%d fetch (%s) failed (exit %d): %s", ownerRepo, attempt, attempts, transport, r.Code, truncStr(strings.TrimSpace(r.Out), 120))
				}
				sshFailed()
				continue
			}
			// fetch ok (exit 0, possibly silent) — reset to remote HEAD (local, no guard needed)
			if out, rerr := exec.Command("bash", "-c", fmt.Sprintf("cd %q && git reset --hard origin/HEAD 2>&1", dir)).CombinedOutput(); rerr != nil {
				log.Printf("git_clone_or_reuse: %s reset after fetch: %v: %s", ownerRepo, rerr, truncStr(strings.TrimSpace(string(out)), 120))
			}
			gitRouteNote(useSSH, true)
			if useSSH {
				noteSSHKeyAccepted()
			}
			log.Printf("git_clone_or_reuse: %s synced (attempt %d, %s)", ownerRepo, attempt, transport)
			gitAttemptNote(ownerRepo, transport, "ok")
			return nil
		}

		// .git missing or corrupt — clean residue, clone fresh. Over the deploy key first
		// (on 2026/11/03 two HTTPS clones failed with exit 128, 7 minutes, before a third
		// went through), judged by progress like a push: no sign of life → new process,
		// no new --progress line for gitPushStallTimeout → new process. origin is set to
		// the HTTPS URL afterwards, as an HTTPS clone leaves it, for the HTTPS fallback.
		os.RemoveAll(dir)
		transport := gitTransport(useSSH)
		cloneCmd := fmt.Sprintf("%sgit clone --progress %q %q", gitHTTPSEnv(), CloneURL(ownerRepo), dir)
		if useSSH {
			url, env := gitRemoteFn(ownerRepo, true)
			cloneCmd = fmt.Sprintf("%sgit clone --progress %q %q && git -C %q remote set-url origin %q", env, url, dir, dir, CloneURL(ownerRepo))
		}
		r := gitGuardFn(cloneCmd, "/tmp", gitStartWindow, gitCloneBackstop, gitPushStallTimeout, func(el time.Duration, line string) {
			log.Printf("git_clone_or_reuse: %s attempt %d/%d clone (%s) in progress (%s): %s", ownerRepo, attempt, attempts, transport, el.Round(time.Second), line)
		})
		if !r.Started || r.TimedOut || r.Code != 0 {
			os.RemoveAll(dir)
			lastErr = fmt.Errorf("clone failed (started=%v timed_out=%v exit=%d)", r.Started, r.TimedOut, r.Code)
			gitAttemptNote(ownerRepo, transport, map[bool]string{true: "failed", false: "killed"}[r.Started])
			log.Printf("git_clone_or_reuse: %s attempt %d/%d clone (%s) failed (started=%v no_progress=%v exit=%d): %s", ownerRepo, attempt, attempts, transport, r.Started, r.TimedOut, r.Code, truncStr(strings.TrimSpace(r.Out), 120))
			sshFailed()
			continue
		}
		if _, err := os.Stat(dir + "/.git"); err != nil {
			os.RemoveAll(dir)
			lastErr = fmt.Errorf("clone exited 0 but left no .git")
			log.Printf("git_clone_or_reuse: %s attempt %d/%d clone left no .git", ownerRepo, attempt, attempts)
			continue
		}
		gitRouteNote(useSSH, true)
		log.Printf("git_clone_or_reuse: %s cloned (attempt %d, %s)", ownerRepo, attempt, transport)
		gitAttemptNote(ownerRepo, transport, "ok")
		return nil
	}
	gitProbeAsync(ownerRepo, fmt.Sprintf("%d attempt(s) of a sync ended without one (%v)", attempts, lastErr))
	return fmt.Errorf("GitCloneOrReuse %s failed after %d attempts: %v", ownerRepo, attempts, lastErr)
}

// devRepoLocalDir returns a local clone of the dev repo that the kernel can run
// git in.
//
// dev_store_theory, dev_store_conv and the merge step assumed
// /home/claude/<repo> — the path of the clone inside Claude's REMOTE sandbox. On
// the machine that runs einsteinOS it does not exist, so ForkExec failed with
// "chdir /home/claude/baloon: no such file or directory": the theory was never
// stored on the branch, the dev child found no .einsteinOS/theory.md and built
// nothing (Strata run, 01:23:41). Use that path only if a real clone is there;
// otherwise use the kernel's own clone (the one ref_store_chunk maintains).
// devRepoLocalDirHook lets a test point the dev repo at a local clone instead of
// cloning from GitHub.
var devRepoLocalDirHook func(ownerRepo string) (string, error)

func devRepoLocalDir(ownerRepo string) (string, error) {
	if devRepoLocalDirHook != nil {
		return devRepoLocalDirHook(ownerRepo)
	}
	name := ownerRepo
	if i := strings.LastIndex(ownerRepo, "/"); i >= 0 {
		name = ownerRepo[i+1:]
	}
	if legacy := legacyDevClone(ownerRepo); legacy != "" {
		return legacy, nil
	}
	dir := "/tmp/ref_store_" + name
	if err := GitCloneOrReuse(ownerRepo, dir); err != nil {
		return "", fmt.Errorf("no local clone of %s: %w", ownerRepo, err)
	}
	return dir, nil
}

// legacyDevClone: an old clone at /home/claude/<name>, unless that is the unit's mirror
// (devMirrorDir) — a .git a conversation starts there is not the kernel's clone. 11/13
// 04:21:46 a dev conversation ran git init in /home/claude/baloon; from then on the kernel
// primed the mirror from itself (the next conversation found it empty) and pushed from it
// ("not a git repository", 90 attempts).
func legacyDevClone(ownerRepo string) string {
	name := ownerRepo
	if i := strings.LastIndex(ownerRepo, "/"); i >= 0 {
		name = ownerRepo[i+1:]
	}
	legacy := "/home/claude/" + name
	if legacy == devMirrorDir(ownerRepo) {
		return ""
	}
	if _, err := os.Stat(legacy + "/.git"); err == nil {
		return legacy
	}
	return ""
}

// gitLocalFailure: output that says the local repository itself is the problem.
func gitLocalFailure(out string) bool {
	o := strings.ToLower(out)
	for _, m := range []string{"not a git repository", "does not have any commits yet", "src refspec"} {
		if strings.Contains(o, m) {
			return true
		}
	}
	return false
}

// gitAuthFailure reports output that means GitHub rejected the credentials.
// Retrying cannot change that, so callers stop at once instead of repeating a
// failure that is deterministic (the Strata run retried 20 pushes).
func gitAuthFailure(out string) bool {
	o := strings.ToLower(out)
	for _, m := range []string{
		"could not read password", "authentication failed", "invalid username or password",
		"bad credentials", "http 401", "error: 401", "returned error: 401",
	} {
		if strings.Contains(o, m) {
			return true
		}
	}
	return false
}

// gitUseBranchFromRemote puts repoDir on `branch` at the REMOTE's tip when the
// remote has it, otherwise starts it from the remote's `base`. GitCloneOrReuse has
// just fetched, so origin/* is current. Without this, a second store to the same
// branch (dev_from_theorems re-runs after a dev_fix) was based on the local reset
// main, diverged from the remote branch and was rejected.
func gitUseBranchFromRemote(repoDir, branch, base string) error {
	// fetch first: without this, "origin/<branch>" is whatever this clone last saw —
	// possibly stale if another process pushed to the shared branch since. Only the
	// two refs, not every conv/<id> branch. For a GitHub origin the fetch is judged by
	// progress and goes over the deploy key first (git_fetch.go); it used to be a bare
	// HTTPS `git fetch origin` that waited 2 minutes on a stuck connection.
	if or := originOwnerRepo(repoDir); or != "" {
		if missing, err := gitFetchRefs(repoDir, or, branch, base); err != nil {
			log.Printf("git_use_branch: %s fetch of %s/%s did not finish: %v (using what this clone has)", or, branch, base, err)
		} else if len(missing) > 0 {
			log.Printf("git_use_branch: %s has no %v yet", or, missing)
		}
	} else {
		runLocalGit(fmt.Sprintf("cd %q && git fetch origin %q %q 2>/dev/null", repoDir, branch, base), repoDir)
	}
	cmd := fmt.Sprintf("cd %q && ("+
		"if git rev-parse --verify -q origin/%s >/dev/null; then git checkout -q -B %s origin/%s; "+
		"elif git rev-parse --verify -q origin/%s >/dev/null; then git checkout -q -B %s origin/%s; "+
		"else git checkout -q -B %s; fi)",
		repoDir, branch, branch, branch, base, branch, base, branch)
	return runLocalGit(cmd, repoDir)
}

// GitCheckoutOrCreate checks out a branch, creating it if needed.
// No fetch — caller (GitCloneOrReuse) already synced to remote HEAD.
// An extra fetch here hangs on TLS-flaky networks with no timeout.
func GitCheckoutOrCreate(repoDir, branch, baseBranch string) error {
	cmd := fmt.Sprintf("cd %q && "+
		"git checkout %s 2>/dev/null || (git checkout %s 2>/dev/null || git checkout -b %s 2>/dev/null; git checkout -b %s 2>/dev/null)",
		repoDir, branch, baseBranch, baseBranch, branch)
	return runLocalGit(cmd, repoDir)
}

// runLocalGit runs a local (no network) git command. Like the ForkExec these
// helpers used, a non-zero exit is not an error: the commands are written as
// "try this, else that" chains. Only failing to start is. It needs no booted
// kernel, so it can run anywhere (and be tested).
func runLocalGit(cmd, dir string) error {
	c := exec.Command("bash", "-c", cmd)
	c.Dir = dir
	if _, err := c.CombinedOutput(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return nil
		}
		return err
	}
	return nil
}

// GitMerge merges branchToMerge into repoDir's CURRENT branch with --no-ff (so
// the merge always leaves a real commit, never a silent fast-forward that could
// be mistaken for "nothing to merge"), and commits with message.
//
// Unlike runLocalGit (used for the idempotent "try this else that" checkout
// chains, where a non-zero exit is expected and not an error), a merge that
// fails is a REAL failure — most likely a conflict — and must not be silently
// treated as success: the caller is about to push whatever state this leaves,
// and a half-merged working tree pushed as-is would corrupt the target branch.
// On failure this runs `git merge --abort` so the clone is left clean for the
// next chunk/run that reuses it, and returns the conflict output.
func GitMerge(repoDir, branchToMerge, message string) error {
	cmd := exec.Command("bash", "-c", fmt.Sprintf(
		"git config user.email 'einsteinOS@kernel' 2>/dev/null; "+
			"git config user.name 'einsteinOS' 2>/dev/null; "+
			"git merge --no-ff %q -m %q 2>&1", branchToMerge, message))
	cmd.Dir = repoDir
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	// leave the clone usable for whoever reuses it next
	abort := exec.Command("bash", "-c", "git merge --abort 2>/dev/null")
	abort.Dir = repoDir
	abort.Run()
	return fmt.Errorf("merge %s: %w: %s", branchToMerge, err, truncStr(strings.TrimSpace(string(out)), 300))
}

// GitCommit stages all and commits with message. Returns true if commit created.
func GitCommit(repoDir, message string) bool {
	cmd := fmt.Sprintf("cd %q && "+
		"git config user.email 'einsteinOS@kernel' 2>/dev/null; "+
		"git config user.name 'einsteinOS' 2>/dev/null; "+
		"git add -A && git commit -m %q --allow-empty 2>&1",
		repoDir, message)
	return runLocalGit(cmd, repoDir) == nil
}

// rejectionReason pulls the lines that actually explain a push rejection out of
// git's full --progress output — the "! [rejected] ... -> ... (reason)" summary
// line and any "error:"/"hint:" lines, which is where GitHub puts the REAL
// reason (non-fast-forward, a protected-branch policy, etc. all print
// differently here even though the trigger strings checked above are the same).
// Falls back to the raw (trimmed) text if none of those markers are found, so
// nothing is ever silently dropped.
func rejectionReason(output string) string {
	var kept []string
	for _, line := range strings.Split(output, "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "!") || strings.HasPrefix(t, "error:") || strings.HasPrefix(t, "hint:") ||
			strings.HasPrefix(t, "To ") || strings.Contains(t, "rejected") {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		return strings.TrimSpace(output)
	}
	return strings.Join(kept, " | ")
}

// gitTokenFn: the GitHub token, if one is here (a variable for tests).
var gitTokenFn = GetGHToken

// gitPushSwitchAfter: consecutive push failures on one transport before the next attempt
// goes over the other.
const gitPushSwitchAfter = 3

// gitPushServerSide reports whether a push was refused by a server-side error on GitHub's
// end — retrying the same push can succeed — and which. A refusal of the update itself
// (non-fast-forward, a protected branch, a hook that declined it) is not: the same push
// gets the same answer.
func gitPushServerSide(out string) (bool, string) {
	o := strings.ToLower(out)
	if !strings.Contains(o, "[remote rejected]") && !strings.Contains(o, "the remote end hung up") &&
		!strings.Contains(o, "internal server error") {
		return false, ""
	}
	for _, m := range []string{"(failure)", "internal server error", "(500", " 500 ", "502", "503", "504",
		"service unavailable", "bad gateway", "gateway time", "timed out", "temporarily",
		"the remote end hung up unexpectedly", "unpacker error"} {
		if strings.Contains(o, m) {
			return true, strings.Trim(m, " (")
		}
	}
	return false, ""
}

// GitPushRetry pushes a branch with retry on TLS/network failures.
// Uses the 10 s start guard — if TLS hangs, kill and retry immediately (no 10s sleep).
// each hung attempt costs 10 s, each real failure gets a 10 s backoff.
func GitPushRetry(repoDir, ownerRepo, branch string, maxRetry int) error {
	// HTTPS push had a 100% failure rate across two separate 90-attempt real
	// runs (0/180 total, every attempt a zero-byte "never connected" within the
	// 10s start window) while HTTPS clone/fetch on the exact same network kept
	// succeeding throughout. SSH (a different port, protocol and auth entirely)
	// was confirmed working on that same network and authenticated for this repo
	// before this was written. Prefer it; fall back to the old HTTPS path only if
	// no deploy key is configured here (e.g. a different machine that hasn't set
	// one up), so this never regresses an environment that relied on HTTPS push
	// actually working.
	keyHere := gitSSHFn()
	usingSSH := gitRouteStartSSH(keyHere)
	// 11/04 09:43-09:46 and 10:13-10:16: 17 and 14 SSH attempts (start timeouts and
	// "Permission denied (publickey)" for a key that worked before and after) while HTTPS
	// fetches of the same repo took 2 s. The push now alternates: after
	// gitPushSwitchAfter consecutive failures on one transport it tries the other, when
	// there is one (a deploy key for SSH, a token for HTTPS).
	tokenHere := gitTokenFn() != ""
	streak, denials := 0, 0
	route := func() (url, env string) {
		if usingSSH {
			return sshRemoteURL(ownerRepo), fmt.Sprintf("GIT_SSH_COMMAND=%q ", gitSSHCommand())
		}
		return CloneURL(ownerRepo), gitHTTPSEnv()
	}
	failed := func(attempt int) {
		gitRouteNote(usingSSH, false)
		if streak++; streak < gitPushSwitchAfter {
			return
		}
		if other := !usingSSH; (other && keyHere) || (!other && tokenHere) {
			usingSSH, streak = other, 0
			log.Printf("git_push: %d failures in a row — attempt %d goes over %s", gitPushSwitchAfter, attempt+1,
				map[bool]string{true: "SSH", false: "HTTPS"}[usingSSH])
		}
	}
	if floor := gitPushAttempts(); maxRetry < floor {
		maxRetry = floor // see gitPushAttempts: a zero-byte connection failure needs
		// more independent tries, not more patience within one — 20 was not enough
		// in a real run (20/20 failed)
	}
	log.Printf("git_push: %s using %s (%s)", branch, map[bool]string{true: "SSH", false: "HTTPS"}[usingSSH],
		map[bool]string{true: gitSSHKeyPath(), false: "token"}[usingSSH])
	for attempt := 1; attempt <= maxRetry; attempt++ {
		pushURL, sshEnv := route()
		// --progress forces git to emit "Counting objects...", "Writing objects..."
		// etc to stderr even though stdout/stderr are not a terminal. Without it a
		// push that is slow but succeeding prints NOTHING until it is completely
		// done (verified: 0 bytes at 300ms, vs 462 bytes of progress with
		// --progress at the same point) — so the "no output = hung" guard was
		// killing pushes that were actually working, not just ones that never
		// connected.
		pushCmd := fmt.Sprintf("cd %q && %sgit push --progress %q %s", repoDir, sshEnv, pushURL, branch)
		r := gitGuardFn(pushCmd, repoDir, gitStartWindow, gitPushMaxRun, gitPushStallTimeout, func(elapsed time.Duration, line string) {
			// this IS the live "it's connected and moving" signal the silent final
			// verdict couldn't give: proof that bytes are actually flowing, with real
			// content (percent complete, object counts), not just elapsed time
			log.Printf("git_push: attempt %d/%d in progress (%s elapsed): %s", attempt, maxRetry, elapsed.Round(time.Second), line)
		})
		if !r.Started {
			log.Printf("git_push: attempt %d/%d start timeout (%s, no progress output at all — likely never connected), retrying",
				attempt, maxRetry, gitStartWindow)
			failed(attempt)
			continue // no sleep — only waited the start window
		}
		if r.TimedOut {
			// it DID produce progress output (otherwise Started would be false),
			// so it connected and was moving — just too slowly to finish within
			// gitPushMaxRun. Worth a fresh retry (a new connection often does
			// better), but this is a different failure mode than "never
			// connected" and is logged as such.
			log.Printf("git_push: attempt %d/%d connected and made progress but did not finish within %s, retrying: %s",
				attempt, maxRetry, gitPushMaxRun, truncStr(lastProgressLine(r.Out), 160))
			failed(attempt)
			continue
		}
		result := r.Out
		// a rejected push prints "! [rejected] a -> a (non-fast-forward)": that line
		// contains "->" too, and used to be read as success. Retrying the same push
		// cannot change a rejection, so stop with the reason.
		if transient, why := gitPushServerSide(result); transient {
			gitRouteNote(usingSSH, true) // the transport worked; GitHub's side did not
			// 11/04 09:35-09:56 (a GitHub Git Operations incident): the pack was uploaded
			// ("Total 18 (delta 11)") and GitHub answered "! [remote rejected] … (Internal
			// Server Error)" / "(failure)". That is GitHub's state, not the branch's: the
			// same push went through minutes later. It was read as final, so plan.json was
			// not stored twice and a verified unit was counted as a failed push.
			wait := time.Duration(min(attempt, 4)) * 15 * time.Second
			log.Printf("git_push: attempt %d/%d: GitHub refused the update with a server-side error (%s) — the same push is retried in %s",
				attempt, maxRetry, why, wait)
			if attempt < maxRetry {
				time.Sleep(wait)
			}
			continue
		}
		if strings.Contains(result, "[rejected]") || strings.Contains(result, "failed to push some refs") ||
			strings.Contains(result, "non-fast-forward") {
			// the actual reason (the "! [rejected] ... (non-fast-forward)" line, any
			// "error:"/"hint:" lines) is near the END of git's output, after the
			// "Enumerating/Counting/Writing objects..." progress text that comes
			// first — truncating the START of the buffer (as the old code did) threw
			// away exactly the diagnostic part and kept only the progress noise.
			return fmt.Errorf("push of %s rejected by the remote — not retrying: %s", branch,
				truncStr(rejectionReason(result), 300))
		}
		// success indicators
		if strings.Contains(result, "->") || strings.Contains(result, "Everything up-to-date") || strings.Contains(result, "already exists") {
			gitRouteNote(usingSSH, true)
			if usingSSH {
				noteSSHKeyAccepted()
			}
			if denials > 0 {
				log.Printf("git_push: GitHub refused the deploy key %d time(s) in this push and accepted the same key at attempt %d — the refusals were GitHub-side", denials, attempt)
			}
			log.Printf("git_push: %s:%s ok (attempt %d, %s)", ownerRepo, branch, attempt, map[bool]string{true: "SSH", false: "HTTPS"}[usingSSH])
			return nil
		}
		if usingSSH && gitSSHDenied(result) {
			denials++
			log.Printf("git_push: attempt %d/%d: %s", attempt, maxRetry, sshDenialNote(result))
		} else {
			log.Printf("git_push: attempt %d/%d failed: %s", attempt, maxRetry, truncStr(result, 200))
		}
		if gitAuthFailure(result) && !usingSSH && keyHere {
			// the token is refused; the deploy key is a different credential
			log.Printf("git_push: the token was refused — back to SSH")
			usingSSH, streak = true, 0
			continue
		}
		if gitLocalFailure(result) {
			// nothing on the network can change this clone: 11/13 05:57:54 "not a git
			// repository" was retried 49 times over SSH and HTTPS before the run was stopped
			return fmt.Errorf("push of %s from %s cannot work (this clone, not the network) — not retrying: %s",
				branch, repoDir, truncStr(strings.TrimSpace(result), 200))
		}
		failed(attempt)
		if gitAuthFailure(result) {
			return fmt.Errorf("push rejected by GitHub (credentials invalid, expired, or without write access to %s) — not retrying: %s",
				ownerRepo, truncStr(strings.TrimSpace(result), 160))
		}
		if attempt < maxRetry {
			time.Sleep(10 * time.Second)
		}
	}
	return fmt.Errorf("push failed after %d attempts", maxRetry)
}

// CreateGitHubPR opens a pull request via the GitHub API. Returns PR URL or error.
func CreateGitHubPR(owner, repo, head, base, title, body string) (string, error) {
	token := GetGHToken()
	if token == "" {
		return "", fmt.Errorf("no GitHub token")
	}

	const maxAttempts = 10
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		jsonBody := fmt.Sprintf(`{"title":%q,"body":%q,"head":%q,"base":%q}`, title, body, head, base)
		cmd := fmt.Sprintf(`curl -s -w "\n%%{http_code}" -X POST `+
			`-H "Authorization: token %s" `+
			`-H "Accept: application/vnd.github.v3+json" `+
			`"https://api.github.com/repos/%s/%s/pulls" `+
			`-d '%s' 2>&1`, token, owner, repo, jsonBody)

		result, started := gitStartGuard(cmd, "/tmp")
		if !started {
			log.Printf("create_pr: attempt %d/%d start timeout (TLS), retrying", attempt, maxAttempts)
			continue
		}

		lines := strings.Split(strings.TrimSpace(result), "\n")
		httpCode := ""
		if len(lines) > 0 {
			httpCode = lines[len(lines)-1]
		}
		prBody := strings.Join(lines[:len(lines)-1], "\n")

		if httpCode == "201" {
			log.Printf("create_pr: %s/%s %s→%s: HTTP %s", owner, repo, head, base, httpCode)
			return prBody, nil
		}
		// 422 "already exists" is success; 422 "head invalid" means conv branch
		// didn't push — retry (the branch might land on a later attempt).
		if httpCode == "422" {
			if strings.Contains(prBody, "already exists") {
				log.Printf("create_pr: %s/%s %s→%s: HTTP 422 (already exists)", owner, repo, head, base)
				return prBody, nil
			}
			log.Printf("create_pr: attempt %d/%d HTTP 422 head invalid — conv branch may not have pushed, retrying",
				attempt, maxAttempts)
			if attempt < maxAttempts {
				time.Sleep(10 * time.Second)
			}
			continue
		}

		if httpCode == "401" {
			return "", fmt.Errorf("create PR rejected by GitHub (HTTP 401: token invalid or expired) — not retrying: %s", truncStr(prBody, 160))
		}
		log.Printf("create_pr: attempt %d/%d got HTTP %s, retrying", attempt, maxAttempts, httpCode)
		if attempt < maxAttempts {
			time.Sleep(10 * time.Second)
		}
	}
	return "", fmt.Errorf("PR creation failed after %d attempts", maxAttempts)
}

func truncStr(s string, n int) string {
	s = redactSecrets(s)
	if len(s) <= n {
		return s
	}
	// at the start of a character: 11/26 10:04:32 the log's gate text ended "check \xe2..."
	// where it cut a "—" in two
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "..."
}

// devUnitCloneDir: the clone of devRepo a unit's attempt works from — its checkouts, the
// workspaces its verifications assemble, its pushes. It is made from the kernel's clone
// (devRepoLocalDir) with git clone --shared, which copies no object, and fetches and pushes
// where that clone does. Units that run side by side (dev_schedule.go) each move their own
// checkout; until 11/19 every attempt checked out and pushed from the one clone.
func devUnitCloneDir(devRepo, unitID string) (string, error) {
	main, err := devRepoLocalDir(devRepo)
	if err != nil {
		return "", err
	}
	dir := main + "_" + unitID
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		return dir, nil
	}
	os.RemoveAll(dir)
	if out, err := exec.Command("git", "clone", "-q", "--shared", main, dir).CombinedOutput(); err != nil {
		return "", fmt.Errorf("clone of %s for unit %s: %v: %s", devRepo, unitID, err, truncStr(strings.TrimSpace(string(out)), 200))
	}
	url, err := exec.Command("git", "-C", main, "remote", "get-url", "origin").Output()
	if err != nil {
		return "", fmt.Errorf("origin of %s: %v", main, err)
	}
	if out, err := exec.Command("git", "-C", dir, "remote", "set-url", "origin", strings.TrimSpace(string(url))).CombinedOutput(); err != nil {
		return "", fmt.Errorf("origin of %s: %v: %s", dir, err, out)
	}
	return dir, nil
}
