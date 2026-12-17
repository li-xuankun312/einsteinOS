package claudeweb

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// 12/02 19:10:04 the account's quota was spent until 12/07 13:00 and the run slept 105h49m with a
// second account at hand: a conversation is created on an account whose quota is not spent, read
// from the accounts file when one is spent; each conversation keeps its account for its
// completions, downloads, uploads and status, across a restart; the quota is the kernel's to wait
// for only when every account's is spent
func TestEachConversationKeepsTheAccountItWasCreatedOn(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	reset := time.Now().Add(100 * time.Hour).In(cst).Format("2006-01-02 15:04:05")
	var mu sync.Mutex
	seen := map[string]string{} // path -> cookie
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.Method+" "+r.URL.Path] = r.Header.Get("Cookie")
		mu.Unlock()
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/chat_conversations"):
			org := strings.Split(r.URL.Path, "/")[3]
			io.WriteString(w, `{"uuid":"conv-`+org+`"}`)
		case strings.HasSuffix(r.URL.Path, "/completion") && strings.Contains(r.URL.Path, "/orgA/"):
			w.WriteHeader(429)
			io.WriteString(w, `{"error":{"message":"当前车队模型【claude-sonnet-4-6-medium-thinking】提问次数已达上限，请 `+reset+` 后重试或换车使用。"}}`)
		default:
			io.WriteString(w, `{}`)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	accounts, binds := filepath.Join(dir, "accounts"), filepath.Join(dir, "binds.json")
	oldWin := apiWin
	apiWin = newAPIWindow(1000, time.Minute)
	t.Cleanup(func() { apiWin = oldWin })

	old := allAccounts
	allAccounts = &webAccounts{conv: map[string]string{}}
	t.Cleanup(func() { allAccounts = old })
	c := NewClient(ClientConfig{BaseURL: srv.URL, OrgID: "orgA", Cookie: "a=1"})
	SetAccountsFile(accounts, binds)
	a, err := c.CreateConversation("x", "m")
	if err != nil || a != "conv-orgA" {
		t.Fatalf("%q %v", a, err)
	}
	// the second account is written while the kernel runs, and A's quota is spent
	os.WriteFile(accounts, []byte("export CLAUDE_WEB_BASE_URL='"+srv.URL+"'\nexport CLAUDE_WEB_MODEL='claude-sonnet-4-6'\nexport CLAUDE_WEB_EFFORT='medium'\nexport CLAUDE_WEB_COOKIE='b=2; x=y'\nexport CLAUDE_WEB_ORG_ID='orgB'\n\n\n\ngoogle web\n"), 0o600)
	// what Completion does on the proxy's refusal naming the reset (its retries sleep for real)
	if all := c.acc.spend("orgA", "", time.Now().Add(100*time.Hour)); !all.IsZero() {
		t.Fatalf("orgB unread: %v", all)
	}
	b, err := c.CreateConversation("y", "m")
	if err != nil || b != "conv-orgB" {
		t.Fatalf("the next conversation: %q %v", b, err)
	}
	// each conversation's requests are its own account's
	c.DownloadConversationRaw(a)
	c.UploadFile(b, "f.md", []byte("x"))
	mu.Lock()
	if seen["GET /api/organizations/orgA/chat_conversations/conv-orgA"] != "a=1" || seen["POST /api/organizations/orgB/conversations/conv-orgB/wiggle/upload-file"] != "b=2; x=y" {
		t.Fatalf("%q", seen)
	}
	mu.Unlock()
	// another client of the process — the kernel makes one per conversation — sends b as orgB
	if _, org, _ := NewClient(ClientConfig{BaseURL: srv.URL, OrgID: "orgA", Cookie: "a=1"}).account(b); org != "orgB" {
		t.Fatalf("another client: %s", org)
	}
	// after a restart the binding is read back
	allAccounts = &webAccounts{conv: map[string]string{}}
	c2 := NewClient(ClientConfig{BaseURL: srv.URL, OrgID: "orgA", Cookie: "a=1"})
	SetAccountsFile(accounts, binds)
	if _, org, cookie := c2.account(b); org != "orgB" || cookie != "b=2; x=y" {
		t.Fatalf("after a restart: %s %s", org, cookie)
	}
	// with one account's quota spent the kernel's quota is not spent; with both, it is
	if all := c.acc.spend("orgA", "", time.Now().Add(time.Hour)); !all.IsZero() {
		t.Fatalf("one account spent: %v", all)
	}
	if all := c.acc.spend("orgB", "", time.Now().Add(2*time.Hour)); all.IsZero() {
		t.Fatalf("every account spent and the kernel told nothing")
	}
}

