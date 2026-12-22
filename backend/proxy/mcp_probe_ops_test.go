package proxy

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"ai-proxy/config"
	"ai-proxy/logger"
)

var probeOpsLoggerOnce sync.Once

func ensureProbeOpsLogger() {
	probeOpsLoggerOnce.Do(func() {
		logger.Init(false)
	})
}

func postProbeOpsTool(t *testing.T, handler *StreamableHTTPHandler, name string, args map[string]interface{}) JSONRPCResponse {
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
	session := handler.sessions.CreateSession("probe-ops")
	req.Header.Set(HeaderMCPSessionID, session.ID)
	rec := httptest.NewRecorder()
	handler.Handle(rec, req)

	var resp JSONRPCResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v body %s", err, rec.Body.String())
	}
	return resp
}

func probeOpsToolText(t *testing.T, resp JSONRPCResponse) (string, bool) {
	t.Helper()
	if resp.Error != nil {
		t.Fatalf("rpc error: %+v", resp.Error)
	}
	result, ok := resp.Result.(map[string]interface{})
	if !ok {
		t.Fatalf("result type %T", resp.Result)
	}
	isErr, _ := result["isError"].(bool)
	content, ok := result["content"].([]interface{})
	if !ok || len(content) == 0 {
		t.Fatalf("content = %#v", result["content"])
	}
	first, ok := content[0].(map[string]interface{})
	if !ok {
		t.Fatalf("content item type %T", content[0])
	}
	text, _ := first["text"].(string)
	return text, isErr
}

func TestProbeAllModelsReportsEachModel(t *testing.T) {
	ensureProbeOpsLogger()

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		model, _ := body["model"].(string)
		if model == "bad" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"error":"down"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"pong"}}]}`)
	}))
	t.Cleanup(srv.Close)

	config.LoadTestConfig(config.Config{
		Providers: []config.Provider{{
			Name:     "lab",
			APIKey:   "k",
			BaseURL:  srv.URL,
			Priority: 1,
			Enabled:  BoolPtr(true),
			Models: []config.Model{
				{Name: "good", MaxTokens: 8},
				{Name: "bad", MaxTokens: 8},
			},
		}},
	})
	t.Cleanup(config.ResetTestConfig)

	handler := NewStreamableHTTPHandler()
	resp := postProbeOpsTool(t, handler, "probe_all_models", map[string]interface{}{"provider": "lab"})
	text, isErr := probeOpsToolText(t, resp)
	if isErr {
		t.Fatalf("probe_all_models marked the whole call as error: %q", text)
	}
	if !strings.Contains(text, "- good: OK") {
		t.Fatalf("missing success line in %q", text)
	}
	if !strings.Contains(text, "- bad: FAIL (500)") {
		t.Fatalf("missing failure line in %q", text)
	}
	if hits.Load() != 2 {
		t.Fatalf("upstream hits = %d, want 2", hits.Load())
	}

	missing := postProbeOpsTool(t, handler, "probe_all_models", map[string]interface{}{"provider": "ghost"})
	if missing.Error == nil || missing.Error.Code != -32602 {
		t.Fatalf("missing provider error = %+v", missing.Error)
	}
	if hits.Load() != 2 {
		t.Fatalf("missing provider dialed upstream, hits = %d", hits.Load())
	}
}

func TestTestProviderReportsUpstreamResult(t *testing.T) {
	ensureProbeOpsLogger()

	var hits atomic.Int32
	var sawModel string
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		var body map[string]interface{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		sawModel, _ = body["model"].(string)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"pong"}}]}`)
	}))
	t.Cleanup(okSrv.Close)

	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, `{"error":"down"}`)
	}))
	t.Cleanup(failSrv.Close)

	handler := NewStreamableHTTPHandler()

	config.LoadTestConfig(config.Config{
		Providers: []config.Provider{{
			Name:     "live",
			APIKey:   "k",
			BaseURL:  okSrv.URL,
			Priority: 1,
			Enabled:  BoolPtr(true),
			Models: []config.Model{
				{Name: "first", MaxTokens: 8},
				{Name: "second", MaxTokens: 8},
			},
		}},
	})
	okResp := postProbeOpsTool(t, handler, "test_provider", map[string]interface{}{"provider": "live"})
	okText, okIsErr := probeOpsToolText(t, okResp)
	if okIsErr {
		t.Fatalf("successful test_provider isError: %q", okText)
	}
	if !strings.Contains(okText, "reachable") {
		t.Fatalf("success text = %q", okText)
	}
	if sawModel != "first" {
		t.Fatalf("test_provider used model %q, want first", sawModel)
	}

	config.LoadTestConfig(config.Config{
		Providers: []config.Provider{{
			Name:     "down",
			APIKey:   "k",
			BaseURL:  failSrv.URL,
			Priority: 1,
			Enabled:  BoolPtr(true),
			Models:   []config.Model{{Name: "m1", MaxTokens: 8}},
		}},
	})
	t.Cleanup(config.ResetTestConfig)

	failResp := postProbeOpsTool(t, handler, "test_provider", map[string]interface{}{"provider": "down"})
	failText, failIsErr := probeOpsToolText(t, failResp)
	if !failIsErr {
		t.Fatalf("failed test_provider was not isError: %q", failText)
	}
	if !strings.Contains(failText, "Provider test failed") {
		t.Fatalf("failure text = %q", failText)
	}
	if hits.Load() != 2 {
		t.Fatalf("upstream hits = %d, want 2", hits.Load())
	}
}

func TestMCPRejectsOversizedBody(t *testing.T) {
	ensureProbeOpsLogger()
	handler := NewStreamableHTTPHandler()

	payload := bytes.Repeat([]byte("a"), maxRequestBodySize+1)
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(payload))
	rec := httptest.NewRecorder()
	handler.Handle(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge && rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 413 or a JSON-RPC parse error", rec.Code)
	}
	if rec.Code == http.StatusOK {
		var resp JSONRPCResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("oversized body was not rejected: %q", rec.Body.String())
		}
		if resp.Error == nil || resp.Error.Code != -32700 {
			t.Fatalf("error = %+v, want parse error", resp.Error)
		}
	}
	if sessionCountSafe(handler) != 0 {
		t.Fatal("oversized body created a session")
	}
}

func sessionCountSafe(h *StreamableHTTPHandler) int {
	h.sessions.mu.Lock()
	defer h.sessions.mu.Unlock()
	return len(h.sessions.sessions)
}
