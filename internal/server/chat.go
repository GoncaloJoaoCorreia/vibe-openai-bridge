package server

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/acp"
)

type chatMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type chatRequest struct {
	Model          string        `json:"model"`
	Messages       []chatMessage `json:"messages"`
	Stream         bool          `json:"stream"`
	User           string        `json:"user"`
	ConversationID string        `json:"conversation_id"`
}

func (s *Server) registerChatRoutes() {
	s.mux.HandleFunc("POST /v1/chat/completions", s.handleChatCompletions)
	s.mux.HandleFunc("GET /v1/models", s.handleModels)
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"object": "list",
		"data": []map[string]any{{
			"id":      s.cfg.ModelID,
			"object":  "model",
			"created": 0,
			"owned_by": "vibe",
		}},
	})
}

func (s *Server) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	if s.backend == nil {
		writeOpenAIError(w, http.StatusServiceUnavailable, "backend not configured", "server_error", "backend_unavailable")
		return
	}
	var req chatRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error(), "invalid_request_error", "invalid_body")
		return
	}
	if req.Stream {
		writeOpenAIError(w, http.StatusNotImplemented, "streaming is not supported yet", "invalid_request_error", "stream_unsupported")
		return
	}
	blocks, err := latestUserBlocks(req.Messages)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, err.Error(), "invalid_request_error", "no_user_message")
		return
	}
	conversationID := resolveConversationID(req)

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-r.Context().Done():
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := s.backend.CancelTurn(ctx, conversationID); err != nil {
				log.Printf("server: cancel turn %s on disconnect: %v", conversationID, err)
			}
		case <-done:
		}
	}()

	var content strings.Builder
	var usage *acp.Usage
	onUpdate := func(u acp.SessionUpdate) {
		switch u.SessionUpdate {
		case "agent_message_chunk":
			if u.Content != nil {
				content.WriteString(u.Content.Text)
			}
		case "usage_update":
			if u.Usage != nil {
				usage = u.Usage
			}
		}
	}
	res, _, err := s.backend.PromptTurn(r.Context(), conversationID, blocks, onUpdate)
	if err != nil {
		writeOpenAIError(w, http.StatusBadGateway, "acp prompt failed: "+err.Error(), "upstream_error", "prompt_failed")
		return
	}
	if res.Usage != nil {
		usage = res.Usage
	}

	model := req.Model
	if model == "" {
		model = s.cfg.ModelID
	}
	completion := map[string]any{
		"id":      "chatcmpl-" + newID(),
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   model,
		"choices": []map[string]any{{
			"index":         0,
			"message":       map[string]any{"role": "assistant", "content": content.String()},
			"finish_reason": stopReasonToFinishReason(res.StopReason),
		}},
	}
	if usage != nil {
		completion["usage"] = map[string]any{
			"prompt_tokens":     usage.InputTokens,
			"completion_tokens": usage.OutputTokens,
			"total_tokens":      usage.TotalTokens,
		}
	}
	writeJSON(w, http.StatusOK, completion)
}

func latestUserBlocks(messages []chatMessage) ([]acp.ContentBlock, error) {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != "user" {
			continue
		}
		switch c := messages[i].Content.(type) {
		case string:
			if c == "" {
				break
			}
			return []acp.ContentBlock{{Type: "text", Text: c}}, nil
		case []any:
			var blocks []acp.ContentBlock
			for _, part := range c {
				pm, ok := part.(map[string]any)
				if !ok || pm["type"] != "text" {
					continue
				}
				if text, ok := pm["text"].(string); ok && text != "" {
					blocks = append(blocks, acp.ContentBlock{Type: "text", Text: text})
				}
			}
			if len(blocks) > 0 {
				return blocks, nil
			}
		}
	}
	return nil, fmt.Errorf("no user message with text content found")
}

func resolveConversationID(req chatRequest) string {
	if req.ConversationID != "" {
		return req.ConversationID
	}
	if req.User != "" {
		return req.User
	}
	return "conv-" + newID()
}

func stopReasonToFinishReason(stop string) string {
	switch stop {
	case "end_turn", "cancelled":
		return "stop"
	default:
		return "stop"
	}
}

func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	const hex = "0123456789abcdef"
	out := make([]byte, 32)
	for i, v := range b {
		out[i*2] = hex[v>>4]
		out[i*2+1] = hex[v&0x0f]
	}
	return string(out)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeOpenAIError(w http.ResponseWriter, status int, message, errType, code string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"message": message,
			"type":    errType,
			"code":    code,
		},
	})
}
