package proxy

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-proxy/config"
)

// hitServer counts requests and returns a fixed status and body.
func hitServer(status int, contentType, body string) (*httptest.Server, *int) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	return srv, &hits
}

func rateLimitedPair(fastURL, mediumURL string) config.Config {
	return config.Config{
		Providers: []config.Provider{
			{
				Name:         "fast",
				BaseURL:      fastURL,
				Priority:     1,
				RateLimit:    1,
				CurrentUsage: 1,
				Enabled:      BoolPtr(true),
				Models:       []config.Model{{Name: "model-a"}},
			},
			{
				Name:         "medium",
				BaseURL:      mediumURL,
				Priority:     2,
				RateLimit:    1,
				CurrentUsage: 1,
				Enabled:      BoolPtr(true),
				Models:       []config.Model{{Name: "model-b"}},
			},
		},
		MaxRetries: 5,
		AutoMode:   config.AutoMode{Enabled: true},
	}
}

// seedBlocked records one success (EWMA) and one 5xx so the model is BlockedTemp
// and eligible for GetBestFallbackModel. Lower latency wins.
func seedBlocked(provider, model string, latency int64) {
	RecordSuccess(provider, model, latency)
	RecordFailure(provider, model, http.StatusInternalServerError, errors.New("temporary"))
}

func TestNonStreamFallbackSuccess(t *testing.T) {
	ResetTestState()

	fastSrv, fastHits := hitServer(http.StatusOK, "application/json", `{"choices":[{"message":{"role":"assistant","content":"from-fast"}}]}`)
	defer fastSrv.Close()
	mediumSrv, mediumHits := hitServer(http.StatusOK, "application/json", `{"choices":[{"message":{"role":"assistant","content":"from-medium"}}]}`)
	defer mediumSrv.Close()

	cfg := rateLimitedPair(fastSrv.URL, mediumSrv.URL)
	config.LoadTestConfig(cfg)
	seedBlocked("medium", "model-b", 100)
	seedBlocked("fast", "model-a", 5000)

	result, code, err := tryProviders(context.Background(), cfg, getCandidates(cfg, "auto", ""), Request{Model: "auto"})
	if err != nil {
		t.Fatalf("fallback success: %v", err)
	}
	if code != http.StatusOK {
		t.Fatalf("status %d, want 200", code)
	}
	if result == nil || result.Choices[0].Message.GetContentString() != "from-medium" {
		t.Fatalf("content = %v, want from-medium", result)
	}
	if *fastHits != 0 {
		t.Fatalf("rate-limited fast was dialed %d times", *fastHits)
	}
	if *mediumHits != 1 {
		t.Fatalf("medium fallback hits = %d, want 1", *mediumHits)
	}
	provider, model, _ := GetLastSuccessfulModel()
	if provider != "medium" || model != "model-b" {
		t.Fatalf("last model = %s/%s, want medium/model-b", provider, model)
	}
	status, _ := GetModelStatus("medium", "model-b")
	if status != StatusActive {
		t.Fatalf("successful fallback left status %v, want active", status)
	}
}

func TestNonStreamFallbackEmptyDoesNotRecoverOrPenalize(t *testing.T) {
	ResetTestState()

	fastSrv, fastHits := hitServer(http.StatusOK, "application/json", `{"choices":[{"message":{"content":"from-fast"}}]}`)
	defer fastSrv.Close()
	mediumSrv, mediumHits := hitServer(http.StatusOK, "application/json", `{"choices":[{"message":{"role":"assistant","content":"  \n"}}]}`)
	defer mediumSrv.Close()

	cfg := rateLimitedPair(fastSrv.URL, mediumSrv.URL)
	config.LoadTestConfig(cfg)
	seedBlocked("medium", "model-b", 100)
	seedBlocked("fast", "model-a", 5000)
	before := GetFailureCount("medium", "model-b")

	result, _, err := tryProviders(context.Background(), cfg, getCandidates(cfg, "auto", ""), Request{Model: "auto"})
	if err == nil || result != nil {
		t.Fatal("empty fallback must not be returned as success")
	}
	if *fastHits != 0 || *mediumHits != 1 {
		t.Fatalf("hits fast=%d medium=%d, want 0 and 1", *fastHits, *mediumHits)
	}
	if GetFailureCount("medium", "model-b") != before {
		t.Fatalf("empty fallback changed failure count %d -> %d", before, GetFailureCount("medium", "model-b"))
	}
	status, _ := GetModelStatus("medium", "model-b")
	if status != StatusBlockedTemp {
		t.Fatalf("empty fallback status %v, want blocked temp", status)
	}
	provider, model, _ := GetLastSuccessfulModel()
	if provider != "" || model != "" {
		t.Fatalf("empty fallback set last model %s/%s", provider, model)
	}
}