// the accounts as the person keeps them — export blocks with a name between — are read whole, a
// base URL holding for the accounts after it, the run's model and effort passed over; and the
// accounts take turns: A spent goes to B, B spent goes back to A once A's reset has come
func TestTheAccountsAreReadAsExportedAndTakeTurns(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "accounts")
	os.WriteFile(f, []byte(`export CLAUDE_WEB_BASE_URL='https://c.zd878.club'
export CLAUDE_WEB_MODEL='claude-sonnet-4-6'
export CLAUDE_WEB_EFFORT='medium'
export CLAUDE_WEB_COOKIE='_ga=GA1; lastActiveOrg=2e4d; signin-locale=zh-Hans'
export CLAUDE_WEB_ORG_ID='2e4d1343-9f2f-489b-8c12-fd57f855cb4b'



google web


export CLAUDE_WEB_COOKIE="share-session=18ak; cf_clearance=CnYK"
export CLAUDE_WEB_ORG_ID='bec48565-6af3-4fda-ae9b-24e51088ab93'
`), 0o600)
	got := readAccountsFile(f)
	want := []webAccount{
		{org: "2e4d1343-9f2f-489b-8c12-fd57f855cb4b", cookie: "_ga=GA1; lastActiveOrg=2e4d; signin-locale=zh-Hans", base: "https://c.zd878.club", model: "claude-sonnet-4-6"},
		{org: "bec48565-6af3-4fda-ae9b-24e51088ab93", cookie: "share-session=18ak; cf_clearance=CnYK", base: "https://c.zd878.club", model: "claude-sonnet-4-6"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	old := allAccounts
	allAccounts = &webAccounts{conv: map[string]string{}}
	t.Cleanup(func() { allAccounts = old })
	newWebAccounts("bec48565-6af3-4fda-ae9b-24e51088ab93", "env")
	SetAccountsFile(f, "")
	a := allAccounts
	if len(a.list) != 2 || a.list[0].cookie != "share-session=18ak; cf_clearance=CnYK" {
		t.Fatalf("the exported account is the file's once: %+v", a.list)
	}
	// A spent: B; B spent too: whichever comes back first; A's reset past: A again
	a.spend(a.list[0].org, "", time.Now().Add(time.Hour))
	if _, org, _, _ := a.forNew(); org != a.list[1].org {
		t.Fatalf("A spent: %s", org)
	}
	if all := a.spend(a.list[1].org, "", time.Now().Add(2*time.Hour)); all.IsZero() {
		t.Fatalf("both spent")
	}
	if _, org, _, _ := a.forNew(); org != a.list[0].org {
		t.Fatalf("both spent, A back first: %s", org)
	}
	a.list[0].spent = nil
	if _, org, _, _ := a.forNew(); org != a.list[0].org {
		t.Fatalf("A's reset past: %s", org)
	}
}

// 12/03 00:29:28 part 59938fcc slept 3h0m31s in account 234960c9 while 36fe9383 had quota: a
// conversation whose account is spent ends at once when another account has quota, and the
// next conversation goes to that account
func TestAConversationOfASpentAccountEndsWhenAnotherHasQuota(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	reset := time.Now().Add(3 * time.Hour).In(cst).Format("2006-01-02 15:04:05")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/chat_conversations"):
			io.WriteString(w, `{"uuid":"conv-`+strings.Split(r.URL.Path, "/")[3]+`"}`)
		case strings.HasSuffix(r.URL.Path, "/completion"):
			w.WriteHeader(429)
			io.WriteString(w, `{"error":{"message":"当前车队模型【claude-sonnet-4-6-medium-thinking】提问次数已达上限，请 `+reset+` 后重试或换车使用。"}}`)
		default:
			io.WriteString(w, `{}`)
		}
	}))
	defer srv.Close()
	old := allAccounts
	allAccounts = &webAccounts{conv: map[string]string{}}
	t.Cleanup(func() { allAccounts = old })
	oldWin := apiWin
	apiWin = newAPIWindow(1000, time.Minute)
	t.Cleanup(func() { apiWin = oldWin })
	f := filepath.Join(t.TempDir(), "accounts")
	os.WriteFile(f, []byte("export CLAUDE_WEB_COOKIE='a=1'\nexport CLAUDE_WEB_ORG_ID='orgA'\nexport CLAUDE_WEB_COOKIE='b=2'\nexport CLAUDE_WEB_ORG_ID='orgB'\n"), 0o600)
	c := NewClient(ClientConfig{BaseURL: srv.URL, OrgID: "orgA", Cookie: "a=1"})
	SetAccountsFile(f, "")
	a, _ := c.CreateConversation("x", "m")
	done := make(chan error, 1)
	go func() { _, err := c.Completion(a, &CompletionRequest{}); done <- err }()
	select {
	case err := <-done:
		var spent *AccountSpentError
		if !errors.As(err, &spent) || spent.Org != "orgA" || spent.Wait < 2*time.Hour {
			t.Fatalf("%v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("the conversation waited for its account")
	}
	if b, _ := c.CreateConversation("y", "m"); b != "conv-orgB" {
		t.Fatalf("the next conversation: %s", b)
	}
}

// 12/03 01:07:19 the poll of 5f964d88 was answered with a page, "invalid character '<'": a
// conversation whose account is not kept is read from each account until one answers JSON,
// which is then kept; an answer that is a page is said with its status, type and title, and
// is never returned as the conversation
func TestAConversationIsReadFromTheAccountThatHasIt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/orgB/") && r.Header.Get("Cookie") == "b=2" {
			io.WriteString(w, `{"model":"m","chat_messages":[{"sender":"assistant","content":[{"type":"text","text":"hi"}]}]}`)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, "<!DOCTYPE html><html><head><title>登录 - 车队</title></head><body></body></html>")
	}))
	defer srv.Close()
	old := allAccounts
	allAccounts = &webAccounts{conv: map[string]string{}}
	t.Cleanup(func() { allAccounts = old })
	f := filepath.Join(t.TempDir(), "accounts")
	os.WriteFile(f, []byte("export CLAUDE_WEB_COOKIE='b=2'\nexport CLAUDE_WEB_ORG_ID='orgB'\n"), 0o600)
	c := NewClient(ClientConfig{BaseURL: srv.URL, OrgID: "orgA", Cookie: "a=1"})
	SetAccountsFile(f, "")
	raw, err := c.DownloadConversationEventual("5f964d88-old")
	if err != nil || !strings.Contains(string(raw), "chat_messages") {
		t.Fatalf("%q %v", raw, err)
	}
	if _, org, _ := c.account("5f964d88-old"); org != "orgB" {
		t.Fatalf("not kept: %s", org)
	}
	// a conversation kept in orgA whose answer is a page
	allAccounts.bind("aaaa1111-x", "orgA")
	if text, err := c.DownloadConversation("aaaa1111-x"); err == nil || text != "" ||
		!strings.Contains(err.Error(), "download aaaa1111 in account orgA: status 200, text/html; charset=utf-8, not JSON: \"<title>登录 - 车队\"") {
		t.Fatalf("%q %v", text, err)
	}
}

// the account switched between runs: a conversation of the second account, its account not kept,
// is continued, stopped and uploaded to with the second account's organization and cookie — the
// first's has no right to it
func TestAnUnkeptConversationIsSentWithTheAccountThatHasIt(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.Method+" "+r.URL.Path] = r.Header.Get("Cookie")
		mu.Unlock()
		if r.Method == http.MethodGet && !(strings.Contains(r.URL.Path, "/orgB/") && r.Header.Get("Cookie") == "b=2") {
			io.WriteString(w, "<html><title>登录</title></html>")
			return
		}
		io.WriteString(w, `{"chat_messages":[]}`)
	}))
	defer srv.Close()
	old := allAccounts
	allAccounts = &webAccounts{conv: map[string]string{}}
	t.Cleanup(func() { allAccounts = old })
	f := filepath.Join(t.TempDir(), "accounts")
	os.WriteFile(f, []byte("export CLAUDE_WEB_COOKIE='b=2'\nexport CLAUDE_WEB_ORG_ID='orgB'\n"), 0o600)
	c := NewClient(ClientConfig{BaseURL: srv.URL, OrgID: "orgA", Cookie: "a=1"})
	SetAccountsFile(f, "")
	c.StopResponse("cccc2222-old")
	c.UploadFile("cccc2222-old", "f.md", []byte("x"))
	mu.Lock()
	defer mu.Unlock()
	if seen["POST /api/organizations/orgB/chat_conversations/cccc2222-old/stop_response"] != "b=2" ||
		seen["POST /api/organizations/orgB/conversations/cccc2222-old/wiggle/upload-file"] != "b=2" {
		t.Fatalf("%q", seen)
	}
	for k := range seen {
		if strings.HasPrefix(k, "POST /api/organizations/orgA/") {
			t.Fatalf("sent with the account that has no right to it: %s", k)
		}
	}
}

// a conversation is created by its first send, its id made here (RunConversation): that send goes
// to the account new conversations are started on — not the first account always, and with no
// account asked whether it has the conversation — and the conversation is kept as that account's
func TestTheSendCreatingAConversationGoesToTheTurnsAccount(t *testing.T) {
	var mu sync.Mutex
	var gets int
	posts := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		if r.Method == http.MethodGet {
			gets++
		} else {
			posts[r.URL.Path] = r.Header.Get("Cookie")
		}
		mu.Unlock()
		io.WriteString(w, "event: message_stop\ndata: {}\n\n")
	}))
	defer srv.Close()
	old := allAccounts
	allAccounts = &webAccounts{conv: map[string]string{}}
	t.Cleanup(func() { allAccounts = old })
	oldWin := apiWin
	apiWin = newAPIWindow(1000, time.Minute)
	t.Cleanup(func() { apiWin = oldWin })
	f := filepath.Join(t.TempDir(), "accounts")
	os.WriteFile(f, []byte("export CLAUDE_WEB_COOKIE='b=2'\nexport CLAUDE_WEB_ORG_ID='orgB'\n"), 0o600)
	c := NewClient(ClientConfig{BaseURL: srv.URL, OrgID: "orgA", Cookie: "a=1"})
	SetAccountsFile(f, "")
	allAccounts.spend("orgA", "", time.Now().Add(3*time.Hour))
	id := "11112222-new"
	body, err := c.Completion(id, &CompletionRequest{Prompt: "x", CreateConversationParams: &CreateConversationParams{Model: "m"}})
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, body)
	body.Close()
	mu.Lock()
	defer mu.Unlock()
	if posts["/api/organizations/orgB/chat_conversations/11112222-new/completion"] != "b=2" || gets != 0 {
		t.Fatalf("%q gets=%d", posts, gets)
	}
	if _, org, _ := c.account(id); org != "orgB" {
		t.Fatalf("kept as %s", org)
	}
}

