package proxy

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStreamOpenAIJSONUsesLaterSubstantiveChoice(t *testing.T) {
	resp := jsonUpstream(`{"choices":[{"message":{"role":"assistant","content":"  "}},{"message":{"role":"assistant","content":"from-second"}}]}`)
	w := httptest.NewRecorder()

	_, err := streamOpenAIResponse(resp, w, w)
	if err != nil {
		t.Fatalf("later-choice JSON stream: %v", err)
	}
	out := w.Body.String()
	if !strings.Contains(out, `"content":"from-second"`) {
		t.Fatalf("second choice content was dropped from SSE conversion: %q", out)
	}
	if strings.Contains(out, `"content":"  "`) {
		t.Fatalf("empty first choice leaked into SSE conversion: %q", out)
	}
}

func TestStreamOpenAIJSONUsesLaterChoiceDelta(t *testing.T) {
	resp := jsonUpstream(`{"choices":[{"message":{"role":"assistant","content":""}},{"message":{"role":"assistant","content":""},"delta":{"content":"from-delta-choice"}}]}`)
	w := httptest.NewRecorder()

	_, err := streamOpenAIResponse(resp, w, w)
	if err != nil {
		t.Fatalf("later-choice delta JSON stream: %v", err)
	}
	out := w.Body.String()
	if !strings.Contains(out, `"content":"from-delta-choice"`) {
		t.Fatalf("later choice delta was dropped from SSE conversion: %q", out)
	}
}
