package claudeweb

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"google.golang.org/adk/v2/kernel"
	"io"
	"log"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ClientConfig configures the claude web API client.
type ClientConfig struct {
	// BaseURL is the base URL of the web API, e.g. "https://chk.aimonkey.plus"
	BaseURL string
	// OrgID is the organization UUID.
	OrgID string
	// Cookie is the full cookie string for authentication.
	Cookie string
	// HTTPClient is optional; defaults to http.DefaultClient.
	HTTPClient *http.Client
}

// Client communicates with the claude.ai web API (or compatible proxy).
type Client struct {
	stats      connStats
	lastOK     atomic.Int64 // unix nanos of the last request that got a response (conn_warm.go)
	baseURL    string
	acc        *webAccounts // the accounts, and the one each conversation is in (accounts.go)
	httpClient *http.Client
	pageMu     sync.Mutex
	pagedSince map[string]time.Time      // account → its first page answered to a read, no JSON since (accounts.go)
	uploads    map[string][]uploadedFile // conversation → the files uploaded to it (upload.go)
	moved      map[string]movedFrom      // conversation → the account it left before it started
}

// NewClient creates a new web API client.
func NewClient(cfg ClientConfig) *Client {
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{
			Transport: &http.Transport{
				TLSHandshakeTimeout:   8 * time.Second,
				ResponseHeaderTimeout: 60 * time.Second,
				Proxy:                 http.ProxyFromEnvironment,
			},
		}
	}
	apiWin.setAccount(windowAccount(cfg.Cookie)) // the window counts this account's requests
	return &Client{
		baseURL:    cfg.BaseURL,
		acc:        newWebAccounts(cfg.OrgID, cfg.Cookie),
		httpClient: withBrowserHeaders(hc), // the site's page's headers (browser_headers.go)
	}
}

