package kernel

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// 12/11 08:37:23 the integration unit's review, with no conversation of the attempt to read and
// no clone of its own, answered FAIL for the dev repo not being there. The review is given the
// unit's files as the branch holds them — and not a file a later commit of the unit removed.
func TestAReviewIsGivenTheUnitsFilesOnTheBranch(t *testing.T) {
	const branch = "einsteinOS/dev-c880662efd"
	remote, dir := t.TempDir(), t.TempDir()
	git := func(d string, a ...string) {
		c := exec.Command("git", append([]string{"-C", d}, a...)...)
		c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", a, out)
		}
	}
	write := func(f, text string) {
		os.MkdirAll(filepath.Dir(filepath.Join(remote, f)), 0o755)
		os.WriteFile(filepath.Join(remote, f), []byte(text), 0o644)
	}
	git(remote, "init", "-q", "-b", branch)
	write("src/driver/generate_cli.cpp", "int main() { return 0; }\n")
	write("src/old.cu", "gone later\n")
	write("README.md", "not the unit's\n")
	git(remote, "add", "-A")
	git(remote, "commit", "-qm", "unit uintegration01529aaa82b9: the driver")
	os.Remove(filepath.Join(remote, "src/old.cu"))
	git(remote, "commit", "-qam", "unit uintegration01529aaa82b9: old.cu removed")
	git(dir, "clone", "-q", "-b", branch, remote, ".")

	f, n, ok := reviewTreeArchive(dir, branch, "uintegration01529aaa82b9")
	if !ok || n != 2 {
		t.Fatalf("archive: ok=%v n=%d", ok, n)
	}
	gz, err := gzip.NewReader(bytes.NewReader(f.Data))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			names[h.Name] = true
		}
	}
	if !names["src/driver/generate_cli.cpp"] || names["src/old.cu"] {
		t.Fatalf("files in the archive: %v", names)
	}
	noteReviewTree("uintegration01529aaa82b9", f)
	if _, ok := takeReviewTree("uintegration01529aaa82b9"); !ok {
		t.Fatal("the archive noted for the review")
	}
	if _, ok := takeReviewTree("uintegration01529aaa82b9"); ok {
		t.Fatal("given once")
	}
}
