package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"ai-proxy/config"
	"ai-proxy/logger"

	"github.com/rs/zerolog"
)

func TestReadStatsToolFiltersByProvider(t *testing.T) {
	GlobalMetricsStore.Reset()
	t.Cleanup(GlobalMetricsStore.Reset)

	GlobalMetricsStore.ReportRequest("cov-alpha", 10, nil)
	GlobalMetricsStore.ReportRequest("cov-alpha", 30, nil)
	GlobalMetricsStore.ReportRequest("cov-beta", 5, errors.New("upstream failed"))

	handler := NewStreamableHTTPHandler()

	t.Run("all providers", func(t *testing.T) {
		stats := decodeStats(t, callMCPTool(t, handler, "read_stats", map[string]interface{}{}))
		if len(stats) != 2 {
			t.Fatalf("providers = %d, want 2 (%v)", len(stats), stats)
		}
		if stats["cov-alpha"].TotalRequests != 2 || stats["cov-alpha"].Latency != 20 {
			t.Fatalf("alpha stats = %+v", stats["cov-alpha"])
		}
		if stats["cov-beta"].TotalRequests != 1 || stats["cov-beta"].TotalErrors != 1 {
			t.Fatalf("beta stats = %+v", stats["cov-beta"])
		}
	})

	t.Run("blank filter returns all", func(t *testing.T) {
		stats := decodeStats(t, callMCPTool(t, handler, "read_stats", map[string]interface{}{
			"provider": "",
		}))
		if len(stats) != 2 {
			t.Fatalf("providers = %d, want 2", len(stats))
		}
	})

	t.Run("non-string filter is ignored", func(t *testing.T) {
		stats := decodeStats(t, callMCPTool(t, handler, "read_stats", map[string]interface{}{
			"provider": 12,
		}))
		if len(stats) != 2 {
			t.Fatalf("providers = %d, want 2", len(stats))
		}
	})

	t.Run("one provider", func(t *testing.T) {
		stats := decodeStats(t, callMCPTool(t, handler, "read_stats", map[string]interface{}{
			"provider": "cov-alpha",
		}))
		if len(stats) != 1 {
			t.Fatalf("providers = %#v, want only cov-alpha", stats)
		}
		if _, ok := stats["cov-alpha"]; !ok {
			t.Fatalf("missing cov-alpha: %#v", stats)
		}
	})

	t.Run("unknown provider is empty success", func(t *testing.T) {
		resp := callMCPTool(t, handler, "read_stats", map[string]interface{}{
			"provider": "cov-missing",
		})
		if resp.Error != nil {
			t.Fatalf("unknown provider must not error, got %+v", resp.Error)
		}
		stats := decodeStats(t, resp)
		if len(stats) != 0 {
			t.Fatalf("providers = %#v, want empty", stats)
		}
	})
}

func TestReadLogsToolLevelAndLimit(t *testing.T) {
	rb := logger.NewRingBuffer(8)
	rb.Add(zerolog.InfoLevel, "i1", nil)
	rb.Add(zerolog.ErrorLevel, "e1", nil)
	rb.Add(zerolog.InfoLevel, "i2", nil)
	rb.Add(zerolog.ErrorLevel, "e2", nil)

	prev := logSnapshot
	var gotLevel zerolog.Level
	logSnapshot = func(level zerolog.Level) []logger.LogEntry {
		gotLevel = level
		return rb.Get(level)
	}
	t.Cleanup(func() { logSnapshot = prev })

	handler := NewStreamableHTTPHandler()

	t.Run("error limit keeps the latest match", func(t *testing.T) {
		logs := decodeLogs(t, callMCPTool(t, handler, "read_logs", map[string]interface{}{
			"level": "error",
			"limit": 1,
		}))
		if gotLevel != zerolog.ErrorLevel {
			t.Fatalf("filter level = %s, want error", gotLevel)
		}
		if len(logs) != 1 || logs[0].Message != "e2" {
			t.Fatalf("logs = %+v, want last error e2", logs)
		}
	})

	t.Run("warn includes error and excludes info", func(t *testing.T) {
		logs := decodeLogs(t, callMCPTool(t, handler, "read_logs", map[string]interface{}{
			"level": "warn",
			"limit": 10,
		}))
		if len(logs) != 2 || logs[0].Message != "e1" || logs[1].Message != "e2" {
			t.Fatalf("logs = %+v, want e1 then e2", logs)
		}
	})

	t.Run("unknown level does not filter", func(t *testing.T) {
		logs := decodeLogs(t, callMCPTool(t, handler, "read_logs", map[string]interface{}{
			"level": "verbose",
			"limit": 2,
		}))
		if gotLevel != zerolog.NoLevel {
			t.Fatalf("filter level = %s, want no filter", gotLevel)
		}
		if len(logs) != 2 || logs[0].Message != "i2" || logs[1].Message != "e2" {
			t.Fatalf("logs = %+v, want the last two entries", logs)
		}
	})

	t.Run("non-positive or non-numeric limit returns the filtered set", func(t *testing.T) {
		for _, args := range []map[string]interface{}{
			{"limit": 0},
			{"limit": -3},
			{"limit": "1"},
			{},
		} {
			logs := decodeLogs(t, callMCPTool(t, handler, "read_logs", args))
			if len(logs) != 4 {
				t.Fatalf("args %#v logs = %d, want 4", args, len(logs))
			}
		}
	})
}

