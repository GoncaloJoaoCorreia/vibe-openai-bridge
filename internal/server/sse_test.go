package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/acp"
)

func parseSSE(t *testing.T, body string) []map[string]any {
	t.Helper()
	var chunks []map[string]any
	sc := bufio.NewScanner(strings.NewReader(body))
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := strings.TrimPrefix(line, "data: ")
		if payload == "[DONE]" {
			continue
		}
		var v map[string]any
		if err := json.Unmarshal([]byte(payload), &v); err != nil {
			t.Fatalf("bad SSE payload %q: %v", payload, err)
		}
		chunks = append(chunks, v)
	}
	return chunks
}

func TestStreamChunksAndDone(t *testing.T) {
	h, _ := newTestServer(t, func(sessionID, text string) []acp.SessionUpdate {
		return []acp.SessionUpdate{
			{SessionUpdate: "agent_thought_chunk", Content: &acp.ContentBlock{Type: "text", Text: "thinking"}},
			{SessionUpdate: "agent_message_chunk", Content: &acp.ContentBlock{Type: "text", Text: "Hello"}},
			{SessionUpdate: "tool_call", ToolCallID: "tc-1", Title: "write_file", Meta: json.RawMessage(`{"tool_name":"write_file"}`), RawInput: json.RawMessage(`{"path":"a.txt"}`)},
			{SessionUpdate: "tool_call_update", ToolCallID: "tc-1", Status: "completed"},
			{SessionUpdate: "agent_message_chunk", Content: &acp.ContentBlock{Type: "text", Text: " world"}},
		}
	})
	rec := postChat(t, h, `{"model":"vibe-acp","messages":[{"role":"user","content":"hi"}],"stream":true,"conversation_id":"sse-1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if !strings.HasSuffix(rec.Body.String(), "data: [DONE]\n\n") {
		t.Fatalf("stream must end with [DONE], body tail = %q", rec.Body.String()[max(0, rec.Body.Len()-30):])
	}

	chunks := parseSSE(t, rec.Body.String())
	if len(chunks) < 6 {
		t.Fatalf("got %d chunks, want >= 6: %s", len(chunks), rec.Body.String())
	}
	var contents, reasoning []string
	var sawToolCall, sawToolStatus bool
	var final map[string]any
	for _, c := range chunks {
		if c["object"] != "chat.completion.chunk" {
			t.Fatalf("object = %v", c["object"])
		}
		choices := c["choices"].([]any)
		choice := choices[0].(map[string]any)
		delta := choice["delta"].(map[string]any)
		if v, ok := delta["content"].(string); ok {
			contents = append(contents, v)
		}
		if v, ok := delta["reasoning_content"].(string); ok {
			reasoning = append(reasoning, v)
		}
		if tcs, ok := delta["tool_calls"].([]any); ok && len(tcs) > 0 {
			tc := tcs[0].(map[string]any)
			if tc["id"] == "tc-1" {
				if fn, ok := tc["function"].(map[string]any); ok && fn["name"] == "write_file" {
					sawToolCall = true
				}
				if tc["status"] == "completed" {
					sawToolStatus = true
				}
			}
		}
		if fr, ok := choice["finish_reason"].(string); ok && fr != "" {
			final = c
		}
	}
	if strings.Join(contents, "") != "Hello world" {
		t.Fatalf("contents = %v", contents)
	}
	if len(reasoning) != 1 || reasoning[0] != "thinking" {
		t.Fatalf("reasoning = %v", reasoning)
	}
	if !sawToolCall || !sawToolStatus {
		t.Fatalf("tool call deltas missing: sawToolCall=%v sawToolStatus=%v", sawToolCall, sawToolStatus)
	}
	if final == nil {
		t.Fatal("no final chunk with finish_reason")
	}
	finalChoice := final["choices"].([]any)[0].(map[string]any)
	if finalChoice["finish_reason"] != "stop" {
		t.Fatalf("final finish_reason = %v", finalChoice)
	}
	usage := final["usage"].(map[string]any)
	if usage["total_tokens"].(float64) != 15 {
		t.Fatalf("final usage = %v", usage)
	}
}

func TestStreamDisconnectCancelsTurn(t *testing.T) {
	h, fake := newTestServer(t, nil)
	fake.SetBlockUntilCancel(true)

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"messages":[{"role":"user","content":"block"}],"stream":true,"conversation_id":"sse-cancel"}`))
	req.Header.Set("Authorization", "Bearer test-token")
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		h.ServeHTTP(rec, req)
		close(done)
	}()

	time.Sleep(200 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stream handler did not return after client disconnect")
	}
	deadline := time.Now().Add(5 * time.Second)
	for fake.CancelCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := fake.CancelCount(); n != 1 {
		t.Fatalf("session/cancel count = %d, want 1 after disconnect", n)
	}
}

func TestStreamDisconnectCancelsStatelessTurn(t *testing.T) {
	h, fake := newTestServer(t, nil)
	fake.SetBlockUntilCancel(true)

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"messages":[{"role":"system","content":"Be helpful."},{"role":"user","content":"block"}],"stream":true}`))
	req.Header.Set("Authorization", "Bearer test-token")
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		h.ServeHTTP(rec, req)
		close(done)
	}()

	time.Sleep(200 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stateless stream handler did not return after client disconnect")
	}
	deadline := time.Now().Add(5 * time.Second)
	for fake.CancelCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := fake.CancelCount(); n != 1 {
		t.Fatalf("session/cancel count = %d, want 1 after stateless disconnect", n)
	}
}
