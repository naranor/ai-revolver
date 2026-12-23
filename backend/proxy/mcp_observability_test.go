package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"testing"

	"ai-proxy/config"
	"ai-proxy/logger"

	"github.com/rs/zerolog"
)

func TestReadStatsToolFiltersByProvider(t *testing.T) {
	ensureMCPTestLogger()
	GlobalMetricsStore.Reset()
	t.Cleanup(GlobalMetricsStore.Reset)

	GlobalMetricsStore.ReportRequest("cov-alpha", 10, nil)
	GlobalMetricsStore.ReportRequest("cov-alpha", 30, nil)
	GlobalMetricsStore.ReportRequest("cov-beta", 5, errors.New("upstream failed"))

	handler := NewStreamableHTTPHandler()

	t.Run("all providers", func(t *testing.T) {
		stats := decodeObservabilityStats(t, callMCPTool(t, handler, 1, "read_stats", map[string]interface{}{}))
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
		stats := decodeObservabilityStats(t, callMCPTool(t, handler, 2, "read_stats", map[string]interface{}{
			"provider": "",
		}))
		if len(stats) != 2 {
			t.Fatalf("providers = %d, want 2", len(stats))
		}
	})

	t.Run("non-string filter is ignored", func(t *testing.T) {
		stats := decodeObservabilityStats(t, callMCPTool(t, handler, 3, "read_stats", map[string]interface{}{
			"provider": 12,
		}))
		if len(stats) != 2 {
			t.Fatalf("providers = %d, want 2", len(stats))
		}
	})

	t.Run("one provider", func(t *testing.T) {
		stats := decodeObservabilityStats(t, callMCPTool(t, handler, 4, "read_stats", map[string]interface{}{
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
		resp := callMCPTool(t, handler, 5, "read_stats", map[string]interface{}{
			"provider": "cov-missing",
		})
		if resp.Error != nil {
			t.Fatalf("unknown provider must not error, got %+v", resp.Error)
		}
		stats := decodeObservabilityStats(t, resp)
		if len(stats) != 0 {
			t.Fatalf("providers = %#v, want empty", stats)
		}
	})
}

func TestReadLogsToolLevelAndLimit(t *testing.T) {
	ensureMCPTestLogger()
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
		logs := decodeObservabilityLogs(t, callMCPTool(t, handler, 1, "read_logs", map[string]interface{}{
			"level": "error",
			"limit": float64(1),
		}))
		if gotLevel != zerolog.ErrorLevel {
			t.Fatalf("filter level = %s, want error", gotLevel)
		}
		if len(logs) != 1 || logs[0].Message != "e2" {
			t.Fatalf("logs = %+v, want last error e2", logs)
		}
	})

	t.Run("warn includes error and excludes info", func(t *testing.T) {
		logs := decodeObservabilityLogs(t, callMCPTool(t, handler, 2, "read_logs", map[string]interface{}{
			"level": "warn",
			"limit": float64(10),
		}))
		if len(logs) != 2 || logs[0].Message != "e1" || logs[1].Message != "e2" {
			t.Fatalf("logs = %+v, want e1 then e2", logs)
		}
	})

	t.Run("unknown level does not filter", func(t *testing.T) {
		logs := decodeObservabilityLogs(t, callMCPTool(t, handler, 3, "read_logs", map[string]interface{}{
			"level": "verbose",
			"limit": float64(2),
		}))
		if gotLevel != zerolog.NoLevel {
			t.Fatalf("filter level = %s, want no filter", gotLevel)
		}
		if len(logs) != 2 || logs[0].Message != "i2" || logs[1].Message != "e2" {
			t.Fatalf("logs = %+v, want the last two entries", logs)
		}
	})

	t.Run("non-positive or non-numeric limit returns the filtered set", func(t *testing.T) {
		for i, args := range []map[string]interface{}{
			{"limit": float64(0)},
			{"limit": float64(-3)},
			{"limit": "1"},
			{},
		} {
			logs := decodeObservabilityLogs(t, callMCPTool(t, handler, 10+i, "read_logs", args))
			if len(logs) != 4 {
				t.Fatalf("args %#v logs = %d, want 4", args, len(logs))
			}
		}
	})
}

func TestScoutProviderTool(t *testing.T) {
	ensureMCPTestLogger()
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
		resp := callMCPTool(t, handler, 1, "scout_provider", map[string]interface{}{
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
		resp := callMCPTool(t, handler, 2, "scout_provider", map[string]interface{}{})
		if resp.Error == nil || resp.Error.Code != -32602 || resp.Error.Data != "Provider not found" {
			t.Fatalf("error = %+v, want not found", resp.Error)
		}
	})

	t.Run("unknown provider", func(t *testing.T) {
		resp := callMCPTool(t, handler, 3, "scout_provider", map[string]interface{}{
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
		resp := callMCPTool(t, handler, 4, "scout_provider", map[string]interface{}{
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
		resp := callMCPTool(t, handler, 5, "scout_provider", map[string]interface{}{
			"provider": "openrouter",
		})
		if ollamaCalled {
			t.Fatal("OpenAI scout must not use the Ollama rewriter")
		}
		if !body.closed {
			t.Fatal("scout left the upstream body open")
		}
		if requireToolOK(t, resp) != `{"data":[{"id":"alpha"}]}` {
			t.Fatalf("text = %q", requireToolOK(t, resp))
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
		resp := callMCPTool(t, handler, 6, "scout_provider", map[string]interface{}{
			"provider": "ollama",
		})
		if !body.closed {
			t.Fatal("ollama scout left the upstream body open")
		}
		if requireToolOK(t, resp) != `{"object":"list","data":[{"id":"llama"}]}` {
			t.Fatalf("text = %q", requireToolOK(t, resp))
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

type observabilityStatsView struct {
	TotalRequests int64   `json:"total_requests"`
	TotalErrors   int64   `json:"total_errors"`
	Latency       float64 `json:"latency_ms"`
}

func decodeObservabilityStats(t *testing.T, resp JSONRPCResponse) map[string]observabilityStatsView {
	t.Helper()
	text := requireToolOK(t, resp)
	var stats map[string]observabilityStatsView
	if err := json.Unmarshal([]byte(text), &stats); err != nil {
		t.Fatalf("stats json: %v text %s", err, text)
	}
	if stats == nil {
		stats = map[string]observabilityStatsView{}
	}
	return stats
}

func decodeObservabilityLogs(t *testing.T, resp JSONRPCResponse) []logger.LogEntry {
	t.Helper()
	text := requireToolOK(t, resp)
	var logs []logger.LogEntry
	if err := json.Unmarshal([]byte(text), &logs); err != nil {
		t.Fatalf("logs json: %v text %s", err, text)
	}
	return logs
}
