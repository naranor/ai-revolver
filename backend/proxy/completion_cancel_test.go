package proxy

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ai-proxy/config"
)

func TestThinkingOnlyCompletionDoesNotFailover(t *testing.T) {
	ResetTestState()

	var thinkingHits, fallbackHits atomic.Int32
	thinkingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		thinkingHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":[{"type":"thinking","thinking":"plan the answer"}]}}]}`))
	}))
	defer thinkingSrv.Close()

	fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fallbackHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"from-fallback"}}]}`))
	}))
	defer fallbackSrv.Close()

	cfg := config.Config{
		Providers: []config.Provider{
			{Name: "thinker", BaseURL: thinkingSrv.URL, Priority: 1, Enabled: BoolPtr(true), Models: []config.Model{{Name: "model-a"}}},
			{Name: "fallback", BaseURL: fallbackSrv.URL, Priority: 2, Enabled: BoolPtr(true), Models: []config.Model{{Name: "model-b"}}},
		},
		MaxRetries: 5,
		AutoMode:   config.AutoMode{Enabled: true},
	}
	config.LoadTestConfig(cfg)

	result, code, err := tryProviders(context.Background(), cfg, getCandidates(cfg, "auto", ""), Request{Model: "auto"})
	if err != nil {
		t.Fatalf("thinking-only completion failed over: %v", err)
	}
	if code != http.StatusOK || result == nil {
		t.Fatalf("status %d result %v", code, result)
	}
	if thinkingHits.Load() != 1 {
		t.Fatalf("thinking provider hits = %d, want 1", thinkingHits.Load())
	}
	if fallbackHits.Load() != 0 {
		t.Fatalf("fallback provider was dialed %d times", fallbackHits.Load())
	}
	provider, model, _ := GetLastSuccessfulModel()
	if provider != "thinker" || model != "model-a" {
		t.Fatalf("last model = %s/%s, want thinker/model-a", provider, model)
	}
}

func TestWhitespaceThinkingCompletionFailovers(t *testing.T) {
	ResetTestState()

	var emptyHits, goodHits atomic.Int32
	emptySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		emptyHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":[{"type":"thinking","thinking":" \n\t"}]}}]}`))
	}))
	defer emptySrv.Close()

	goodSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		goodHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"from-good"}}]}`))
	}))
	defer goodSrv.Close()

	cfg := config.Config{
		Providers: []config.Provider{
			{Name: "blank-think", BaseURL: emptySrv.URL, Priority: 1, Enabled: BoolPtr(true), Models: []config.Model{{Name: "model-a"}}},
			{Name: "good", BaseURL: goodSrv.URL, Priority: 2, Enabled: BoolPtr(true), Models: []config.Model{{Name: "model-b"}}},
		},
		MaxRetries: 5,
		AutoMode:   config.AutoMode{Enabled: true},
	}
	config.LoadTestConfig(cfg)

	result, _, err := tryProviders(context.Background(), cfg, getCandidates(cfg, "auto", ""), Request{Model: "auto"})
	if err != nil {
		t.Fatalf("failover after whitespace thinking: %v", err)
	}
	if result == nil || result.Choices[0].Message.GetContentString() != "from-good" {
		t.Fatalf("result = %+v, want from-good", result)
	}
	if emptyHits.Load() != 1 || goodHits.Load() != 1 {
		t.Fatalf("hits empty=%d good=%d, want 1 and 1", emptyHits.Load(), goodHits.Load())
	}
	if GetFailureCount("blank-think", "model-a") != 0 {
		t.Fatal("whitespace thinking must failover without blocking the model")
	}
}

func TestStreamingThinkingDeltaDoesNotFailover(t *testing.T) {
	ResetTestState()

	var thinkingHits, fallbackHits atomic.Int32
	thinkingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		thinkingHits.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, ok := w.(http.Flusher)
		if !ok {
			return
		}
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":[{\"type\":\"thinking\",\"thinking\":\"plan\"}]}}]}\n\n")
		flusher.Flush()
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer thinkingSrv.Close()

	fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fallbackHits.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"from-fallback\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer fallbackSrv.Close()

	cfg := config.Config{
		Providers: []config.Provider{
			{Name: "think-stream", BaseURL: thinkingSrv.URL, Priority: 1, Enabled: BoolPtr(true), Models: []config.Model{{Name: "model-a"}}},
			{Name: "fallback-stream", BaseURL: fallbackSrv.URL, Priority: 2, Enabled: BoolPtr(true), Models: []config.Model{{Name: "model-b"}}},
		},
		MaxRetries: 5,
		AutoMode:   config.AutoMode{Enabled: true},
	}
	config.LoadTestConfig(cfg)

	rr := httptest.NewRecorder()
	_, err := Stream(context.Background(), Request{Model: "auto", Stream: true}, rr)
	if err != nil {
		t.Fatalf("thinking stream failed over: %v", err)
	}
	if thinkingHits.Load() != 1 {
		t.Fatalf("thinking stream hits = %d, want 1", thinkingHits.Load())
	}
	if fallbackHits.Load() != 0 {
		t.Fatalf("fallback stream was dialed %d times", fallbackHits.Load())
	}
	body := rr.Body.String()
	if !strings.Contains(body, "thinking") || !strings.Contains(body, "plan") {
		t.Fatalf("thinking delta was not forwarded: %q", body)
	}
}

func TestCanceledContextStopsFailoverWithoutBlocking(t *testing.T) {
	ResetTestState()

	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	var slowHits, fastHits atomic.Int32
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slowHits.Add(1)
		startOnce.Do(func() { close(started) })
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer slowSrv.Close()
	defer close(release)

	fastSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fastHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"from-fast"}}]}`))
	}))
	defer fastSrv.Close()

	cfg := config.Config{
		Providers: []config.Provider{
			{Name: "slow-cancel", BaseURL: slowSrv.URL, Priority: 1, Enabled: BoolPtr(true), Models: []config.Model{{Name: "model-a"}}},
			{Name: "fast-cancel", BaseURL: fastSrv.URL, Priority: 2, Enabled: BoolPtr(true), Models: []config.Model{{Name: "model-b"}}},
		},
		MaxRetries: 5,
		AutoMode:   config.AutoMode{Enabled: true},
	}
	config.LoadTestConfig(cfg)

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, _, err := tryProviders(ctx, cfg, getCandidates(cfg, "auto", ""), Request{Model: "auto"})
		errCh <- err
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("slow provider was not contacted")
	}
	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("tryProviders did not return after cancel")
	}

	if fastHits.Load() != 0 {
		t.Fatalf("canceled request failed over to the next provider (%d hits)", fastHits.Load())
	}
	status, _ := GetModelStatus("slow-cancel", "model-a")
	if status != StatusActive {
		t.Fatalf("canceled attempt blocked the model: %v", status)
	}
}

