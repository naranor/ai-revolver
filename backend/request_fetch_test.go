package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-proxy/config"
	"ai-proxy/proxy"
)

func TestFetchFromProviderSendsBearerAndReturnsBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s", r.Method)
		}
		if r.Header.Get("Authorization") != "Bearer scout-key" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"alpha"}]}`)
	}))
	defer srv.Close()

	body, err := FetchFromProvider(context.Background(), &config.Provider{Name: "openrouter", APIKey: "scout-key"}, srv.URL)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	defer body.Close()
	got, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"data":[{"id":"alpha"}]}` {
		t.Fatalf("body = %s", got)
	}
}

func TestFetchFromProviderOmitsAuthWhenKeyEmpty(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected authorization %q", r.Header.Get("Authorization"))
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	body, err := FetchFromProvider(context.Background(), &config.Provider{Name: "local"}, srv.URL)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	_ = body.Close()
}

func TestFetchFromProviderSurfacesUpstreamErrorBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, "bad key")
	}))
	defer srv.Close()

	body, err := FetchFromProvider(context.Background(), &config.Provider{Name: "openrouter", APIKey: "k"}, srv.URL)
	if body != nil {
		_ = body.Close()
		t.Fatal("error response returned a body")
	}
	if err == nil || err.Error() != "API error (401): bad key" {
		t.Fatalf("err = %v", err)
	}
}

func TestFetchFromProviderHonorsCanceledContext(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := FetchFromProvider(ctx, &config.Provider{Name: "hang"}, srv.URL)
		errCh <- err
	}()

	<-started
	cancel()
	err := <-errCh
	if err == nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestReadProxyRequestKeepsUnknownFieldsInRawBody(t *testing.T) {
	payload := `{"model":"fresh","messages":[{"role":"user","content":"hi"}],"response_format":{"type":"json_object"},"seed":7}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/chat/completions", strings.NewReader(payload))
	parsed, err := readProxyRequest(req)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	t.Cleanup(func() { proxy.RequestPool.Put(parsed) })

	if parsed.Model != "fresh" {
		t.Fatalf("model = %q", parsed.Model)
	}
	if string(parsed.RawBody) != payload {
		t.Fatalf("raw body = %q", parsed.RawBody)
	}
	var raw map[string]interface{}
	if err := json.Unmarshal(parsed.RawBody, &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["response_format"]; !ok {
		t.Fatal("unknown field response_format was dropped from RawBody")
	}
	if raw["seed"] != float64(7) {
		t.Fatalf("seed = %#v", raw["seed"])
	}
}

func TestReadProxyRequestRejectsInvalidAndOversizedBodies(t *testing.T) {
	bad := httptest.NewRequest(http.MethodPost, "/api/v1/chat/completions", strings.NewReader("{"))
	if _, err := readProxyRequest(bad); err == nil {
		t.Fatal("invalid JSON must fail")
	}

	oversized := bytes.Repeat([]byte("a"), maxRequestBodySize+1)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/chat/completions", bytes.NewReader(oversized))
	if _, err := readProxyRequest(req); err == nil {
		t.Fatal("body over the size limit must fail")
	}
}

func TestWithCORSHandlesPreflightWithoutCallingNext(t *testing.T) {
	called := false
	handler := withCORS(func(http.ResponseWriter, *http.Request) {
		called = true
	})

	opt := httptest.NewRequest(http.MethodOptions, "/api/v1/chat/completions", nil)
	optRec := httptest.NewRecorder()
	handler(optRec, opt)
	if optRec.Code != http.StatusOK {
		t.Fatalf("OPTIONS status = %d", optRec.Code)
	}
	if called {
		t.Fatal("OPTIONS reached the next handler")
	}
	if optRec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("allow origin = %q", optRec.Header().Get("Access-Control-Allow-Origin"))
	}
	if !strings.Contains(optRec.Header().Get("Access-Control-Allow-Headers"), "Mcp-Session-Id") {
		t.Fatalf("allow headers = %q", optRec.Header().Get("Access-Control-Allow-Headers"))
	}

	get := httptest.NewRequest(http.MethodGet, "/health", nil)
	getRec := httptest.NewRecorder()
	handler(getRec, get)
	if !called {
		t.Fatal("GET did not reach the next handler")
	}
	if getRec.Header().Get("Access-Control-Expose-Headers") != "Mcp-Session-Id" {
		t.Fatalf("expose headers = %q", getRec.Header().Get("Access-Control-Expose-Headers"))
	}
}

func TestChatCompletionsHandlerStreamDoneAndCancel(t *testing.T) {
	originalRead := readProxyRequestFunc
	originalStream := proxyStreamFunc
	t.Cleanup(func() {
		readProxyRequestFunc = originalRead
		proxyStreamFunc = originalStream
	})

	readProxyRequestFunc = func(_ *http.Request) (*proxy.Request, error) {
		return &proxy.Request{Model: "test-model", Stream: true}, nil
	}

	t.Run("upstream done is not duplicated", func(t *testing.T) {
		proxyStreamFunc = func(_ context.Context, _ proxy.Request, w http.ResponseWriter) (bool, error) {
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			return true, nil
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/chat/completions", nil)
		rec := httptest.NewRecorder()
		chatCompletionsHandler(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		if strings.Count(rec.Body.String(), "data: [DONE]") != 1 {
			t.Fatalf("DONE count = %d body %q", strings.Count(rec.Body.String(), "data: [DONE]"), rec.Body.String())
		}
	})

	t.Run("missing upstream done is appended", func(t *testing.T) {
		proxyStreamFunc = func(_ context.Context, _ proxy.Request, w http.ResponseWriter) (bool, error) {
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n"))
			return false, nil
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/chat/completions", nil)
		rec := httptest.NewRecorder()
		chatCompletionsHandler(rec, req)
		if strings.Count(rec.Body.String(), "data: [DONE]") != 1 {
			t.Fatalf("handler did not append DONE: %q", rec.Body.String())
		}
	})

	t.Run("context canceled stays silent", func(t *testing.T) {
		proxyStreamFunc = func(_ context.Context, _ proxy.Request, _ http.ResponseWriter) (bool, error) {
			return false, context.Canceled
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/chat/completions", nil)
		rec := httptest.NewRecorder()
		chatCompletionsHandler(rec, req)
		if rec.Body.Len() != 0 {
			t.Fatalf("canceled stream wrote %q", rec.Body.String())
		}
	})
}
