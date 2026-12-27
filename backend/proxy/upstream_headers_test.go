package proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"ai-proxy/config"
)

type capturedUpstream struct {
	mu      sync.Mutex
	path    string
	headers http.Header
	hits    int
}

func (c *capturedUpstream) snapshot() (string, http.Header, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.path, c.headers.Clone(), c.hits
}

func startHeaderCaptureServer(t *testing.T, body string, contentType string) (*httptest.Server, *capturedUpstream) {
	t.Helper()
	cap := &capturedUpstream{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cap.mu.Lock()
		cap.hits++
		cap.path = r.URL.Path
		cap.headers = r.Header.Clone()
		cap.mu.Unlock()
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, cap
}

func TestProxyForwardsBearerAndProviderHeaders(t *testing.T) {
	ResetTestState()
	srv, cap := startHeaderCaptureServer(t,
		`{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`,
		"application/json",
	)

	config.LoadTestConfig(config.Config{
		MaxRetries: 1,
		Providers: []config.Provider{{
			Name:     "openrouter",
			APIKey:   "live-secret",
			BaseURL:  srv.URL,
			Priority: 1,
			Enabled:  BoolPtr(true),
			Models:   []config.Model{{Name: "alpha"}},
		}},
	})
	t.Cleanup(config.ResetTestConfig)

	_, _, err := Proxy(context.Background(), Request{
		Model:    "alpha",
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("proxy: %v", err)
	}

	path, headers, hits := cap.snapshot()
	if hits != 1 {
		t.Fatalf("upstream hits = %d, want 1", hits)
	}
	if path != "/chat/completions" {
		t.Fatalf("path = %q, want /chat/completions", path)
	}
	if headers.Get("Authorization") != "Bearer live-secret" {
		t.Fatalf("Authorization = %q, want Bearer live-secret", headers.Get("Authorization"))
	}
	if headers.Get("X-Provider") != "openrouter" {
		t.Fatalf("X-Provider = %q, want openrouter", headers.Get("X-Provider"))
	}
	if headers.Get("Content-Type") != "application/json" {
		t.Fatalf("Content-Type = %q", headers.Get("Content-Type"))
	}
}

func TestProxyOmitsAuthorizationWhenAPIKeyEmpty(t *testing.T) {
	ResetTestState()
	srv, cap := startHeaderCaptureServer(t,
		`{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`,
		"application/json",
	)

	config.LoadTestConfig(config.Config{
		MaxRetries: 1,
		Providers: []config.Provider{{
			Name:     "local",
			APIKey:   "",
			BaseURL:  srv.URL,
			Priority: 1,
			Enabled:  BoolPtr(true),
			Models:   []config.Model{{Name: "alpha"}},
		}},
	})
	t.Cleanup(config.ResetTestConfig)

	_, _, err := Proxy(context.Background(), Request{
		Model:    "alpha",
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("proxy: %v", err)
	}

	_, headers, hits := cap.snapshot()
	if hits != 1 {
		t.Fatalf("upstream hits = %d, want 1", hits)
	}
	if headers.Get("Authorization") != "" {
		t.Fatalf("empty API key still sent Authorization %q", headers.Get("Authorization"))
	}
}

func TestStreamSetsSSEAcceptForOpenAICompatibleProviders(t *testing.T) {
	ResetTestState()
	srv, cap := startHeaderCaptureServer(t,
		"data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\ndata: [DONE]\n\n",
		"text/event-stream",
	)

	config.LoadTestConfig(config.Config{
		MaxRetries: 1,
		Providers: []config.Provider{{
			Name:     "openai",
			APIKey:   "stream-key",
			BaseURL:  srv.URL,
			Priority: 1,
			Enabled:  BoolPtr(true),
			Models:   []config.Model{{Name: "alpha"}},
		}},
	})
	t.Cleanup(config.ResetTestConfig)

	rr := httptest.NewRecorder()
	_, err := Stream(context.Background(), Request{
		Model:    "alpha",
		Stream:   true,
		Messages: []Message{{Role: "user", Content: "hi"}},
	}, rr)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}

	_, headers, hits := cap.snapshot()
	if hits != 1 {
		t.Fatalf("upstream hits = %d, want 1", hits)
	}
	if headers.Get("Authorization") != "Bearer stream-key" {
		t.Fatalf("Authorization = %q", headers.Get("Authorization"))
	}
	if headers.Get("Accept") != "text/event-stream" {
		t.Fatalf("Accept = %q, want text/event-stream", headers.Get("Accept"))
	}
}

func TestNativeOllamaStreamUsesChatEndpointWithoutSSEAccept(t *testing.T) {
	ResetTestState()
	srv, cap := startHeaderCaptureServer(t,
		`{"model":"llama3","message":{"role":"assistant","content":"ok"},"done":true}`+"\n",
		"application/x-ndjson",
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

	rr := httptest.NewRecorder()
	_, err := Stream(context.Background(), Request{
		Model:    "llama3",
		Stream:   true,
		Messages: []Message{{Role: "user", Content: "hi"}},
	}, rr)
	if err != nil {
		t.Fatalf("ollama stream: %v", err)
	}

	path, headers, hits := cap.snapshot()
	if hits != 1 {
		t.Fatalf("upstream hits = %d, want 1", hits)
	}
	if path != "/api/chat" {
		t.Fatalf("path = %q, want /api/chat", path)
	}
	if headers.Get("Authorization") != "Bearer ollama-key" {
		t.Fatalf("Authorization = %q", headers.Get("Authorization"))
	}
	if headers.Get("Accept") == "text/event-stream" {
		t.Fatal("native ollama stream must not request SSE")
	}
	if !strings.Contains(rr.Body.String(), "ok") {
		t.Fatalf("client body missing ollama content: %q", rr.Body.String())
	}
}