// the other account's quota window is started by one question at the start, in a conversation of
// its own; the first account is not asked, and the kernel's conversations go on to the first
func TestEachAccountButTheFirstIsAskedOnceToStartItsWindow(t *testing.T) {
	asked := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/completion") {
			b, _ := io.ReadAll(r.Body)
			if strings.Contains(string(b), `"create_conversation_params"`) {
				asked <- strings.Split(r.URL.Path, "/")[3] + " " + r.Header.Get("Cookie")
			}
		}
		io.WriteString(w, "event: message_stop\ndata: {}\n\n")
	}))
	defer srv.Close()
	old := allAccounts
	allAccounts = &webAccounts{conv: map[string]string{}}
	t.Cleanup(func() { allAccounts = old })
	oldWin := apiWin
	apiWin = newAPIWindow(1000, time.Minute)
	t.Cleanup(func() { apiWin = oldWin })
	f := filepath.Join(t.TempDir(), "accounts")
	os.WriteFile(f, []byte("export CLAUDE_WEB_COOKIE='a=1'\nexport CLAUDE_WEB_ORG_ID='orgA'\nexport CLAUDE_WEB_COOKIE='b=2'\nexport CLAUDE_WEB_ORG_ID='orgB'\n"), 0o600)
	c := NewClient(ClientConfig{BaseURL: srv.URL, OrgID: "orgA", Cookie: "a=1"})
	SetAccountsFile(f, "")
	c.StartAccountClocks("m", "medium")
	select {
	case got := <-asked:
		if got != "orgB b=2" {
			t.Fatalf("asked %s", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("the other account was not asked")
	}
	select {
	case got := <-asked:
		t.Fatalf("asked again: %s", got)
	case <-time.After(300 * time.Millisecond):
	}
	if _, org, _, _ := allAccounts.forNew(); org != "orgA" {
		t.Fatalf("the kernel's next conversation goes to %s", org)
	}
}

// the accounts file edited while the run goes on: an account put in is taken for the next
// conversation, one taken out starts no new conversation while its own conversations keep it, a
// half-written (empty) file changes nothing, and the run's own account is never dropped
func TestTheAccountsFileEditedWhileRunning(t *testing.T) {
	old := allAccounts
	allAccounts = &webAccounts{conv: map[string]string{}}
	t.Cleanup(func() { allAccounts = old })
	f := filepath.Join(t.TempDir(), "accounts")
	put := func(s string) { os.WriteFile(f, []byte(s), 0o600) }
	put("export CLAUDE_WEB_COOKIE='b=2'\nexport CLAUDE_WEB_ORG_ID='orgB'\n")
	c := NewClient(ClientConfig{BaseURL: "http://x", OrgID: "orgA", Cookie: "a=1"})
	SetAccountsFile(f, "")
	a := allAccounts
	a.bind("conv-of-b", "orgB")
	a.spend("orgA", "", time.Now().Add(3*time.Hour))
	a.spend("orgB", "", time.Now().Add(4*time.Minute))
	// B taken out, C put in: the next conversation goes to C
	put("google web\nexport CLAUDE_WEB_COOKIE='c=3'\nexport CLAUDE_WEB_ORG_ID='orgC'\n")
	if _, org, _, _ := a.forNew(); org != "orgC" {
		t.Fatalf("after the edit: %s", org)
	}
	if _, org, cookie := c.account("conv-of-b"); org != "orgB" || cookie != "b=2" {
		t.Fatalf("B's conversation: %s %s", org, cookie)
	}
	// C spent too, B out of the file: no new conversation goes to B even though its reset is first
	a.spend("orgC", "", time.Now().Add(2*time.Hour))
	if _, org, _, _ := a.forNew(); org == "orgB" {
		t.Fatalf("a conversation started in the account taken out")
	}
	// an empty save changes nothing; the run's own account was never dropped
	put("")
	if _, org, _, _ := a.forNew(); org != "orgC" {
		t.Fatalf("after an empty save: %s", org)
	}
	// B put back, with a new cookie: it is taken again, its reset the soonest
	put("export CLAUDE_WEB_ORG_ID='orgB'\nexport CLAUDE_WEB_COOKIE='b=new'\nexport CLAUDE_WEB_COOKIE='c=3'\nexport CLAUDE_WEB_ORG_ID='orgC'\n")
	if _, org, cookie, _ := a.forNew(); org != "orgB" || cookie != "b=new" {
		t.Fatalf("B back: %s %s", org, cookie)
	}
	// the file is what the accounts are: the run's own account, orgA, not in it, starts none
	for _, w := range a.list {
		if w.org == "orgA" && !w.dropped {
			t.Fatalf("the run's own account, not in the file, still started conversations")
		}
	}
}

// once the PR's steps begin new conversations are opus 5.5 at medium: the preferred model in
// every account first, then each account's own; a conversation whose opus quota is spent goes
// on with its account's own model, in the same conversation
func TestThePreferredModelComesFirstAndAConversationGoesOnWithTheAccountsModel(t *testing.T) {
	old := allAccounts
	allAccounts = newAccountsState()
	t.Cleanup(func() { allAccounts = old })
	f := filepath.Join(t.TempDir(), "accounts")
	os.WriteFile(f, []byte("export CLAUDE_WEB_MODEL='claude-sonnet-4-6'\nexport CLAUDE_WEB_COOKIE='a=1'\nexport CLAUDE_WEB_ORG_ID='orgA'\nexport CLAUDE_WEB_COOKIE='b=2'\nexport CLAUDE_WEB_ORG_ID='orgB'\n"), 0o600)
	cst := time.FixedZone("CST", 8*3600)
	reset := time.Now().Add(2 * time.Hour).In(cst).Format("2006-01-02 15:04:05")
	var mu sync.Mutex
	var models []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/completion") {
			return
		}
		b, _ := io.ReadAll(r.Body)
		var req CompletionRequest
		json.Unmarshal(b, &req)
		mu.Lock()
		models = append(models, req.Model+"/"+req.Effort)
		mu.Unlock()
		if req.Model == "claude-opus-5-5" {
			w.WriteHeader(429)
			io.WriteString(w, `{"error":{"message":"当前车队模型【claude-opus-5-5-medium-thinking】提问次数已达上限，请 `+reset+` 后重试或换车使用。"}}`)
			return
		}
		io.WriteString(w, "event: message_stop\ndata: {}\n\n")
	}))
	defer srv.Close()
	oldWin := apiWin
	apiWin = newAPIWindow(1000, time.Millisecond) // a refusal narrows the window: not waited for here
	t.Cleanup(func() { apiWin = oldWin })
	c := NewClient(ClientConfig{BaseURL: srv.URL, OrgID: "orgA", Cookie: "a=1"})
	SetAccountsFile(f, "")
	SetPreferredModel("claude-opus-5-5", "medium", "claude-sonnet-4-6")
	a := allAccounts
	if _, org, _, m := a.forNew(); org != "orgA" || m != "claude-opus-5-5" {
		t.Fatalf("first: %s %s", org, m)
	}
	// the turns: A opus, B opus, A sonnet, B sonnet
	a.spend("orgA", "claude-opus-5-5", time.Now().Add(time.Hour))
	if _, org, _, m := a.forNew(); org != "orgB" || m != "claude-opus-5-5" {
		t.Fatalf("A's opus spent: %s %s", org, m)
	}
	a.spend("orgB", "claude-opus-5-5", time.Now().Add(time.Hour))
	if _, org, _, m := a.forNew(); org != "orgA" || m != "claude-sonnet-4-6" {
		t.Fatalf("every opus spent: %s %s", org, m)
	}
	// a conversation started with opus whose opus is refused goes on with sonnet, same account
	a.spend("orgA", "claude-opus-5-5", time.Time{})
	a.spend("orgB", "claude-opus-5-5", time.Time{})
	body, err := c.Completion("33334444-new", &CompletionRequest{Prompt: "x", Model: "claude-sonnet-4-6", Effort: "high", CreateConversationParams: &CreateConversationParams{Model: "claude-sonnet-4-6"}})
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, body)
	body.Close()
	mu.Lock()
	defer mu.Unlock()
	// a conversation not yet made goes where a new conversation would: B's opus, refused too, then
	// A's own model
	if strings.Join(models, " ") != "claude-opus-5-5/medium claude-opus-5-5/medium claude-sonnet-4-6/high" {
		t.Fatalf("%q", models)
	}
	if _, org, _ := c.account("33334444-new"); org != "orgA" {
		t.Fatalf("moved to %s", org)
	}
}

