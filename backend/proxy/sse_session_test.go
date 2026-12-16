package proxy

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// statusResponseWriter records a response and does not implement http.Flusher.
type statusResponseWriter struct {
	header http.Header
	body   bytes.Buffer
	code   int
}

func newStatusResponseWriter() *statusResponseWriter {
	return &statusResponseWriter{header: make(http.Header)}
}

func (w *statusResponseWriter) Header() http.Header { return w.header }

func (w *statusResponseWriter) Write(p []byte) (int, error) { return w.body.Write(p) }

func (w *statusResponseWriter) WriteHeader(code int) { w.code = code }

// flushResponseWriter signals the first flush so tests can observe the session
// without reading httptest.ResponseRecorder concurrently with the handler.
type flushResponseWriter struct {
	mu      sync.Mutex
	header  http.Header
	body    bytes.Buffer
	flushed chan struct{}
	once    sync.Once
	code    int
}

func newFlushResponseWriter() *flushResponseWriter {
	return &flushResponseWriter{
		header:  make(http.Header),
		flushed: make(chan struct{}),
	}
}

func (w *flushResponseWriter) Header() http.Header { return w.header }

func (w *flushResponseWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.body.Write(p)
}

func (w *flushResponseWriter) WriteHeader(code int) {
	w.mu.Lock()
	w.code = code
	w.mu.Unlock()
}

func (w *flushResponseWriter) Flush() {
	w.once.Do(func() { close(w.flushed) })
}

func (w *flushResponseWriter) bodyString() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.body.String()
}

func sessionCount(sm *SessionManager) int {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	return len(sm.sessions)
}

func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met before deadline")
}

func TestSSESessionWithoutFlusherIsDeleted(t *testing.T) {
	handler := NewStreamableHTTPHandler()
	req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	w := newStatusResponseWriter()

	handler.Handle(w, req)

	if w.code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", w.code, http.StatusInternalServerError)
	}
	if !strings.Contains(w.body.String(), "Streaming not supported") {
		t.Fatalf("body = %q, want streaming rejection", w.body.String())
	}
	if n := sessionCount(handler.sessions); n != 0 {
		t.Fatalf("sessions = %d, want 0 after flusher rejection", n)
	}
}

func TestSSEClientDisconnectDeletesSession(t *testing.T) {
	handler := NewStreamableHTTPHandler()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req := httptest.NewRequest(http.MethodGet, "/mcp", nil).WithContext(ctx)
	req.Header.Set(HeaderMCPProtocolVer, "2024-11-05")
	w := newFlushResponseWriter()

	done := make(chan struct{})
	go func() {
		handler.Handle(w, req)
		close(done)
	}()

	select {
	case <-w.flushed:
	case <-time.After(2 * time.Second):
		t.Fatal("welcome event was not flushed")
	}

	sessionID := w.Header().Get(HeaderMCPSessionID)
	if sessionID == "" {
		t.Fatal("session id header is empty")
	}
	session := handler.sessions.GetSession(sessionID)
	if session == nil {
		t.Fatal("session missing after welcome event")
	}
	if session.Protocol != "2024-11-05" {
		t.Fatalf("protocol = %q, want 2024-11-05", session.Protocol)
	}
	if !strings.Contains(w.bodyString(), "session_created") {
		t.Fatalf("welcome body = %q", w.bodyString())
	}

	session.Notifier <- SSEEvent{
		Event: "message",
		ID:    "evt-1",
		Data:  map[string]string{"kind": "ping"},
	}
	waitUntil(t, func() bool {
		return strings.Contains(w.bodyString(), "evt-1")
	})

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not return after client disconnect")
	}
	if handler.sessions.GetSession(sessionID) != nil {
		t.Fatal("session survived client disconnect")
	}
}

func TestSSESessionDeleteClosesHandler(t *testing.T) {
	handler := NewStreamableHTTPHandler()
	req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	w := newFlushResponseWriter()

	done := make(chan struct{})
	go func() {
		handler.Handle(w, req)
		close(done)
	}()

	select {
	case <-w.flushed:
	case <-time.After(2 * time.Second):
		t.Fatal("welcome event was not flushed")
	}

	sessionID := w.Header().Get(HeaderMCPSessionID)
	if sessionID == "" {
		t.Fatal("session id header is empty")
	}

	handler.sessions.DeleteSession(sessionID)
	// Closing an already removed session must not panic.
	handler.sessions.DeleteSession(sessionID)

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not return after session delete")
	}
	if n := sessionCount(handler.sessions); n != 0 {
		t.Fatalf("sessions = %d, want 0", n)
	}
}
