package proxy

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"ai-proxy/logger"

	"github.com/rs/zerolog"
)

func TestLogsResourceLevelFilter(t *testing.T) {
	rb := logger.NewRingBuffer(8)
	rb.Add(zerolog.DebugLevel, "d1", nil)
	rb.Add(zerolog.InfoLevel, "i1", nil)
	rb.Add(zerolog.WarnLevel, "w1", nil)
	rb.Add(zerolog.ErrorLevel, "e1", nil)

	prev := logsResourceSnapshot
	logsResourceSnapshot = func(level zerolog.Level) []logger.LogEntry {
		return rb.Get(level)
	}
	t.Cleanup(func() { logsResourceSnapshot = prev })

	handler := NewStreamableHTTPHandler()

	cases := []struct {
		uri   string
		want  []string
		error string
	}{
		{uri: "ai-revolver://logs", want: []string{"d1", "i1", "w1", "e1"}},
		{uri: "ai-revolver://logs?level=error", want: []string{"e1"}},
		{uri: "ai-revolver://logs?level=ERROR", want: []string{"e1"}},
		{uri: "ai-revolver://logs?level=warn&source=mcp", want: []string{"w1", "e1"}},
		{uri: "ai-revolver://logs?foo=1&level=info", want: []string{"i1", "w1", "e1"}},
		{uri: "ai-revolver://logs?level=", want: []string{"d1", "i1", "w1", "e1"}},
		{uri: "ai-revolver://logs?level=nope", want: []string{"d1", "i1", "w1", "e1"}},
		{uri: "ai-revolver://logs?level=panic", want: []string{}},
		{uri: "ai-revolver://log", error: "Unknown resource URI"},
		{uri: "", error: "Unknown resource URI"},
	}

	for _, tc := range cases {
		t.Run(tc.uri, func(t *testing.T) {
			resp := readResource(t, handler, tc.uri)
			if tc.error != "" {
				if resp.Error == nil || resp.Error.Message != tc.error {
					t.Fatalf("error = %+v, want %s", resp.Error, tc.error)
				}
				return
			}
			if resp.Error != nil {
				t.Fatalf("unexpected error: %+v", resp.Error)
			}
			got := resourceLogMessages(t, resp)
			if len(got) != len(tc.want) {
				t.Fatalf("messages = %v, want %v", got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("messages = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

func TestLogsResourceRejectsInvalidParams(t *testing.T) {
	handler := NewStreamableHTTPHandler()
	body, err := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "resources/read",
		"params":  "not-an-object",
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	session := handler.sessions.CreateSession("logs")
	req.Header.Set(HeaderMCPSessionID, session.ID)
	rec := httptest.NewRecorder()
	handler.Handle(rec, req)

	var resp JSONRPCResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v body %s", err, rec.Body.String())
	}
	if resp.Error == nil || resp.Error.Code != -32602 || resp.Error.Message != "Invalid params" {
		t.Fatalf("error = %+v, want invalid params", resp.Error)
	}
}

func readResource(t *testing.T, handler *StreamableHTTPHandler, uri string) JSONRPCResponse {
	t.Helper()
	params, err := json.Marshal(map[string]interface{}{"uri": uri})
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	body, err := json.Marshal(JSONRPCRequest{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "resources/read",
		Params:  params,
	})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	session := handler.sessions.CreateSession("logs")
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

func resourceLogMessages(t *testing.T, resp JSONRPCResponse) []string {
	t.Helper()
	result, ok := resp.Result.(map[string]interface{})
	if !ok {
		t.Fatalf("result type %T", resp.Result)
	}
	contents, ok := result["contents"].([]interface{})
	if !ok || len(contents) == 0 {
		t.Fatalf("contents = %#v", result["contents"])
	}
	first, ok := contents[0].(map[string]interface{})
	if !ok {
		t.Fatalf("contents[0] type %T", contents[0])
	}
	text, ok := first["text"].(string)
	if !ok {
		t.Fatalf("text type %T", first["text"])
	}
	var entries []logger.LogEntry
	if err := json.Unmarshal([]byte(text), &entries); err != nil {
		t.Fatalf("logs json: %v text %s", err, text)
	}
	messages := make([]string, 0, len(entries))
	for _, entry := range entries {
		messages = append(messages, entry.Message)
	}
	return messages
}
