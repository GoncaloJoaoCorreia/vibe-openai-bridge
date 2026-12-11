package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/acp"
	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/acp/acptest"
	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/sessions"
)

func newTestServer(t *testing.T, script func(sessionID, text string) []acp.SessionUpdate) (http.Handler, *acptest.Fake) {
	t.Helper()
	client, fake := acptest.New(t)
	t.Cleanup(func() { client.Close() })
	if script != nil {
		fake.SetPromptScript(script)
	}
	mgr, err := sessions.NewManager(client, filepath.Join(t.TempDir(), "sessions.json"), time.Hour, t.TempDir(), "accept-edits", "allow")
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	cfg := testConfig()
	cfg.ModelID = "vibe-acp"
	return New(cfg, mgr).Handler(), fake
}

func postChat(t *testing.T, h http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/v1/chat/completions", bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer test-token")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestModelsListsBridgeModel(t *testing.T) {
	h, _ := newTestServer(t, nil)
	req := httptest.NewRequest("GET", "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d, want 200", rec.Code)
	}
	var body struct {
		Object string `json:"object"`
		Data   []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Object != "list" || len(body.Data) != 1 || body.Data[0].ID != "vibe-acp" {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestChatCompletionSingleTurn(t *testing.T) {
	h, _ := newTestServer(t, func(sessionID, text string) []acp.SessionUpdate {
		return []acp.SessionUpdate{
			{SessionUpdate: "agent_message_chunk", Content: &acp.ContentBlock{Type: "text", Text: "Hello"}},
			{SessionUpdate: "agent_message_chunk", Content: &acp.ContentBlock{Type: "text", Text: " world"}},
		}
	})
	rec := postChat(t, h, `{"model":"vibe-acp","messages":[{"role":"user","content":"hi"}],"conversation_id":"c1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d: %s", rec.Code, rec.Body.String())
	}
	var completion struct {
		Object   string `json:"object"`
		Model    string `json:"model"`
		Choices  []struct {
			Message struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
			TotalTokens      int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &completion); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if completion.Object != "chat.completion" {
		t.Fatalf("object = %q", completion.Object)
	}
	if len(completion.Choices) != 1 || completion.Choices[0].Message.Role != "assistant" || completion.Choices[0].Message.Content != "Hello world" {
		t.Fatalf("choices = %s", rec.Body.String())
	}
	if completion.Choices[0].FinishReason != "stop" {
		t.Fatalf("finish_reason = %q", completion.Choices[0].FinishReason)
	}
	if completion.Usage.PromptTokens != 10 || completion.Usage.CompletionTokens != 5 || completion.Usage.TotalTokens != 15 {
		t.Fatalf("usage = %+v", completion.Usage)
	}
}

func TestChatCompletionMultiTurnSameConversation(t *testing.T) {
	h, fake := newTestServer(t, func(sessionID, text string) []acp.SessionUpdate {
		return []acp.SessionUpdate{{SessionUpdate: "agent_message_chunk", Content: &acp.ContentBlock{Type: "text", Text: "echo:" + text}}}
	})
	body := `{"model":"vibe-acp","messages":[{"role":"user","content":"%s"}],"conversation_id":"c-multi"}`
	for _, msg := range []string{"one", "two"} {
		rec := postChat(t, h, fmt.Sprintf(body, msg))
		if rec.Code != http.StatusOK {
			t.Fatalf("got %d: %s", rec.Code, rec.Body.String())
		}
	}
	if n := fake.NewCount(); n != 1 {
		t.Fatalf("session/new called %d times for one conversation, want 1", n)
	}
}

func TestConversationIDFallbacks(t *testing.T) {
	h, fake := newTestServer(t, func(sessionID, text string) []acp.SessionUpdate {
		return []acp.SessionUpdate{{SessionUpdate: "agent_message_chunk", Content: &acp.ContentBlock{Type: "text", Text: "ok"}}}
	})
	postChat(t, h, `{"messages":[{"role":"user","content":"a"}],"user":"user-1"}`)
	postChat(t, h, `{"messages":[{"role":"user","content":"b"}],"user":"user-1"}`)
	if n := fake.NewCount(); n != 1 {
		t.Fatalf("user fallback: session/new called %d times, want 1", n)
	}
	postChat(t, h, `{"messages":[{"role":"user","content":"c"}]}`)
	postChat(t, h, `{"messages":[{"role":"user","content":"d"}]}`)
	if n := fake.NewCount(); n != 3 {
		t.Fatalf("fresh UUID per request: session/new called %d times total, want 3", n)
	}
}

func TestChatErrors(t *testing.T) {
	h, _ := newTestServer(t, nil)
	if rec := postChat(t, h, `{invalid`); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid JSON: got %d, want 400", rec.Code)
	}
	if rec := postChat(t, h, `{"messages":[{"role":"assistant","content":"hi"}],"conversation_id":"x"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("no user message: got %d, want 400", rec.Code)
	}
	if rec := postChat(t, h, `{"messages":[{"role":"user","content":"hi"}],"stream":true}`); rec.Code != http.StatusNotImplemented {
		t.Fatalf("stream:true before G-166: got %d, want 501", rec.Code)
	}
	var errBody struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"error"`
	}
	rec := postChat(t, h, `{invalid`)
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil || errBody.Error.Type != "invalid_request_error" {
		t.Fatalf("error body = %s", rec.Body.String())
	}
}
