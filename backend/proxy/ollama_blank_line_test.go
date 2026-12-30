package proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStreamOllamaSkipsBlankLines(t *testing.T) {
	payload := "\n\n" +
		`{"model":"llama3","message":{"role":"assistant","content":"blank-ok"},"done":true}` + "\n\n"
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(payload)), Header: make(http.Header)}
	w := httptest.NewRecorder()

	done, err := streamOllamaResponse(resp, w, w)
	if err != nil {
		t.Fatalf("ollama stream with blank lines: %v", err)
	}
	if !done {
		t.Fatal("expected upstream [DONE] after finished ollama chunk")
	}
	if !strings.Contains(w.Body.String(), "blank-ok") {
		t.Fatalf("blank lines dropped ollama content: %q", w.Body.String())
	}
}
