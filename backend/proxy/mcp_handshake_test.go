package proxy

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-proxy/config"
	"ai-proxy/logger"
)

func TestMCPInitializeCreatesSessionWithoutPriorGET(t *testing.T) {
	logger.Init(false)
	handler := NewStreamableHTTPHandler()

	body, err := json.Marshal(JSONRPCRequest{JSONRPC: "2.0", ID: 1, Method: "initialize"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	req.Header.Set(HeaderMCPProtocolVer, "2024-11-05")
	rec := httptest.NewRecorder()
	handler.Handle(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	sessionID := rec.Header().Get(HeaderMCPSessionID)
	if sessionID == "" {
		t.Fatal("initialize did not return a session id")
	}
	if handler.sessions.GetSession(sessionID) == nil {
		t.Fatal("initialize did not store the session")
	}

	var resp JSONRPCResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v body %s", err, rec.Body.String())
	}
	if resp.Error != nil {
		t.Fatalf("initialize error: %+v", resp.Error)
	}
	result, ok := resp.Result.(map[string]interface{})
	if !ok {
		t.Fatalf("result type %T", resp.Result)
	}
	if result["protocolVersion"] != "2024-11-05" {
		t.Fatalf("protocolVersion = %#v", result["protocolVersion"])
	}
}

func TestMCPRejectsCallsWithoutSession(t *testing.T) {
	logger.Init(false)
	handler := NewStreamableHTTPHandler()

	body, err := json.Marshal(JSONRPCRequest{JSONRPC: "2.0", ID: 2, Method: "ping"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	handler.Handle(rec, req)

	var resp JSONRPCResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v body %s", err, rec.Body.String())
	}
	if resp.Error == nil || resp.Error.Code != -32603 {
		t.Fatalf("error = %+v, want session rejection", resp.Error)
	}
	if !strings.Contains(fmtErrorData(resp.Error), "Session not found") {
		t.Fatalf("error data = %#v", resp.Error.Data)
	}
}

func TestMCPHandshakeValidationAndNotifications(t *testing.T) {
	logger.Init(false)
	handler := NewStreamableHTTPHandler()

	t.Run("invalid json", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader("{"))
		rec := httptest.NewRecorder()
		handler.Handle(rec, req)
		resp := decodeRPC(t, rec)
		if resp.Error == nil || resp.Error.Code != -32700 {
			t.Fatalf("error = %+v, want parse error", resp.Error)
		}
	})

	t.Run("wrong jsonrpc version", func(t *testing.T) {
		body, _ := json.Marshal(JSONRPCRequest{JSONRPC: "1.0", ID: 3, Method: "initialize"})
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		handler.Handle(rec, req)
		resp := decodeRPC(t, rec)
		if resp.Error == nil || resp.Error.Code != -32600 {
			t.Fatalf("error = %+v, want invalid request", resp.Error)
		}
	})

	t.Run("method not allowed", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPut, "/mcp", nil)
		rec := httptest.NewRecorder()
		handler.Handle(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405", rec.Code)
		}
	})

	session := handler.sessions.CreateSession("test")

	t.Run("ping", func(t *testing.T) {
		resp := postSessionRPC(t, handler, session.ID, JSONRPCRequest{JSONRPC: "2.0", ID: 4, Method: "ping"})
		if resp.Error != nil {
			t.Fatalf("ping error: %+v", resp.Error)
		}
	})

	t.Run("unknown method", func(t *testing.T) {
		resp := postSessionRPC(t, handler, session.ID, JSONRPCRequest{JSONRPC: "2.0", ID: 5, Method: "nope"})
		if resp.Error == nil || resp.Error.Code != -32601 {
			t.Fatalf("error = %+v, want method not found", resp.Error)
		}
	})

	t.Run("initialized notification", func(t *testing.T) {
		body, _ := json.Marshal(JSONRPCRequest{JSONRPC: "2.0", Method: "notifications/initialized"})
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
		req.Header.Set(HeaderMCPSessionID, session.ID)
		rec := httptest.NewRecorder()
		handler.Handle(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("status = %d, want 202", rec.Code)
		}
		if rec.Body.Len() != 0 {
			t.Fatalf("notification wrote a body: %q", rec.Body.String())
		}
	})
}

func TestMCPReadConfigToolMasksAPIKeys(t *testing.T) {
	logger.Init(false)
	config.LoadTestConfig(config.Config{
		Providers: []config.Provider{{
			Name:   "masked",
			APIKey: "super-secret-key",
			Models: []config.Model{{Name: "m1"}},
		}},
	})
	t.Cleanup(config.ResetTestConfig)

	handler := NewStreamableHTTPHandler()
	session := handler.sessions.CreateSession("cfg")
	params, err := json.Marshal(map[string]interface{}{"name": "read_config", "arguments": map[string]interface{}{}})
	if err != nil {
		t.Fatal(err)
	}
	resp := postSessionRPC(t, handler, session.ID, JSONRPCRequest{
		JSONRPC: "2.0",
		ID:      6,
		Method:  "tools/call",
		Params:  params,
	})
	if resp.Error != nil {
		t.Fatalf("read_config error: %+v", resp.Error)
	}
	text := handshakeToolText(t, resp)
	if strings.Contains(text, "super-secret-key") {
		t.Fatalf("read_config leaked the API key: %s", text)
	}
	if !strings.Contains(text, "********") {
		t.Fatalf("read_config missing mask: %s", text)
	}
	if config.GetConfig().Providers[0].APIKey != "super-secret-key" {
		t.Fatal("read_config mutated the live API key")
	}
}

func postSessionRPC(t *testing.T, handler *StreamableHTTPHandler, sessionID string, rpc JSONRPCRequest) JSONRPCResponse {
	t.Helper()
	body, err := json.Marshal(rpc)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	req.Header.Set(HeaderMCPSessionID, sessionID)
	rec := httptest.NewRecorder()
	handler.Handle(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	return decodeRPC(t, rec)
}

func decodeRPC(t *testing.T, rec *httptest.ResponseRecorder) JSONRPCResponse {
	t.Helper()
	var resp JSONRPCResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v body %s", err, rec.Body.String())
	}
	return resp
}

func handshakeToolText(t *testing.T, resp JSONRPCResponse) string {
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
		t.Fatalf("content[0] type %T", content[0])
	}
	text, _ := first["text"].(string)
	return text
}

func fmtErrorData(err *JSONRPCError) string {
	if err == nil || err.Data == nil {
		return ""
	}
	if s, ok := err.Data.(string); ok {
		return s
	}
	return ""
}