func TestNonStreamFallbackUpstreamErrorRecordsFailure(t *testing.T) {
	ResetTestState()

	fastSrv, fastHits := hitServer(http.StatusOK, "application/json", `{"choices":[{"message":{"content":"from-fast"}}]}`)
	defer fastSrv.Close()
	mediumSrv, mediumHits := hitServer(http.StatusInternalServerError, "application/json", `{"error":"down"}`)
	defer mediumSrv.Close()

	cfg := rateLimitedPair(fastSrv.URL, mediumSrv.URL)
	config.LoadTestConfig(cfg)
	seedBlocked("medium", "model-b", 100)
	seedBlocked("fast", "model-a", 5000)
	before := GetFailureCount("medium", "model-b")

	result, _, err := tryProviders(context.Background(), cfg, getCandidates(cfg, "auto", ""), Request{Model: "auto"})
	if err == nil || result != nil {
		t.Fatal("expected upstream error from fallback")
	}
	if *fastHits != 0 || *mediumHits != 1 {
		t.Fatalf("hits fast=%d medium=%d, want 0 and 1", *fastHits, *mediumHits)
	}
	if GetFailureCount("medium", "model-b") != before+1 {
		t.Fatalf("failure count = %d, want %d", GetFailureCount("medium", "model-b"), before+1)
	}
	status, _ := GetModelStatus("medium", "model-b")
	if status != StatusBlockedTemp {
		t.Fatalf("status %v, want blocked temp", status)
	}
}

func TestNonStreamNoFallbackDoesNotDial(t *testing.T) {
	ResetTestState()

	fastSrv, fastHits := hitServer(http.StatusOK, "application/json", `{"choices":[{"message":{"content":"from-fast"}}]}`)
	defer fastSrv.Close()
	mediumSrv, mediumHits := hitServer(http.StatusOK, "application/json", `{"choices":[{"message":{"content":"from-medium"}}]}`)
	defer mediumSrv.Close()

	cfg := rateLimitedPair(fastSrv.URL, mediumSrv.URL)
	config.LoadTestConfig(cfg)

	_, err := tryFallbackModel(context.Background(), cfg, Request{Model: "auto"})
	if err == nil || !strings.Contains(err.Error(), "no fallback available") {
		t.Fatalf("direct fallback error = %v", err)
	}

	_, _, err = tryProviders(context.Background(), cfg, getCandidates(cfg, "auto", ""), Request{Model: "auto"})
	if err == nil || !strings.Contains(err.Error(), "all providers failed") {
		t.Fatalf("tryProviders error = %v", err)
	}
	if *fastHits != 0 || *mediumHits != 0 {
		t.Fatalf("dialed fast=%d medium=%d with no fallback candidate", *fastHits, *mediumHits)
	}
}

func TestNonStreamFallbackProviderMissingFromConfig(t *testing.T) {
	ResetTestState()
	seedBlocked("ghost", "model-z", 10)

	cfg := config.Config{
		Providers: []config.Provider{
			{
				Name:     "fast",
				BaseURL:  "http://127.0.0.1:1",
				Priority: 1,
				Enabled:  BoolPtr(true),
				Models:   []config.Model{{Name: "model-a"}},
			},
		},
		MaxRetries: 5,
	}

	_, err := tryFallbackModel(context.Background(), cfg, Request{Model: "auto"})
	if err == nil || !strings.Contains(err.Error(), "ghost") {
		t.Fatalf("error = %v, want missing provider ghost", err)
	}
}