// a conversation whose account's every model is spent for less than 30 minutes waits for it,
// another account's quota notwithstanding; 12/03 one ended for a wait of 3m39s
func TestAShortWaitIsWaitedForNotEnded(t *testing.T) {
	old := allAccounts
	allAccounts = newAccountsState()
	t.Cleanup(func() { allAccounts = old })
	cst := time.FixedZone("CST", 8*3600)
	reset := time.Now().Add(2 * time.Second).In(cst).Format("2006-01-02 15:04:05")
	var mu sync.Mutex
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/completion") {
			return
		}
		mu.Lock()
		n++
		first := n == 1
		mu.Unlock()
		if first {
			w.WriteHeader(429)
			io.WriteString(w, `{"error":{"message":"当前车队模型【m】提问次数已达上限，请 `+reset+` 后重试或换车使用。"}}`)
			return
		}
		io.WriteString(w, "event: message_stop\ndata: {}\n\n")
	}))
	defer srv.Close()
	oldWin := apiWin
	apiWin = newAPIWindow(1000, time.Millisecond)
	t.Cleanup(func() { apiWin = oldWin })
	f := filepath.Join(t.TempDir(), "accounts")
	os.WriteFile(f, []byte("export CLAUDE_WEB_COOKIE='b=2'\nexport CLAUDE_WEB_ORG_ID='orgB'\n"), 0o600)
	c := NewClient(ClientConfig{BaseURL: srv.URL, OrgID: "orgA", Cookie: "a=1"})
	SetAccountsFile(f, "")
	allAccounts.bind("5555-a", "orgA")
	start := time.Now()
	body, err := c.Completion("5555-a", &CompletionRequest{Prompt: "x", Model: "m"})
	if err != nil {
		t.Fatalf("ended: %v", err)
	}
	body.Close()
	if mu.Lock(); n != 2 || time.Since(start) < time.Second {
		t.Fatalf("asked %d times in %v", n, time.Since(start))
	}
	mu.Unlock()
}

// 12/03 05:17:55 the account's own limit of opus — status 500, "您当前账号的模型
// claude-opus-5-5-medium-thinking 使用次数已达到限制 … 合计占用21/20 (周期: 3h) … 请…后重试" — had the
// conversations switch effort and wait 2h9m56s: the model's quota is spent and the conversation
// goes on with the account's own model in the same conversation
func TestTheAccountsLimitOfAModelMovesTheConversationToTheNextModel(t *testing.T) {
	old := allAccounts
	allAccounts = newAccountsState()
	t.Cleanup(func() { allAccounts = old })
	cst := time.FixedZone("CST", 8*3600)
	reset := time.Now().Add(2 * time.Hour).In(cst).Format("2006-01-02 15:04:05")
	var mu sync.Mutex
	var models []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/completion") {
			return
		}
		b, _ := io.ReadAll(r.Body)
		var req CompletionRequest
		json.Unmarshal(b, &req)
		mu.Lock()
		models = append(models, req.Model)
		mu.Unlock()
		if req.Model == "claude-opus-5-5" {
			w.WriteHeader(500)
			io.WriteString(w, `{"error":{"details":{"error_visibility":"user_facing"},"message":"您当前账号的模型 claude-opus-5-5-medium-thinking 使用次数已达到限制: 已使用21，预占中0，合计占用21/20 (周期: 3h)，本次需要1，请`+reset+`后重试或购买更高使用量的套餐。"}}`)
			return
		}
		io.WriteString(w, "event: message_stop\ndata: {}\n\n")
	}))
	defer srv.Close()
	oldWin := apiWin
	apiWin = newAPIWindow(1000, time.Millisecond)
	t.Cleanup(func() { apiWin = oldWin })
	c := NewClient(ClientConfig{BaseURL: srv.URL, OrgID: "orgA", Cookie: "a=1"})
	SetPreferredModel("claude-opus-5-5", "medium", "claude-sonnet-4-6")
	body, err := c.Completion("6666-new", &CompletionRequest{Prompt: "x", Model: "claude-sonnet-4-6", Effort: "medium", CreateConversationParams: &CreateConversationParams{}})
	if err != nil {
		t.Fatal(err)
	}
	body.Close()
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(models, " ") != "claude-opus-5-5 claude-sonnet-4-6" {
		t.Fatalf("%q", models)
	}
	if _, _, _, m := allAccounts.forNew(); m != "claude-sonnet-4-6" {
		t.Fatalf("the next conversation: %s", m)
	}
}

