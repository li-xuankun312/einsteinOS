package kernel

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 12/10 06:49:10 to 06:49:41 each repository's size was asked once, by one route, and each ended
// in a TLS handshake timeout: the size is asked by each route until one answers, and when none
// does every route's failure is said
func TestARepositorysSizeIsAskedByEachRoute(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/ggml-org/llama.cpp" {
			w.Write([]byte(`{"size": 4096}`))
			return
		}
		w.WriteHeader(404)
	}))
	old := evalSizeURLFmt
	evalSizeURLFmt = srv.URL + "/repos/%s/%s"
	t.Cleanup(func() { evalSizeURLFmt = old })
	if kib, err := evalSizeFn("ggml-org", "llama.cpp"); err != nil || kib != 4096 {
		t.Fatalf("%d %v", kib, err)
	}
	_, err := evalSizeFn("nobody", "none")
	if err == nil || !strings.Contains(err.Error(), "directly: GitHub answered 404") {
		t.Fatalf("%v", err)
	}
	srv.Close()
	if _, err := evalSizeBy("ggml-org", "llama.cpp", ""); err == nil {
		t.Fatal("a route that does not answer is an error")
	}
}