func TestFatalModelIsNotDialedAndFallsBack(t *testing.T) {
	ResetTestState()

	fastSrv, fastHits := hitServer(http.StatusOK, "application/json", `{"choices":[{"message":{"role":"assistant","content":"from-fast"}}]}`)
	defer fastSrv.Close()
	mediumSrv, mediumHits := hitServer(http.StatusOK, "application/json", `{"choices":[{"message":{"role":"assistant","content":"from-medium"}}]}`)
	defer mediumSrv.Close()

	cfg := config.Config{
		Providers: []config.Provider{
			{
				Name:     "fast",
				BaseURL:  fastSrv.URL,
				Priority: 1,
				Enabled:  BoolPtr(true),
				Models:   []config.Model{{Name: "model-a"}},
			},
			{
				Name:     "medium",
				BaseURL:  mediumSrv.URL,
				Priority: 2,
				Enabled:  BoolPtr(true),
				Models:   []config.Model{{Name: "model-b"}},
			},
		},
		MaxRetries: 5,
		AutoMode:   config.AutoMode{Enabled: true},
	}
	config.LoadTestConfig(cfg)
	RecordFailure("fast", "model-a", http.StatusNotFound, errors.New("missing model"))
	seedBlocked("medium", "model-b", 80)

	req := Request{Model: "model-a", Provider: "fast"}
	result, code, err := tryProviders(context.Background(), cfg, getCandidates(cfg, req.Model, req.Provider), req)
	if err != nil {
		t.Fatalf("fatal skip fallback: %v", err)
	}
	if code != http.StatusOK || result.Choices[0].Message.GetContentString() != "from-medium" {
		t.Fatalf("result code=%d body=%v", code, result)
	}
	if *fastHits != 0 {
		t.Fatalf("fatally blocked model was dialed %d times", *fastHits)
	}
	if *mediumHits != 1 {
		t.Fatalf("medium fallback hits = %d, want 1", *mediumHits)
	}
	status, _ := GetModelStatus("fast", "model-a")
	if status != StatusBlockedFatal {
		t.Fatalf("fast status %v, want fatal", status)
	}
}

