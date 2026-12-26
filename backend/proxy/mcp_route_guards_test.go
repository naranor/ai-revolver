package proxy

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"ai-proxy/config"
)

func TestHandleMCPEndpointInitializesAndReusesHandler(t *testing.T) {
	ensureMCPTestLogger()

	body, err := json.Marshal(JSONRPCRequest{JSONRPC: "2.0", ID: 1, Method: "initialize"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	req.Header.Set(HeaderMCPProtocolVer, "2024-11-05")
	rec := httptest.NewRecorder()
	HandleMCPEndpoint(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body %s", rec.Code, rec.Body.String())
	}
	sessionID := rec.Header().Get(HeaderMCPSessionID)
	if sessionID == "" {
		t.Fatal("HandleMCPEndpoint initialize did not return a session id")
	}
	if mcpHandler == nil {
		t.Fatal("HandleMCPEndpoint did not initialize the package handler")
	}
	if mcpHandler.sessions.GetSession(sessionID) == nil {
		t.Fatal("initialize session was not stored on the package handler")
	}

	pingBody, err := json.Marshal(JSONRPCRequest{JSONRPC: "2.0", ID: 2, Method: "ping"})
	if err != nil {
		t.Fatal(err)
	}
	pingReq := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(pingBody))
	pingReq.Header.Set(HeaderMCPSessionID, sessionID)
	pingRec := httptest.NewRecorder()
	HandleMCPEndpoint(pingRec, pingReq)

	var resp JSONRPCResponse
	if err := json.Unmarshal(pingRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode ping: %v body %s", err, pingRec.Body.String())
	}
	if resp.Error != nil {
		t.Fatalf("ping via HandleMCPEndpoint failed: %+v", resp.Error)
	}
}

func TestMCPUnknownToolDoesNotMutateConfig(t *testing.T) {
	h := withMCPConfig(t, sampleLoadoutConfig())
	before := len(config.GetConfig().Providers)

	resp := callMCPTool(t, h, 1, "no_such_tool", map[string]interface{}{"name": "alpha"})
	requireToolError(t, resp, -32601, "not found")
	if len(config.GetConfig().Providers) != before {
		t.Fatal("unknown tool mutated the provider list")
	}
}

func TestMCPProbeModelRejectsUnknownProviderBeforeDial(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		hits.Add(1)
	}))
	t.Cleanup(srv.Close)

	h := withMCPConfig(t, config.Config{
		Providers: []config.Provider{{
			Name: "live", APIKey: "k", BaseURL: srv.URL,
			Priority: 1, Enabled: BoolPtr(true),
			Models: []config.Model{{Name: "m1", MaxTokens: 8}},
		}},
	})

	resp := callMCPTool(t, h, 1, "probe_model", map[string]interface{}{
		"provider": "missing",
		"model":    "m1",
	})
	requireToolError(t, resp, -32602, "not found")
	if hits.Load() != 0 {
		t.Fatalf("unknown probe_model dialed upstream %d times", hits.Load())
	}
}
