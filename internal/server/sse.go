package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/acp"
	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/sessions"
)

func (s *Server) handleChatStream(w http.ResponseWriter, r *http.Request, req *chatRequest, blocks []acp.ContentBlock, conversationID, requestedModel, model string, stateless bool) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeOpenAIError(w, http.StatusInternalServerError, "streaming unsupported by server", "server_error", "no_flusher")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	created := time.Now().Unix()
	chunkID := "chatcmpl-" + newID()

	writeChunk := func(v map[string]any) {
		data, err := json.Marshal(v)
		if err != nil {
			return
		}
		fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
	}
	baseChunk := func(delta map[string]any) map[string]any {
		return map[string]any{
			"id":      chunkID,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   model,
			"choices": []map[string]any{{"index": 0, "delta": delta}},
		}
	}

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-r.Context().Done():
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := s.backend.CancelTurn(ctx, conversationID); err != nil {
				log.Printf("server: cancel stream %s on disconnect: %v", conversationID, err)
			}
		case <-done:
		}
	}()

	var usage *acp.Usage
	onUpdate := func(u acp.SessionUpdate) {
		switch u.SessionUpdate {
		case "agent_message_chunk":
			if u.Content != nil && u.Content.Text != "" {
				writeChunk(baseChunk(map[string]any{"content": u.Content.Text}))
			}
		case "agent_thought_chunk":
			if u.Content != nil && u.Content.Text != "" {
				writeChunk(baseChunk(map[string]any{"reasoning_content": u.Content.Text}))
			}
		case "tool_call":
			name := toolName(u)
			args := ""
			if len(u.RawInput) > 0 {
				args = string(u.RawInput)
			}
			writeChunk(baseChunk(map[string]any{"tool_calls": []map[string]any{{
				"index":    0,
				"id":       u.ToolCallID,
				"type":     "function",
				"function": map[string]any{"name": name, "arguments": args},
			}}}))
		case "tool_call_update":
			writeChunk(baseChunk(map[string]any{"tool_calls": []map[string]any{{
				"index":    0,
				"id":       u.ToolCallID,
				"type":     "function",
				"function": map[string]any{"name": toolName(u)},
				"status":   u.Status,
			}}}))
		case "usage_update":
			if u.Usage != nil {
				usage = u.Usage
			}
		}
	}

	var res *acp.PromptResult
	var err error
	if stateless {
		res, _, err = s.backend.PromptStateless(r.Context(), conversationID, requestedModel, blocks, onUpdate)
	} else {
		res, _, err = s.backend.PromptTurn(r.Context(), conversationID, requestedModel, blocks, onUpdate)
	}
	if err != nil {
		errType := "upstream_error"
		var invalid *sessions.InvalidModelError
		if errors.As(err, &invalid) {
			errType = "invalid_request_error"
		}
		writeChunk(map[string]any{
			"id":      chunkID,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   model,
			"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
			"error":   map[string]any{"message": "acp prompt failed: " + err.Error(), "type": errType},
		})
		fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
		return
	}
	if res.Usage != nil {
		usage = res.Usage
	}

	final := baseChunk(map[string]any{})
	final["choices"] = []map[string]any{{
		"index":         0,
		"delta":         map[string]any{},
		"finish_reason": stopReasonToFinishReason(res.StopReason),
	}}
	if usage != nil {
		final["usage"] = map[string]any{
			"prompt_tokens":     usage.InputTokens,
			"completion_tokens": usage.OutputTokens,
			"total_tokens":      usage.TotalTokens,
		}
	}
	writeChunk(final)
	fmt.Fprint(w, "data: [DONE]\n\n")
	flusher.Flush()
}

func toolName(u acp.SessionUpdate) string {
	if len(u.Meta) > 0 {
		var meta struct {
			ToolName string `json:"tool_name"`
		}
		if json.Unmarshal(u.Meta, &meta) == nil && meta.ToolName != "" {
			return meta.ToolName
		}
	}
	if u.Title != "" {
		return u.Title
	}
	return "tool"
}
