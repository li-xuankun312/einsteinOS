package claudeweb

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// A conversation lives in the organization of the account that created it: its completions,
// its download, its files and its stop are that account's, whatever account the kernel would
// start a new conversation on. 12/02 19:10:04 the account's quota was spent until 12/07 13:00
// and every conversation — the planner's, the parts', the unit's — slept 105h49m; the person
// had another account and could only stop the run, export it and start again.

// webAccount: one account of the proxy — its organization, its cookie, and when its quota
// comes back once spent.
type webAccount struct {
	org, cookie string
	base        string               // the proxy's URL when the account's is not the client's ("" — the client's)
	model       string               // the account's model (its CLAUDE_WEB_MODEL in the file; "" — the run's)
	spent       map[string]time.Time // model -> until when the account's quota of it is spent
	env         bool                 // the account the run was started with (CLAUDE_WEB_ORG_ID), never dropped
	dropped     bool                 // taken out of the accounts file: no new conversation is started in it
}

// webAccounts: the accounts a Client sends with, the organization each conversation was created
// in, and where the bindings are kept across a restart.
type webAccounts struct {
	mu sync.Mutex
	// prefer, preferEffort: the model a new conversation is started with while an account has
	// quota of it (SetPreferredModel); runModel: the run's model, an account's when it names none
	prefer, preferEffort, runModel string
	model                          map[string]string // conversation -> the model it is sent with
	refused                        map[string]bool   // conversation -> the preferred model refused it
	list                           []*webAccount
	conv                           map[string]string // conversation -> organization
	file                           string            // CLAUDE_WEB_ACCOUNTS: more accounts, read again when one is spent
	bindPath                       string            // where conv is kept
	// quotaPath: where each account's spent quotas are kept across a restart; savedSpent, those
	// read from it for accounts not yet known
	quotaPath  string
	savedSpent map[string]map[string]time.Time
	// clockPath: where the last time each account was asked — a conversation started in it, or
	// its quota window's question — is kept across a restart; asked, those times
	clockPath string
	asked     map[string]time.Time
}

// %[1]d accounts, %[2]s their organizations
const accountsLogFmt = "claudeweb: %[1]d account(s) to start conversations on: %[2]s"

// %[1]s the organization, %[2]s the model ("" — every model), %[3]s until when
const accountSpentLogFmt = "claudeweb: account %[1]s: quota of %[2]q spent until %[3]s — new conversations go to another account or model"

// allAccounts: the accounts of every Client of the process — the kernel makes one per
// conversation it runs (examples/claudeweb newConversation), and an account's spent quota and a
// conversation's account are the same whichever Client sends.
var allAccounts = &webAccounts{conv: map[string]string{}}

// newAccountsState: an empty allAccounts (tests).
func newAccountsState() *webAccounts { return &webAccounts{conv: map[string]string{}} }

// newWebAccounts: allAccounts, with org's account in it (its cookie the one given).
func newWebAccounts(org, cookie string) *webAccounts {
	a := allAccounts
	a.mu.Lock()
	defer a.mu.Unlock()
	if org == "" {
		return a
	}
	if w := a.byOrg(org); w != nil {
		w.cookie = cookie
		return a
	}
	a.list = append(a.list, &webAccount{org: org, cookie: cookie, env: true})
	return a
}

// accountEnvRe: a line of the accounts file — "export CLAUDE_WEB_COOKIE='…'", the way the
// person keeps the accounts they export, the export word optional.
var accountEnvRe = regexp.MustCompile(`^\s*(?:export\s+)?(CLAUDE_WEB_[A-Z_]+)=(.*)$`)

// accountValue: an assignment's value without its shell quotes.
func accountValue(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && (v[0] == '\'' && v[len(v)-1] == '\'' || v[0] == '"' && v[len(v)-1] == '"') {
		return v[1 : len(v)-1]
	}
	return v
}

