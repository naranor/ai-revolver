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

func postMCPRequest(t *testing.T, handler *StreamableHTTPHandler, sessionID string, reqBody JSONRPCRequest) JSONRPCResponse {
	t.Helper()
	data, err := json.Marshal(reqBody)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBuffer(data))
	req.Header.Set(HeaderMCPSessionID, sessionID)
	w := httptest.NewRecorder()
	handler.Handle(w, req)

	var resp JSONRPCResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response %q: %v", w.Body.String(), err)
	}
	return resp
}

func mcpToolText(t *testing.T, resp JSONRPCResponse) string {
	t.Helper()
	if resp.Error != nil {
		t.Fatalf("rpc error: %+v", resp.Error)
	}
	result, ok := resp.Result.(map[string]interface{})
	if !ok {
		t.Fatalf("result type %T", resp.Result)
	}
	content, ok := result["content"].([]interface{})
	if !ok || len(content) == 0 {
		t.Fatalf("missing content: %#v", result["content"])
	}
	item, ok := content[0].(map[string]interface{})
	if !ok {
		t.Fatalf("content item type %T", content[0])
	}
	text, _ := item["text"].(string)
	return text
}

func TestMCPGetActiveModelReportsLastSuccess(t *testing.T) {
	logger.Init(false)
	config.ResetTestConfig()
	ResetTestState()
	t.Cleanup(ResetTestState)

	handler := NewStreamableHTTPHandler()
	session := handler.sessions.CreateSession("active-model")

	SetLastSuccessfulModel("kilocode", "alpha", 42)
	params, _ := json.Marshal(map[string]interface{}{"name": "get_active_model"})
	resp := postMCPRequest(t, handler, session.ID, JSONRPCRequest{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "tools/call",
		Params:  params,
	})
	text := mcpToolText(t, resp)
	if !strings.Contains(text, "Active Provider: kilocode") {
		t.Fatalf("missing provider in %q", text)
	}
	if !strings.Contains(text, "Active Model: alpha") {
		t.Fatalf("missing model in %q", text)
	}
	if !strings.Contains(text, "Last Latency: 42ms") {
		t.Fatalf("missing latency in %q", text)
	}

	ClearLastSuccessfulModel()
	resp = postMCPRequest(t, handler, session.ID, JSONRPCRequest{
		JSONRPC: "2.0",
		ID:      2,
		Method:  "tools/call",
		Params:  params,
	})
	text = mcpToolText(t, resp)
	if !strings.Contains(text, "Active Provider: \n") || !strings.Contains(text, "Active Model: \n") {
		t.Fatalf("cleared active model still populated: %q", text)
	}
	if !strings.Contains(text, "Last Latency: 0ms") {
		t.Fatalf("cleared latency = %q, want 0ms", text)
	}
}

func TestMCPResourcesReadRejectsBadURI(t *testing.T) {
	logger.Init(false)
	config.ResetTestConfig()

	handler := NewStreamableHTTPHandler()
	session := handler.sessions.CreateSession("resources-read")

	resp := postMCPRequest(t, handler, session.ID, JSONRPCRequest{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "resources/read",
		Params:  json.RawMessage(`"not-an-object"`),
	})
	if resp.Error == nil || resp.Error.Code != -32602 {
		t.Fatalf("invalid params error = %+v, want -32602", resp.Error)
	}

	params, _ := json.Marshal(map[string]interface{}{"uri": "ai-revolver://missing"})
	resp = postMCPRequest(t, handler, session.ID, JSONRPCRequest{
		JSONRPC: "2.0",
		ID:      2,
		Method:  "resources/read",
		Params:  params,
	})
	if resp.Error == nil || resp.Error.Code != -32602 {
		t.Fatalf("unknown URI error = %+v, want -32602", resp.Error)
	}
}
