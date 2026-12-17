package kernel

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func diagGitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

// the push goes to a local bare repository instead of GitHub
func withLocalRemote(t *testing.T) (bare string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	bare = filepath.Join(t.TempDir(), "remote.git")
	diagGitOut(t, t.TempDir(), "init", "-q", "--bare", bare)
	old := diagPush
	t.Cleanup(func() { diagPush = old })
	diagPush = func(dir, ownerRepo, branch string, maxRetry int) error {
		c := exec.Command("git", "push", "-q", bare, branch)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Logf("push: %s", out)
			return err
		}
		return nil
	}
	return bare
}

func TestPublishDiagPushesAnOrphanBranchWithOnlyTheRecord(t *testing.T) {
	bare := withLocalRemote(t)
	old := knownSecretValuesFn
	defer func() { knownSecretValuesFn = old }()
	knownSecretValuesFn = func() []string { return []string{"AXLE-SESSION-VALUE-123456"} }
	rec := sampleDiag("[Error] {\"type\":\"overloaded_error\"} AXLE-SESSION-VALUE-123456", "Continue now")
	branch := DiagBranchName()
	if err := PublishDiag("o/r", branch, rec); err != nil {
		t.Fatal(err)
	}
	files := strings.Fields(diagGitOut(t, bare, "ls-tree", "-r", "--name-only", branch))
	if len(files) != 1 || files[0] != ".einsteinOS/diag/20261116-120739-f1cac064.json" {
		t.Fatalf("files: %v", files)
	}
	if parents := strings.TrimSpace(diagGitOut(t, bare, "log", "-1", "--format=%P", branch)); parents != "" {
		t.Fatalf("not an orphan commit: parents %q", parents)
	}
	var got DiagRecord
	if err := json.Unmarshal([]byte(diagGitOut(t, bare, "show", branch+":"+files[0])), &got); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Text, "overloaded_error") || strings.Contains(got.Text, "AXLE-SESSION-VALUE-123456") ||
		got.ConvID != rec.ConvID || got.Request.Kind != "continue" || got.Request.Prompt != "Continue now" {
		t.Fatalf("%+v", got)
	}
}

func TestPublishDiagKeepsTheLocalRecordWhenThePushFails(t *testing.T) {
	withLocalRemote(t)
	diagPush = func(dir, ownerRepo, branch string, maxRetry int) error { return os.ErrDeadlineExceeded }
	branch := DiagBranchName()
	err := PublishDiag("o/r", branch, sampleDiag("[API Error] 502", "p"))
	if err == nil {
		t.Fatal("no error")
	}
	path := filepath.Join(os.TempDir(), "einsteinos_diag", strings.ReplaceAll(branch, "/", "_")+".json")
	defer os.Remove(path)
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("the error does not say where the record is: %v", err)
	}
	if b, rerr := os.ReadFile(path); rerr != nil || !strings.Contains(string(b), "502") {
		t.Fatalf("local record: %v %q", rerr, b)
	}
}

// the record must never be made in the clone the kernel's other git work shares
func TestPublishDiagDoesNotTouchTheSharedClone(t *testing.T) {
	withLocalRemote(t)
	old := devRepoLocalDirHook
	defer func() { devRepoLocalDirHook = old }()
	devRepoLocalDirHook = func(string) (string, error) {
		t.Fatal("PublishDiag asked for the shared clone")
		return "", nil
	}
	if err := PublishDiag("o/r", DiagBranchName(), sampleDiag("x", "y")); err != nil {
		t.Fatal(err)
	}
}

func TestPublishDiagWithoutARepositoryKeepsTheRecordLocally(t *testing.T) {
	branch := DiagBranchName()
	err := PublishDiag("", branch, sampleDiag("x", "y"))
	defer os.Remove(filepath.Join(os.TempDir(), "einsteinos_diag", strings.ReplaceAll(branch, "/", "_")+".json"))
	if err == nil || !strings.Contains(err.Error(), "no repository") {
		t.Fatalf("%v", err)
	}
}

// a long text is cut once: one marker, and the count in it is the bytes that were left out
func TestPublishDiagCutsALongTextOnce(t *testing.T) {
	bare := withLocalRemote(t)
	long := strings.Repeat("x", 100<<10) + "THE-END"
	branch := DiagBranchName()
	if err := PublishDiag("o/r", branch, sampleDiag(long, "p")); err != nil {
		t.Fatal(err)
	}
	files := strings.Fields(diagGitOut(t, bare, "ls-tree", "-r", "--name-only", branch))
	var got DiagRecord
	if err := json.Unmarshal([]byte(diagGitOut(t, bare, "show", branch+":"+files[0])), &got); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(got.Text, "bytes left out"); n != 1 {
		t.Fatalf("%d markers in the text of the pushed record", n)
	}
	m := regexp.MustCompile(`\[(\d+) bytes left out\]`).FindStringSubmatch(got.Text)
	if m == nil || m[1] != strconv.Itoa(len(long)-diagTextHead-diagTextTail) {
		t.Fatalf("marker %v, want %d bytes left out", m, len(long)-diagTextHead-diagTextTail)
	}
	local := filepath.Join(os.TempDir(), "einsteinos_diag", strings.ReplaceAll(branch, "/", "_")+".json")
	defer os.Remove(local)
}

// 12/03 06:44 the person took the refused first message of dev_fix_17, 80362 bytes, from the
// conversation's page to try its words one by one: a record of a refused message keeps the
// message whole beside it, on the branch and on this machine, secrets redacted, nothing cut
func TestARefusedMessageIsKeptWholeBesideItsRecord(t *testing.T) {
	bare := withLocalRemote(t)
	old := knownSecretValuesFn
	defer func() { knownSecretValuesFn = old }()
	knownSecretValuesFn = func() []string { return []string{"AXLE-SESSION-VALUE-123456"} }
	msg := "G&PUs: 0,1,2,3\n" + strings.Repeat("a line of the message\n", 3000) + "cookie AXLE-SESSION-VALUE-123456\nthe end\n"
	rec := sampleDiag("stop_reason refusal, category frontier_llm", msg)
	rec.Exit = "refusal"
	rec.MessageWhole = msg
	branch := DiagBranchName()
	if err := PublishDiag("o/r", branch, rec); err != nil {
		t.Fatal(err)
	}
	files := strings.Fields(diagGitOut(t, bare, "ls-tree", "-r", "--name-only", branch))
	if len(files) != 2 || files[1] != ".einsteinOS/diag/20261116-120739-f1cac064.message.md" {
		t.Fatalf("files: %v", files)
	}
	got := diagGitOut(t, bare, "show", branch+":"+files[1])
	if !strings.HasPrefix(got, "G&PUs: 0,1,2,3\n") || !strings.HasSuffix(got, "the end\n") || strings.Contains(got, "AXLE-SESSION-VALUE-123456") || len(got) < 3000*22 {
		t.Fatalf("%d bytes: %q…", len(got), got[:80])
	}
	local, err := SaveDiagLocal(branch, rec)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(strings.TrimSuffix(local, ".json") + ".message.md"); err != nil || !strings.HasSuffix(string(b), "the end\n") {
		t.Fatalf("local: %v", err)
	}
}