// readAccountsFile: the accounts of a file written as the person keeps them — each account its
// export lines, CLAUDE_WEB_ORG_ID and CLAUDE_WEB_COOKIE, CLAUDE_WEB_BASE_URL beside them when its
// proxy is another; an account is complete once its organization and cookie are both read, a
// base URL holding for the accounts after it; every other line (a name like "google web", a
// blank, CLAUDE_WEB_MODEL and CLAUDE_WEB_EFFORT, which are the run's) is passed over. A line
// "<organization> <cookie>" is an account too.
func readAccountsFile(path string) []webAccount {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []webAccount
	var org, cookie, base, mdl string
	for _, line := range strings.Split(strings.ReplaceAll(string(b), "\r", ""), "\n") {
		if m := accountEnvRe.FindStringSubmatch(line); m != nil {
			switch m[1] {
			case "CLAUDE_WEB_ORG_ID":
				org = accountValue(m[2])
			case "CLAUDE_WEB_COOKIE":
				cookie = accountValue(m[2])
			case "CLAUDE_WEB_BASE_URL":
				base = strings.TrimRight(accountValue(m[2]), "/")
			case "CLAUDE_WEB_MODEL":
				mdl = accountValue(m[2])
			}
		} else if f := strings.Fields(line); len(f) >= 2 && !strings.HasPrefix(f[0], "#") && strings.Count(f[0], "-") == 4 {
			org, cookie = f[0], accountValue(strings.TrimSpace(line[strings.Index(line, f[0])+len(f[0]):]))
		}
		if org != "" && cookie != "" {
			out = append(out, webAccount{org: org, cookie: cookie, base: base, model: mdl})
			org, cookie = "", ""
		}
	}
	return out
}

// reload reads the accounts file again: an account written into it is added, a known account
// takes its new cookie and proxy, and an account not in it — the run's own too — is started no new
// conversation in, its conversations still sent with what was last read for it; a
// file that cannot be read or holds no account (an editor's half-written save) changes nothing.
// The caller holds a.mu. 12/03 the person, an account's quota spent while the run went on, asked
// what an edit of the file then does.
func (a *webAccounts) reload() {
	if a.file == "" {
		return
	}
	read := readAccountsFile(a.file)
	if len(read) == 0 {
		return
	}
	in := map[string]bool{}
	for _, r := range read {
		in[r.org] = true
		if w := a.byOrg(r.org); w != nil {
			if w.dropped {
				log.Printf(accountBackLogFmt, w.org)
			}
			w.cookie, w.base, w.model, w.dropped = r.cookie, r.base, r.model, false
			continue
		}
		r := r
		r.spent = a.savedSpent[r.org]
		a.list = append(a.list, &r)
		log.Printf(accountAddedLogFmt, r.org)
	}
	// the file is what the accounts are: the run's own account (CLAUDE_WEB_ORG_ID) not in it is
	// left like any other. 12/03 11:05:42 the person's file held 80008ad8 and 58cd53e2, the run was
	// started with 36fe9383, no longer signed in, and the first conversation was started there and
	// answered with a page
	for _, w := range a.list {
		if !in[w.org] && !w.dropped {
			w.dropped = true
			if w.env {
				log.Printf(accountRunNotInFileLogFmt, w.org)
			} else {
				log.Printf(accountDroppedLogFmt, w.org)
			}
		}
	}
}

const (
	// %[1]s the account
	accountAddedLogFmt   = "claudeweb: account %[1]s read from the accounts file — new conversations may start in it"
	accountDroppedLogFmt = "claudeweb: account %[1]s is no longer in the accounts file — no new conversation starts in it; its conversations keep it"
	accountBackLogFmt    = "claudeweb: account %[1]s is in the accounts file again"
	// %[1]s the run's account
	accountRunNotInFileLogFmt = "claudeweb: account %[1]s, the run's (CLAUDE_WEB_ORG_ID), is not in the accounts file — new conversations start only in the file's accounts; its conversations keep it"
)

// orgs: the accounts new conversations may start in — not one dropped from the file. 12/09 14:37:31
// the run's 80008ad8, not in the file, was said to start no new conversation, and the next line
// gave it first of the 4 accounts to start conversations on.
func (a *webAccounts) orgs() []string {
	var out []string
	for _, w := range a.list {
		if !w.dropped {
			out = append(out, w.org)
		}
	}
	return out
}

func (a *webAccounts) byOrg(org string) *webAccount {
	for _, w := range a.list {
		if w.org == org {
			return w
		}
	}
	return nil
}

// models: the models a conversation in w is sent with, in turn — the preferred one, then the
// account's own; the caller holds a.mu.
func (a *webAccounts) models(w *webAccount) []string {
	own := w.model
	if own == "" {
		own = a.runModel
	}
	var out []string
	if a.prefer != "" {
		out = append(out, a.prefer)
	}
	if own != "" && own != a.prefer {
		out = append(out, own)
	}
	if len(out) == 0 {
		out = append(out, "")
	}
	return out
}

// spentUntil: until when w's quota of model is spent (the zero time while it has quota); a
// refusal not knowing its model ("") spends every model.
func (w *webAccount) spentUntil(model string) time.Time {
	t := w.spent[model]
	if u := w.spent[""]; u.After(t) {
		t = u
	}
	return t
}

