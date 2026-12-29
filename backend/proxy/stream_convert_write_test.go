package proxy

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestStreamOpenAIJSONWriteFailureIsClientError(t *testing.T) {
	resp := jsonUpstream(`{"choices":[{"message":{"role":"assistant","content":"hello"}}]}`)
	_, err := streamOpenAIResponse(resp, &failingResponseWriter{}, &failingResponseWriter{})
	if err == nil {
		t.Fatal("expected client write failure during JSON-to-SSE conversion")
	}
	if !errors.Is(err, ErrClientWrite) {
		t.Fatalf("error = %v, want ErrClientWrite", err)
	}
}

func TestStreamOllamaWriteFailureIsClientError(t *testing.T) {
	payload := `{"model":"llama3","message":{"role":"assistant","content":"hello"},"done":true}` + "\n"
	resp := &http.Response{
		Header: make(http.Header),
		Body:   io.NopCloser(strings.NewReader(payload)),
	}
	_, err := streamOllamaResponse(resp, &failingResponseWriter{}, &failingResponseWriter{})
	if err == nil {
		t.Fatal("expected client write failure during ollama stream conversion")
	}
	if !errors.Is(err, ErrClientWrite) {
		t.Fatalf("error = %v, want ErrClientWrite", err)
	}
}
