package server

import (
	"fmt"
	"strings"

	"github.com/GoncaloJoaoCorreia/vibe-openai-bridge/internal/acp"
)

func messageText(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, part := range c {
			pm, ok := part.(map[string]any)
			if !ok || pm["type"] != "text" {
				continue
			}
			if text, ok := pm["text"].(string); ok && text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func latestUserBlocks(messages []chatMessage) ([]acp.ContentBlock, error) {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != "user" {
			continue
		}
		text := messageText(messages[i].Content)
		if text == "" {
			continue
		}
		return []acp.ContentBlock{{Type: "text", Text: text}}, nil
	}
	return nil, fmt.Errorf("no user message with text content found")
}

func fullHistoryBlocks(messages []chatMessage) ([]acp.ContentBlock, error) {
	lastUserIdx := -1
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" && messageText(messages[i].Content) != "" {
			lastUserIdx = i
			break
		}
	}
	if lastUserIdx == -1 {
		return nil, fmt.Errorf("no user message with text content found")
	}

	var systemParts []string
	var transcriptParts []string
	for i := 0; i < lastUserIdx; i++ {
		text := messageText(messages[i].Content)
		if text == "" {
			continue
		}
		switch messages[i].Role {
		case "system":
			systemParts = append(systemParts, text)
		case "user", "assistant":
			transcriptParts = append(transcriptParts, messages[i].Role+": "+text)
		}
	}

	var blocks []acp.ContentBlock
	if len(systemParts) > 0 {
		blocks = append(blocks, acp.ContentBlock{Type: "text", Text: "System instructions:\n" + strings.Join(systemParts, "\n")})
	}
	if len(transcriptParts) > 0 {
		blocks = append(blocks, acp.ContentBlock{Type: "text", Text: "Previous conversation:\n" + strings.Join(transcriptParts, "\n")})
	}

	final, err := latestUserBlocks(messages[lastUserIdx:])
	if err != nil {
		return nil, err
	}
	blocks = append(blocks, final...)
	return blocks, nil
}
