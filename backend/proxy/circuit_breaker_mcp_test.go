package proxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"ai-proxy/config"
)

func TestSetLatencyThresholdAppliesTruncatedValue(t *testing.T) {
	restoreCircuitBreakerState(t)
	SetLatencyThreshold(10000)
	SetBlockDuration(5 * time.Minute)
	handler := NewStreamableHTTPHandler()

	rejected := callOpsTool(t, handler, "set_latency_threshold", map[string]interface{}{
		"threshold_ms": "1500",
	})
	requireOpsError(t, rejected, -32602, "threshold_ms must be an integer")
	if GetLatencyThreshold() != 10000 {
		t.Fatalf("threshold = %d, want default 10000 after rejected string", GetLatencyThreshold())
	}

	missing := callOpsTool(t, handler, "set_latency_threshold", nil)
	requireOpsError(t, missing, -32602, "threshold_ms must be an integer")

	// JSON numbers arrive as float64. The tool truncates toward zero.
	applied := callOpsTool(t, handler, "set_latency_threshold", map[string]interface{}{
		"threshold_ms": 1500.9,
	})
	if text := opsToolText(t, applied); text != "Latency threshold set to 1500ms" {
		t.Fatalf("text = %q", text)
	}
	if GetLatencyThreshold() != 1500 {
		t.Fatalf("threshold = %d, want 1500", GetLatencyThreshold())
	}

	typo := callOpsTool(t, handler, "set_latency_treshold", map[string]interface{}{
		"threshold_ms": 1,
	})
	requireOpsError(t, typo, -32601, "Tool 'set_latency_treshold' not found")
	if GetLatencyThreshold() != 1500 {
		t.Fatalf("unknown tool changed threshold to %d", GetLatencyThreshold())
	}

	raw := postMCP(t, handler, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":"nope"}`))
	requireOpsError(t, raw, -32602, "")
	if raw.Error.Message != "Invalid params" {
		t.Fatalf("message = %q, want Invalid params", raw.Error.Message)
	}
	if GetLatencyThreshold() != 1500 {
		t.Fatalf("invalid params changed threshold to %d", GetLatencyThreshold())
	}

	settings := opsToolText(t, callOpsTool(t, handler, "get_circuit_breaker_settings", map[string]interface{}{}))
	if settings != "Latency Threshold: 1500ms\nBlock Duration: 300s" {
		t.Fatalf("settings = %q", settings)
	}

	ResetAllFailures()
	RecordSuccess("cb-lat", "at", 1500)
	status, reason := GetModelStatus("cb-lat", "at")
	if status != StatusActive || reason != ReasonNone {
		t.Fatalf("latency equal to the threshold = %v/%v, want active", status, reason)
	}
	RecordSuccess("cb-lat", "over", 1501)
	status, reason = GetModelStatus("cb-lat", "over")
	if status != StatusDegraded || reason != ReasonSlow {
		t.Fatalf("latency above the threshold = %v/%v, want degraded/slow", status, reason)
	}
}

func TestSetBlockDurationChangesCleanupWindow(t *testing.T) {
	restoreCircuitBreakerState(t)
	SetLatencyThreshold(10000)
	SetBlockDuration(5 * time.Minute)
	handler := NewStreamableHTTPHandler()

	rejected := callOpsTool(t, handler, "set_block_duration", map[string]interface{}{
		"duration_sec": "3600",
	})
	requireOpsError(t, rejected, -32602, "duration_sec must be an integer")
	if GetBlockDuration() != 5*time.Minute {
		t.Fatalf("duration = %s, want 5m after rejected string", GetBlockDuration())
	}

	missing := callOpsTool(t, handler, "set_block_duration", nil)
	requireOpsError(t, missing, -32602, "duration_sec must be an integer")

	applied := callOpsTool(t, handler, "set_block_duration", map[string]interface{}{
		"duration_sec": 3600.9,
	})
	if text := opsToolText(t, applied); text != "Block duration set to 3600s" {
		t.Fatalf("text = %q", text)
	}
	if GetBlockDuration() != time.Hour {
		t.Fatalf("duration = %s, want 1h", GetBlockDuration())
	}

	ResetAllFailures()
	RecordFailure("cb-cool", "m", http.StatusInternalServerError, nil)
	// Expire the temporary block while keeping a recent failure timestamp.
	// Cleanup must keep the row for the new hour-long window.
	tracker.mu.Lock()
	track := tracker.failures["cb-cool:m"]
	track.blockedUntil = time.Now().Add(-time.Second)
	track.lastFailure = time.Now().Add(-time.Second)
	tracker.mu.Unlock()

	CleanupOldEntries()
	if GetFailureCount("cb-cool", "m") == 0 {
		t.Fatal("hour-long block duration cleaned up a one-second-old failure")
	}

	cleared := callOpsTool(t, handler, "set_block_duration", map[string]interface{}{
		"duration_sec": 0,
	})
	if text := opsToolText(t, cleared); text != "Block duration set to 0s" {
		t.Fatalf("text = %q", text)
	}
	settings := opsToolText(t, callOpsTool(t, handler, "get_circuit_breaker_settings", nil))
	if settings != "Latency Threshold: 10000ms\nBlock Duration: 0s" {
		t.Fatalf("settings = %q", settings)
	}

	CleanupOldEntries()
	if GetFailureCount("cb-cool", "m") != 0 {
		t.Fatal("zero block duration left a recent failure in the tracker")
	}
}

func TestResetFailuresClearsBlocksAndStrikeCount(t *testing.T) {
	restoreCircuitBreakerState(t)
	handler := NewStreamableHTTPHandler()

	var strikes int
	OnPersistentFailure = func(string, error) {
		strikes++
	}

	ResetAllFailures()
	RecordSuccess("cb-ok", "fine", 10)
	RecordFailure("cb-strikes", "temp", http.StatusInternalServerError, errors.New("down"))
	RecordFailure("cb-strikes", "temp", http.StatusInternalServerError, errors.New("down"))
	RecordFailure("cb-fatal", "dead", http.StatusUnauthorized, errors.New("denied"))
	if strikes != 0 {
		t.Fatalf("callback fired after %d strikes, want 0 before the third", strikes)
	}

	blocked := decodeBlockedModels(t, callOpsTool(t, handler, "get_blocked_models", nil))
	if _, ok := blocked["cb-ok:fine"]; ok {
		t.Fatal("active model was reported as blocked")
	}
	assertBlockedStatus(t, blocked, "cb-strikes:temp", StatusBlockedTemp)
	assertBlockedStatus(t, blocked, "cb-fatal:dead", StatusBlockedFatal)
	if len(blocked) != 2 {
		t.Fatalf("blocked = %v, want the two failed models", blockedKeys(blocked))
	}

	if text := opsToolText(t, callOpsTool(t, handler, "reset_failures", nil)); text != "All failure counters reset and models unblocked." {
		t.Fatalf("text = %q", text)
	}
	for _, pair := range [][2]string{{"cb-strikes", "temp"}, {"cb-fatal", "dead"}, {"cb-ok", "fine"}} {
		status, reason := GetModelStatus(pair[0], pair[1])
		if status != StatusActive || reason != ReasonNone {
			t.Fatalf("%s/%s after reset = %v/%v, want active", pair[0], pair[1], status, reason)
		}
	}
	if again := decodeBlockedModels(t, callOpsTool(t, handler, "get_blocked_models", nil)); len(again) != 0 {
		t.Fatalf("blocked after reset = %v", blockedKeys(again))
	}

	// Two strikes were cleared. One more failure must not look like the third.
	RecordFailure("cb-strikes", "temp", http.StatusInternalServerError, errors.New("down"))
	if strikes != 0 {
		t.Fatalf("callback fired %d times; reset_failures left the provider strike count", strikes)
	}
	if _, ok := decodeBlockedModels(t, callOpsTool(t, handler, "get_blocked_models", nil))["cb-fatal:dead"]; ok {
		t.Fatal("fatal model reappeared after a later failure on another provider")
	}
}

func TestClearLastModelKeepsFailureState(t *testing.T) {
	restoreCircuitBreakerState(t)
	handler := NewStreamableHTTPHandler()

	SetLastSuccessfulModel("cb-active", "preferred", 42)
	RecordFailure("cb-fatal", "dead", http.StatusNotFound, errors.New("missing"))

	text := opsToolText(t, callOpsTool(t, handler, "get_active_model", nil))
	if text != "Active Provider: cb-active\nActive Model: preferred\nLast Latency: 42ms" {
		t.Fatalf("active model = %q", text)
	}

	cleared := opsToolText(t, callOpsTool(t, handler, "clear_last_model", nil))
	if cleared != "Last successful model record cleared." {
		t.Fatalf("text = %q", cleared)
	}
	provider, model, latency := GetLastSuccessfulModel()
	if provider != "" || model != "" || latency != 0 {
		t.Fatalf("last model = %s/%s/%d, want cleared", provider, model, latency)
	}
	text = opsToolText(t, callOpsTool(t, handler, "get_active_model", nil))
	if text != "Active Provider: \nActive Model: \nLast Latency: 0ms" {
		t.Fatalf("active model after clear = %q", text)
	}

	status, reason := GetModelStatus("cb-fatal", "dead")
	if status != StatusBlockedFatal || reason != ReasonFatal {
		t.Fatalf("fatal model after clear_last_model = %v/%v", status, reason)
	}
}

func TestAnalyzeFailureRequiresErrorText(t *testing.T) {
	handler := NewStreamableHTTPHandler()

	cases := []interface{}{
		nil,
		map[string]interface{}{},
		map[string]interface{}{"error_text": ""},
		map[string]interface{}{"error_text": 500},
	}
	for _, args := range cases {
		resp := callOpsTool(t, handler, "analyze_failure", args)
		requireOpsError(t, resp, -32602, "error_text is required")
	}

	ok := callOpsTool(t, handler, "analyze_failure", map[string]interface{}{
		"error_text": "upstream 500",
		"session_id": "sess-1",
	})
	text := opsToolText(t, ok)
	if text != "Analysis request received. Please analyze the system state using 'ai-revolver://logs' and 'ai-revolver://config' resources to identify the root cause." {
		t.Fatalf("text = %q", text)
	}
}

func TestUpdateConfigRejectsNonArrayPatch(t *testing.T) {
	restoreCircuitBreakerState(t)
	config.SetConfigPath("")
	config.LoadTestConfig(config.Config{
		Providers: []config.Provider{{
			Name:     "kept",
			APIKey:   "secret",
			Priority: 1,
			Models:   []config.Model{{Name: "m1", MaxTokens: 8}},
		}},
	})
	handler := NewStreamableHTTPHandler()

	cases := []interface{}{
		nil,
		map[string]interface{}{"patch": map[string]interface{}{"providers": []interface{}{}}},
		map[string]interface{}{"patch": "[]"},
		map[string]interface{}{"patch": 1},
	}
	for _, args := range cases {
		resp := callOpsTool(t, handler, "update_config", args)
		requireOpsError(t, resp, -32602, "patch must be an array")
		if resp.Error.Message != "Invalid params" {
			t.Fatalf("message = %q", resp.Error.Message)
		}
		got := config.GetConfig()
		if len(got.Providers) != 1 || got.Providers[0].Name != "kept" || got.Providers[0].APIKey != "secret" {
			t.Fatalf("config changed after rejected patch: %+v", got.Providers)
		}
	}
}

func TestTestProviderRejectsBeforeDial(t *testing.T) {
	restoreCircuitBreakerState(t)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		hits.Add(1)
	}))
	t.Cleanup(srv.Close)

	config.LoadTestConfig(config.Config{
		Providers: []config.Provider{
			{
				Name:    "empty",
				BaseURL: srv.URL,
				Enabled: BoolPtr(true),
			},
			{
				Name:     "live",
				BaseURL:  srv.URL,
				Enabled:  BoolPtr(true),
				Models:   []config.Model{{Name: "m1"}},
				Priority: 1,
			},
		},
	})
	handler := NewStreamableHTTPHandler()

	nonString := callOpsTool(t, handler, "test_provider", map[string]interface{}{
		"provider": 1,
	})
	requireOpsError(t, nonString, -32602, "provider must be a string")

	mismatch := callOpsTool(t, handler, "test_provider", map[string]interface{}{
		"provider": "Empty",
	})
	requireOpsError(t, mismatch, -32602, "Provider 'Empty' not found")

	noModels := callOpsTool(t, handler, "test_provider", map[string]interface{}{
		"provider": "empty",
	})
	requireOpsError(t, noModels, -32603, "Provider has no models")

	if hits.Load() != 0 {
		t.Fatalf("rejected test_provider dialed upstream %d times", hits.Load())
	}
}