func TestCanceledStreamStopsFailoverWithoutBlocking(t *testing.T) {
	ResetTestState()

	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	var slowHits, fastHits atomic.Int32
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slowHits.Add(1)
		startOnce.Do(func() { close(started) })
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer slowSrv.Close()
	defer close(release)

	fastSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fastHits.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"from-fast\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer fastSrv.Close()

	cfg := config.Config{
		Providers: []config.Provider{
			{Name: "slow-stream-cancel", BaseURL: slowSrv.URL, Priority: 1, Enabled: BoolPtr(true), Models: []config.Model{{Name: "model-a"}}},
			{Name: "fast-stream-cancel", BaseURL: fastSrv.URL, Priority: 2, Enabled: BoolPtr(true), Models: []config.Model{{Name: "model-b"}}},
		},
		MaxRetries: 5,
		AutoMode:   config.AutoMode{Enabled: true},
	}
	config.LoadTestConfig(cfg)

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := Stream(ctx, Request{Model: "auto", Stream: true}, httptest.NewRecorder())
		errCh <- err
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("slow stream provider was not contacted")
	}
	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Stream did not return after cancel")
	}

	if fastHits.Load() != 0 {
		t.Fatalf("canceled stream failed over to the next provider (%d hits)", fastHits.Load())
	}
	status, _ := GetModelStatus("slow-stream-cancel", "model-a")
	if status != StatusActive {
		t.Fatalf("canceled stream blocked the model: %v", status)
	}
}

func TestWarmupSuccessDoesNotPinLastModel(t *testing.T) {
	ResetTestState()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"warm"}}]}`))
	}))
	defer srv.Close()

	cfg := config.Config{
		Providers: []config.Provider{{
			Name:     "warm-pin",
			BaseURL:  srv.URL,
			Priority: 1,
			Enabled:  BoolPtr(true),
			Models:   []config.Model{{Name: "m1"}},
		}},
		MaxRetries: 5,
	}
	config.LoadTestConfig(cfg)
	ClearLastSuccessfulModel()

	NewWarmupManager().sendWarmupRequest("warm-pin", "m1")

	provider, model, latency := GetLastSuccessfulModel()
	if provider != "" || model != "" || latency != 0 {
		t.Fatalf("warmup pinned last model %s/%s/%d", provider, model, latency)
	}
}
