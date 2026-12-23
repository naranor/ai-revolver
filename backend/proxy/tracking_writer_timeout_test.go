package proxy

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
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
