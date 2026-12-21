package proxy

import (
	"ai-proxy/config"
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGetCandidatesPinnedProviderGuards(t *testing.T) {
	cfg := config.Config{
		Providers: []config.Provider{
			{
				Name:    "alpha",
				Enabled: BoolPtr(true),
				Models: []config.Model{
					{Name: "m1"},
					{Name: "m2"},
				},
			},
			{
				Name:    "beta",
				Enabled: BoolPtr(true),
				Models:  []config.Model{{Name: "m1"}},
			},
		},
	}

	if got := getCandidates(cfg, "m1", "missing"); len(got) != 0 {
		t.Fatalf("unknown provider returned %d candidates, want 0", len(got))
	}
	if got := getCandidates(cfg, "no-such-model", "alpha"); len(got) != 0 {
		t.Fatalf("missing model on pinned provider returned %d candidates, want 0", len(got))
	}

	got := getCandidates(cfg, "auto", "alpha")
	if len(got) != 2 {
		t.Fatalf("pinned auto returned %d candidates, want 2", len(got))
	}
	for _, c := range got {
		if c.Provider.Name != "alpha" {
			t.Fatalf("pinned auto leaked provider %s", c.Provider.Name)
		}
	}
	if got[0].Model != "m1" || got[1].Model != "m2" {
		t.Fatalf("pinned auto models = %s,%s want m1,m2", got[0].Model, got[1].Model)
	}

	got = getCandidates(cfg, "", "alpha")
	if len(got) != 2 || got[0].Provider.Name != "alpha" || got[1].Provider.Name != "alpha" {
		t.Fatalf("empty model on pinned provider = %+v, want both alpha models", got)
	}
}

func TestGetAllCandidatesOmitsFatalAndOrdersDegradedByLatency(t *testing.T) {
	ResetTestState()
	origThreshold := GetLatencyThreshold()
	SetLatencyThreshold(1000)
	t.Cleanup(func() {
		SetLatencyThreshold(origThreshold)
		ResetTestState()
	})

	cfg := config.Config{
		Providers: []config.Provider{
			{
				Name:     "active",
				Priority: 2,
				Enabled:  BoolPtr(true),
				Models:   []config.Model{{Name: "ok"}},
			},
			{
				Name:     "slow",
				Priority: 1,
				Enabled:  BoolPtr(true),
				Models:   []config.Model{{Name: "laggy"}},
			},
			{
				Name:     "mid",
				Priority: 1,
				Enabled:  BoolPtr(true),
				Models:   []config.Model{{Name: "warm"}},
			},
			{
				Name:     "dead",
				Priority: 1,
				Enabled:  BoolPtr(true),
				Models:   []config.Model{{Name: "gone"}},
			},
		},
	}

	RecordSuccess("active", "ok", 80)
	RecordSuccess("slow", "laggy", 9000)
	RecordSuccess("mid", "warm", 2500)
	RecordFailure("dead", "gone", 401, nil)

	if status, _ := GetModelStatus("slow", "laggy"); status != StatusDegraded {
		t.Fatalf("slow status = %v, want degraded", status)
	}
	if status, _ := GetModelStatus("mid", "warm"); status != StatusDegraded {
		t.Fatalf("mid status = %v, want degraded", status)
	}

	got := getAllCandidates(cfg)
	if len(got) != 3 {
		t.Fatalf("candidates = %d, want 3 (fatal omitted)", len(got))
	}
	if got[0].Provider.Name != "active" || got[0].Model != "ok" {
		t.Fatalf("first candidate = %s:%s, want active:ok", got[0].Provider.Name, got[0].Model)
	}
	if got[1].Provider.Name != "mid" || got[1].Model != "warm" {
		t.Fatalf("second candidate = %s:%s, want mid:warm (lower EWMA)", got[1].Provider.Name, got[1].Model)
	}
	if got[2].Provider.Name != "slow" || got[2].Model != "laggy" {
		t.Fatalf("third candidate = %s:%s, want slow:laggy", got[2].Provider.Name, got[2].Model)
	}
	for _, c := range got {
		if c.Provider.Name == "dead" {
			t.Fatal("fatal model must not appear in candidates")
		}
	}
}

func TestFatalProviderSkippedOnLaterAutoRequest(t *testing.T) {
	ResetTestState()
	mock := NewMultiMockServer().
		Add("fast", MockResponseConfig{Success: false, StatusCode: 401}).
		Add("medium", MockResponseConfig{Success: true, StatusCode: 200})
	defer mock.Stop()

	cfg := TestConfigWithMultiMock(mock)
	cfg.Providers = cfg.Providers[:2]
	config.LoadTestConfig(cfg)

	req := Request{
		Model:    "auto",
		Messages: []Message{{Role: "user", Content: "hi"}},
	}
	if _, _, err := Proxy(context.Background(), req); err != nil {
		t.Fatalf("first request: %v", err)
	}
	if mock.GetRequestCount("fast") != 1 {
		t.Fatalf("first request hits on fast = %d, want 1", mock.GetRequestCount("fast"))
	}
	if mock.GetRequestCount("medium") != 1 {
		t.Fatalf("first request hits on medium = %d, want 1", mock.GetRequestCount("medium"))
	}

	status, reason := GetModelStatus("fast", "model-a")
	if status != StatusBlockedFatal || reason != ReasonFatal {
		t.Fatalf("fast status = %v reason = %v, want fatal", status, reason)
	}

	if _, _, err := Proxy(context.Background(), req); err != nil {
		t.Fatalf("second request: %v", err)
	}
	if mock.GetRequestCount("fast") != 1 {
		t.Fatalf("fatal provider was retried, hits = %d", mock.GetRequestCount("fast"))
	}
	if mock.GetRequestCount("medium") != 2 {
		t.Fatalf("healthy provider hits = %d, want 2", mock.GetRequestCount("medium"))
	}
}

func TestProxyAndStreamRejectEmptyCandidatePool(t *testing.T) {
	ResetTestState()
	config.LoadTestConfig(config.Config{MaxRetries: 5, WarmupInterval: 180})

	_, _, err := Proxy(context.Background(), Request{Model: "auto"})
	if err == nil || !strings.Contains(err.Error(), "no providers available") {
		t.Fatalf("Proxy empty pool error = %v, want no providers available", err)
	}

	_, err = Stream(context.Background(), Request{Model: "auto"}, httptest.NewRecorder())
	if err == nil || !strings.Contains(err.Error(), "no providers available") {
		t.Fatalf("Stream empty pool error = %v, want no providers available", err)
	}
}