// Completion sends a completion request and returns the raw SSE response body.
// The caller is responsible for closing the body.
func (c *Client) Completion(convID string, req *CompletionRequest) (io.ReadCloser, error) {
	// the send that creates the conversation (its id made here, RunConversation) goes to the
	// account a new conversation is started on, and the conversation is kept as that account's
	if req != nil && req.CreateConversationParams != nil {
		c.startIn(convID)
	}
	effort := ""
	if req != nil {
		effort = req.Effort
		c.acc.applyModel(convID, req, effort)
	}
	base, orgID, cookie := c.account(convID)
	url := fmt.Sprintf("%s/api/organizations/%s/chat_conversations/%s/completion",
		base, orgID, convID)

	// the message is sent written as outboundWords has it (outbound.go)
	if req != nil {
		req.Prompt = outbound(req.Prompt)
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	// onQuota: the account's quota of the request's model is spent for waitDur — the conversation,
	// not yet made (its first send), is started wherever a new conversation would be; made, it goes
	// on with its account's next model; it ends when every model of its account is spent for more
	// than accountSpentEndAfter and another account has quota. handled: the request is sent again.
	// 12/03 the run restarted with 36fe9383's opus spent and 2e4d1343's not: the first conversation
	// would have gone on with 36fe9383's sonnet, a conversation not yet made being free to go to
	// 2e4d1343's opus.
	onQuota := func(errStr string, waitDur time.Duration) (handled bool, all time.Time, end error) {
		all = c.acc.spend(orgID, req.Model, time.Now().Add(waitDur))
		if req.CreateConversationParams != nil && all.IsZero() {
			if _, org, _, m := c.acc.forNew(); org != "" && (org != orgID || m != req.Model) {
				if org != orgID {
					c.noteMoved(convID, orgID, req.Model)
				}
				c.acc.bind(convID, org)
				if m != "" {
					c.acc.setModel(convID, m)
				}
				c.acc.applyModel(convID, req, effort)
				base, orgID, cookie = c.account(convID)
				url = fmt.Sprintf("%s/api/organizations/%s/chat_conversations/%s/completion", base, orgID, convID)
				req.Files = c.reuploadMoved(convID, req.Files)
				if b, merr := json.Marshal(req); merr == nil {
					body = b
				}
				log.Printf(newConvAccountFmt, convID[:min(8, len(convID))], orgID, m)
				return true, all, nil
			}
		}
		if next, ok := c.acc.nextModel(orgID, req.Model, convID); ok {
			// another model of the same account has quota: the conversation goes on with it,
			// keeping all it holds
			log.Printf(convModelSwitchFmt, convID[:min(8, len(convID))], orgID, req.Model, next)
			c.acc.setModel(convID, next)
			c.acc.applyModel(convID, req, effort)
			if b, merr := json.Marshal(req); merr == nil {
				body = b
			}
			return true, all, nil
		}
		if all.IsZero() && waitDur > accountSpentEndAfter {
			// another account has quota: the conversation, which lives in this one's
			// organization, ends here rather than sleeping, and the kernel's next conversations go
			// to that account; what it wrote stays downloadable
			log.Printf(accountSpentEndFmt, convID, orgID, waitDur.Truncate(time.Second))
			return true, all, &AccountSpentError{Org: orgID, Wait: waitDur, Body: errStr}
		}
		return false, all, nil
	}

	// alive while bytes arrive, cancelled after streamIdleMax without any (stream_progress.go)
	ctx, watch := newProgressContext()
	httpReq, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	if err != nil {
		watch.stop()
		return nil, fmt.Errorf("create request: %w", err)
	}

	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("anthropic-client-platform", "web_claude_ai")
	httpReq.Header.Set("anthropic-client-version", "1.0.0")
	httpReq.Header.Set("Cookie", cookie)
	httpReq = httpReq.WithContext(httptrace.WithClientTrace(httpReq.Context(), c.stats.trace()))

	maxRetries := 6
	backoffs := []time.Duration{1 * time.Second, 1 * time.Second, 2 * time.Second, 2 * time.Second, 3 * time.Second, 3 * time.Second}
	var lastErr error

	// a cold pool: race fresh handshakes first, so this request finds a live connection
	if c.coldPool() {
		c.warm("idle pool")
	}

	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			// the last attempt's handshake did not complete: race several now instead of
			// trying one more after the backoff
			if errIsHandshake(lastErr) {
				c.warm("handshake failed")
			}
			wait := backoffs[attempt-1]
			log.Printf("claudeweb: retry %d/%d after %v", attempt, maxRetries, wait)
			time.Sleep(wait)
			watch.stop()
			ctx, watch = newProgressContext()
			httpReq, _ = http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
			httpReq.Header.Set("Accept", "text/event-stream")
			httpReq.Header.Set("Content-Type", "application/json")
			httpReq.Header.Set("anthropic-client-platform", "web_claude_ai")
			httpReq.Header.Set("anthropic-client-version", "1.0.0")
			httpReq.Header.Set("Cookie", cookie)
			httpReq = httpReq.WithContext(httptrace.WithClientTrace(httpReq.Context(), c.stats.trace()))
		}

		// every attempt that reaches the proxy is a question to it (api_window.go). Waiting
		// for a slot is the kernel sleeping on purpose, not a silent stream: 11/12 03:47 a
		// 5m7s wait for a slot was judged "no byte from the stream for 5m0s" and the
		// request, not yet sent, was cancelled.
		watch.pause()
		slot := windowFor(cookie).acquire()
		watch.touch()
		resp, err := c.httpClient.Do(httpReq)
		if err == nil {
			c.markOK()
		}
		if err != nil {
			if requestNeverSent(err) {
				windowFor(cookie).refund(slot)
			}
			lastErr = fmt.Errorf("http request: %w", err)
			log.Printf("claudeweb: attempt %d http error: %v", attempt, err)
			continue
		}

		if resp.StatusCode >= 400 && resp.StatusCode != http.StatusOK {
			errBody, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			errStr := string(errBody)
			log.Printf("claudeweb: attempt %d status %d: %s", attempt, resp.StatusCode, truncBody(errBody))

			if isRateLimit(errStr) {
				if isProxyThrottle(errStr) {
					windowFor(cookie).throttled() // the window lets out no more than the proxy took (api_window.go)
					if waitDur := parseRetryAfter(errStr); waitDur > 0 {
						// the account's quota is spent until then: new conversations go to another
						// account (accounts.go), and no unit is started only while every account's is
						handled, all, end := onQuota(errStr, waitDur)
						if end != nil {
							watch.stop()
							return nil, end
						}
						if handled {
							lastErr = &RateLimitError{Body: errStr}
							continue
						}
						if !all.IsZero() {
							kernel.SetProxyQuotaSpent(all)
						}
						log.Printf("claudeweb: proxy throttle, sleeping %v until quota resets", waitDur)
						watch.pause()
						sleepWithHeartbeat(waitDur)
					} else {
						log.Printf("claudeweb: proxy throttle, waiting 2 minutes before retry")
						watch.pause()
						sleepWithHeartbeat(2 * time.Minute)
					}
					lastErr = &RateLimitError{Body: errStr}
					continue
				}
				// the account's limit of a model, with when it resets ("您当前账号的模型
				// claude-opus-5-5-medium-thinking 使用次数已达到限制 … 请2026-12-03 15:28:13后重试"):
				// the model's quota is the account's spent, and the conversation goes on with the
				// account's next model, as for the proxy's refusal above. 12/03 05:17:55 opus's 20 of
				// 3 hours were spent on 36fe9383 and the conversations switched effort, medium to
				// high and back, and waited 2h9m56s, sonnet unasked.
				if waitDur := parseRetryAfter(errStr); waitDur > 0 && req != nil {
					handled, _, end := onQuota(errStr, waitDur)
					if end != nil {
						watch.stop()
						return nil, end
					}
					if handled {
						lastErr = &RateLimitError{Body: errStr}
						continue
					}
				}
				// the account's limit says when it resets ("请2026-11-12 05:25:05后重试"): 11/11
				// 19:07-20:35 without it each effort was retried every 3 minutes for 10 hours
				lastErr = &RateLimitError{Body: errStr, RetryAfter: parseRetryAfter(errStr)}
				watch.stop()
				return nil, lastErr
			}

			if resp.StatusCode == 403 && contains(errStr, "Just a moment") {
				// Cloudflare challenge — IP flagged, wait and retry
				log.Printf("claudeweb: Cloudflare challenge, waiting 3 minutes before retry")
				watch.pause()
				sleepWithHeartbeat(3 * time.Minute)
				lastErr = fmt.Errorf("cloudflare 403: challenge page")
				continue
			}

			if isOrgRefused(errStr) && req != nil {
				c.acc.spend(orgID, "", time.Now().Add(orgRefusedFor))
				handled, _, end := onQuota(errStr, orgRefusedFor)
				if end != nil {
					watch.stop()
					return nil, end
				}
				if handled {
					lastErr = fmt.Errorf("API %d: %s", resp.StatusCode, truncBody(errBody))
					continue
				}
			}
			if isAccountRefused(errStr) {
				kernel.SetProxyAccountUnusable(truncBody(errBody))
			}
			if createRetryable(errStr) && req != nil {
				// a conversation the account it moved to cannot create goes back to the account it
				// left, on a model of it with quota (movedBack)
				if from, m, ok := c.movedBack(convID); ok {
					c.acc.applyModel(convID, req, effort)
					base, orgID, cookie = c.account(convID)
					url = fmt.Sprintf("%s/api/organizations/%s/chat_conversations/%s/completion", base, orgID, convID)
					req.Files = c.reuploadMoved(convID, req.Files)
					if b, merr := json.Marshal(req); merr == nil {
						body = b
					}
					log.Printf(convMovedBackFmt, convID[:min(8, len(convID))], from, m)
				}
			}
			if resp.StatusCode >= 500 || createRetryable(errStr) {
				lastErr = fmt.Errorf("API %d: %s", resp.StatusCode, truncBody(errBody))
				continue
			}
			// the request is over: its silence clock stops with it. Left running, it said five
			// minutes later "no byte from the stream for 5m0s — cancelling it" about a request
			// that had no stream (11/21 05:49:17, while the round of fe0b9e5d went on unharmed)
			watch.stop()
			return nil, fmt.Errorf("API %d: %s", resp.StatusCode, truncBody(errBody))
		}

		kernel.ProxyAccountAnswered()
		windowFor(cookie).answered()
		return &progressBody{ReadCloser: resp.Body, w: watch}, nil
	}

	// slow retry phase: network may recover in a few minutes.
	// especially important for Continue (writeback) where the child's work is done.
	log.Printf("claudeweb: fast retries exhausted, entering slow retry (3 attempts, 3min intervals)")
	for slowAttempt := 0; slowAttempt < 3; slowAttempt++ {
		watch.pause()
		sleepWithHeartbeat(3 * time.Minute)
		log.Printf("claudeweb: slow retry %d/3", slowAttempt+1)
		watch.stop()
		ctx, watch = newProgressContext()
		httpReq, _ = http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
		httpReq.Header.Set("Accept", "text/event-stream")
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("anthropic-client-platform", "web_claude_ai")
		httpReq.Header.Set("anthropic-client-version", "1.0.0")
		httpReq.Header.Set("Cookie", cookie)
		httpReq = httpReq.WithContext(httptrace.WithClientTrace(httpReq.Context(), c.stats.trace()))
		watch.pause()
		slot := windowFor(cookie).acquire()
		watch.touch()
		resp, err := c.httpClient.Do(httpReq)
		if err == nil {
			c.markOK()
		}
		if err != nil {
			if requestNeverSent(err) {
				windowFor(cookie).refund(slot)
			}
			lastErr = fmt.Errorf("http request: %w", err)
			log.Printf("claudeweb: slow retry %d/3 http error: %v", slowAttempt+1, err)
			continue
		}
		if resp.StatusCode >= 400 {
			errBody, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			lastErr = fmt.Errorf("API %d: %s", resp.StatusCode, truncBody(errBody))
			if isAccountRefused(string(errBody)) {
				kernel.SetProxyAccountUnusable(truncBody(errBody))
			}
			log.Printf("claudeweb: slow retry %d/3 status %d", slowAttempt+1, resp.StatusCode)
			continue
		}
		kernel.ProxyAccountAnswered()
		windowFor(cookie).answered()
		return &progressBody{ReadCloser: resp.Body, w: watch}, nil
	}

	watch.stop()
	return nil, lastErr
}

