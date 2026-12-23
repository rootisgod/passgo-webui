package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/rootisgod/passgo-web/internal/aiaccess"
	"github.com/rootisgod/passgo-web/internal/config"
)

// OpenAI-compatible message types

type chatMessage struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCalls  []toolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type toolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function functionCall `json:"function"`
}

type functionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type llmChatRequest struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
	Tools    []toolDef     `json:"tools,omitempty"`
	Stream   bool          `json:"stream"`
}

type llmUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type llmChatResponse struct {
	Choices []llmChoice `json:"choices"`
	Usage   *llmUsage   `json:"usage,omitempty"`
}

type llmChoice struct {
	Message chatMessage `json:"message"`
}

var llmHTTPClient = &http.Client{Timeout: 5 * time.Minute}

// llmChat makes a non-streaming call to the OpenAI-compatible chat completions endpoint.
// Used during the tool-calling loop where we need the full response before proceeding.
func llmChat(ctx context.Context, cfg *config.LLMConfig, messages []chatMessage, tools []toolDef) (*chatMessage, *llmUsage, error) {
	resolved := resolveLLMConfig(*cfg)
	reqBody := llmChatRequest{
		Model:    resolved.Model,
		Messages: messages,
		Tools:    tools,
		Stream:   false,
	}

	data, err := json.Marshal(reqBody)
	if err != nil {
		return nil, nil, fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", resolved.ChatCompletionsURL(), bytes.NewReader(data))
	if err != nil {
		return nil, nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resolved.Authorize(req)

	resp, err := llmHTTPClient.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("LLM request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 10*1024*1024))
	if err != nil {
		return nil, nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, nil, aiaccess.ProviderError("LLM", resp.StatusCode, body)
	}

	var chatResp llmChatResponse
	if err := json.Unmarshal(body, &chatResp); err != nil {
		return nil, nil, fmt.Errorf("parse response: %w", err)
	}
	if len(chatResp.Choices) == 0 {
		return nil, nil, fmt.Errorf("LLM returned no choices")
	}

	msg := chatResp.Choices[0].Message
	return &msg, chatResp.Usage, nil
}
