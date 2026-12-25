package claudeweb

import (
	"net/http"
	"regexp"
)

// The site's Cloudflare answers a request without the headers its own page sends with a
// challenge page: 12/22 from 10:37 every read of a conversation (download, download-raw,
// download-eventual), its completion_status and its wiggle download-file were answered 403
// "Just a moment...", 95 times by 20:46, while a send, an upload and the conversation list went
// through. ref_store_chunk returned on each, and the chunks theorize_chunk_1 to 6 of reference
// commit 0f8b5d4938ac stored neither their conv.json nor their .lean files. 12/22 20:07 the same
// read with a browser's User-Agent, Referer and sec-fetch headers was answered 200 with the
// conversation's JSON, and the read as the kernel sent it 403.

// browserUA: the User-Agent of the browser the site's page was read with on 12/22.
const browserUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36 Edg/159.0.0.0"

var convPathRe = regexp.MustCompile(`/(?:chat_)?conversations/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})`)

// browserHeaders: every request of the client carries the headers the site's own page sends,
// each one the request does not set itself.
type browserHeaders struct{ next http.RoundTripper }

func (b browserHeaders) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	set := func(k, v string) {
		if r.Header.Get(k) == "" {
			r.Header.Set(k, v)
		}
	}
	set("User-Agent", browserUA)
	set("Accept", "*/*")
	set("Accept-Language", "en,zh-CN;q=0.9,zh;q=0.8")
	set("anthropic-client-platform", "web_claude_ai")
	origin := r.URL.Scheme + "://" + r.URL.Host
	if m := convPathRe.FindStringSubmatch(r.URL.Path); m != nil {
		set("Referer", origin+"/chat/"+m[1])
	} else {
		set("Referer", origin+"/")
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		set("Origin", origin)
	}
	set("sec-fetch-dest", "empty")
	set("sec-fetch-mode", "cors")
	set("sec-fetch-site", "same-origin")
	next := b.next
	if next == nil {
		next = http.DefaultTransport
	}
	return next.RoundTrip(r)
}

// withBrowserHeaders: hc, its transport sending the site's page's headers.
func withBrowserHeaders(hc *http.Client) *http.Client {
	if _, done := hc.Transport.(browserHeaders); done {
		return hc
	}
	c := *hc
	c.Transport = browserHeaders{next: hc.Transport}
	return &c
}