func (c *Client) CreateConversation(name, modelName string) (string, error) {
	base, orgID, cookie := c.newAccount()
	return c.createIn(base, orgID, cookie, name, modelName)
}

// createIn creates a conversation in the account of orgID and keeps it as the conversation's.
func (c *Client) createIn(base, orgID, cookie, name, modelName string) (string, error) {
	url := fmt.Sprintf("%s/api/organizations/%s/chat_conversations",
		base, orgID)

	body, err := json.Marshal(map[string]interface{}{
		"name":  name,
		"model": modelName,
	})
	if err != nil {
		return "", err
	}

	req, err := http.NewRequest("POST", url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", cookie)
	req.Header.Set("anthropic-client-platform", "web_claude_ai")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("create conversation: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("create conversation %d: %s", resp.StatusCode, truncBody(respBody))
	}

	var result struct {
		UUID string `json:"uuid"`
		ID   string `json:"id"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return "", fmt.Errorf("parse create response: %w (body: %s)", err, truncBody(respBody))
	}
	convID := result.UUID
	if convID == "" {
		convID = result.ID
	}
	if convID == "" {
		return "", fmt.Errorf("no conversation id in response: %s", truncBody(respBody))
	}
	c.acc.bind(convID, orgID)
	return convID, nil
}

func (c *Client) DownloadConversation(convID string) (string, error) {
	// tree=True: return the full message tree, not just the last leaf.
	// rendering_mode=messages: raw message format with tool_use/tool_result.
	// render_all_tools=true: include tool_use input (create_file file_text).
	// consistency=strong: don't return stale cache if remote just wrote.
	body, err := c.readConversation(convID, "tree=True&rendering_mode=messages&render_all_tools=true&consistency=strong", "download")
	if err != nil {
		return "", err
	}

	var conv struct {
		// the model the SERVER has recorded for this conversation (it can differ from the
		// one we request: a model_update event changes it mid-stream)
		Model        string `json:"model"`
		ChatMessages []struct {
			Sender  string            `json:"sender"`
			Content []json.RawMessage `json:"content"`
		} `json:"chat_messages"`
	}
	if err := json.Unmarshal(body, &conv); err != nil {
		return string(body), nil
	}

	var md strings.Builder
	var createdFiles int
	for _, msg := range conv.ChatMessages {
		for _, raw := range msg.Content {
			var block struct {
				Type    string          `json:"type"`
				Text    string          `json:"text"`
				Name    string          `json:"name"`
				Input   json.RawMessage `json:"input"`
				Content json.RawMessage `json:"content"`
			}
			if json.Unmarshal(raw, &block) != nil {
				continue
			}

			switch block.Type {
			case "text":
				if msg.Sender == "assistant" && len(block.Text) > 0 {
					md.WriteString(block.Text)
					md.WriteString("\n\n")
				}
			case "tool_use":
				if block.Name == "create_file" || block.Name == "str_replace" {
					// create_file: input has {path, file_text}
					// this is the primary output channel for theory/code.
					// even if SSE broke mid-stream, the remote conversation
					// has the full file_text in its message history.
					var inp struct {
						Path     string `json:"path"`
						FileText string `json:"file_text"`
					}
					if json.Unmarshal(block.Input, &inp) == nil && inp.FileText != "" {
						md.WriteString(fmt.Sprintf("\n## FILE: %s\n", inp.Path))
						md.WriteString(inp.FileText)
						md.WriteString("\n\n")
						createdFiles++
					}
				} else if block.Name == "bash_tool" || block.Name == "bash" {
					var inp struct {
						Command string `json:"command"`
					}
					if json.Unmarshal(block.Input, &inp) == nil && inp.Command != "" {
						md.WriteString("$ " + inp.Command + "\n")
					}
				}
			case "tool_result":
				// shell execution output — compile results, test output
				var content string
				if json.Unmarshal(block.Content, &content) == nil {
					if len(content) > 0 {
						md.WriteString(content)
						md.WriteString("\n\n")
					}
				} else {
					var parts []struct {
						Type string `json:"type"`
						Text string `json:"text"`
					}
					if json.Unmarshal(block.Content, &parts) == nil {
						for _, p := range parts {
							if p.Type == "text" && len(p.Text) > 0 {
								md.WriteString(p.Text)
								md.WriteString("\n\n")
							}
						}
					}
				}
			}
		}
	}
	log.Printf("claudeweb: downloaded %s: %d chars from %d messages (%d created files) server-side model=%q",
		convID[:8], md.Len(), len(conv.ChatMessages), createdFiles, conv.Model)
	return md.String(), nil
}

// DownloadConversationRaw returns the raw JSON body of a conversation.
// same request as DownloadConversation but no parsing — caller handles it.
func (c *Client) DownloadConversationRaw(convID string) ([]byte, error) {
	return c.readConversation(convID, "tree=True&rendering_mode=messages&render_all_tools=true&consistency=strong", "download-raw")
}

// DownloadFile downloads a file from the remote sandbox (create_file outputs).
// uses the wiggle/download-file endpoint. parameters only, no text content.
func (c *Client) DownloadFile(convID, filePath string) ([]byte, error) {
	base, orgID, cookie := c.account(convID)
	url := fmt.Sprintf("%s/api/organizations/%s/conversations/%s/wiggle/download-file?path=%s",
		base, orgID, convID, filePath)
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cookie", cookie)
	req.Header.Set("Accept", "*/*")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("download-file %s %s: status %d", convID[:8], filePath, resp.StatusCode)
	}
	log.Printf("claudeweb: download-file %s %s: %d bytes", convID[:8], filePath, len(body))
	return body, nil
}

func (c *Client) StopResponse(convID string) error {
	base, orgID, cookie := c.account(convID)
	url := fmt.Sprintf("%s/api/organizations/%s/chat_conversations/%s/stop_response",
		base, orgID, convID)
	body, _ := json.Marshal(map[string]string{})
	req, err := http.NewRequest("POST", url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", cookie)
	req.Header.Set("anthropic-client-platform", "web_claude_ai")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	log.Printf("claudeweb: stop_response %s -> %d", convID[:8], resp.StatusCode)
	return nil
}

// RecoveredTool is a tool_use block extracted from a downloaded conversation.
type RecoveredTool struct {
	ID    string
	Name  string
	Input string // raw JSON
}

// DownloadLastTools downloads a conversation and extracts tool_use blocks from
// the last assistant message. used for SSE recovery: the server finished generating
// but the SSE stream broke, so we download the complete response and extract the
// tools we missed.
func (c *Client) DownloadLastTools(convID string) ([]RecoveredTool, error) {
	raw, err := c.DownloadConversationEventual(convID)
	if err != nil {
		return nil, err
	}

	var conv struct {
		ChatMessages []struct {
			Sender  string            `json:"sender"`
			Content []json.RawMessage `json:"content"`
		} `json:"chat_messages"`
	}
	if err := json.Unmarshal(raw, &conv); err != nil {
		return nil, fmt.Errorf("parse conversation: %w", err)
	}

	// find the last assistant message
	var lastAssistant []json.RawMessage
	for i := len(conv.ChatMessages) - 1; i >= 0; i-- {
		if conv.ChatMessages[i].Sender == "assistant" {
			lastAssistant = conv.ChatMessages[i].Content
			break
		}
	}
	if lastAssistant == nil {
		return nil, fmt.Errorf("no assistant message found")
	}

	var tools []RecoveredTool
	for _, raw := range lastAssistant {
		var block struct {
			Type  string          `json:"type"`
			ID    string          `json:"id"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		}
		if json.Unmarshal(raw, &block) != nil || block.Type != "tool_use" {
			continue
		}
		tools = append(tools, RecoveredTool{
			ID:    block.ID,
			Name:  block.Name,
			Input: string(block.Input),
		})
	}
	return tools, nil
}