// 12/03 05:2x the run restarted with 36fe9383's opus spent until 15:28 and the other account's
// opus unspent: the spent quotas are kept across a restart, and the first new conversation after
// it goes to the other account's opus; a reset already come is not kept
func TestSpentQuotasAreKeptAcrossARestart(t *testing.T) {
	old := allAccounts
	t.Cleanup(func() { allAccounts = old })
	dir := t.TempDir()
	f, binds := filepath.Join(dir, "accounts"), filepath.Join(dir, "conv_accounts.json")
	os.WriteFile(f, []byte("export CLAUDE_WEB_COOKIE='b=2'\nexport CLAUDE_WEB_ORG_ID='orgB'\n"), 0o600)
	allAccounts = newAccountsState()
	NewClient(ClientConfig{BaseURL: "http://x", OrgID: "orgA", Cookie: "a=1"})
	SetAccountsFile(f, binds)
	SetPreferredModel("claude-opus-5-5", "medium", "claude-sonnet-4-6")
	allAccounts.spend("orgA", "claude-opus-5-5", time.Now().Add(2*time.Hour))
	allAccounts.spend("orgB", "claude-sonnet-4-6", time.Now().Add(-time.Minute))
	// the restart
	allAccounts = newAccountsState()
	NewClient(ClientConfig{BaseURL: "http://x", OrgID: "orgA", Cookie: "a=1"})
	SetAccountsFile(f, binds)
	SetPreferredModel("claude-opus-5-5", "medium", "claude-sonnet-4-6")
	if _, org, _, m := allAccounts.forNew(); org != "orgB" || m != "claude-opus-5-5" {
		t.Fatalf("after the restart: %s %s", org, m)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "conv_accounts_quota.json"))
	if strings.Contains(string(b), "orgB") || !strings.Contains(string(b), "claude-opus-5-5") {
		t.Fatalf("kept: %s", b)
	}
}

// a conversation already made, whose opus is refused, goes on with its account's own model in the
// same conversation; one not yet made goes to the other account's opus when that has quota
func TestAConversationNotYetMadeGoesToTheOtherAccountsOpus(t *testing.T) {
	old := allAccounts
	allAccounts = newAccountsState()
	t.Cleanup(func() { allAccounts = old })
	cst := time.FixedZone("CST", 8*3600)
	reset := time.Now().Add(2 * time.Hour).In(cst).Format("2006-01-02 15:04:05")
	var mu sync.Mutex
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/completion") {
			return
		}
		b, _ := io.ReadAll(r.Body)
		var req CompletionRequest
		json.Unmarshal(b, &req)
		org := strings.Split(r.URL.Path, "/")[3]
		mu.Lock()
		sent = append(sent, org+":"+req.Model)
		mu.Unlock()
		if org == "orgA" && req.Model == "claude-opus-5-5" {
			w.WriteHeader(500)
			io.WriteString(w, `{"error":{"message":"您当前账号的模型 claude-opus-5-5-medium-thinking 使用次数已达到限制: 已使用21，预占中0，合计占用21/20 (周期: 3h)，本次需要1，请`+reset+`后重试或购买更高使用量的套餐。"}}`)
			return
		}
		io.WriteString(w, "event: message_stop\ndata: {}\n\n")
	}))
	defer srv.Close()
	oldWin := apiWin
	apiWin = newAPIWindow(1000, time.Millisecond)
	t.Cleanup(func() { apiWin = oldWin })
	f := filepath.Join(t.TempDir(), "accounts")
	os.WriteFile(f, []byte("export CLAUDE_WEB_COOKIE='a=1'\nexport CLAUDE_WEB_ORG_ID='orgA'\nexport CLAUDE_WEB_COOKIE='b=2'\nexport CLAUDE_WEB_ORG_ID='orgB'\n"), 0o600)
	c := NewClient(ClientConfig{BaseURL: srv.URL, OrgID: "orgA", Cookie: "a=1"})
	SetAccountsFile(f, "")
	SetPreferredModel("claude-opus-5-5", "medium", "claude-sonnet-4-6")
	// made: A's opus, then A's sonnet in the same conversation
	allAccounts.bind("made-1", "orgA")
	allAccounts.setModel("made-1", "claude-opus-5-5")
	if b, err := c.Completion("made-1", &CompletionRequest{Prompt: "x", Model: "claude-sonnet-4-6"}); err != nil {
		t.Fatal(err)
	} else {
		b.Close()
	}
	// not yet made: A's opus is known spent now, so it starts in B's opus
	allAccounts.spend("orgA", "claude-opus-5-5", time.Time{}) // forgotten, as after a restart
	if b, err := c.Completion("new-2", &CompletionRequest{Prompt: "x", Model: "claude-sonnet-4-6", CreateConversationParams: &CreateConversationParams{}}); err != nil {
		t.Fatal(err)
	} else {
		b.Close()
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(sent, " ") != "orgA:claude-opus-5-5 orgA:claude-sonnet-4-6 orgA:claude-opus-5-5 orgB:claude-opus-5-5" {
		t.Fatalf("%q", sent)
	}
	if _, org, _ := c.account("new-2"); org != "orgB" {
		t.Fatalf("kept in %s", org)
	}
}

// 12/03 06:35 opus refused six conversations' first message with nothing said: such a
// conversation is sent with its account's own model from then on; one not on the preferred model,
// or an account with no other model, is not
func TestARefusalOfThePreferredModelMovesTheConversationToTheAccountsModel(t *testing.T) {
	t.Setenv("CLAUDE_WEB_REFUSAL_MODEL", "") // the path without the refusal model
	old := allAccounts
	allAccounts = newAccountsState()
	t.Cleanup(func() { allAccounts = old })
	c := NewClient(ClientConfig{BaseURL: "http://x", OrgID: "orgA", Cookie: "a=1"})
	SetPreferredModel("claude-opus-5-5", "medium", "claude-sonnet-4-6")
	allAccounts.bind("r1", "orgA")
	allAccounts.setModel("r1", "claude-opus-5-5")
	if m, ok := c.ModelAfterRefusal("r1", ""); !ok || m != "claude-sonnet-4-6" {
		t.Fatalf("%s %v", m, ok)
	}
	req := &CompletionRequest{Model: "claude-opus-5-5", Effort: "high"}
	allAccounts.applyModel("r1", req, "high")
	if req.Model != "claude-sonnet-4-6" || req.Effort != "high" {
		t.Fatalf("%+v", req)
	}
	if _, ok := c.ModelAfterRefusal("r1", ""); ok {
		t.Fatalf("moved again from the account's own model")
	}
	allAccounts.bind("r2", "orgA")
	if _, ok := c.ModelAfterRefusal("r2", ""); ok {
		t.Fatalf("a conversation with no model of its own moved")
	}
}

// the files of a new conversation are uploaded before its first send: they go to the account the
// conversation is then started in, with no account asked first whether it holds it
func TestANewConversationsFilesGoToTheAccountItIsStartedIn(t *testing.T) {
	old := allAccounts
	allAccounts = newAccountsState()
	t.Cleanup(func() { allAccounts = old })
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Method+" "+strings.Split(r.URL.Path, "/")[3]+" "+r.Header.Get("Cookie"))
		mu.Unlock()
		io.WriteString(w, `{"file_uuid":"u1"}`)
	}))
	defer srv.Close()
	f := filepath.Join(t.TempDir(), "accounts")
	os.WriteFile(f, []byte("export CLAUDE_WEB_COOKIE='b=2'\nexport CLAUDE_WEB_ORG_ID='orgB'\n"), 0o600)
	c := NewClient(ClientConfig{BaseURL: srv.URL, OrgID: "orgA", Cookie: "a=1"})
	SetAccountsFile(f, "")
	allAccounts.spend("orgA", "", time.Now().Add(time.Hour))
	c.UploadFile("8888-new", "theory.md", []byte("x"))
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 || seen[0] != "POST orgB b=2" {
		t.Fatalf("%q", seen)
	}
	if _, org, _ := c.account("8888-new"); org != "orgB" {
		t.Fatalf("kept as %s", org)
	}
}