// pick: the account and model a new conversation is started with — the preferred model in the
// first account with quota of it, then each account's own model in the first with quota of it;
// every quota spent, the account and model whose quota comes back first. The caller holds a.mu.
func (a *webAccounts) pick() (*webAccount, string) {
	now := time.Now()
	var soonest *webAccount
	var soonestModel string
	for rank := 0; rank < 2; rank++ {
		for _, w := range a.list {
			if w.dropped {
				continue
			}
			ms := a.models(w)
			if rank >= len(ms) {
				continue
			}
			m := ms[rank]
			t := w.spentUntil(m)
			if !t.After(now) {
				return w, m
			}
			if soonest == nil || t.Before(soonest.spentUntil(soonestModel)) {
				soonest, soonestModel = w, m
			}
		}
	}
	return soonest, soonestModel
}

// of: the account convID was created on — its proxy's URL ("" for the client's), organization
// and cookie; one created before its binding was kept, the first.
func (a *webAccounts) of(convID string) (base, org, cookie string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if w := a.byOrg(a.conv[convID]); w != nil {
		return w.base, w.org, w.cookie
	}
	if len(a.list) == 0 {
		return "", "", ""
	}
	return a.list[0].base, a.list[0].org, a.list[0].cookie
}

// forNew: the account the next conversation is started on, and the model it is started with
// ("" — the one the request names).
func (a *webAccounts) forNew() (base, org, cookie, model string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reload()
	w, m := a.pick()
	if w == nil {
		return "", "", "", ""
	}
	return w.base, w.org, w.cookie, m
}

// account: convID's account, its proxy's URL the client's when the account names none. A
// conversation whose account is not kept — created before bindings were kept, or before the
// accounts were changed — is first looked for in each account (readConversation keeps the one
// that has it), so its completions, upload, files, status and stop do not go with an account
// that has no right to it.
func (c *Client) account(convID string) (base, org, cookie string) {
	if accs, bound := c.acc.candidates(convID); !bound && len(accs) > 1 && convID != "" {
		c.readConversation(convID, "rendering_mode=messages&consistency=eventual", "find-account")
	}
	base, org, cookie = c.acc.of(convID)
	if base == "" {
		base = c.baseURL
	}
	return
}

// newAccount: the account a new conversation is started on, as account.
func (c *Client) newAccount() (base, org, cookie string) {
	base, org, cookie, _ = c.acc.forNew()
	if base == "" {
		base = c.baseURL
	}
	return
}

// bind keeps that convID was created in org.
func (a *webAccounts) bind(convID, org string) {
	a.mu.Lock()
	a.conv[convID] = org
	path, data := a.bindPath, map[string]string{}
	for k, v := range a.conv {
		data[k] = v
	}
	a.mu.Unlock()
	if path == "" {
		return
	}
	if b, err := json.Marshal(data); err == nil {
		os.MkdirAll(filepath.Dir(path), 0o700)
		tmp := path + ".tmp"
		if os.WriteFile(tmp, b, 0o600) == nil {
			os.Rename(tmp, path)
		}
	}
}

// spend records that org's quota of model ("" — every model) is spent until t, and returns
// when the quota of every account and model is spent until — the zero time while one has quota.
func (a *webAccounts) spend(org, model string, t time.Time) time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	if w := a.byOrg(org); w != nil {
		if w.spent == nil {
			w.spent = map[string]time.Time{}
		}
		w.spent[model] = t
		log.Printf(accountSpentLogFmt, org, model, t.Format("2006-01-02 15:04:05"))
		a.saveSpent()
	}
	a.reload()
	w, m := a.pick()
	if w == nil {
		return t
	}
	if u := w.spentUntil(m); u.After(time.Now()) {
		return u
	}
	return time.Time{}
}

// setModel keeps that convID is sent with model.
func (a *webAccounts) setModel(convID, model string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.model == nil {
		a.model = map[string]string{}
	}
	a.model[convID] = model
}

// applyModel sends req with the model convID is sent with, and with the preferred effort when
// that is the preferred model, else effort (the one the request came with); a conversation with no model of its own is sent as req has it.
func (a *webAccounts) applyModel(convID string, req *CompletionRequest, effort string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	m := a.model[convID]
	if m == "" {
		return
	}
	req.Model = m
	if req.CreateConversationParams != nil {
		req.CreateConversationParams.Model = m
	}
	req.Effort = effort // the effort the request came with, for any model but the preferred
	if m == a.prefer && a.preferEffort != "" {
		req.Effort = a.preferEffort
	}
}

