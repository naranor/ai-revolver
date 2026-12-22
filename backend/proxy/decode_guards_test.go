package proxy

import (
	"strings"
	"testing"

	"ai-proxy/config"
)

func TestDecodeResponseRejectsInvalidJSON(t *testing.T) {
	openai := config.Provider{Name: "openai", BaseURL: "https://api.openai.com/v1"}
	if _, err := decodeResponse(openai, strings.NewReader("{")); err == nil {
		t.Fatal("expected OpenAI decode error for truncated JSON")
	}

	ollama := config.Provider{Name: "ollama", BaseURL: "http://localhost:11434"}
	if _, err := decodeResponse(ollama, strings.NewReader("not-json")); err == nil {
		t.Fatal("expected Ollama decode error for invalid JSON")
	}
}

func TestDecodeOllamaResponseKeepsToolCalls(t *testing.T) {
	body := `{
		"model": "llama3",
		"message": {
			"role": "assistant",
			"content": "",
			"tool_calls": [
				{"id": "call_1", "type": "function", "function": {"name": "lookup", "arguments": "{}"}}
			]
		},
		"done": true,
		"prompt_eval_count": 3,
		"eval_count": 4
	}`

	resp, err := decodeOllamaResponse(strings.NewReader(body))
	if err != nil {
		t.Fatalf("decodeOllamaResponse: %v", err)
	}
	if len(resp.Choices) != 1 {
		t.Fatalf("choices = %d, want 1", len(resp.Choices))
	}
	if !hasToolCalls(resp.Choices[0].Message.ToolCalls) {
		t.Fatalf("tool_calls missing: %s", resp.Choices[0].Message.ToolCalls)
	}
	if !strings.Contains(string(resp.Choices[0].Message.ToolCalls), "lookup") {
		t.Fatalf("tool_calls = %s, want lookup", resp.Choices[0].Message.ToolCalls)
	}
	if isEmptyCompletion(resp) {
		t.Fatal("tool-only Ollama completion must not be treated as empty")
	}
}
