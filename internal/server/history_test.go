package server

import (
	"strings"
	"testing"
)

func TestMessageTextString(t *testing.T) {
	if got := messageText("hello"); got != "hello" {
		t.Fatalf("messageText(string) = %q, want %q", got, "hello")
	}
	if got := messageText(""); got != "" {
		t.Fatalf("messageText(empty string) = %q, want empty", got)
	}
}

func TestMessageTextContentParts(t *testing.T) {
	content := []any{
		map[string]any{"type": "text", "text": "first"},
		map[string]any{"type": "image_url", "image_url": map[string]any{"url": "http://example.com/img.png"}},
		map[string]any{"type": "text", "text": "second"},
	}
	if got := messageText(content); got != "first\nsecond" {
		t.Fatalf("messageText(parts) = %q, want %q", got, "first\nsecond")
	}
}

func TestMessageTextUnsupported(t *testing.T) {
	if got := messageText(42); got != "" {
		t.Fatalf("messageText(int) = %q, want empty", got)
	}
	if got := messageText(nil); got != "" {
		t.Fatalf("messageText(nil) = %q, want empty", got)
	}
}

func TestFullHistoryBlocksOrdering(t *testing.T) {
	messages := []chatMessage{
		{Role: "system", Content: "You are a coach."},
		{Role: "system", Content: "Always respond in JSON."},
		{Role: "user", Content: "hi there"},
		{Role: "assistant", Content: "hello!"},
		{Role: "user", Content: "what is 2+2?"},
	}
	blocks, err := fullHistoryBlocks(messages)
	if err != nil {
		t.Fatalf("fullHistoryBlocks: %v", err)
	}
	if len(blocks) != 3 {
		t.Fatalf("got %d blocks, want 3: %v", len(blocks), blocks)
	}
	if !strings.HasPrefix(blocks[0].Text, "System instructions:\n") {
		t.Fatalf("block[0] missing system label: %q", blocks[0].Text)
	}
	if !strings.Contains(blocks[0].Text, "You are a coach.") || !strings.Contains(blocks[0].Text, "Always respond in JSON.") {
		t.Fatalf("block[0] missing system content: %q", blocks[0].Text)
	}
	if !strings.HasPrefix(blocks[1].Text, "Previous conversation:\n") {
		t.Fatalf("block[1] missing transcript label: %q", blocks[1].Text)
	}
	if !strings.Contains(blocks[1].Text, "user: hi there") || !strings.Contains(blocks[1].Text, "assistant: hello!") {
		t.Fatalf("block[1] missing transcript content: %q", blocks[1].Text)
	}
	if blocks[2].Text != "what is 2+2?" {
		t.Fatalf("block[2] = %q, want final user message only", blocks[2].Text)
	}
}

func TestFullHistoryBlocksSingleUserMessage(t *testing.T) {
	messages := []chatMessage{
		{Role: "user", Content: "just a question"},
	}
	blocks, err := fullHistoryBlocks(messages)
	if err != nil {
		t.Fatalf("fullHistoryBlocks: %v", err)
	}
	if len(blocks) != 1 {
		t.Fatalf("got %d blocks, want 1: %v", len(blocks), blocks)
	}
	if blocks[0].Text != "just a question" {
		t.Fatalf("block[0] = %q, want %q", blocks[0].Text, "just a question")
	}
}

func TestFullHistoryBlocksSystemOnly(t *testing.T) {
	messages := []chatMessage{
		{Role: "system", Content: "Be helpful."},
		{Role: "user", Content: "hello"},
	}
	blocks, err := fullHistoryBlocks(messages)
	if err != nil {
		t.Fatalf("fullHistoryBlocks: %v", err)
	}
	if len(blocks) != 2 {
		t.Fatalf("got %d blocks, want 2: %v", len(blocks), blocks)
	}
	if !strings.HasPrefix(blocks[0].Text, "System instructions:\n") {
		t.Fatalf("block[0] = %q, want system label", blocks[0].Text)
	}
	if blocks[1].Text != "hello" {
		t.Fatalf("block[1] = %q, want %q", blocks[1].Text, "hello")
	}
}

func TestFullHistoryBlocksNoUserMessage(t *testing.T) {
	messages := []chatMessage{
		{Role: "system", Content: "Be helpful."},
		{Role: "assistant", Content: "hello"},
	}
	if _, err := fullHistoryBlocks(messages); err == nil {
		t.Fatal("expected error for messages with no user message")
	}
}

func TestFullHistoryBlocksSkipsEmptyContent(t *testing.T) {
	messages := []chatMessage{
		{Role: "system", Content: ""},
		{Role: "user", Content: ""},
		{Role: "assistant", Content: ""},
		{Role: "user", Content: "real question"},
	}
	blocks, err := fullHistoryBlocks(messages)
	if err != nil {
		t.Fatalf("fullHistoryBlocks: %v", err)
	}
	if len(blocks) != 1 {
		t.Fatalf("got %d blocks, want 1 (empty messages skipped): %v", len(blocks), blocks)
	}
	if blocks[0].Text != "real question" {
		t.Fatalf("block[0] = %q, want %q", blocks[0].Text, "real question")
	}
}

func TestLatestUserBlocksRefactored(t *testing.T) {
	messages := []chatMessage{
		{Role: "user", Content: "first"},
		{Role: "assistant", Content: "response"},
		{Role: "user", Content: "second"},
	}
	blocks, err := latestUserBlocks(messages)
	if err != nil {
		t.Fatalf("latestUserBlocks: %v", err)
	}
	if len(blocks) != 1 || blocks[0].Text != "second" {
		t.Fatalf("blocks = %v, want single block with %q", blocks, "second")
	}
}
