package proxy

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-proxy/config"
)

func TestDecodeOllamaResponseToolCalls(t *testing.T) {
	body := `{
		"model": "llama3",
		"message": {
			"role": "assistant",
			"content": "",
			"tool_calls": [{"function": {"name": "lookup", "arguments": {"q": "x"}}}]
		},
		"done": true,
		"prompt_eval_count": 3,
		"eval_count": 1
	}`

	resp, err := decodeOllamaResponse(strings.NewReader(body))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if isEmptyCompletion(resp) {
		t.Fatal("ollama tool_calls must count as a completion")
	}
	raw := string(resp.Choices[0].Message.ToolCalls)
	if !strings.Contains(raw, "lookup") {
		t.Fatalf("tool_calls = %s", raw)
	}
	if resp.Usage == nil || resp.Usage.TotalTokens != 4 {
		t.Fatalf("usage = %+v", resp.Usage)
	}

	if _, err := decodeOllamaResponse(strings.NewReader("{")); err == nil {
		t.Fatal("expected decode error for truncated JSON")
	}
}

func TestStreamOllamaResponseToolCalls(t *testing.T) {
	// A malformed line is skipped. A later tool-call chunk must still reach the client
	// and must not be treated as an empty completion.
	payload := "not-json\n" +
		`{"model":"llama3","message":{"role":"assistant","content":"","tool_calls":[{"function":{"name":"lookup","arguments":{"q":"x"}}}]},"done":true,"prompt_eval_count":3,"eval_count":1}` + "\n"

	resp := &http.Response{Body: io.NopCloser(strings.NewReader(payload)), Header: make(http.Header)}
	w := httptest.NewRecorder()
	done, err := streamOllamaResponse(resp, w, w)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	if !done {
		t.Fatal("expected upstream [DONE] after a finished ollama chunk")
	}
	out := w.Body.String()
	if !strings.Contains(out, "lookup") || !strings.Contains(out, "tool_calls") {
		t.Fatalf("SSE dropped tool_calls: %s", out)
	}
}

func TestBuildOllamaBodyHyperparameters(t *testing.T) {
	raw, err := json.Marshal(map[string]interface{}{
		"max_completion_tokens": 64,
		"seed":                  7,
	})
	if err != nil {
		t.Fatal(err)
	}
	body, err := buildOllamaBody("llama3", Request{
		Messages:    []Message{{Role: "user", Content: "hi"}},
		Temperature: 0.2,
		TopP:        0.9,
		RawBody:     raw,
	})
	if err != nil {
		t.Fatal(err)
	}

	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	opts, ok := payload["options"].(map[string]interface{})
	if !ok {
		t.Fatalf("options missing: %s", body)
	}
	if opts["temperature"] != 0.2 {
		t.Errorf("temperature = %v", opts["temperature"])
	}
	if opts["top_p"] != 0.9 {
		t.Errorf("top_p = %v", opts["top_p"])
	}
	if opts["num_predict"] != float64(64) {
		t.Errorf("num_predict = %v, want 64 from max_completion_tokens", opts["num_predict"])
	}
	if opts["seed"] != float64(7) {
		t.Errorf("seed = %v", opts["seed"])
	}
	if bytes.Contains(body, []byte("max_completion_tokens")) {
		t.Errorf("OpenAI token field leaked into ollama body: %s", body)
	}

	native := config.Provider{Name: "ollama", BaseURL: "http://127.0.0.1:11434"}
	if _, err := decodeResponse(native, strings.NewReader("{")); err == nil {
		t.Fatal("native provider must use the ollama decoder")
	}
}

func TestBuildOllamaBodyKeepsNativeFormat(t *testing.T) {
	raw, err := json.Marshal(map[string]interface{}{"format": "json"})
	if err != nil {
		t.Fatal(err)
	}
	body, err := buildOllamaBody("llama3", Request{
		Messages: []Message{{Role: "user", Content: "json please"}},
		RawBody:  raw,
	})
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["format"] != "json" {
		t.Fatalf("format = %v, want json", payload["format"])
	}
}
