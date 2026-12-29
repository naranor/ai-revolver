package proxy

import (
	"context"
	"testing"

	"ai-proxy/config"
)

func TestOpenAICompatibleProxySendsRefererAndTitle(t *testing.T) {
	ResetTestState()
	srv, cap := startCapturingChatServer(t,
		`{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`,
		"application/json",
	)

	config.LoadTestConfig(config.Config{
		MaxRetries: 1,
		Providers: []config.Provider{{
			Name:     "openrouter",
			APIKey:   "or-key",
			BaseURL:  srv.URL,
			Priority: 1,
			Enabled:  BoolPtr(true),
			Models:   []config.Model{{Name: "alpha"}},
		}},
	})
	t.Cleanup(config.ResetTestConfig)

	if _, _, err := Proxy(context.Background(), Request{
		Model:    "alpha",
		Messages: []Message{{Role: "user", Content: "hi"}},
	}); err != nil {
		t.Fatalf("proxy: %v", err)
	}

	_, _, headers, hits := cap.snapshot()
	if hits != 1 {
		t.Fatalf("upstream hits = %d, want 1", hits)
	}
	if headers.Get("HTTP-Referer") != "http://localhost:3000" {
		t.Fatalf("HTTP-Referer = %q, want http://localhost:3000", headers.Get("HTTP-Referer"))
	}
	if headers.Get("X-Title") != "AI Revolver Proxy" {
		t.Fatalf("X-Title = %q, want AI Revolver Proxy", headers.Get("X-Title"))
	}
}
