package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"ai-proxy/config"
)

func TestInvalidJSONCompletionFailovers(t *testing.T) {
	ResetTestState()

	var badHits, goodHits atomic.Int32
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		badHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{`))
	}))
	t.Cleanup(badSrv.Close)

	goodSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		goodHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"from-good"}}]}`))
	}))
	t.Cleanup(goodSrv.Close)

	cfg := config.Config{
		Providers: []config.Provider{
			{Name: "bad-json", BaseURL: badSrv.URL, Priority: 1, Enabled: BoolPtr(true), Models: []config.Model{{Name: "model-a"}}},
			{Name: "good-json", BaseURL: goodSrv.URL, Priority: 2, Enabled: BoolPtr(true), Models: []config.Model{{Name: "model-b"}}},
		},
		MaxRetries: 5,
		AutoMode:   config.AutoMode{Enabled: true},
	}
	config.LoadTestConfig(cfg)
	t.Cleanup(config.ResetTestConfig)

	result, code, err := tryProviders(context.Background(), cfg, getCandidates(cfg, "auto", ""), Request{Model: "auto"})
	if err != nil {
		t.Fatalf("failover after invalid JSON: %v", err)
	}
	if code != http.StatusOK || result == nil || result.Choices[0].Message.GetContentString() != "from-good" {
		t.Fatalf("result code=%d body=%v", code, result)
	}
	if badHits.Load() != 1 || goodHits.Load() != 1 {
		t.Fatalf("hits bad=%d good=%d, want 1 and 1", badHits.Load(), goodHits.Load())
	}

	status, _ := GetModelStatus("bad-json", "model-a")
	if status != StatusBlockedTemp {
		t.Fatalf("invalid JSON status = %v, want BlockedTemp", status)
	}
	provider, model, _ := GetLastSuccessfulModel()
	if provider != "good-json" || model != "model-b" {
		t.Fatalf("last model = %s/%s, want good-json/model-b", provider, model)
	}
}

func TestInvalidJSONStreamFailoversBeforeWrite(t *testing.T) {
	ResetTestState()

	var badHits, goodHits atomic.Int32
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		badHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{`))
	}))
	t.Cleanup(badSrv.Close)

	goodSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		goodHits.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"from-good\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	t.Cleanup(goodSrv.Close)

	cfg := config.Config{
		Providers: []config.Provider{
			{Name: "bad-stream-json", BaseURL: badSrv.URL, Priority: 1, Enabled: BoolPtr(true), Models: []config.Model{{Name: "model-a"}}},
			{Name: "good-stream", BaseURL: goodSrv.URL, Priority: 2, Enabled: BoolPtr(true), Models: []config.Model{{Name: "model-b"}}},
		},
		MaxRetries: 5,
		AutoMode:   config.AutoMode{Enabled: true},
	}
	config.LoadTestConfig(cfg)
	t.Cleanup(config.ResetTestConfig)

	rr := httptest.NewRecorder()
	_, err := Stream(context.Background(), Request{Model: "auto", Stream: true}, rr)
	if err != nil {
		t.Fatalf("stream failover after invalid JSON: %v", err)
	}
	if badHits.Load() != 1 || goodHits.Load() != 1 {
		t.Fatalf("hits bad=%d good=%d, want 1 and 1", badHits.Load(), goodHits.Load())
	}
	if !strings.Contains(rr.Body.String(), "from-good") {
		t.Fatalf("client did not receive fallback stream: %q", rr.Body.String())
	}
}