func TestStreamFallbackEmptyClientWriteAndUpstream(t *testing.T) {
	t.Run("empty completion does not add a failure", func(t *testing.T) {
		ResetTestState()
		fastSrv, fastHits := hitServer(http.StatusOK, "text/event-stream", "data: [DONE]\n\n")
		defer fastSrv.Close()
		mediumSrv, mediumHits := hitServer(http.StatusOK, "text/event-stream", "data: [DONE]\n\n")
		defer mediumSrv.Close()

		cfg := rateLimitedPair(fastSrv.URL, mediumSrv.URL)
		config.LoadTestConfig(cfg)
		seedBlocked("medium", "model-b", 100)
		seedBlocked("fast", "model-a", 5000)
		before := GetFailureCount("medium", "model-b")

		_, err := Stream(context.Background(), Request{Model: "auto", Stream: true}, httptest.NewRecorder())
		if !errors.Is(err, ErrEmptyCompletion) {
			t.Fatalf("error = %v, want empty completion", err)
		}
		if *fastHits != 0 || *mediumHits != 1 {
			t.Fatalf("hits fast=%d medium=%d", *fastHits, *mediumHits)
		}
		if GetFailureCount("medium", "model-b") != before {
			t.Fatalf("failure count changed %d -> %d", before, GetFailureCount("medium", "model-b"))
		}
	})

	t.Run("client write does not penalize the fallback model", func(t *testing.T) {
		ResetTestState()
		body := "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\ndata: [DONE]\n\n"
		fastSrv, fastHits := hitServer(http.StatusOK, "text/event-stream", body)
		defer fastSrv.Close()
		mediumSrv, mediumHits := hitServer(http.StatusOK, "text/event-stream", body)
		defer mediumSrv.Close()

		cfg := rateLimitedPair(fastSrv.URL, mediumSrv.URL)
		config.LoadTestConfig(cfg)
		seedBlocked("medium", "model-b", 100)
		seedBlocked("fast", "model-a", 5000)
		before := GetFailureCount("medium", "model-b")

		_, err := Stream(context.Background(), Request{Model: "auto", Stream: true}, &failingResponseWriter{})
		if !errors.Is(err, ErrClientWrite) {
			t.Fatalf("error = %v, want client write", err)
		}
		if *fastHits != 0 || *mediumHits != 1 {
			t.Fatalf("hits fast=%d medium=%d", *fastHits, *mediumHits)
		}
		if GetFailureCount("medium", "model-b") != before {
			t.Fatalf("client write changed failure count %d -> %d", before, GetFailureCount("medium", "model-b"))
		}
	})

	t.Run("upstream error records another failure", func(t *testing.T) {
		ResetTestState()
		fastSrv, fastHits := hitServer(http.StatusInternalServerError, "application/json", `{"error":"down"}`)
		defer fastSrv.Close()
		mediumSrv, mediumHits := hitServer(http.StatusInternalServerError, "application/json", `{"error":"down"}`)
		defer mediumSrv.Close()

		cfg := rateLimitedPair(fastSrv.URL, mediumSrv.URL)
		config.LoadTestConfig(cfg)
		seedBlocked("medium", "model-b", 100)
		seedBlocked("fast", "model-a", 5000)
		before := GetFailureCount("medium", "model-b")

		_, err := Stream(context.Background(), Request{Model: "auto", Stream: true}, httptest.NewRecorder())
		if err == nil || errors.Is(err, ErrClientWrite) || errors.Is(err, ErrEmptyCompletion) {
			t.Fatalf("error = %v, want upstream failure", err)
		}
		if *fastHits != 0 || *mediumHits != 1 {
			t.Fatalf("hits fast=%d medium=%d", *fastHits, *mediumHits)
		}
		if GetFailureCount("medium", "model-b") != before+1 {
			t.Fatalf("failure count = %d, want %d", GetFailureCount("medium", "model-b"), before+1)
		}
	})
}

func TestStreamFallbackProviderMissingFromConfig(t *testing.T) {
	ResetTestState()
	fastSrv, fastHits := hitServer(http.StatusOK, "text/event-stream", "data: [DONE]\n\n")
	defer fastSrv.Close()
	mediumSrv, mediumHits := hitServer(http.StatusOK, "text/event-stream", "data: [DONE]\n\n")
	defer mediumSrv.Close()

	cfg := rateLimitedPair(fastSrv.URL, mediumSrv.URL)
	config.LoadTestConfig(cfg)
	seedBlocked("ghost", "model-z", 10)

	_, err := Stream(context.Background(), Request{Model: "auto", Stream: true}, httptest.NewRecorder())
	if err == nil || !strings.Contains(err.Error(), "ghost") {
		t.Fatalf("error = %v, want missing provider", err)
	}
	if *fastHits != 0 || *mediumHits != 0 {
		t.Fatalf("dialed fast=%d medium=%d", *fastHits, *mediumHits)
	}
}

func TestTryFallbackModelErrorText(t *testing.T) {
	ResetTestState()
	_, err := tryFallbackModel(context.Background(), config.Config{}, Request{})
	if err == nil || !strings.Contains(err.Error(), "no fallback available") {
		t.Fatalf("error = %v", err)
	}

	seedBlocked("ghost", "model-z", 10)
	_, err = tryFallbackStreamModel(context.Background(), config.Config{}, Request{Stream: true}, httptest.NewRecorder())
	if err == nil || !strings.Contains(err.Error(), "fallback provider ghost not found") {
		t.Fatalf("stream error = %v", err)
	}
}
