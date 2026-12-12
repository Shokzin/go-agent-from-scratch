package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Message is one entry of the conversation, in the format the Ollama chat API expects.
type Message struct {
	Role      string     `json:"role"` // system, user, assistant or tool
	Content   string     `json:"content"`
	ToolCalls []ToolCall `json:"tool_calls,omitempty"`
	ToolName  string     `json:"tool_name,omitempty"` // set on role=tool messages
}

// ToolCall is the model asking us to run one of our tools.
type ToolCall struct {
	Function struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	} `json:"function"`
}

// ToolSpec describes a tool to the model (name, what it does, which arguments it takes).
type ToolSpec struct {
	Type     string       `json:"type"`
	Function FunctionSpec `json:"function"`
}

type FunctionSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// ChatModel is anything that can take a conversation plus tools and return the next message.
// The agent depends on this interface, not on Ollama, so tests can use a fake model.
type ChatModel interface {
	Chat(ctx context.Context, messages []Message, tools []ToolSpec) (Message, error)
}

// OllamaClient talks to a local Ollama server over plain HTTP. No SDK, no framework.
type OllamaClient struct {
	BaseURL string
	Model   string
	Think   bool
	HTTP    *http.Client
}

func NewOllamaClient(baseURL, model string, think bool) *OllamaClient {
	return &OllamaClient{
		BaseURL: baseURL,
		Model:   model,
		Think:   think,
		HTTP:    &http.Client{Timeout: 5 * time.Minute},
	}
}

type chatRequest struct {
	Model    string     `json:"model"`
	Messages []Message  `json:"messages"`
	Tools    []ToolSpec `json:"tools,omitempty"`
	Stream   bool       `json:"stream"`
	Think    bool       `json:"think"`
}

type chatResponse struct {
	Message Message `json:"message"`
	Error   string  `json:"error"`
}

func (c *OllamaClient) Chat(ctx context.Context, messages []Message, tools []ToolSpec) (Message, error) {
	body, err := json.Marshal(chatRequest{
		Model:    c.Model,
		Messages: messages,
		Tools:    tools,
		Stream:   false,
		Think:    c.Think,
	})
	if err != nil {
		return Message{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return Message{}, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return Message{}, fmt.Errorf("could not reach Ollama at %s (is it running?): %w", c.BaseURL, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return Message{}, err
	}

	var out chatResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return Message{}, fmt.Errorf("unexpected response from Ollama (%s): %s", resp.Status, string(raw))
	}
	if out.Error != "" {
		return Message{}, fmt.Errorf("ollama error: %s", out.Error)
	}
	if resp.StatusCode != http.StatusOK {
		return Message{}, fmt.Errorf("ollama returned %s", resp.Status)
	}
	return out.Message, nil
}