// CompletionStatus checks if a conversation's generation is still in progress.
// lightweight GET — no completion request, no quota consumed, no side effects.
// this is the endpoint the real browser client uses for SSE recovery.
// returns: pending (still generating), error state, or idle (done).
func (c *Client) CompletionStatus(convID string) (pending bool, isError bool, err error) {
	base, orgID, cookie := c.account(convID)
	url := fmt.Sprintf("%s/api/organizations/%s/chat_conversations/%s/completion_status?poll=false",
		base, orgID, convID)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return false, false, fmt.Errorf("create status request: %w", err)
	}
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", cookie)
	req.Header.Set("anthropic-client-platform", "web_claude_ai")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return false, false, fmt.Errorf("status http: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return false, false, fmt.Errorf("status %d: %s", resp.StatusCode, truncBody(body))
	}

	var status struct {
		IsPending bool   `json:"is_pending"`
		IsError   bool   `json:"is_error"`
		ErrorCode string `json:"error_code"`
	}
	if json.Unmarshal(body, &status) != nil {
		return false, false, fmt.Errorf("parse status: %s", truncBody(body))
	}

	return status.IsPending, status.IsError, nil
}

// DownloadConversationEventual downloads a conversation with eventual consistency
// and return_dangling_human_message=true — the parameters the real browser client
// uses after SSE recovery, which ensures the latest assistant message is included.
func (c *Client) DownloadConversationEventual(convID string) ([]byte, error) {
	return c.readConversation(convID, "tree=True&rendering_mode=messages&render_all_tools=true&consistency=eventual&return_dangling_human_message=true", "download-eventual")
}

