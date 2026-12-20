package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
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

func testCatalog() (string, []acp.ConfigOptionValue) {
	return "mistral-large", []acp.ConfigOptionValue{
		{Value: "mistral-large", Name: "Mistral Large", Description: "mistral-large-latest"},
		{Value: "mistral-small", Name: "Mistral Small", Description: "mistral-small-latest"},
	}
}

func getModels(t *testing.T, h http.Handler) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeModelIDs(t *testing.T, rec *httptest.ResponseRecorder) []string {
	t.Helper()
	var body struct {
		Object string `json:"object"`
		Data   []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Object != "list" {
		t.Fatalf("object = %q, body = %s", body.Object, rec.Body.String())
	}
	ids := make([]string, 0, len(body.Data))
	for _, m := range body.Data {
		ids = append(ids, m.ID)
	}
	return ids
}

func TestModelsListsAgentCatalog(t *testing.T) {
	h, fake := newTestServer(t, nil)
	current, models := testCatalog()
	fake.SetModelCatalog(current, models)
	rec := getModels(t, h)
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	ids := decodeModelIDs(t, rec)
	if len(ids) != 2 || ids[0] != "mistral-large" || ids[1] != "mistral-small" {
		t.Fatalf("model ids = %v, body = %s", ids, rec.Body.String())
	}
	if n := fake.NewCount(); n != 1 {
		t.Fatalf("catalog fetch created %d sessions, want 1", n)
	}
	if rec := getModels(t, h); rec.Code != http.StatusOK {
		t.Fatalf("second fetch: got %d", rec.Code)
	}
	if n := fake.NewCount(); n != 1 {
		t.Fatalf("cached catalog refetched: session/new called %d times, want 1", n)
	}
}

func TestChatCompletionModelSelection(t *testing.T) {
	h, fake := newTestServer(t, func(sessionID, text string) []acp.SessionUpdate {
		return []acp.SessionUpdate{{SessionUpdate: "agent_message_chunk", Content: &acp.ContentBlock{Type: "text", Text: "ok"}}}
	})
	current, models := testCatalog()
	fake.SetModelCatalog(current, models)

	rec := postChat(t, h, `{"model":"mistral-small","messages":[{"role":"user","content":"hi"}],"conversation_id":"c-model"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d: %s", rec.Code, rec.Body.String())
	}
	var completion struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &completion); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if completion.Model != "mistral-small" {
		t.Fatalf("model = %q, want mistral-small", completion.Model)
	}

	rec = postChat(t, h, `{"messages":[{"role":"user","content":"again"}],"conversation_id":"c-model"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("second turn: got %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &completion); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if completion.Model != "mistral-small" {
		t.Fatalf("model after model-less turn = %q, want mistral-small to stick", completion.Model)
	}
}

func TestChatCompletionInvalidModel(t *testing.T) {
	h, fake := newTestServer(t, nil)
	current, models := testCatalog()
	fake.SetModelCatalog(current, models)
	if rec := getModels(t, h); rec.Code != http.StatusOK {
		t.Fatalf("catalog fetch: got %d", rec.Code)
	}
	rec := postChat(t, h, `{"model":"no-such-model","messages":[{"role":"user","content":"hi"}],"conversation_id":"c-bad"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("got %d, want 400: %s", rec.Code, rec.Body.String())
	}
	var errBody struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if errBody.Error.Code != "invalid_model" {
		t.Fatalf("error code = %q, body = %s", errBody.Error.Code, rec.Body.String())
	}
	if n := fake.NewCount(); n != 1 {
		t.Fatalf("invalid model created sessions: session/new called %d times, want only the catalog fetch", n)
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
		Object  string `json:"object"`
		Model   string `json:"model"`
		Choices []struct {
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

func TestChatCompletionStatelessFullHistory(t *testing.T) {
	var capturedText string
	h, fake := newTestServer(t, func(sessionID, text string) []acp.SessionUpdate {
		capturedText = text
		return []acp.SessionUpdate{{SessionUpdate: "agent_message_chunk", Content: &acp.ContentBlock{Type: "text", Text: "ok"}}}
	})
	body := `{"messages":[` +
		`{"role":"system","content":"You are a coach."},` +
		`{"role":"user","content":"hi"},` +
		`{"role":"assistant","content":"hello!"},` +
		`{"role":"user","content":"what is 2+2?"}` +
		`]}`
	rec := postChat(t, h, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(capturedText, "System instructions:") {
		t.Fatalf("prompt missing system instructions: %q", capturedText)
	}
	if !strings.Contains(capturedText, "You are a coach.") {
		t.Fatalf("prompt missing system content: %q", capturedText)
	}
	if !strings.Contains(capturedText, "Previous conversation:") {
		t.Fatalf("prompt missing transcript: %q", capturedText)
	}
	if !strings.Contains(capturedText, "user: hi") || !strings.Contains(capturedText, "assistant: hello!") {
		t.Fatalf("prompt missing transcript turns: %q", capturedText)
	}
	if !strings.Contains(capturedText, "what is 2+2?") {
		t.Fatalf("prompt missing final user message: %q", capturedText)
	}
	if n := fake.NewCount(); n != 1 {
		t.Fatalf("session/new called %d times, want 1", n)
	}
	closed := fake.Closed()
	if len(closed) != 1 {
		t.Fatalf("session/close calls = %v, want exactly 1 (stateless session closed)", closed)
	}
}

func TestChatCompletionStatelessNoStateFile(t *testing.T) {
	h, _ := newTestServer(t, func(sessionID, text string) []acp.SessionUpdate {
		return []acp.SessionUpdate{{SessionUpdate: "agent_message_chunk", Content: &acp.ContentBlock{Type: "text", Text: "ok"}}}
	})
	rec := postChat(t, h, `{"messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d: %s", rec.Code, rec.Body.String())
	}
	rec = postChat(t, h, `{"messages":[{"role":"user","content":"again"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("second stateless request: got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestChatCompletionResponseFormatRejected(t *testing.T) {
	h, fake := newTestServer(t, nil)
	rec := postChat(t, h, `{"messages":[{"role":"user","content":"hi"}],"response_format":{"type":"json_object"}}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("got %d, want 400: %s", rec.Code, rec.Body.String())
	}
	var errBody struct {
		Error struct {
			Message string `json:"message"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if errBody.Error.Code != "unsupported_response_format" {
		t.Fatalf("error code = %q, want unsupported_response_format: %s", errBody.Error.Code, rec.Body.String())
	}
	if !strings.Contains(errBody.Error.Message, "response_format") {
		t.Fatalf("error message = %q, want it to name response_format", errBody.Error.Message)
	}
	if n := fake.NewCount(); n != 0 {
		t.Fatalf("session/new called %d times, want 0 (rejected before session creation)", n)
	}
}

func TestChatCompletionStatelessStreaming(t *testing.T) {
	var capturedText string
	h, fake := newTestServer(t, func(sessionID, text string) []acp.SessionUpdate {
		capturedText = text
		return []acp.SessionUpdate{{SessionUpdate: "agent_message_chunk", Content: &acp.ContentBlock{Type: "text", Text: "streamed"}}}
	})
	body := `{"messages":[` +
		`{"role":"system","content":"Be terse."},` +
		`{"role":"user","content":"hello"}` +
		`],"stream":true}`
	rec := postChat(t, h, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(capturedText, "System instructions:") || !strings.Contains(capturedText, "Be terse.") {
		t.Fatalf("stream prompt missing system content: %q", capturedText)
	}
	if !strings.HasSuffix(rec.Body.String(), "data: [DONE]\n\n") {
		t.Fatalf("stream must end with [DONE]")
	}
	if len(fake.Closed()) != 1 {
		t.Fatalf("stateless stream session not closed: %v", fake.Closed())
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
	if rec := postChat(t, h, `{"messages":[{"role":"user","content":"hi"}],"stream":true}`); rec.Code != http.StatusOK {
		t.Fatalf("stream:true: got %d, want 200", rec.Code)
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
