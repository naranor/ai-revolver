package proxy

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-proxy/config"
)

func TestStreamSkipsRateLimitedProvider(t *testing.T) {
	ResetTestState()
	multiMock := NewMultiMockServer().
		Add("fast", MockResponseConfig{Success: true, StatusCode: 200}).
		Add("medium", MockResponseConfig{Success: true, StatusCode: 200})
	defer multiMock.Stop()

	cfg := TestConfigWithMultiMock(multiMock)
	cfg.Providers = cfg.Providers[:2]
	cfg.Providers[0].RateLimit = 1
	cfg.Providers[0].CurrentUsage = 1
	cfg.MaxRetries = 5
	config.LoadTestConfig(cfg)
	t.Cleanup(config.ResetTestConfig)

	rr := httptest.NewRecorder()
	_, err := Stream(context.Background(), Request{
		Model:    "auto",
		Stream:   true,
		Messages: []Message{{Role: "user", Content: "hi"}},
	}, rr)
	if err != nil {
		t.Fatalf("stream after rate-limit skip: %v", err)
	}
	if multiMock.GetRequestCount("fast") != 0 {
		t.Fatalf("rate-limited provider was dialed %d times", multiMock.GetRequestCount("fast"))
	}
	if multiMock.GetRequestCount("medium") != 1 {
		t.Fatalf("healthy provider hits = %d, want 1", multiMock.GetRequestCount("medium"))
	}
	if !strings.Contains(rr.Body.String(), "Mock response from medium") {
		t.Fatalf("stream body missing healthy provider content: %q", rr.Body.String())
	}
}