// 12/03 07:16 to 07:50 the requests of both accounts went through the first account's window, nine
// in ten minutes: each account's requests go through a window of its own
func TestEachAccountsRequestsGoThroughItsOwnWindow(t *testing.T) {
	oldWin := apiWin
	apiWin = newAPIWindow(9, time.Minute)
	t.Cleanup(func() { apiWin = oldWin })
	otherWinsMu.Lock()
	oldOthers := otherWins
	otherWins = map[string]*apiWindow{}
	otherWinsMu.Unlock()
	t.Cleanup(func() { otherWinsMu.Lock(); otherWins = oldOthers; otherWinsMu.Unlock() })
	a, b := "share-session=aaa; x=1", "share-session=bbb; y=2"
	apiWin.setAccount(windowAccount(a))
	if windowFor(a) != apiWin {
		t.Fatalf("the first account's requests not through its window")
	}
	wb := windowFor(b)
	if wb == apiWin || windowFor(b) != wb || wb.limit != 9 {
		t.Fatalf("the second account's window: %p %p", wb, apiWin)
	}
	for i := 0; i < 9; i++ {
		apiWin.acquire()
	}
	done := make(chan bool, 1)
	go func() { wb.acquire(); done <- true }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("the second account waited for the first's window")
	}
}

// 12/03 11:05:42 the run's first conversation, before the PR's steps, was started in 36fe9383 with
// model "" although its sonnet was spent until 13:20: with the run's model known from the start, a
// new conversation goes where that model's quota is not spent
func TestTheRunsModelDecidesWhereTheFirstConversationGoes(t *testing.T) {
	old := allAccounts
	allAccounts = newAccountsState()
	t.Cleanup(func() { allAccounts = old })
	f := filepath.Join(t.TempDir(), "accounts")
	os.WriteFile(f, []byte("export CLAUDE_WEB_COOKIE='b=2'\nexport CLAUDE_WEB_ORG_ID='orgB'\n"), 0o600)
	NewClient(ClientConfig{BaseURL: "http://x", OrgID: "orgA", Cookie: "a=1"})
	SetAccountsFile(f, "")
	allAccounts.spend("orgA", "claude-sonnet-4-6", time.Now().Add(2*time.Hour))
	SetRunModel("claude-sonnet-4-6")
	if _, org, _, m := allAccounts.forNew(); org != "orgB" || m != "claude-sonnet-4-6" {
		t.Fatalf("%s %q", org, m)
	}
}

// 12/03 11:05:42 the person's file held two accounts, the run was started with a third no longer
// signed in, and its first conversation, before the PR's steps, was kept with model "" so the
// sonnet spent on that account was not read: the run's account not in the file starts no
// conversation, and before the PR's steps a new one is kept with the run's model
func TestOnlyTheFilesAccountsStartConversationsWithTheRunsModel(t *testing.T) {
	old := allAccounts
	allAccounts = newAccountsState()
	t.Cleanup(func() { allAccounts = old })
	f := filepath.Join(t.TempDir(), "accounts")
	os.WriteFile(f, []byte("export CLAUDE_WEB_COOKIE='b=2'\nexport CLAUDE_WEB_ORG_ID='orgB'\n\nexport CLAUDE_WEB_COOKIE='c=3'\nexport CLAUDE_WEB_ORG_ID='orgC'\n"), 0o600)
	NewClient(ClientConfig{BaseURL: "http://x", OrgID: "orgA", Cookie: "a=1"})
	SetAccountsFile(f, "")
	SetRunModel("claude-sonnet-4-6")
	a := allAccounts
	a.spend("orgB", "claude-sonnet-4-6", time.Now().Add(2*time.Hour))
	if _, org, _, m := a.forNew(); org != "orgC" || m != "claude-sonnet-4-6" {
		t.Fatalf("%s %q", org, m)
	}
	// a file that cannot be read keeps what was read before: orgA stays out
	os.WriteFile(f, nil, 0o600)
	if _, org, _, _ := a.forNew(); org == "orgA" {
		t.Fatalf("the run's account came back with an empty save")
	}
}