// nextModel: a model of org's account with quota now, after model, for a conversation of it
// whose model's quota is spent — the conversation is sent on with it, keeping all it holds.
func (a *webAccounts) nextModel(org, model, convID string) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	w := a.byOrg(org)
	if w == nil {
		return "", false
	}
	now := time.Now()
	for _, m := range a.models(w) {
		// never back to the preferred model that refused it: 12/04 02:04:54 cfc41e07 and
		// de1ea22a, refused by claude-opus-5-5 at 01:38:57 and 01:34:53 and sent on with
		// claude-opus-4-6, were sent back to claude-opus-5-5 when 4-6's quota was spent
		if a.refused[convID] && m == a.prefer {
			continue
		}
		if m != model && m != "" && !w.spentUntil(m).After(now) {
			return m, true
		}
	}
	return "", false
}

// SetRunModel: the run's model (CLAUDE_WEB_MODEL), an account's when it names none, from the start
// of the run — before the PR's steps name a preferred one — so a new conversation is started where
// that model's quota is not spent. 12/03 11:05:42 the run's first conversation was started in
// 36fe9383 with model "", its sonnet and opus spent until 13:20 by the quotas read back at 11:04:57,
// the run's model not known until SetPreferredModel.
func SetRunModel(model string) {
	a := allAccounts
	a.mu.Lock()
	if a.runModel == "" {
		a.runModel = model
	}
	a.mu.Unlock()
}

// SetPreferredModel: the model and effort a new conversation is started with while an account
// has quota of it, each account's own model after; runModel is the run's (CLAUDE_WEB_MODEL).
// 12/03 the person: once the PR's steps begin, the conversations are opus 5.5 at medium, 20
// questions in 3 hours of an account, its window not sonnet's; opus spent, the model the
// accounts are configured with.
func SetPreferredModel(prefer, effort, runModel string) {
	a := allAccounts
	a.mu.Lock()
	a.prefer, a.preferEffort, a.runModel = prefer, effort, runModel
	a.mu.Unlock()
	if prefer != "" {
		log.Printf(preferredModelLogFmt, prefer, effort, runModel)
	}
}

// %[1]s the model, %[2]s its effort, %[3]s the run's model
const preferredModelLogFmt = "claudeweb: new conversations start with %[1]s at %[2]s while an account has quota of it, then with each account's model (the run's: %[3]s)"

// %[1]s the conversation, %[2]s its account, %[3]s the spent model, %[4]s the model it goes on with
const convModelSwitchFmt = "claudeweb: conversation %[1]s: account %[2]s has no quota of %[3]s — the conversation goes on with %[4]s, keeping all it holds"

// accountSpentEndAfter: a conversation whose account's every model is spent ends — another
// account having quota — only when the quota comes back later than this; sooner, it waits.
// 12/03 03:0x a conversation of 36fe9383 ended for a wait of 3m39s, and the person set it at
// 30 minutes.
const accountSpentEndAfter = 30 * time.Minute

// SetAccountsFile: more accounts than the one the clients are made with, read from path now and
// whenever a new conversation is started or an account's quota is spent, so an account written
// there while the kernel runs is taken for the next conversation; bindPath keeps which account
// each conversation is in, across a restart.
func SetAccountsFile(path, bindPath string) {
	a := allAccounts
	a.mu.Lock()
	a.file, a.bindPath = path, bindPath
	if b, err := os.ReadFile(bindPath); err == nil {
		json.Unmarshal(b, &a.conv)
		if a.conv == nil {
			a.conv = map[string]string{}
		}
	}
	if bindPath != "" {
		a.quotaPath = strings.TrimSuffix(bindPath, ".json") + "_quota.json"
		a.loadSpent()
		a.clockPath = strings.TrimSuffix(bindPath, ".json") + "_asked.json"
		if b, err := os.ReadFile(a.clockPath); err == nil {
			json.Unmarshal(b, &a.asked)
		}
	}
	a.reload()
	orgs := a.orgs()
	n := len(orgs)
	a.mu.Unlock()
	log.Printf(accountsLogFmt, n, strings.Join(orgs, " "))
}

// %[1]s the conversation, %[2]s its account, %[3]s how long its quota is spent
const accountSpentEndFmt = "claudeweb: conversation %[1]s: its account %[2]s has no quota for %[3]s and another has — the conversation ends here; what it wrote stays downloadable (downloadConv)"

// AccountSpentError: a conversation's account has spent its quota while another account has
// quota — the conversation ends rather than waiting. 12/03 00:29:28 account 234960c9's quota was
// spent until 03:30 with 36fe9383's unspent, and part 59938fcc slept 3h0m31s in 234960c9 while
// its attempt waited on it.
type AccountSpentError struct {
	Org  string
	Wait time.Duration
	Body string
}

