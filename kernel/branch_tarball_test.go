package kernel

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// 12/10 14:06:04–14:13:54 every fetch of the whole dev repository (695 branches) was killed with
// no output after 10 s, and the branch could not be read. A branch's files come from one archive
// of it, fetched in one request and unpacked here; the clone is read only when no archive can be.
func TestABranchIsReadFromOneArchiveOfIt(t *testing.T) {
	var body bytes.Buffer
	gz := gzip.NewWriter(&body)
	tw := tar.NewWriter(gz)
	for name, text := range map[string]string{
		"zeng-bin3123-baloon-682ffe3/.einsteinOS/port/pcd027bc02f.tsv": "src/kernels/cuda/bf16_gemv.cu\tTHREADS\tsrc/kernels/gpu/gemv_bf16.cu\tTHREADS\n",
		"zeng-bin3123-baloon-682ffe3/src/kernels/gpu/gemv_bf16.cu":     "constexpr int GEMV_THREADS = 256;\n",
	} {
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(text)), Typeflag: tar.TypeReg})
		tw.Write([]byte(text))
	}
	tw.Close()
	gz.Close()
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path)
		if r.URL.Path != "/zeng-bin3123/baloon/einsteinOS/dev-c880662efd" {
			http.NotFound(w, r)
			return
		}
		w.Write(body.Bytes())
	}))
	defer srv.Close()
	old := branchTarballURLFmt
	branchTarballURLFmt = srv.URL + "/%[1]s/%[2]s"
	defer func() { branchTarballURLFmt = old }()
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "")

	cloned := false
	clone := func() (string, error) { cloned = true; return "", os.ErrNotExist }
	tree, err := branchTree("zeng-bin3123/baloon", "einsteinOS/dev-c880662efd", clone)
	if err != nil {
		t.Fatalf("branchTree: %v (asked %v)", err, asked)
	}
	defer os.RemoveAll(tree)
	if cloned {
		t.Fatal("the clone was asked for though the archive was fetched")
	}
	b, err := os.ReadFile(filepath.Join(tree, "src/kernels/gpu/gemv_bf16.cu"))
	if err != nil || string(b) != "constexpr int GEMV_THREADS = 256;\n" {
		t.Fatalf("the branch's file from the archive: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(tree, ".complete")); err == nil {
		t.Fatal("the unpack's mark is not one of the branch's files")
	}
	// no archive of the branch: the clone is read
	if _, err := branchTree("zeng-bin3123/baloon", "einsteinOS/no-such-branch", clone); err == nil || !cloned {
		t.Fatalf("no archive: the clone is asked for (cloned=%v, err=%v)", cloned, err)
	}
}