// ProbeConvBusy checks if a remote conversation's code execution environment is busy.
// Sends a minimal completion request. If the server returns wiggle_container_in_use,
// the remote is still running (SSE dropped but execution continues).
// Returns:
//   - true, nil:  remote is busy
//   - false, nil: remote is idle (accepted the probe or returned non-busy error)
//   - false, err: network error, inconclusive
func (c *Client) ProbeConvBusy(convID string) (bool, error) {
	base, orgID, cookie := c.account(convID)
	url := fmt.Sprintf("%s/api/organizations/%s/chat_conversations/%s/completion",
		base, orgID, convID)

	probeReq := map[string]interface{}{
		"prompt":         "continue",
		"model":          "claude-sonnet-4-6",
		"timezone":       "Asia/Shanghai",
		"locale":         "en-US",
		"effort":         "low",
		"thinking_mode":  "off",
		"rendering_mode": "messages",
		"attachments":    []interface{}{},
		"files":          []interface{}{},
		"sync_sources":   []interface{}{},
		"tools":          []interface{}{},
	}

	body, err := json.Marshal(probeReq)
	if err != nil {
		return false, fmt.Errorf("marshal probe: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	if err != nil {
		return false, fmt.Errorf("create probe request: %w", err)
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("anthropic-client-platform", "web_claude_ai")
	req.Header.Set("Cookie", cookie)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return false, fmt.Errorf("probe http: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == 200 {
		// remote accepted the probe — it was idle. BUT the probe message ("continue")
		// may go to a stale/reset context and generate garbage (e.g. metamaterials).
		// immediately stop the response so it doesn't contaminate the conversation.
		resp.Body.Close()
		if stopErr := c.StopResponse(convID); stopErr != nil {
			log.Printf("claudeweb: probe %s → 200 (idle), stop failed: %v", convID[:8], stopErr)
		} else {
			log.Printf("claudeweb: probe %s → 200 (idle, stopped)", convID[:8])
		}
		return false, nil
	}

	errBody, _ := io.ReadAll(resp.Body)
	errStr := string(errBody)

	if strings.Contains(errStr, "wiggle_container_in_use") || strings.Contains(errStr, "Another response is already running") {
		log.Printf("claudeweb: probe %s → busy (container_in_use)", convID[:8])
		return true, nil
	}

	// rate limit or other error — inconclusive about busy-ness
	log.Printf("claudeweb: probe %s → %d: %s", convID[:8], resp.StatusCode, truncBody(errBody))
	return false, nil
}

func truncBody(b []byte) string {
	s := string(b)
	if len(s) > 300 {
		return s[:300] + "..."
	}
	return s
}

type RateLimitError struct {
	Body       string
	RetryAfter time.Duration
}

func (e *RateLimitError) Error() string {
	if e.RetryAfter > 0 {
		return fmt.Sprintf("rate limit: retry after %v", e.RetryAfter)
	}
	return "rate limit: " + truncBody([]byte(e.Body))
}

// parseRetryAfter: extract "请 2026-10-18 13:40:00 后重试" or "try again after 2026-10-18 13:40:00"
// returns duration until that time, or 0 if not parseable.
func parseRetryAfter(body string) time.Duration {
	// look for YYYY-MM-DD HH:MM:SS pattern
	for i := 0; i+18 < len(body); i++ {
		if body[i] >= '2' && body[i] <= '2' && body[i+4] == '-' && body[i+7] == '-' && body[i+10] == ' ' && body[i+13] == ':' && body[i+16] == ':' {
			ts := body[i : i+19]
			// try parsing with Shanghai timezone (proxy is Chinese)
			loc, _ := time.LoadLocation("Asia/Shanghai")
			if loc == nil {
				loc = time.FixedZone("CST", 8*3600)
			}
			t, err := time.ParseInLocation("2006-01-02 15:04:05", ts, loc)
			if err == nil {
				dur := time.Until(t)
				if dur > 0 {
					return dur
				}
			}
		}
	}
	return 0
}

func isRateLimit(body string) bool {
	return len(body) > 0 &&
		(contains(body, "使用次数已达到限制") ||
			contains(body, "使用次数已达上限") ||
			contains(body, "usage count has reached") ||
			contains(body, "rate limit") ||
			contains(body, "usage limit") ||
			contains(body, "为防止claude封号") ||
			contains(body, "提问次数已达上限") ||
			contains(body, "频率过快") ||
			contains(body, "count has reached the limit"))
}

// isAccountRefused: the proxy refuses the account itself, not a request ("你当前的车暂时无法使用，
// 请重新选择车辆", 403 — 11/19 08:29:51): no unit is started beside the running ones until a
// request of the account is answered again (kernel/proxy_quota.go).
const orgRefusedFor = time.Hour

func isOrgRefused(body string) bool {
	return contains(body, "can't receive replies from Claude")
}

func isAccountRefused(body string) bool {
	return contains(body, "重新选择车辆") || contains(body, "车暂时无法使用")
}

func isProxyThrottle(body string) bool {
	return contains(body, "为防止claude封号") ||
		contains(body, "提问次数已达上限") ||
		contains(body, "频率过快") ||
		contains(body, "count has reached the limit")
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && searchStr(s, sub)
}

func searchStr(s, sub string) bool {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// %[1]s the conversation, %[2]s the account it goes back to, %[3]s the model
const convMovedBackFmt = "claudeweb: conversation %[1]s: the account it moved to cannot create it — it goes back to account %[2]s, where its first send was answered, with model %[3]q"

// movedFrom: a conversation not yet started that moved to another account, its own spent — the
// account it left and the model refused there.
type movedFrom struct{ Org, Model string }

func (c *Client) noteMoved(convID, org, model string) {
	c.pageMu.Lock()
	defer c.pageMu.Unlock()
	if c.moved == nil {
		c.moved = map[string]movedFrom{}
	}
	if _, ok := c.moved[convID]; !ok {
		c.moved[convID] = movedFrom{Org: org, Model: model}
	}
}

// movedBack: when the account a conversation moved to answers that it could not be created, the
// conversation goes back to the account it left, on a model of it with quota — the first send there,
// refused for its quota, had already made it. 12/09 06:25:53 and 06:26:18 the build and moe
// conversations 86119972 and d29e87f6, refused for 302664fb's opus quota and moved to 80008ad8, were
// answered "Conversation could not be created" at every one of their fast and slow retries for 16
// and 20 minutes and ended with no round, while 302664fb's sonnet answered a7187630 and 1a9e3314;
// 12/05 16:56:38 9292c4ea, moved to d39b0e5e, was answered the same (6192cfdd).
func (c *Client) movedBack(convID string) (org, model string, ok bool) {
	c.pageMu.Lock()
	mv, had := c.moved[convID]
	c.pageMu.Unlock()
	if !had {
		return "", "", false
	}
	m, ok := c.acc.nextModel(mv.Org, mv.Model, convID)
	if !ok {
		return "", "", false
	}
	c.pageMu.Lock()
	delete(c.moved, convID)
	c.pageMu.Unlock()
	c.acc.bind(convID, mv.Org)
	c.acc.setModel(convID, m)
	return mv.Org, m, true
}

func createRetryable(body string) bool {
	return contains(body, "could not be created") && contains(body, "try again")
}
