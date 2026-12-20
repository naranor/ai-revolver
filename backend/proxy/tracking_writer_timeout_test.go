package proxy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ai-proxy/config"
)

func TestTrackingResponseWriterSSEHeadersAndWritten(t *testing.T) {
	rec := httptest.NewRecorder()
	tw := NewTrackingResponseWriter(rec)
	tw.SSEHeaders = true

	if tw.Written() {
		t.Fatal("fresh writer reported written")
	}

	n, err := tw.Write(nil)
	if err != nil || n != 0 {
		t.Fatalf("empty write = %d, %v", n, err)
	}
	if tw.Written() {
		t.Fatal("empty write marked the response as written")
	}
	if rec.Header().Get("Content-Type") == "text/event-stream" {
		t.Fatal("empty write injected SSE headers")
	}

	if _, err := tw.Write([]byte("data: hi\n\n")); err != nil {
		t.Fatal(err)
	}
	if !tw.Written() {
		t.Fatal("payload write did not mark written")
	}
	if rec.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("content type = %q", rec.Header().Get("Content-Type"))
	}
	if rec.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("cache control = %q", rec.Header().Get("Cache-Control"))
	}
	if rec.Body.String() != "data: hi\n\n" {
		t.Fatalf("body = %q", rec.Body.String())
	}

	headerOnly := httptest.NewRecorder()
	hw := NewTrackingResponseWriter(headerOnly)
	hw.WriteHeader(http.StatusInternalServerError)
	if !hw.Written() {
		t.Fatal("WriteHeader must mark the response as written")
	}
	if headerOnly.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", headerOnly.Code)
	}
}

func TestGetResponseTimeoutDefaultsWhenUnset(t *testing.T) {
	prev := respTimeoutDuration
	t.Cleanup(func() { respTimeoutDuration = prev })

	respTimeoutDuration = 0
	if got := GetResponseTimeout(); got != 300*time.Second {
		t.Fatalf("zero timeout = %s, want 300s", got)
	}
	respTimeoutDuration = -time.Second
	if got := GetResponseTimeout(); got != 300*time.Second {
		t.Fatalf("negative timeout = %s, want 300s", got)
	}
	respTimeoutDuration = 12 * time.Second
	if got := GetResponseTimeout(); got != 12*time.Second {
		t.Fatalf("configured timeout = %s, want 12s", got)
	}
}

func TestStreamConvertsJSONToolCallsAndReasoningToSSE(t *testing.T) {
	ResetTestState()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"","reasoning_content":"because","tool_calls":[{"id":"c1","type":"function","function":{"name":"lookup","arguments":"{}"}}]}}]}`))
	}))
	t.Cleanup(srv.Close)

	cfg := config.Config{
		Providers: []config.Provider{{
			Name:     "json-stream",
			BaseURL:  srv.URL,
			Priority: 1,
			Enabled:  BoolPtr(true),
			Models:   []config.Model{{Name: "m1"}},
		}},
		MaxRetries: 5,
	}
	config.LoadTestConfig(cfg)
	t.Cleanup(config.ResetTestConfig)

	rr := httptest.NewRecorder()
	_, err := Stream(context.Background(), Request{Model: "auto", Stream: true}, rr)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	body := rr.Body.String()
	if !strings.Contains(body, "lookup") || !strings.Contains(body, "tool_calls") {
		t.Fatalf("JSON tool_calls were not converted to SSE: %q", body)
	}
	if !strings.Contains(body, "because") || !strings.Contains(body, "reasoning_content") {
		t.Fatalf("JSON reasoning was not converted to SSE: %q", body)
	}

	var sawDelta bool
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(line, "data: ") || strings.Contains(line, "[DONE]") {
			continue
		}
		var payload map[string]interface{}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &payload); err != nil {
			t.Fatalf("SSE payload is not JSON: %v line %q", err, line)
		}
		sawDelta = true
	}
	if !sawDelta {
		t.Fatalf("no SSE delta in %q", body)
	}
}
