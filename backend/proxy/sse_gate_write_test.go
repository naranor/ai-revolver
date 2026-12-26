package proxy

import (
	"errors"
	"testing"
)

func TestSSEGatePreambleFlushWriteFailureIsClientError(t *testing.T) {
	gate := newSubstantiveSSEGate(&failingResponseWriter{}, &failingResponseWriter{})

	if err := gate.FeedLine(`data: {"choices":[{"delta":{"role":"assistant"}}]}`); err != nil {
		t.Fatalf("role preamble should be buffered, got %v", err)
	}
	err := gate.FeedLine(`data: {"choices":[{"delta":{"content":"hello"}}]}`)
	if err == nil {
		t.Fatal("expected client write failure while flushing preamble")
	}
	if !errors.Is(err, ErrClientWrite) {
		t.Fatalf("error = %v, want ErrClientWrite", err)
	}
}