func TestScoutProviderTool(t *testing.T) {
	prevFind := FindProviderFunc
	prevBuild := BuildModelsEndpointFunc
	prevFetch := FetchFromProviderFunc
	prevWrite := WriteOllamaModelsResponseFunc
	t.Cleanup(func() {
		FindProviderFunc = prevFind
		BuildModelsEndpointFunc = prevBuild
		FetchFromProviderFunc = prevFetch
		WriteOllamaModelsResponseFunc = prevWrite
	})

	handler := NewStreamableHTTPHandler()

	t.Run("uninitialized", func(t *testing.T) {
		FindProviderFunc = nil
		resp := callMCPTool(t, handler, "scout_provider", map[string]interface{}{
			"provider": "openrouter",
		})
		if resp.Error == nil || resp.Error.Code != -32603 || resp.Error.Data != "Scout functionality not initialized" {
			t.Fatalf("error = %+v, want uninitialized scout", resp.Error)
		}
	})

	FindProviderFunc = func(name string) *config.Provider {
		switch name {
		case "ollama":
			return &config.Provider{Name: "ollama", BaseURL: "http://127.0.0.1:11434"}
		case "openrouter":
			return &config.Provider{Name: "openrouter", BaseURL: "https://example.test/v1"}
		default:
			return nil
		}
	}
	BuildModelsEndpointFunc = func(p *config.Provider) string {
		return "https://models.test/" + p.Name
	}

	t.Run("missing provider", func(t *testing.T) {
		resp := callMCPTool(t, handler, "scout_provider", map[string]interface{}{})
		if resp.Error == nil || resp.Error.Code != -32602 || resp.Error.Data != "Provider not found" {
			t.Fatalf("error = %+v, want not found", resp.Error)
		}
	})

	t.Run("unknown provider", func(t *testing.T) {
		resp := callMCPTool(t, handler, "scout_provider", map[string]interface{}{
			"provider": "nope",
		})
		if resp.Error == nil || resp.Error.Code != -32602 {
			t.Fatalf("error = %+v, want invalid params", resp.Error)
		}
	})

	t.Run("upstream error", func(t *testing.T) {
		FetchFromProviderFunc = func(_ context.Context, p *config.Provider, endpoint string) (io.ReadCloser, error) {
			if p.Name != "openrouter" || endpoint != "https://models.test/openrouter" {
				t.Fatalf("fetch target %s %s", p.Name, endpoint)
			}
			return nil, errors.New("upstream down")
		}
		resp := callMCPTool(t, handler, "scout_provider", map[string]interface{}{
			"provider": "openrouter",
		})
		if resp.Error == nil || resp.Error.Code != -32603 || resp.Error.Message != "Provider error" || resp.Error.Data != "upstream down" {
			t.Fatalf("error = %+v, want provider error", resp.Error)
		}
	})

	t.Run("openai body is copied and closed", func(t *testing.T) {
		body := &closeTracker{Reader: bytes.NewReader([]byte(`{"data":[{"id":"alpha"}]}`))}
		ollamaCalled := false
		FetchFromProviderFunc = func(_ context.Context, _ *config.Provider, _ string) (io.ReadCloser, error) {
			return body, nil
		}
		WriteOllamaModelsResponseFunc = func(http.ResponseWriter, io.ReadCloser) {
			ollamaCalled = true
		}
		resp := callMCPTool(t, handler, "scout_provider", map[string]interface{}{
			"provider": "openrouter",
		})
		if ollamaCalled {
			t.Fatal("OpenAI scout must not use the Ollama rewriter")
		}
		if !body.closed {
			t.Fatal("scout left the upstream body open")
		}
		if toolText(t, resp) != `{"data":[{"id":"alpha"}]}` {
			t.Fatalf("text = %q", toolText(t, resp))
		}
	})

	t.Run("ollama uses the native rewriter", func(t *testing.T) {
		body := &closeTracker{Reader: bytes.NewReader([]byte(`{"models":[]}`))}
		FetchFromProviderFunc = func(_ context.Context, p *config.Provider, endpoint string) (io.ReadCloser, error) {
			if p.Name != "ollama" || endpoint != "https://models.test/ollama" {
				t.Fatalf("fetch target %s %s", p.Name, endpoint)
			}
			return body, nil
		}
		WriteOllamaModelsResponseFunc = func(w http.ResponseWriter, src io.ReadCloser) {
			defer func() { _ = src.Close() }()
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"llama"}]}`)
		}
		resp := callMCPTool(t, handler, "scout_provider", map[string]interface{}{
			"provider": "ollama",
		})
		if !body.closed {
			t.Fatal("ollama scout left the upstream body open")
		}
		if toolText(t, resp) != `{"object":"list","data":[{"id":"llama"}]}` {
			t.Fatalf("text = %q", toolText(t, resp))
		}
	})
}

type closeTracker struct {
	io.Reader
	closed bool
}

func (c *closeTracker) Close() error {
	c.closed = true
	return nil
}

func callMCPTool(t *testing.T, handler *StreamableHTTPHandler, name string, args interface{}) JSONRPCResponse {
	t.Helper()
	params, err := json.Marshal(map[string]interface{}{
		"name":      name,
		"arguments": args,
	})
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	body, err := json.Marshal(JSONRPCRequest{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "tools/call",
		Params:  params,
	})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	session := handler.sessions.CreateSession("coverage")
	req.Header.Set(HeaderMCPSessionID, session.ID)
	rec := httptest.NewRecorder()
	handler.Handle(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	var resp JSONRPCResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v body %s", err, rec.Body.String())
	}
	return resp
}

type statsView struct {
	TotalRequests int64   `json:"total_requests"`
	TotalErrors   int64   `json:"total_errors"`
	Latency       float64 `json:"latency_ms"`
}

func decodeStats(t *testing.T, resp JSONRPCResponse) map[string]statsView {
	t.Helper()
	if resp.Error != nil {
		t.Fatalf("rpc error: %+v", resp.Error)
	}
	var stats map[string]statsView
	if err := json.Unmarshal([]byte(toolText(t, resp)), &stats); err != nil {
		t.Fatalf("stats json: %v text %s", err, toolText(t, resp))
	}
	if stats == nil {
		stats = map[string]statsView{}
	}
	return stats
}

func decodeLogs(t *testing.T, resp JSONRPCResponse) []logger.LogEntry {
	t.Helper()
	if resp.Error != nil {
		t.Fatalf("rpc error: %+v", resp.Error)
	}
	var logs []logger.LogEntry
	if err := json.Unmarshal([]byte(toolText(t, resp)), &logs); err != nil {
		t.Fatalf("logs json: %v text %s", err, toolText(t, resp))
	}
	return logs
}

func toolText(t *testing.T, resp JSONRPCResponse) string {
	t.Helper()
	result, ok := resp.Result.(map[string]interface{})
	if !ok {
		t.Fatalf("result type %T", resp.Result)
	}
	content, ok := result["content"].([]interface{})
	if !ok || len(content) == 0 {
		t.Fatalf("content = %#v", result["content"])
	}
	first, ok := content[0].(map[string]interface{})
	if !ok {
		t.Fatalf("content item type %T", content[0])
	}
	text, ok := first["text"].(string)
	if !ok {
		t.Fatalf("text type %T", first["text"])
	}
	return text
}
