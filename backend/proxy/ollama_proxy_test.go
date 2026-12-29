package proxy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"ai-proxy/config"
)

type capturedProxyCall struct {
	mu      sync.Mutex
	path    string
	body    map[string]interface{}
	headers http.Header
	hits    int
}

func (c *capturedProxyCall) snapshot() (string, map[string]interface{}, http.Header, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	bodyCopy := make(map[string]interface{}, len(c.body))
	for k, v := range c.body {
		bodyCopy[k] = v
	}
	return c.path, bodyCopy, c.headers.Clone(), c.hits
}

func startCapturingChatServer(t *testing.T, responseBody, contentType string) (*httptest.Server, *capturedProxyCall) {
	t.Helper()
	cap := &capturedProxyCall{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var payload map[string]interface{}
		_ = json.Unmarshal(raw, &payload)

		cap.mu.Lock()
		cap.hits++
		cap.path = r.URL.Path
		cap.body = payload
		cap.headers = r.Header.Clone()
		cap.mu.Unlock()

		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		_, _ = io.WriteString(w, responseBody)
	}))
	t.Cleanup(srv.Close)
	return srv, cap
}

func TestNativeOllamaProxyUsesChatEndpointAndDecodesMessage(t *testing.T) {
	ResetTestState()
	srv, cap := startCapturingChatServer(t,
		`{"model":"llama3","message":{"role":"assistant","content":"native-ok"},"done":true,"prompt_eval_count":2,"eval_count":3}`,
		"application/json",
	)

	config.LoadTestConfig(config.Config{
		MaxRetries: 1,
		Providers: []config.Provider{{
			Name:     "ollama",
			APIKey:   "ollama-key",
			BaseURL:  srv.URL,
			Priority: 1,
			Enabled:  BoolPtr(true),
			Models:   []config.Model{{Name: "llama3"}},
		}},
	})
	t.Cleanup(config.ResetTestConfig)

	resp, code, err := Proxy(context.Background(), Request{
		Model:    "llama3",
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("native ollama proxy: %v", err)
	}
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if resp == nil || len(resp.Choices) == 0 || resp.Choices[0].Message.GetContentString() != "native-ok" {
		t.Fatalf("decoded response = %+v", resp)
	}

	path, body, headers, hits := cap.snapshot()
	if hits != 1 {
		t.Fatalf("upstream hits = %d, want 1", hits)
	}
	if path != "/api/chat" {
		t.Fatalf("path = %q, want /api/chat", path)
	}
	if body["model"] != "llama3" {
		t.Fatalf("upstream model = %v, want llama3", body["model"])
	}
	if _, ok := body["stream"]; !ok {
		t.Fatal("native ollama body missing stream field")
	}
	if _, ok := body["messages"]; !ok {
		t.Fatal("native ollama body missing messages")
	}
	if headers.Get("HTTP-Referer") != "" || headers.Get("X-Title") != "" {
		t.Fatalf("native ollama sent OpenRouter headers: referer=%q title=%q",
			headers.Get("HTTP-Referer"), headers.Get("X-Title"))
	}
}

func TestOllamaOpenAICompatProxyUsesV1ChatCompletions(t *testing.T) {
	ResetTestState()
	srv, cap := startCapturingChatServer(t,
		`{"choices":[{"message":{"role":"assistant","content":"compat-ok"}}]}`,
		"application/json",
	)

	config.LoadTestConfig(config.Config{
		MaxRetries: 1,
		Providers: []config.Provider{{
			Name:     "ollama",
			APIKey:   "compat-key",
			BaseURL:  srv.URL + "/v1",
			Priority: 1,
			Enabled:  BoolPtr(true),
			Models:   []config.Model{{Name: "llama3"}},
		}},
	})
	t.Cleanup(config.ResetTestConfig)

	resp, _, err := Proxy(context.Background(), Request{
		Model:    "llama3",
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("ollama /v1 proxy: %v", err)
	}
	if resp == nil || len(resp.Choices) == 0 || resp.Choices[0].Message.GetContentString() != "compat-ok" {
		t.Fatalf("decoded response = %+v", resp)
	}

	path, body, headers, hits := cap.snapshot()
	if hits != 1 {
		t.Fatalf("upstream hits = %d, want 1", hits)
	}
	if path != "/v1/chat/completions" {
		t.Fatalf("path = %q, want /v1/chat/completions", path)
	}
	if _, ok := body["stream"]; ok {
		t.Fatal("openai-compat ollama body must not use native stream field unless requested")
	}
	if body["model"] != "llama3" {
		t.Fatalf("upstream model = %v, want llama3", body["model"])
	}
	if headers.Get("HTTP-Referer") == "" || headers.Get("X-Title") == "" {
		t.Fatal("openai-compat ollama must send HTTP-Referer and X-Title")
	}
}
