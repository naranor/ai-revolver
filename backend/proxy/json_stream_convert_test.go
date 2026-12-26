package proxy

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-proxy/config"
)

// statusOnlyWriter records a response and does not implement http.Flusher.
type statusOnlyWriter struct {
	header http.Header
	body   bytes.Buffer
	code   int
}

func (w *statusOnlyWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *statusOnlyWriter) Write(p []byte) (int, error) { return w.body.Write(p) }

func (w *statusOnlyWriter) WriteHeader(code int) { w.code = code }

func jsonUpstream(body string) *http.Response {
	return &http.Response{
		Header: http.Header{"Content-Type": []string{"application/json"}},
		Body:   io.NopCloser(strings.NewReader(body)),
	}
}

func TestStreamOpenAIJSONConvertsRefusalOnlyCompletion(t *testing.T) {
	resp := jsonUpstream(`{"choices":[{"message":{"role":"assistant","content":"","refusal":"cannot comply"}}]}`)
	w := httptest.NewRecorder()

	done, err := streamOpenAIResponse(resp, w, w)
	if err != nil {
		t.Fatalf("refusal-only JSON stream: %v", err)
	}
	if done {
		t.Fatal("JSON conversion must not claim upstream already sent [DONE]")
	}
	out := w.Body.String()
	if !strings.Contains(out, `"refusal":"cannot comply"`) {
		t.Fatalf("refusal was dropped from SSE conversion: %q", out)
	}
	if strings.Contains(out, "[DONE]") {
		t.Fatalf("JSON conversion wrote [DONE] itself: %q", out)
	}
}

func TestStreamOpenAIJSONConvertsThinkingArray(t *testing.T) {
	resp := jsonUpstream(`{"choices":[{"message":{"role":"assistant","content":[{"type":"thinking","thinking":"plan the answer"}]}}]}`)
	w := httptest.NewRecorder()

	_, err := streamOpenAIResponse(resp, w, w)
	if err != nil {
		t.Fatalf("thinking-array JSON stream: %v", err)
	}
	out := w.Body.String()
	if !strings.Contains(out, "plan the answer") || !strings.Contains(out, "thinking") {
		t.Fatalf("thinking array was dropped from SSE conversion: %q", out)
	}
}

func TestStreamOpenAIJSONRejectsEmptyAndInvalidBodies(t *testing.T) {
	t.Run("empty completion", func(t *testing.T) {
		resp := jsonUpstream(`{"choices":[{"message":{"role":"assistant","content":"  "}}]}`)
		w := httptest.NewRecorder()
		_, err := streamOpenAIResponse(resp, w, w)
		if err != ErrEmptyCompletion {
			t.Fatalf("error = %v, want empty completion", err)
		}
		if w.Body.Len() != 0 {
			t.Fatalf("empty JSON stream wrote a body: %q", w.Body.String())
		}
	})

	t.Run("invalid json", func(t *testing.T) {
		resp := jsonUpstream(`{`)
		w := httptest.NewRecorder()
		_, err := streamOpenAIResponse(resp, w, w)
		if err == nil {
			t.Fatal("truncated JSON must fail conversion")
		}
		if w.Body.Len() != 0 {
			t.Fatalf("invalid JSON stream wrote a body: %q", w.Body.String())
		}
	})
}

func TestStreamOpenAIJSONConvertsCharsetContentType(t *testing.T) {
	resp := &http.Response{
		Header: http.Header{"Content-Type": []string{"application/json; charset=utf-8"}},
		Body:   io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"charset-ok"}}]}`)),
	}
	w := httptest.NewRecorder()

	_, err := streamOpenAIResponse(resp, w, w)
	if err != nil {
		t.Fatalf("charset JSON stream: %v", err)
	}
	out := w.Body.String()
	if !strings.Contains(out, `"content":"charset-ok"`) {
		t.Fatalf("charset JSON completion was not converted to SSE: %q", out)
	}
}

func TestStreamOpenAIJSONDoesNotTreatSSEAsJSON(t *testing.T) {
	resp := &http.Response{
		Header: http.Header{"Content-Type": []string{"text/event-stream"}},
		Body: io.NopCloser(strings.NewReader(
			"data: {\"choices\":[{\"delta\":{\"content\":\"from-sse\"}}]}\n\ndata: [DONE]\n\n",
		)),
	}
	w := httptest.NewRecorder()

	done, err := streamOpenAIResponse(resp, w, w)
	if err != nil {
		t.Fatalf("SSE stream: %v", err)
	}
	if !done {
		t.Fatal("SSE stream with [DONE] must report upstreamDone")
	}
	if !strings.Contains(w.Body.String(), "from-sse") {
		t.Fatalf("SSE content missing: %q", w.Body.String())
	}
}

func TestStreamResponseRequiresFlusher(t *testing.T) {
	resp := jsonUpstream(`{"choices":[{"message":{"role":"assistant","content":"hi"}}]}`)
	w := &statusOnlyWriter{}

	_, err := streamResponse(config.Provider{Name: "openai", BaseURL: "https://api.openai.com/v1"}, resp, w)
	if err == nil || !strings.Contains(err.Error(), "streaming not supported") {
		t.Fatalf("error = %v, want streaming not supported", err)
	}
	if w.body.Len() != 0 {
		t.Fatalf("writer without Flusher received %q", w.body.String())
	}
}