// 12/03 11:12:04 a restart asked each account again: an account asked within its quota window — its
// question, or a conversation started in it, kept across the restart — is not asked again, nor is
// the account new conversations start in first, nor one not in the file
func TestARestartDoesNotAskAnAccountAgainWithinItsWindow(t *testing.T) {
	asked := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/completion") {
			asked <- strings.Split(r.URL.Path, "/")[3]
		}
		io.WriteString(w, "event: message_stop\ndata: {}\n\n")
	}))
	defer srv.Close()
	old := allAccounts
	t.Cleanup(func() { allAccounts = old })
	oldWin := apiWin
	apiWin = newAPIWindow(1000, time.Millisecond)
	t.Cleanup(func() { apiWin = oldWin })
	dir := t.TempDir()
	f, binds := filepath.Join(dir, "accounts"), filepath.Join(dir, "conv_accounts.json")
	os.WriteFile(f, []byte("export CLAUDE_WEB_COOKIE='b=2'\nexport CLAUDE_WEB_ORG_ID='orgB'\n\nexport CLAUDE_WEB_COOKIE='c=3'\nexport CLAUDE_WEB_ORG_ID='orgC'\n"), 0o600)
	start := func() *Client {
		allAccounts = newAccountsState()
		c := NewClient(ClientConfig{BaseURL: srv.URL, OrgID: "orgA", Cookie: "a=1"})
		SetAccountsFile(f, binds)
		return c
	}
	start().StartAccountClocks("m", "medium")
	select {
	case got := <-asked:
		if got != "orgC" {
			t.Fatalf("asked %s", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("orgC not asked")
	}
	time.Sleep(200 * time.Millisecond)
	// the restart: orgC was asked within its window
	start().StartAccountClocks("m", "medium")
	select {
	case got := <-asked:
		t.Fatalf("asked again: %s", got)
	case <-time.After(500 * time.Millisecond):
	}
}

// 12/03 11:12:05 a refusal with 2 of ours, the window just started, let 1 out for ten minutes: a
// refusal with fewer of ours than half the proxy's count does not narrow the window
func TestARefusalWithFewOfOursDoesNotNarrowTheWindow(t *testing.T) {
	w := newAPIWindow(9, time.Minute)
	w.acquire()
	w.answered()
	w.acquire()
	w.throttled()
	if w.cap != 9 {
		t.Fatalf("narrowed to %d", w.cap)
	}
}

// 12/03 19:03:52 Opus 5.5 refused the part 558d3e1d: a conversation the preferred model refused goes
// on with claude-opus-4-6, before the model the refusal suggests and whatever its quota, and once
// on it is not moved again; CLAUDE_WEB_REFUSAL_MODEL names another
func TestARefusalOfThePreferredModelMovesTheConversationToTheRefusalModel(t *testing.T) {
	old := allAccounts
	allAccounts = newAccountsState()
	t.Cleanup(func() { allAccounts = old })
	c := NewClient(ClientConfig{BaseURL: "http://x", OrgID: "orgA", Cookie: "a=1"})
	SetPreferredModel("claude-opus-5-5", "medium", "claude-sonnet-4-6")
	allAccounts.bind("r1", "orgA")
	allAccounts.setModel("r1", "claude-opus-5-5")
	allAccounts.spend("orgA", "claude-opus-4-6", time.Now().Add(time.Hour))
	if m, ok := c.ModelAfterRefusal("r1", "claude-opus-5"); !ok || m != "claude-opus-4-6" {
		t.Fatalf("%s %v", m, ok)
	}
	req := &CompletionRequest{Model: "claude-opus-5-5", Effort: "medium"}
	allAccounts.applyModel("r1", req, "medium")
	if req.Model != "claude-opus-4-6" || req.Effort != "medium" {
		t.Fatalf("%+v", req)
	}
	if _, ok := c.ModelAfterRefusal("r1", ""); ok {
		t.Fatalf("moved again from the refusal model")
	}
	t.Setenv("CLAUDE_WEB_REFUSAL_MODEL", "claude-x")
	allAccounts.bind("r2", "orgA")
	allAccounts.setModel("r2", "claude-opus-5-5")
	if m, ok := c.ModelAfterRefusal("r2", "claude-opus-5"); !ok || m != "claude-x" {
		t.Fatalf("%s %v", m, ok)
	}
}

// 12/04 02:04:54 cfc41e07, refused by claude-opus-5-5 and sent on with claude-opus-4-6, was sent
// back to claude-opus-5-5 when 4-6's quota was spent: a conversation the preferred model refused
// goes on with another model of the account, never the preferred; one not refused still may
func TestARefusedConversationIsNotSentBackToThePreferredModel(t *testing.T) {
	old := allAccounts
	allAccounts = newAccountsState()
	t.Cleanup(func() { allAccounts = old })
	c := NewClient(ClientConfig{BaseURL: "http://x", OrgID: "orgA", Cookie: "a=1"})
	SetPreferredModel("claude-opus-5-5", "medium", "claude-sonnet-4-6")
	allAccounts.bind("r1", "orgA")
	allAccounts.setModel("r1", "claude-opus-5-5")
	if m, ok := c.ModelAfterRefusal("r1", ""); !ok || m != "claude-opus-4-6" {
		t.Fatalf("%s %v", m, ok)
	}
	if m, ok := allAccounts.nextModel("orgA", "claude-opus-4-6", "r1"); !ok || m != "claude-sonnet-4-6" {
		t.Fatalf("%s %v", m, ok)
	}
	allAccounts.spend("orgA", "claude-sonnet-4-6", time.Now().Add(time.Hour))
	if m, ok := allAccounts.nextModel("orgA", "claude-opus-4-6", "r1"); ok {
		t.Fatalf("sent back to %s", m)
	}
	allAccounts.bind("r2", "orgA")
	allAccounts.setModel("r2", "claude-sonnet-4-6")
	if m, ok := allAccounts.nextModel("orgA", "claude-sonnet-4-6", "r2"); !ok || m != "claude-opus-5-5" {
		t.Fatalf("a conversation not refused: %s %v", m, ok)
	}
}

func TestAnOrganizationThatCannotReceiveRepliesStartsNoConversationForAnHour(t *testing.T) {
	old := allAccounts
	allAccounts = newAccountsState()
	t.Cleanup(func() { allAccounts = old })
	var mu sync.Mutex
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/completion") {
			return
		}
		b, _ := io.ReadAll(r.Body)
		var req CompletionRequest
		json.Unmarshal(b, &req)
		org := strings.Split(r.URL.Path, "/")[3]
		mu.Lock()
		sent = append(sent, org+":"+req.Model)
		mu.Unlock()
		if org == "orgA" {
			w.WriteHeader(400)
			io.WriteString(w, `{"error":{"details":{"error_visibility":"user_facing"},"message":"This organization can't receive replies from Claude right now. An Admin of this organization can find the next step in the Anthropic Verification Portal: https://portal.anthropic.com/verify?org=orgA"}}`)
			return
		}
		io.WriteString(w, "event: message_stop\ndata: {}\n\n")
	}))
	defer srv.Close()
	oldWin := apiWin
	apiWin = newAPIWindow(1000, time.Millisecond)
	t.Cleanup(func() { apiWin = oldWin })
	f := filepath.Join(t.TempDir(), "accounts")
	os.WriteFile(f, []byte("export CLAUDE_WEB_COOKIE='a=1'\nexport CLAUDE_WEB_ORG_ID='orgA'\nexport CLAUDE_WEB_COOKIE='b=2'\nexport CLAUDE_WEB_ORG_ID='orgB'\n"), 0o600)
	c := NewClient(ClientConfig{BaseURL: srv.URL, OrgID: "orgA", Cookie: "a=1"})
	SetAccountsFile(f, "")
	SetPreferredModel("claude-opus-5-5", "medium", "claude-sonnet-4-6")
	if b, err := c.Completion("new-1", &CompletionRequest{Prompt: "x", Model: "claude-sonnet-4-6", CreateConversationParams: &CreateConversationParams{}}); err != nil {
		t.Fatal(err)
	} else {
		b.Close()
	}
	if _, org, _ := c.account("new-1"); org != "orgB" {
		t.Fatalf("new-1 kept in %s", org)
	}
	if b, err := c.Completion("new-2", &CompletionRequest{Prompt: "x", Model: "claude-sonnet-4-6", CreateConversationParams: &CreateConversationParams{}}); err != nil {
		t.Fatal(err)
	} else {
		b.Close()
	}
	allAccounts.mu.Lock()
	until := allAccounts.byOrg("orgA").spentUntil("claude-sonnet-4-6")
	allAccounts.mu.Unlock()
	if d := time.Until(until); d < 55*time.Minute || d > 61*time.Minute {
		t.Fatalf("orgA's every model spent for %v", d)
	}
	allAccounts.bind("made-3", "orgA")
	if _, err := c.Completion("made-3", &CompletionRequest{Prompt: "x", Model: "claude-opus-5-5"}); err == nil {
		t.Fatal("a conversation of orgA went on")
	} else if _, ok := err.(*AccountSpentError); !ok {
		t.Fatalf("made-3: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(sent, " ") != "orgA:claude-opus-5-5 orgB:claude-opus-5-5 orgB:claude-opus-5-5 orgA:claude-opus-5-5" {
		t.Fatalf("%q", sent)
	}
}