func (e *AccountSpentError) Error() string {
	return "account " + e.Org + " quota spent for " + e.Wait.Truncate(time.Second).String() + ", another account has quota: " + truncBody([]byte(e.Body))
}

// candidates: the accounts to read convID with — its own when its binding is kept; else every
// account, the first first, since a conversation created before its binding was kept (or before
// the accounts changed) may be in any of them.
func (a *webAccounts) candidates(convID string) (out []webAccount, bound bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if w := a.byOrg(a.conv[convID]); w != nil {
		return []webAccount{*w}, true
	}
	for _, w := range a.list {
		out = append(out, *w)
	}
	return out, false
}

// %[1]s what was read, %[2]s the conversation, %[3]s the account, %[4]d status, %[5]s content
// type, %[6]q the body's start
const convNotJSONFmt = "%[1]s %[2]s in account %[3]s: status %[4]d, %[5]s, not JSON: %[6]q"

// titleRe: a page's title, for an answer that is a page and not the conversation.
var titleRe = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)

// readConversation GETs the conversation with query from its account — or, its account not
// kept, from each account until one answers with JSON, which is then kept as its account — and
// says, for an answer that is not JSON, its status, content type and the page's title. 12/03
// 01:07:19 the poll of 5f964d88 was answered with a page, read as "parse conversation: invalid
// character '<' looking for beginning of value", and nothing said what page or from which account.
func (c *Client) readConversation(convID, query, what string) ([]byte, error) {
	accs, bound := c.acc.candidates(convID)
	var lastErr error
	for _, w := range accs {
		base := w.base
		if base == "" {
			base = c.baseURL
		}
		url := fmt.Sprintf("%s/api/organizations/%s/chat_conversations/%s?%s", base, w.org, convID, query)
		req, err := http.NewRequest("GET", url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Cookie", w.cookie)
		req.Header.Set("Content-Type", "application/json")
		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t := bytes.TrimSpace(body)
		if resp.StatusCode == 200 && len(t) > 0 && (t[0] == '{' || t[0] == '[') {
			c.notePage(w.org, false)
			if !bound {
				c.acc.bind(convID, w.org)
			}
			return body, nil
		}
		start := string(t)
		if m := titleRe.FindStringSubmatch(start); m != nil {
			start = "<title>" + strings.TrimSpace(m[1])
		}
		if len(start) > 160 {
			start = start[:160]
		}
		if resp.StatusCode != 200 && len(t) > 0 && t[0] == '{' {
			lastErr = fmt.Errorf("%s %s: status %d", what, convID[:min(8, len(convID))], resp.StatusCode)
			continue
		}
		if bound {
			c.notePage(w.org, true)
		}
		lastErr = fmt.Errorf(convNotJSONFmt, what, convID[:min(8, len(convID))], w.org, resp.StatusCode, resp.Header.Get("Content-Type"), start)
		log.Printf("claudeweb: %v", lastErr)
	}
	if bound && len(accs) == 1 {
		if body, ok := c.readMovedFrom(convID, query, accs[0].org); ok {
			return body, nil
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("%s %s: no account to read it with", what, convID)
	}
	return nil, lastErr
}

// readMovedFrom reads convID, moved before it was made from the account its first send was
// refused in for its quota (noteMoved) to its account `to`, which answered its read with a page:
// from the account it left, where that first send had made it. Read there, the conversation goes
// back to it (movedBack), and the pages `to` answered are not counted against `to`. movedBack
// went with an answer "could not be created" only: 12/11 02:59:19 2e4d1343 answered the first
// sends of 0e31d68a, 9bd9131d and ddfced7d with its opus quota spent, "已使用17，预占中3" — the
// three held there — and they were started again in 36fe9383, whose streams ended with nothing
// and whose every read answered a page from 02:59:20, the account then near being counted as one
// that cannot receive replies.
func (c *Client) readMovedFrom(convID, query, to string) ([]byte, bool) {
	c.pageMu.Lock()
	mv, had := c.moved[convID]
	c.pageMu.Unlock()
	if !had || mv.Org == "" || mv.Org == to {
		return nil, false
	}
	c.acc.mu.Lock()
	var w webAccount
	pw := c.acc.byOrg(mv.Org)
	if pw != nil {
		w = *pw
	}
	c.acc.mu.Unlock()
	if pw == nil {
		return nil, false
	}
	base := w.base
	if base == "" {
		base = c.baseURL
	}
	req, err := http.NewRequest("GET", fmt.Sprintf("%s/api/organizations/%s/chat_conversations/%s?%s", base, w.org, convID, query), nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("Cookie", w.cookie)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, false
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	t := bytes.TrimSpace(body)
	if resp.StatusCode != 200 || len(t) == 0 || (t[0] != '{' && t[0] != '[') {
		return nil, false
	}
	c.notePage(to, false)
	if from, m, ok := c.movedBack(convID); ok {
		log.Printf(convReadMovedBackFmt, convID[:min(8, len(convID))], to, from, m)
	} else {
		c.acc.bind(convID, mv.Org)
		log.Printf(convReadMovedBackFmt, convID[:min(8, len(convID))], to, mv.Org, "")
	}
	return body, true
}

// %[1]s the conversation, %[2]s the account it had moved to, %[3]s the account it is read from,
// %[4]s the model it goes on with there ("" — none of that account's has quota yet)
const convReadMovedBackFmt = "claudeweb: conversation %[1]s: account %[2]s answers its reads with a page — it is read from account %[3]s, where its first send made it, and goes back to it with model %[4]q"

// %[1]s the conversation, %[2]s the account it is started in, %[3]s its model ("" — the request's)
const newConvAccountFmt = "claudeweb: conversation %[1]s is started in account %[2]s with model %[3]q"

// %[1]s the account, %[2]s the conversation
const accountClockLogFmt = "claudeweb: account %[1]s: conversation %[2]s asked once, so the account's quota window starts now and comes back the sooner when the first account's is spent"

// accountClockPrompt: what the one question to an account that is not the first asks.
const accountClockPrompt = "hi"

// StartAccountClocks asks one question, in a conversation of its own, of each account but the
// first, so its quota window is running when the first account's is spent; the kernel's
// conversations still go to the first account whose quota is not spent. 12/03 the person: the
// first account's three hours are enough to fill several conversations, and one conversation
// opened on the other account to start its count is all the turn-taking needs.
func (c *Client) StartAccountClocks(modelName, effort string) {
	// the accounts a new conversation does not start in first, not dropped, not asked within
	// their quota window: 12/03 11:12:04 a restart asked each account again, a question of its
	// quota spent at every restart, and the proxy's refusal at 11:12:05 followed
	c.acc.mu.Lock()
	var rest []webAccount
	first := true
	now := time.Now()
	for _, w := range c.acc.list {
		if w.dropped {
			continue
		}
		if first {
			first = false
			continue
		}
		if t, ok := c.acc.asked[w.org]; ok && now.Sub(t) < accountClockWindow {
			log.Printf(accountClockSkipLogFmt, w.org, t.UTC().Format("15:04:05"))
			continue
		}
		rest = append(rest, *w)
	}
	c.acc.mu.Unlock()
	for _, w := range rest {
		w := w
		go func() {
			conv := generateUUID()
			c.acc.bind(conv, w.org)
			c.acc.noteAsked(w.org)
			body, err := c.Completion(conv, &CompletionRequest{
				Prompt: accountClockPrompt, Model: modelName, Effort: effort, Timezone: "Asia/Shanghai",
				Tools: []WebTool{}, Attachments: []json.RawMessage{}, Files: []json.RawMessage{}, SyncSources: []json.RawMessage{},
				RenderingMode:            "messages",
				CreateConversationParams: &CreateConversationParams{Model: modelName, IncludeConversationPreferences: true},
			})
			if err != nil {
				log.Printf("claudeweb: account %s: its quota window's question was not answered (%v)", w.org, err)
				return
			}
			io.Copy(io.Discard, body)
			body.Close()
			log.Printf(accountClockLogFmt, w.org, conv)
		}()
	}
}

// the PR's model and effort (CLAUDE_WEB_PR_MODEL, CLAUDE_WEB_PR_EFFORT override them)
const (
	prModelDefault  = "claude-opus-5-5"
	prEffortDefault = "medium"
)

// envOrDefault: the environment's value of name, or def when it is unset or empty.
func envOrDefault(name, def string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return def
}

// loadSpent reads the spent quotas kept at quotaPath — those whose reset has not come — into the
// accounts known and, for the others, into savedSpent; the caller holds a.mu. 12/03 the run was
// restarted at 05:2x with account 36fe9383's opus spent until 15:28 and 2e4d1343's not, and the
// kernel, knowing nothing of it, would have started its first conversation with 36fe9383's opus.
func (a *webAccounts) loadSpent() {
	b, err := os.ReadFile(a.quotaPath)
	if err != nil {
		return
	}
	var kept map[string]map[string]time.Time
	if json.Unmarshal(b, &kept) != nil {
		return
	}
	now := time.Now()
	a.savedSpent = map[string]map[string]time.Time{}
	for org, ms := range kept {
		for m, t := range ms {
			if t.After(now) {
				if a.savedSpent[org] == nil {
					a.savedSpent[org] = map[string]time.Time{}
				}
				a.savedSpent[org][m] = t
			}
		}
	}
	for _, w := range a.list {
		if ms := a.savedSpent[w.org]; ms != nil {
			if w.spent == nil {
				w.spent = map[string]time.Time{}
			}
			for m, t := range ms {
				if t.After(w.spent[m]) {
					w.spent[m] = t
				}
			}
		}
	}
	if n := len(a.savedSpent); n > 0 {
		log.Printf(quotaReadLogFmt, n, a.quotaPath)
	}
}

// saveSpent keeps every account's spent quotas whose reset has not come at quotaPath; the caller
// holds a.mu.
func (a *webAccounts) saveSpent() {
	if a.quotaPath == "" {
		return
	}
	now := time.Now()
	kept := map[string]map[string]time.Time{}
	for org, ms := range a.savedSpent {
		for m, t := range ms {
			if t.After(now) {
				if kept[org] == nil {
					kept[org] = map[string]time.Time{}
				}
				kept[org][m] = t
			}
		}
	}
	for _, w := range a.list {
		for m, t := range w.spent {
			if t.After(now) {
				if kept[w.org] == nil {
					kept[w.org] = map[string]time.Time{}
				}
				kept[w.org][m] = t
			}
		}
	}
	if b, err := json.Marshal(kept); err == nil {
		os.MkdirAll(filepath.Dir(a.quotaPath), 0o700)
		tmp := a.quotaPath + ".tmp"
		if os.WriteFile(tmp, b, 0o600) == nil {
			os.Rename(tmp, a.quotaPath)
		}
	}
}

// %[1]d accounts, %[2]s the file
const quotaReadLogFmt = "claudeweb: the spent quotas of %[1]d account(s) read from %[2]s — new conversations start where quota is"

// %[1]s the conversation, %[2]s the refusal's category, %[3]s the model it is sent with now
const refusalModelSwitchFmt = "claudeweb: conversation %[1]s: the preferred model refused its message with nothing said (category %[2]q) — the message is sent again with %[3]s"

// ModelAfterRefusal: for a conversation sent with the preferred model whose round was refused with
// nothing said (stop_reason "refusal"), the model the refusal suggests (its retry_suggestion) or
// else the account's next model with quota, the conversation sent with it from now on; false for
// any other conversation. 12/03 06:44:00 Opus 5.5 refused 2828ec7e with category frontier_llm and
// suggested claude-opus-5. 12/03 06:35:34 to 06:36:09 opus refused,
// with an empty answer, the first message of six conversations of dev_fix_17 in a row, each
// ended after its text rounds, and the attempt was verified having written nothing.
func (c *Client) ModelAfterRefusal(convID, suggested string) (string, bool) {
	next, ok := c.modelAfterRefusal(convID, suggested)
	if ok {
		c.acc.setModel(convID, next)
		c.acc.mu.Lock()
		if c.acc.refused == nil {
			c.acc.refused = map[string]bool{}
		}
		c.acc.refused[convID] = true
		c.acc.mu.Unlock()
	}
	return next, ok
}

// modelAfterRefusal: the model ModelAfterRefusal sends convID on with, the conversation's model
// not changed.
func (c *Client) modelAfterRefusal(convID, suggested string) (string, bool) {
	a := c.acc
	a.mu.Lock()
	cur := a.model[convID]
	w := a.byOrg(a.conv[convID])
	if cur == "" || cur != a.prefer || w == nil {
		a.mu.Unlock()
		return "", false
	}
	now := time.Now()
	next := ""
	// the refusal model first, its quota not asked: a spent quota of it is answered as any is
	if r := refusalModel(); r != "" && r != cur {
		next = r
	}
	// the model the server suggests, when it is not the one refused and its quota is not spent
	if next == "" && suggested != "" && suggested != cur && !w.spentUntil(suggested).After(now) {
		next = suggested
	}
	for _, m := range a.models(w) {
		if next == "" && m != cur && m != "" && !w.spentUntil(m).After(now) {
			next = m
		}
	}
	a.mu.Unlock()
	return next, next != ""
}

// refusalModelDefault: the model a conversation the preferred model refused is sent on with,
// before the model the refusal suggests and the account's own. 12/03 19:03:52 and 19:25:09 Opus
// 5.5 refused the parts 558d3e1d (driver_and_port_map) and 66d6e82d (attention_layer), the server
// moving each to claude-opus-5; the person: such a conversation goes on with Opus 4.6. A scaffold
// until the refusal keys are complete, then taken out.
const refusalModelDefault = "claude-opus-4-6"

// refusalModel: CLAUDE_WEB_REFUSAL_MODEL, refusalModelDefault when it is not set; set empty, a
// refused conversation goes on with the model the refusal suggests or the account's own.
func refusalModel() string {
	if v, ok := os.LookupEnv("CLAUDE_WEB_REFUSAL_MODEL"); ok {
		return strings.TrimSpace(v)
	}
	return refusalModelDefault
}

// startIn keeps a conversation not yet made — its id made here, its first send or the files
// uploaded before it to come — as the account and model a new conversation is started in, when
// no account is kept for it. 12/03 the files of a new conversation were uploaded before its first
// send kept it, each account asked first whether it held the conversation, and the upload sent
// with the first account while the conversation was then started in another.
func (c *Client) startIn(convID string) {
	if _, bound := c.acc.candidates(convID); bound {
		return
	}
	_, org, _, mdl := c.acc.forNew()
	c.acc.bind(convID, org)
	if mdl != "" {
		c.acc.setModel(convID, mdl)
	}
	c.acc.noteAsked(org)
	log.Printf(newConvAccountFmt, convID[:min(8, len(convID))], org, mdl)
}

// accountClockWindow: how long an account's quota window runs once it is asked.
const accountClockWindow = 3 * time.Hour

// noteAsked keeps that org was asked now, across a restart.
func (a *webAccounts) noteAsked(org string) {
	a.mu.Lock()
	if a.asked == nil {
		a.asked = map[string]time.Time{}
	}
	a.asked[org] = time.Now()
	path, data := a.clockPath, map[string]time.Time{}
	for k, v := range a.asked {
		data[k] = v
	}
	a.mu.Unlock()
	if path == "" {
		return
	}
	if b, err := json.Marshal(data); err == nil {
		tmp := path + ".tmp"
		if os.WriteFile(tmp, b, 0o600) == nil {
			os.Rename(tmp, path)
		}
	}
}

// %[1]s the account, %[2]s when it was last asked
const accountClockSkipLogFmt = "claudeweb: account %[1]s was asked at %[2]s, its quota window running — not asked again to start it"

// pagedAccountAfter: how long an account may answer every read of a conversation in it with a page
// before it is taken for an account that cannot answer. 12/08 17:26:56 to 20:23:31 account
// 80008ad8 answered 3679 reads of its five conversations (attn, gdn, weights, driver and the
// integration's own 970cb233) with a page titled "", not one with JSON; each waited 45 minutes
// three times, wrote nothing (tools=0), and attn's file src/driver/q35_attn.cu was its alone.
const pagedAccountAfter = 5 * time.Minute

// pageNow: the clock the page answers are measured on (a test sets it)
var pageNow = time.Now

// errAccountPaged: the conversation's account has answered every read of it with a page
var errAccountPaged = errors.New("its account answers every read of it with a page, not JSON")

// %[1]s the conversation, %[2]s its account, %[3]s since when every read was answered with a page
const accountPagedFmt = "claudeweb: conversation %[1]s: its account %[2]s has answered every read of it with a page, not JSON, for %[3]s — no conversation starts in it for an hour, every model of it counted spent, and this one ends; what it wrote stays downloadable"

// notePage: an account answered a read with a page (paged) or with JSON.
func (c *Client) notePage(org string, paged bool) {
	c.pageMu.Lock()
	defer c.pageMu.Unlock()
	if !paged {
		delete(c.pagedSince, org)
		return
	}
	if c.pagedSince == nil {
		c.pagedSince = map[string]time.Time{}
	}
	if _, ok := c.pagedSince[org]; !ok {
		c.pagedSince[org] = pageNow()
	}
}

// accountPaged: when convID's account has answered every read with a page for pagedAccountAfter,
// it is counted as an organization that cannot receive replies (isOrgRefused) — every model of it
// spent for orgRefusedFor — and an error ends the conversation; nil otherwise.
func (c *Client) accountPaged(convID string) error {
	_, org, _ := c.account(convID)
	c.pageMu.Lock()
	since, ok := c.pagedSince[org]
	c.pageMu.Unlock()
	if !ok {
		return nil
	}
	d := pageNow().Sub(since)
	if d < pagedAccountAfter {
		return nil
	}
	c.acc.spend(org, "", pageNow().Add(orgRefusedFor))
	log.Printf(accountPagedFmt, convID[:min(8, len(convID))], org, d.Round(time.Second))
	return fmt.Errorf("%w: account %s, %s", errAccountPaged, org, d.Round(time.Second))
}