func restoreCircuitBreakerState(t *testing.T) {
	t.Helper()
	threshold := GetLatencyThreshold()
	duration := GetBlockDuration()
	callback := OnPersistentFailure
	t.Cleanup(func() {
		SetLatencyThreshold(threshold)
		SetBlockDuration(duration)
		OnPersistentFailure = callback
		ResetAllFailures()
		ClearLastSuccessfulModel()
		config.ResetTestConfig()
		config.SetConfigPath("")
	})
}

func callOpsTool(t *testing.T, handler *StreamableHTTPHandler, name string, args interface{}) JSONRPCResponse {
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
	return postMCP(t, handler, body)
}

func postMCP(t *testing.T, handler *StreamableHTTPHandler, body []byte) JSONRPCResponse {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	session := handler.sessions.CreateSession("ops")
	req.Header.Set(HeaderMCPSessionID, session.ID)
	rec := httptest.NewRecorder()
	handler.Handle(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	var resp JSONRPCResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v body %s", err, rec.Body.String())
	}
	return resp
}

func opsToolText(t *testing.T, resp JSONRPCResponse) string {
	t.Helper()
	if resp.Error != nil {
		t.Fatalf("rpc error: %+v", resp.Error)
	}
	result, ok := resp.Result.(map[string]interface{})
	if !ok {
		t.Fatalf("result type %T", resp.Result)
	}
	if isErr, _ := result["isError"].(bool); isErr {
		t.Fatalf("tool isError: %#v", result)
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

func requireOpsError(t *testing.T, resp JSONRPCResponse, code int, data string) {
	t.Helper()
	if resp.Error == nil {
		t.Fatal("expected JSON-RPC error")
	}
	if resp.Error.Code != code {
		t.Fatalf("error code = %d, want %d (%+v)", resp.Error.Code, code, resp.Error)
	}
	if data != "" && resp.Error.Data != data {
		t.Fatalf("error data = %#v, want %q", resp.Error.Data, data)
	}
}

func decodeBlockedModels(t *testing.T, resp JSONRPCResponse) map[string]map[string]interface{} {
	t.Helper()
	var blocked map[string]map[string]interface{}
	if err := json.Unmarshal([]byte(opsToolText(t, resp)), &blocked); err != nil {
		t.Fatalf("blocked json: %v", err)
	}
	if blocked == nil {
		blocked = map[string]map[string]interface{}{}
	}
	return blocked
}

func assertBlockedStatus(t *testing.T, blocked map[string]map[string]interface{}, key string, status ModelStatus) {
	t.Helper()
	entry, ok := blocked[key]
	if !ok {
		t.Fatalf("missing %s in %v", key, blockedKeys(blocked))
	}
	if entry["blocked"] != true {
		t.Fatalf("%s blocked = %#v", key, entry["blocked"])
	}
	if entry["status"] != float64(status) {
		t.Fatalf("%s status = %#v, want %d", key, entry["status"], status)
	}
}

func blockedKeys(blocked map[string]map[string]interface{}) []string {
	keys := make([]string, 0, len(blocked))
	for key := range blocked {
		keys = append(keys, key)
	}
	return keys
}
