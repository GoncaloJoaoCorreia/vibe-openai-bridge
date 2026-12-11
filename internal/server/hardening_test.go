package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/acp"
	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/acp/acptest"
	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/sessions"
)

func TestConcurrentConversationsNoCrossSessionBleed(t *testing.T) {
	h, fake := newTestServer(t, func(sessionID, text string) []acp.SessionUpdate {
		return []acp.SessionUpdate{
			{SessionUpdate: "agent_message_chunk", Content: &acp.ContentBlock{Type: "text", Text: sessionID + ":" + text}},
		}
	})

	const n = 8
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			conv := fmt.Sprintf("conc-%d", i)
			msg := fmt.Sprintf("msg-%d", i)
			rec := postChat(t, h, fmt.Sprintf(`{"messages":[{"role":"user","content":%q}],"conversation_id":%q}`, msg, conv))
			if rec.Code != http.StatusOK {
				errs <- fmt.Errorf("conv %d: got %d: %s", i, rec.Code, rec.Body.String())
				return
			}
			var completion struct {
				Choices []struct {
					Message struct {
						Content string `json:"content"`
					} `json:"message"`
				} `json:"choices"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &completion); err != nil {
				errs <- fmt.Errorf("conv %d: decode: %v", i, err)
				return
			}
			content := completion.Choices[0].Message.Content
			if !strings.HasSuffix(content, ":"+msg) {
				errs <- fmt.Errorf("conv %d: content %q does not end with own message %q (cross-session bleed)", i, content, msg)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if got := fake.NewCount(); got != n {
		t.Fatalf("session/new count = %d, want %d distinct sessions", got, n)
	}
}

func TestRestartResumeAtHTTPLevel(t *testing.T) {
	client, fake := acptest.New(t)
	defer client.Close()
	fake.SetPromptScript(func(sessionID, text string) []acp.SessionUpdate {
		return []acp.SessionUpdate{{SessionUpdate: "agent_message_chunk", Content: &acp.ContentBlock{Type: "text", Text: "ack:" + text}}}
	})
	statePath := filepath.Join(t.TempDir(), "sessions.json")
	cfg := testConfig()
	cfg.ModelID = "vibe-acp"

	mgr1, err := sessions.NewManager(client, statePath, time.Hour, t.TempDir(), "accept-edits", "allow")
	if err != nil {
		t.Fatalf("mgr1: %v", err)
	}
	h1 := New(cfg, mgr1).Handler()
	rec := postChat(t, h1, `{"messages":[{"role":"user","content":"before-restart"}],"conversation_id":"restart-1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("turn before restart: %d: %s", rec.Code, rec.Body.String())
	}

	mgr2, err := sessions.NewManager(client, statePath, time.Hour, t.TempDir(), "accept-edits", "allow")
	if err != nil {
		t.Fatalf("mgr2 (bridge restart): %v", err)
	}
	h2 := New(cfg, mgr2).Handler()
	rec = postChat(t, h2, `{"messages":[{"role":"user","content":"after-restart"}],"conversation_id":"restart-1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("turn after restart: %d: %s", rec.Code, rec.Body.String())
	}

	if n := fake.NewCount(); n != 1 {
		t.Fatalf("session/new count after restart = %d, want 1 (resumed via session/load)", n)
	}
	loaded := fake.Loaded()
	if len(loaded) != 1 {
		t.Fatalf("session/load calls = %v, want exactly 1", loaded)
	}
	prompts := fake.Prompts(loaded[0])
	if len(prompts) != 2 || prompts[0] != "before-restart" || prompts[1] != "after-restart" {
		t.Fatalf("prompts on resumed session = %v", prompts)
	}
}
