package claudeweb

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// 12/22 20:07: a read of a conversation with a browser's headers was answered 200, without 403
func TestEveryRequestCarriesTheHeadersOfTheSitesPage(t *testing.T) {
	var got http.Header
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, path = r.Header.Clone(), r.URL.Path
		if r.Header.Get("sec-fetch-site") == "" || r.Header.Get("User-Agent") != browserUA {
			w.WriteHeader(403)
			w.Write([]byte("<title>Just a moment...</title>"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"uuid":"80c879a0-6e31-42d5-8f09-337195262303","chat_messages":[]}`))
	}))
	defer srv.Close()
	c := NewClient(ClientConfig{BaseURL: srv.URL, OrgID: "80008ad8-c3c8-4f47-b1a1-ca77c382bff2", Cookie: "k=v"})
	if _, err := c.DownloadConversationRaw("80c879a0-6e31-42d5-8f09-337195262303"); err != nil {
		t.Fatalf("read: %v (path %s, headers %v)", err, path, got)
	}
	if r := got.Get("Referer"); r != srv.URL+"/chat/80c879a0-6e31-42d5-8f09-337195262303" {
		t.Fatalf("Referer %q", r)
	}
	if got.Get("Cookie") == "" || got.Get("Content-Type") != "application/json" {
		t.Fatalf("the request's own headers: %v", got)
	}
	// once only
	if hc := withBrowserHeaders(c.httpClient); hc != c.httpClient {
		t.Fatalf("wrapped twice")
	}
}
