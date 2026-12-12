package claudeweb

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/adk/v2/kernel"
	"google.golang.org/adk/v2/model"
)

// 12/03 06:35 opus answered the first message of six dev_fix_17 conversations with a refusal and
// nothing in it, each ended after its text rounds: the conversation sends the same message again
// with its account's own model, and goes on with it
func TestARefusedRoundIsSentAgainWithTheAccountsModel(t *testing.T) {
	t.Setenv("CLAUDE_WEB_REFUSAL_MODEL", "") // the path without the refusal model
	old := allAccounts
	allAccounts = newAccountsState()
	t.Cleanup(func() { allAccounts = old })
	var mu sync.Mutex
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/completion") {
			w.WriteHeader(404)
			return
		}
		b, _ := io.ReadAll(r.Body)
		var req CompletionRequest
		json.Unmarshal(b, &req)
		mu.Lock()
		sent = append(sent, req.Model+"|"+req.Prompt)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		evs := []struct{ name, data string }{
			{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"refusal","stop_sequence":null,"stop_details":{"type":"refusal","category":"frontier_llm","explanation":"Opus 5.5 的安全防护机制标记了此消息。","retry_suggestion":{"model":"claude-opus-5","thinking":{"type":"effort_and_mode","effort":"medium","mode":"auto"}}}}}`},
			{"message_stop", `{"type":"message_stop"}`},
		}
		if req.Model != "claude-opus-5-5" {
			evs = []struct{ name, data string }{
				{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
				{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"answered"}}`},
				{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`},
				{"message_stop", `{"type":"message_stop"}`},
			}
		}
		for _, ev := range evs {
			w.Write([]byte("event: " + ev.name + "\ndata: " + ev.data + "\n\n"))
		}
	}))
	defer srv.Close()
	oldWin := apiWin
	apiWin = newAPIWindow(1000, time.Minute)
	t.Cleanup(func() { apiWin = oldWin })
	SetPreferredModel("claude-opus-5-5", "medium", "claude-sonnet-4-6")
	before, _ := filepath.Glob(filepath.Join(os.TempDir(), "einsteinos_diag", "*.message.md"))
	m := NewModel(NewClient(ClientConfig{BaseURL: srv.URL, OrgID: "orgA", Cookie: "a=1"}), "claude-sonnet-4-6", "medium")
	kernel.SetForkRole("detect_dev")
	req := m.newCompletionRequest("the task")
	req.CreateConversationParams = &CreateConversationParams{Model: "claude-sonnet-4-6"}
	var got strings.Builder
	m.completionLoop(context.Background(), "conv-refused-1", req, false,
		func(r *model.LLMResponse, err error) bool {
			if r != nil && r.Content != nil {
				for _, p := range r.Content.Parts {
					got.WriteString(p.Text)
				}
			}
			return true
		}, true)
	mu.Lock()
	defer mu.Unlock()
	// the model the refusal suggests: claude-opus-5
	if len(sent) < 2 || !strings.HasPrefix(sent[0], "claude-opus-5-5|") || !strings.HasPrefix(sent[1], "claude-opus-5|") ||
		!strings.Contains(sent[1], "the task") || !strings.Contains(got.String(), "answered") {
		t.Fatalf("%q %q", sent, got.String())
	}
	// the refused message, as sent, is kept whole for the person to try its words (no dev
	// repository named here: on this machine)
	after, _ := filepath.Glob(filepath.Join(os.TempDir(), "einsteinos_diag", "*.message.md"))
	found := false
	for _, f := range after {
		if !containsStr(before, f) {
			if b, _ := os.ReadFile(f); strings.Contains(string(b), "the task") {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("no whole message kept: %v", after)
	}
}

func containsStr(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// 12/03 19:03:52 the part 558d3e1d was moved by the server from claude-opus-5-5 to claude-opus-5 in
// the middle of its first round, reason "refusal", and ended: the round is refused instead, its
// message sent again with the refusal model, and the conversation goes on with it
func TestARoundTheServerMovesForARefusalIsSentAgainWithTheRefusalModel(t *testing.T) {
	var settledBefore []int
	var sentN int
	oldSettle := refusedRoundSettle
	refusedRoundSettle = func(c *Client, convID string) { settledBefore = append(settledBefore, sentN) }
	t.Cleanup(func() { refusedRoundSettle = oldSettle })
	old := allAccounts
	allAccounts = newAccountsState()
	t.Cleanup(func() { allAccounts = old })
	var mu sync.Mutex
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/completion") {
			w.WriteHeader(404)
			return
		}
		b, _ := io.ReadAll(r.Body)
		var req CompletionRequest
		json.Unmarshal(b, &req)
		mu.Lock()
		sent = append(sent, req.Model+"|"+req.Prompt)
		sentN = len(sent)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		evs := []struct{ name, data string }{
			{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"I will"}}`},
			{"model_update", `{"type":"model_update","from_model":{"model":"claude-opus-5-5","thinking":{"type":"effort_and_mode","effort":"medium","mode":"auto"}},"to_model":{"model":"claude-opus-5","thinking":{"type":"effort_and_mode","effort":"medium","mode":"auto"}},"reason":"refusal","category":"frontier_llm","explanation":"Opus 5.5 的安全防护机制标记了此消息。"}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" go on as opus-5"}}`},
			{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`},
			{"message_stop", `{"type":"message_stop"}`},
		}
		if req.Model != "claude-opus-5-5" {
			evs = []struct{ name, data string }{
				{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
				{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"answered"}}`},
				{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`},
				{"message_stop", `{"type":"message_stop"}`},
			}
		}
		for _, ev := range evs {
			w.Write([]byte("event: " + ev.name + "\ndata: " + ev.data + "\n\n"))
		}
	}))
	defer srv.Close()
	oldWin := apiWin
	apiWin = newAPIWindow(1000, time.Minute)
	t.Cleanup(func() { apiWin = oldWin })
	SetPreferredModel("claude-opus-5-5", "medium", "claude-sonnet-4-6")
	m := NewModel(NewClient(ClientConfig{BaseURL: srv.URL, OrgID: "orgA", Cookie: "a=1"}), "claude-sonnet-4-6", "medium")
	kernel.SetForkRole("detect_dev")
	req := m.newCompletionRequest("the task")
	req.CreateConversationParams = &CreateConversationParams{Model: "claude-sonnet-4-6"}
	var got strings.Builder
	m.completionLoop(context.Background(), "conv-moved-1", req, false,
		func(r *model.LLMResponse, err error) bool {
			if r != nil && r.Content != nil {
				for _, p := range r.Content.Parts {
					got.WriteString(p.Text)
				}
			}
			return true
		}, true)
	mu.Lock()
	defer mu.Unlock()
	if len(sent) < 2 || !strings.HasPrefix(sent[0], "claude-opus-5-5|") || !strings.HasPrefix(sent[1], "claude-opus-4-6|") ||
		!strings.Contains(sent[1], "the task") || !strings.Contains(got.String(), "answered") ||
		strings.Contains(got.String(), "go on as opus-5") {
		t.Fatalf("%q %q", sent, got.String())
	}
	// 12/04 04:52:45 the message was sent again into the round still running: the round is waited
	// on once, after the first send and before the second
	if len(settledBefore) != 1 || settledBefore[0] != 1 {
		t.Fatalf("the moved round waited on before sends %v", settledBefore)
	}
}

// a model_update's reason and category are read; one with none reads empty
func TestAModelUpdatesReasonIsRead(t *testing.T) {
	if r, c := modelUpdateReason([]byte(`{"type":"model_update","reason":"refusal","category":"frontier_llm"}`)); r != "refusal" || c != "frontier_llm" {
		t.Fatalf("%q %q", r, c)
	}
	if r, c := modelUpdateReason([]byte(`{"type":"model_update"}`)); r != "" || c != "" {
		t.Fatalf("%q %q", r, c)
	}
}

// a conversation the server moves for a refusal when it is already on the refusal model is not
// sent again: it stops as a moved conversation does, with the model downgrade's marker
func TestARoundMovedForARefusalOffThePreferredModelStops(t *testing.T) {
	old := allAccounts
	allAccounts = newAccountsState()
	t.Cleanup(func() { allAccounts = old })
	var mu sync.Mutex
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/completion") {
			w.WriteHeader(404)
			return
		}
		mu.Lock()
		n++
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("event: model_update\ndata: " + `{"type":"model_update","from_model":{"model":"claude-opus-4-6"},"to_model":{"model":"claude-opus-5"},"reason":"refusal","category":"frontier_llm"}` + "\n\n"))
		w.Write([]byte("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
	}))
	defer srv.Close()
	oldWin := apiWin
	apiWin = newAPIWindow(1000, time.Minute)
	t.Cleanup(func() { apiWin = oldWin })
	SetPreferredModel("claude-opus-5-5", "medium", "claude-sonnet-4-6")
	c := NewClient(ClientConfig{BaseURL: srv.URL, OrgID: "orgA", Cookie: "a=1"})
	allAccounts.bind("conv-moved-2", "orgA")
	allAccounts.setModel("conv-moved-2", "claude-opus-4-6")
	m := NewModel(c, "claude-sonnet-4-6", "medium")
	kernel.SetForkRole("detect_dev")
	req := m.newCompletionRequest("the task")
	req.CreateConversationParams = &CreateConversationParams{Model: "claude-sonnet-4-6"}
	var got strings.Builder
	m.completionLoop(context.Background(), "conv-moved-2", req, false,
		func(r *model.LLMResponse, err error) bool {
			if r != nil && r.Content != nil {
				for _, p := range r.Content.Parts {
					got.WriteString(p.Text)
				}
			}
			return true
		}, true)
	mu.Lock()
	defer mu.Unlock()
	if n != 1 || !strings.Contains(got.String(), kernel.ModelDowngradeMarker) {
		t.Fatalf("%d sends: %q", n, got.String())
	}
}
