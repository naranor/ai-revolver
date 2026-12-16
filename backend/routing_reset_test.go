package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"ai-proxy/config"
	"ai-proxy/proxy"
)

func TestConfigUpdateResetsRoutingStateOnlyOnSuccess(t *testing.T) {
	originalUpdate := config.UpdateConfig
	t.Cleanup(func() {
		config.UpdateConfig = originalUpdate
		proxy.ClearLastSuccessfulModel()
		proxy.ResetAllFailures()
	})

	const (
		provider = "config-reset-provider"
		model    = "config-reset-model"
	)

	proxy.SetLastSuccessfulModel(provider, model, 42)
	proxy.RecordFailure(provider, model, http.StatusUnauthorized, errors.New("unauthorized"))

	config.UpdateConfig = func(_ []byte) error {
		return errors.New("rejected")
	}

	body := []byte(`{"providers":[]}`)
	req := httptest.NewRequest(http.MethodPut, "/api/v1/config", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	configHandler(rr, req)

	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("rejected update status = %d, want %d", rr.Code, http.StatusInternalServerError)
	}
	gotProvider, gotModel, latency := proxy.GetLastSuccessfulModel()
	if gotProvider != provider || gotModel != model || latency != 42 {
		t.Fatalf("last model after rejected update = %s/%s/%d", gotProvider, gotModel, latency)
	}
	status, reason := proxy.GetModelStatus(provider, model)
	if status != proxy.StatusBlockedFatal || reason != proxy.ReasonFatal {
		t.Fatalf("status after rejected update = %v/%v, want fatal", status, reason)
	}

	config.UpdateConfig = func(_ []byte) error { return nil }
	req = httptest.NewRequest(http.MethodPut, "/api/v1/config", bytes.NewReader(body))
	rr = httptest.NewRecorder()
	configHandler(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("accepted update status = %d, want %d", rr.Code, http.StatusOK)
	}
	gotProvider, gotModel, latency = proxy.GetLastSuccessfulModel()
	if gotProvider != "" || gotModel != "" || latency != 0 {
		t.Fatalf("last model after accepted update = %s/%s/%d, want cleared", gotProvider, gotModel, latency)
	}
	status, reason = proxy.GetModelStatus(provider, model)
	if status != proxy.StatusActive || reason != proxy.ReasonNone {
		t.Fatalf("status after accepted update = %v/%v, want active/none", status, reason)
	}
}

func TestReadProxyRequestDropsPooledFields(t *testing.T) {
	originalPool := proxy.RequestPool
	proxy.RequestPool = sync.Pool{
		New: func() interface{} {
			return &proxy.Request{
				Model:       "stale-model",
				Provider:    "stale-provider",
				Messages:    []proxy.Message{{Role: "system", Content: "leak"}},
				Tools:       []interface{}{"leak"},
				ToolChoice:  "auto",
				ExtraParams: map[string]interface{}{"x": 1},
				RawBody:     []byte("stale"),
				MaxTokens:   99,
				Temperature: 0.9,
				TopP:        0.5,
				Stream:      true,
				Probe:       true,
			}
		},
	}
	t.Cleanup(func() { proxy.RequestPool = originalPool })

	body := `{"model":"fresh-model"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/chat/completions", bytes.NewBufferString(body))
	parsed, err := readProxyRequest(req)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	t.Cleanup(func() { proxy.RequestPool.Put(parsed) })

	if parsed.Model != "fresh-model" {
		t.Fatalf("model = %q, want fresh-model", parsed.Model)
	}
	if parsed.Provider != "" || parsed.Probe || parsed.Stream {
		t.Fatalf("sticky flags survived reset: provider=%q probe=%v stream=%v",
			parsed.Provider, parsed.Probe, parsed.Stream)
	}
	if parsed.MaxTokens != 0 || parsed.Temperature != 0 || parsed.TopP != 0 {
		t.Fatalf("sampling fields survived reset: max=%d temp=%v top_p=%v",
			parsed.MaxTokens, parsed.Temperature, parsed.TopP)
	}
	if len(parsed.Messages) != 0 {
		t.Fatalf("messages leaked from pool: %+v", parsed.Messages)
	}
	if parsed.Tools != nil || parsed.ToolChoice != nil || parsed.ExtraParams != nil {
		t.Fatalf("optional fields leaked: tools=%v choice=%v extra=%v",
			parsed.Tools, parsed.ToolChoice, parsed.ExtraParams)
	}
	if string(parsed.RawBody) != body {
		t.Fatalf("raw body = %q, want %q", parsed.RawBody, body)
	}
}

func TestTestHandlerForcesSingleShotProbe(t *testing.T) {
	originalProxy := proxyProxyFunc
	var calls int
	var sawProbe bool
	proxyProxyFunc = func(_ context.Context, req proxy.Request) (*proxy.Response, int, error) {
		calls++
		sawProbe = req.Probe
		if calls == 1 {
			return &proxy.Response{
				Choices: []proxy.Choice{{
					Message: proxy.Message{Role: "assistant", Content: "ok"},
				}},
			}, http.StatusOK, nil
		}
		return nil, http.StatusBadGateway, errors.New("upstream down")
	}
	t.Cleanup(func() { proxyProxyFunc = originalProxy })

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/test", nil)
	testHandler(rr, req)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want %d", rr.Code, http.StatusMethodNotAllowed)
	}
	if calls != 0 {
		t.Fatal("GET must not call the proxy")
	}

	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/test", bytes.NewBufferString("{"))
	testHandler(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("bad JSON status = %d, want %d", rr.Code, http.StatusBadRequest)
	}
	if calls != 0 {
		t.Fatal("bad JSON must not call the proxy")
	}

	// Client-supplied probe:false must not disable the single-shot probe.
	payload := `{"model":"fresh-model","probe":false,"messages":[{"role":"user","content":"hi"}]}`
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/test", bytes.NewBufferString(payload))
	testHandler(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("probe status = %d, want %d", rr.Code, http.StatusOK)
	}
	if !sawProbe {
		t.Fatal("test handler did not force Probe=true")
	}
	var okBody map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &okBody); err != nil {
		t.Fatalf("probe body: %v", err)
	}
	if okBody["success"] != true {
		t.Fatalf("success = %v, want true", okBody["success"])
	}
	if okBody["last_code"] != float64(http.StatusOK) {
		t.Fatalf("last_code = %v, want 200", okBody["last_code"])
	}

	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/test", bytes.NewBufferString(payload))
	testHandler(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("failed probe HTTP status = %d, want 200", rr.Code)
	}
	var failBody map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &failBody); err != nil {
		t.Fatalf("failed probe body: %v", err)
	}
	if failBody["success"] != false {
		t.Fatalf("success = %v, want false", failBody["success"])
	}
	if failBody["error"] != "upstream down" {
		t.Fatalf("error = %v", failBody["error"])
	}
	if failBody["last_code"] != float64(http.StatusBadGateway) {
		t.Fatalf("last_code = %v, want 502", failBody["last_code"])
	}
}
