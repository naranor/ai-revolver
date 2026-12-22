package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"ai-proxy/config"
)

// Probe requests must stop after the first real attempt. Failover would
// measure a different model than the one the caller asked to test, and
// would record failures against providers the probe did not target.
func TestProbeStopsAfterFirstFailedAttempt(t *testing.T) {
	ResetTestState()
	multiMock := NewMultiMockServer().
		Add("fast", MockResponseConfig{Success: false, StatusCode: http.StatusInternalServerError}).
		Add("medium", MockResponseConfig{Success: true, StatusCode: http.StatusOK})
	defer multiMock.Stop()

	cfg := TestConfigWithMultiMock(multiMock)
	cfg.MaxRetries = 5
	config.LoadTestConfig(cfg)

	req := Request{Model: "auto", Probe: true}
	candidates := getCandidates(cfg, req.Model, "")
	_, code, err := tryProviders(context.Background(), cfg, candidates, req)

	if err == nil {
		t.Fatal("probe of a failing upstream must return an error")
	}
	if code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", code, http.StatusInternalServerError)
	}
	if multiMock.GetRequestCount("fast") != 1 {
		t.Fatalf("fast attempts = %d, want 1", multiMock.GetRequestCount("fast"))
	}
	if multiMock.GetRequestCount("medium") != 0 {
		t.Fatalf("medium attempts = %d, want 0", multiMock.GetRequestCount("medium"))
	}

	fastStatus, _ := GetModelStatus("fast", "model-a")
	if fastStatus != StatusBlockedTemp {
		t.Fatalf("probed model status = %v, want BlockedTemp", fastStatus)
	}
	mediumStatus, _ := GetModelStatus("medium", "model-b")
	if mediumStatus != StatusActive {
		t.Fatalf("unprobed model status = %v, want Active", mediumStatus)
	}
}

func TestStreamProbeStopsAfterFirstFailedAttempt(t *testing.T) {
	ResetTestState()
	multiMock := NewMultiMockServer().
		Add("fast", MockResponseConfig{Success: false, StatusCode: http.StatusInternalServerError}).
		Add("medium", MockResponseConfig{Success: true, StatusCode: http.StatusOK})
	defer multiMock.Stop()

	cfg := TestConfigWithMultiMock(multiMock)
	cfg.MaxRetries = 5
	config.LoadTestConfig(cfg)

	rr := httptest.NewRecorder()
	_, err := Stream(context.Background(), Request{Model: "auto", Probe: true}, rr)
	if err == nil {
		t.Fatal("stream probe of a failing upstream must return an error")
	}
	if multiMock.GetRequestCount("fast") != 1 {
		t.Fatalf("fast attempts = %d, want 1", multiMock.GetRequestCount("fast"))
	}
	if multiMock.GetRequestCount("medium") != 0 {
		t.Fatalf("medium attempts = %d, want 0", multiMock.GetRequestCount("medium"))
	}
	if rr.Body.Len() != 0 {
		t.Fatalf("failed stream probe wrote a body: %q", rr.Body.String())
	}

	fastStatus, _ := GetModelStatus("fast", "model-a")
	if fastStatus != StatusBlockedTemp {
		t.Fatalf("probed model status = %v, want BlockedTemp", fastStatus)
	}
}
