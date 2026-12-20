package sessions

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/acp"
	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/acp/acptest"
)

func newTestManager(t *testing.T, client *acp.Client, ttl time.Duration) (*Manager, string) {
	t.Helper()
	statePath := filepath.Join(t.TempDir(), "sessions.json")
	m, err := NewManager(client, statePath, ttl, t.TempDir(), "accept-edits", "allow")
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	return m, statePath
}

func TestTwoTurnsSameConversationOneSession(t *testing.T) {
	client, fake := acptest.New(t)
	defer client.Close()
	m, _ := newTestManager(t, client, time.Hour)
	ctx := context.Background()

	blocks := []acp.ContentBlock{{Type: "text", Text: "hello"}}
	res1, sess1, err := m.PromptTurn(ctx, "conv-1", "", blocks, nil)
	if err != nil {
		t.Fatalf("turn 1: %v", err)
	}
	if res1.StopReason != "end_turn" {
		t.Fatalf("stopReason = %q", res1.StopReason)
	}
	_, sess2, err := m.PromptTurn(ctx, "conv-1", "", []acp.ContentBlock{{Type: "text", Text: "again"}}, nil)
	if err != nil {
		t.Fatalf("turn 2: %v", err)
	}
	if sess1.ID != sess2.ID {
		t.Fatalf("same conversation id mapped to different sessions: %s vs %s", sess1.ID, sess2.ID)
	}
	if n := fake.NewCount(); n != 1 {
		t.Fatalf("session/new called %d times, want 1", n)
	}
	prompts := fake.Prompts(sess1.ID)
	if len(prompts) != 2 || prompts[0] != "hello" || prompts[1] != "again" {
		t.Fatalf("prompts = %v, want [hello again] on one session", prompts)
	}
}

func TestRestartResumesViaSessionLoad(t *testing.T) {
	client, fake := acptest.New(t)
	defer client.Close()
	m, statePath := newTestManager(t, client, time.Hour)
	ctx := context.Background()

	_, sess, err := m.PromptTurn(ctx, "conv-1", "", []acp.ContentBlock{{Type: "text", Text: "hi"}}, nil)
	if err != nil {
		t.Fatalf("turn: %v", err)
	}
	if _, err := os.Stat(statePath); err != nil {
		t.Fatalf("state file not persisted: %v", err)
	}

	m2, err := NewManager(client, statePath, time.Hour, t.TempDir(), "accept-edits", "allow")
	if err != nil {
		t.Fatalf("reload manager: %v", err)
	}
	_, sess2, err := m2.PromptTurn(ctx, "conv-1", "", []acp.ContentBlock{{Type: "text", Text: "back"}}, nil)
	if err != nil {
		t.Fatalf("turn after restart: %v", err)
	}
	if sess2.ID != sess.ID {
		t.Fatalf("after restart got session %s, want resumed %s", sess2.ID, sess.ID)
	}
	loaded := fake.Loaded()
	if len(loaded) != 1 || loaded[0] != sess.ID {
		t.Fatalf("session/load calls = %v, want [%s]", loaded, sess.ID)
	}
	if n := fake.NewCount(); n != 1 {
		t.Fatalf("session/new called %d times after restart, want 1", n)
	}
}

func TestStaleSessionFallsBackToNew(t *testing.T) {
	client, fake := acptest.New(t)
	defer client.Close()
	m, statePath := newTestManager(t, client, time.Hour)
	ctx := context.Background()

	_, sess, err := m.PromptTurn(ctx, "conv-1", "", []acp.ContentBlock{{Type: "text", Text: "hi"}}, nil)
	if err != nil {
		t.Fatalf("turn: %v", err)
	}

	m2, err := NewManager(client, statePath, time.Hour, t.TempDir(), "accept-edits", "allow")
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	fake.ForgetSession(sess.ID)

	_, sess2, err := m2.PromptTurn(ctx, "conv-1", "", []acp.ContentBlock{{Type: "text", Text: "hi"}}, nil)
	if err != nil {
		t.Fatalf("turn with stale session: %v", err)
	}
	if sess2.ID == sess.ID {
		t.Fatal("stale session should fall back to a fresh session/new")
	}
	if n := fake.NewCount(); n != 2 {
		t.Fatalf("session/new called %d times, want 2", n)
	}
}

func TestIdleEvictionClosesSession(t *testing.T) {
	client, fake := acptest.New(t)
	defer client.Close()
	m, _ := newTestManager(t, client, 50*time.Millisecond)
	ctx := context.Background()

	_, sess, err := m.PromptTurn(ctx, "conv-1", "", []acp.ContentBlock{{Type: "text", Text: "hi"}}, nil)
	if err != nil {
		t.Fatalf("turn: %v", err)
	}
	time.Sleep(80 * time.Millisecond)
	m.EvictIdle(ctx)
	if n := m.Count(); n != 0 {
		t.Fatalf("conversations after eviction = %d, want 0", n)
	}
	closed := fake.Closed()
	if len(closed) != 1 || closed[0] != sess.ID {
		t.Fatalf("session/close calls = %v, want [%s]", closed, sess.ID)
	}
}

func TestPromptStatelessEphemeralSession(t *testing.T) {
	client, fake := acptest.New(t)
	defer client.Close()
	m, statePath := newTestManager(t, client, time.Hour)
	ctx := context.Background()

	blocks := []acp.ContentBlock{{Type: "text", Text: "System instructions:\nBe helpful.\nhello"}}
	res, sess, err := m.PromptStateless(ctx, "conv-stateless-1", "", blocks, nil)
	if err != nil {
		t.Fatalf("PromptStateless: %v", err)
	}
	if res.StopReason != "end_turn" {
		t.Fatalf("stopReason = %q", res.StopReason)
	}
	if n := m.Count(); n != 0 {
		t.Fatalf("conversations after stateless prompt = %d, want 0 (no persistence)", n)
	}
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("state file should not exist after stateless prompt, got err=%v", err)
	}
	closed := fake.Closed()
	if len(closed) != 1 || closed[0] != sess.ID {
		t.Fatalf("session/close calls = %v, want [%s]", closed, sess.ID)
	}

	res2, sess2, err := m.PromptStateless(ctx, "conv-stateless-2", "", blocks, nil)
	if err != nil {
		t.Fatalf("second PromptStateless: %v", err)
	}
	if sess2.ID == sess.ID {
		t.Fatal("each stateless prompt should get a fresh session")
	}
	if n := fake.NewCount(); n != 2 {
		t.Fatalf("session/new called %d times, want 2 (one per stateless prompt)", n)
	}
	_ = res2
}