// 12/08 17:26:56 to 20:23:31 account 80008ad8 answered every read of five conversations with a page:
// after pagedAccountAfter of that, no conversation starts in it and the waiting one ends
func TestAnAccountThatAnswersEveryReadWithAPageStartsNoConversationAndEndsItsOwn(t *testing.T) {
	old := allAccounts
	allAccounts = newAccountsState()
	t.Cleanup(func() { allAccounts = old })
	now := time.Date(2026, 12, 8, 17, 26, 56, 0, time.UTC)
	oldNow := pageNow
	pageNow = func() time.Time { return now }
	t.Cleanup(func() { pageNow = oldNow })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Split(r.URL.Path, "/")[3] == "orgA" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			io.WriteString(w, "<html><head><title></title></head></html>")
			return
		}
		io.WriteString(w, `{"uuid":"c1","chat_messages":[]}`)
	}))
	defer srv.Close()
	f := filepath.Join(t.TempDir(), "accounts")
	os.WriteFile(f, []byte("export CLAUDE_WEB_COOKIE='a=1'\nexport CLAUDE_WEB_ORG_ID='orgA'\nexport CLAUDE_WEB_COOKIE='b=2'\nexport CLAUDE_WEB_ORG_ID='orgB'\n"), 0o600)
	c := NewClient(ClientConfig{BaseURL: srv.URL, OrgID: "orgA", Cookie: "a=1"})
	SetAccountsFile(f, "")
	c.acc.bind("c1", "orgA")
	if _, err := c.readConversation("c1", "q", "download-eventual"); err == nil || !strings.Contains(err.Error(), "not JSON") {
		t.Fatalf("a page read as the conversation: %v", err)
	}
	now = now.Add(4 * time.Minute)
	c.readConversation("c1", "q", "download-eventual")
	if err := c.accountPaged("c1"); err != nil {
		t.Fatalf("4 minutes of pages: %v", err)
	}
	now = now.Add(2 * time.Minute)
	err := c.accountPaged("c1")
	if !errors.Is(err, errAccountPaged) || !strings.Contains(err.Error(), "6m0s") {
		t.Fatalf("6 minutes of pages: %v", err)
	}
	allAccounts.mu.Lock()
	until := allAccounts.byOrg("orgA").spentUntil("claude-sonnet-4-6")
	allAccounts.mu.Unlock()
	if d := until.Sub(now); d != orgRefusedFor {
		t.Fatalf("orgA's every model spent for %v", d)
	}
	cfg := recoverCfg{Interval: time.Millisecond, Now: time.Now, Sleep: func(time.Duration) {}, Logf: t.Logf}
	polls := 0
	if werr := waitSettled(c, "c1", func(id string) (bool, error) {
		polls++
		return false, c.accountPaged(id)
	}, cfg); !errors.Is(werr, errAccountPaged) || polls != 1 {
		t.Fatalf("the wait goes on after the account is taken for paged: %v, %d poll(s)", werr, polls)
	}
	c.acc.bind("c2", "orgB")
	if _, err := c.readConversation("c2", "q", "download-eventual"); err != nil {
		t.Fatal(err)
	}
	c.notePage("orgA", false)
	if err := c.accountPaged("c1"); err != nil {
		t.Fatalf("a JSON answer of orgA ends its pages: %v", err)
	}
}

// 12/09 05:34:44 b4647da9 uploaded its files in 80008ad8, whose quota was then found spent, was
// started in 302664fb and was answered 404 files_not_found: the files are uploaded again in the
// account the conversation moved to, and their ids in files replaced
func TestTheFilesOfAConversationMovedToAnotherAccountAreUploadedThereAgain(t *testing.T) {
	old := allAccounts
	allAccounts = newAccountsState()
	t.Cleanup(func() { allAccounts = old })
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		org := strings.Split(r.URL.Path, "/")[3]
		got = append(got, org)
		io.WriteString(w, `{"file_uuid":"id-`+org+`"}`)
	}))
	defer srv.Close()
	f := filepath.Join(t.TempDir(), "accounts")
	os.WriteFile(f, []byte("export CLAUDE_WEB_COOKIE='a=1'\nexport CLAUDE_WEB_ORG_ID='orgA'\nexport CLAUDE_WEB_COOKIE='b=2'\nexport CLAUDE_WEB_ORG_ID='orgB'\n"), 0o600)
	c := NewClient(ClientConfig{BaseURL: srv.URL, OrgID: "orgA", Cookie: "a=1"})
	SetAccountsFile(f, "")
	c.acc.bind("c1", "orgA")
	id, err := c.UploadFile("c1", "theory.md", []byte("t"))
	if err != nil || id != "id-orgA" {
		t.Fatal(id, err)
	}
	files := []json.RawMessage{json.RawMessage(strconv.Quote(id)), json.RawMessage(`"other"`)}
	if out := c.reuploadMoved("c1", files); string(out[0]) != `"id-orgA"` || len(got) != 1 {
		t.Fatalf("not moved, nothing uploaded again: %s %v", out, got)
	}
	c.acc.bind("c1", "orgB")
	out := c.reuploadMoved("c1", files)
	if string(out[0]) != `"id-orgB"` || string(out[1]) != `"other"` || strings.Join(got, " ") != "orgA orgB" {
		t.Fatalf("%s %v", out, got)
	}
	if out := c.reuploadMoved("c1", out); string(out[0]) != `"id-orgB"` || len(got) != 2 {
		t.Fatalf("uploaded again in the account it is already in: %s %v", out, got)
	}
}

// 12/09 06:25:53 86119972, refused for 302664fb's opus quota and moved to 80008ad8, was answered
// "Conversation could not be created" for 16 minutes: it goes back to the account it left, on a model
// of it with quota, once
func TestAConversationTheAccountItMovedToCannotCreateGoesBack(t *testing.T) {
	old := allAccounts
	allAccounts = newAccountsState()
	t.Cleanup(func() { allAccounts = old })
	f := filepath.Join(t.TempDir(), "accounts")
	os.WriteFile(f, []byte("export CLAUDE_WEB_COOKIE='a=1'\nexport CLAUDE_WEB_ORG_ID='orgA'\nexport CLAUDE_WEB_COOKIE='b=2'\nexport CLAUDE_WEB_ORG_ID='orgB'\n"), 0o600)
	c := NewClient(ClientConfig{BaseURL: "http://x", OrgID: "orgA", Cookie: "a=1"})
	SetAccountsFile(f, "")
	SetPreferredModel("claude-opus-5-5", "medium", "claude-sonnet-4-6")
	if _, _, ok := c.movedBack("c1"); ok {
		t.Fatal("a conversation that never moved goes nowhere")
	}
	c.acc.bind("c1", "orgA")
	c.acc.spend("orgA", "claude-opus-5-5", time.Now().Add(time.Hour))
	c.noteMoved("c1", "orgA", "claude-opus-5-5")
	c.acc.bind("c1", "orgB")
	org, m, ok := c.movedBack("c1")
	if !ok || org != "orgA" || m == "claude-opus-5-5" || m == "" {
		t.Fatalf("%q %q %v", org, m, ok)
	}
	if _, o, _ := c.account("c1"); o != "orgA" {
		t.Fatalf("bound to %s", o)
	}
	if _, _, ok := c.movedBack("c1"); ok {
		t.Fatal("it goes back once")
	}
	// with no model of the account it left having quota, it stays
	c.acc.spend("orgA", "", time.Now().Add(time.Hour))
	c.noteMoved("c2", "orgA", "claude-opus-5-5")
	if _, _, ok := c.movedBack("c2"); ok {
		t.Fatal("back to an account with no quota")
	}
}

// 12/09 14:37:31 the run's account, not in the accounts file, was listed first of the accounts to
// start conversations on, the line before saying it starts none
func TestAnAccountDroppedFromTheFileIsNotListedToStartConversationsOn(t *testing.T) {
	old := allAccounts
	allAccounts = newAccountsState()
	t.Cleanup(func() { allAccounts = old })
	f := filepath.Join(t.TempDir(), "accounts")
	os.WriteFile(f, []byte("export CLAUDE_WEB_COOKIE='b=2'\nexport CLAUDE_WEB_ORG_ID='orgB'\n"), 0o600)
	NewClient(ClientConfig{BaseURL: "http://x", OrgID: "orgRun", Cookie: "a=1"})
	SetAccountsFile(f, "")
	allAccounts.mu.Lock()
	got := strings.Join(allAccounts.orgs(), " ")
	allAccounts.mu.Unlock()
	if got != "orgB" {
		t.Fatalf("accounts to start conversations on: %q", got)
	}
}
