package proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ai-proxy/config"
	"ai-proxy/db"
)

func TestForwardRequestRateLimitHidesBodyAndLogsReset(t *testing.T) {
	const secret = "SECRET-BODY"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("path = %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, secret)
	}))
	t.Cleanup(srv.Close)

	provider := config.Provider{Name: "cov-rate-limit", BaseURL: srv.URL, APIKey: "k"}
	_, status, err := forwardRequest(context.Background(), provider, "m", Request{
		Messages: []Message{{Role: "user", Content: "ping"}},
	})
	if status != http.StatusTooManyRequests {
		t.Fatalf("status = %d", status)
	}
	if err == nil || err.Error() != "rate limit exceeded for provider cov-rate-limit" {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("rate-limit error leaked body: %v", err)
	}

	waitForCount(t, "SELECT COUNT(*) FROM rate_limits WHERE provider = ?", "cov-rate-limit")
	// The worker flushes every 10ms. An api_error row would already be queued if 429 took that branch.
	time.Sleep(100 * time.Millisecond)
	assertCount(t, 0, "SELECT COUNT(*) FROM errors WHERE provider = ?", "cov-rate-limit")

	var reset time.Time
	if scanErr := db.DB.QueryRow("SELECT reset_time FROM rate_limits WHERE provider = ?", "cov-rate-limit").Scan(&reset); scanErr != nil {
		t.Fatalf("scan reset_time: %v", scanErr)
	}
	until := time.Until(reset)
	if until < 30*time.Second || until > 90*time.Second {
		t.Fatalf("reset in %s, want about 60s", until)
	}
}

func TestForwardRequestAPIErrorIncludesBody(t *testing.T) {
	const secret = "SECRET-BODY"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, secret)
	}))
	t.Cleanup(srv.Close)

	provider := config.Provider{Name: "cov-api-error", BaseURL: srv.URL, APIKey: "k"}
	_, status, err := forwardRequest(context.Background(), provider, "m", Request{
		Messages: []Message{{Role: "user", Content: "ping"}},
	})
	if status != http.StatusBadGateway {
		t.Fatalf("status = %d", status)
	}
	if err == nil || err.Error() != "API error (502): "+secret {
		t.Fatalf("err = %v", err)
	}
	waitForCount(t, "SELECT COUNT(*) FROM errors WHERE provider = ? AND error_type = ?", "cov-api-error", "api_error")
	time.Sleep(100 * time.Millisecond)
	assertCount(t, 0, "SELECT COUNT(*) FROM rate_limits WHERE provider = ?", "cov-api-error")
}

func TestForwardRequestSuccessDecodesBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"pong"}}]}`)
	}))
	t.Cleanup(srv.Close)

	provider := config.Provider{Name: "cov-ok", BaseURL: srv.URL, APIKey: "k"}
	resp, status, err := forwardRequest(context.Background(), provider, "m", Request{
		Messages: []Message{{Role: "user", Content: "ping"}},
	})
	if err != nil || status != http.StatusOK || resp == nil {
		t.Fatalf("status %d err %v resp %v", status, err, resp)
	}
	if len(resp.Choices) != 1 || resp.Choices[0].Message.GetContentString() != "pong" {
		t.Fatalf("choices = %+v", resp.Choices)
	}
}

func TestWarmHTTP2ConnectionsSkipsDisarmedAndBlankURLs(t *testing.T) {
	var allowed atomic.Int32
	var denied atomic.Int32
	allowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s", r.Method)
		}
		allowed.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	denySrv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		denied.Add(1)
	}))
	t.Cleanup(allowSrv.Close)
	t.Cleanup(denySrv.Close)
	t.Cleanup(config.ResetTestConfig)

	disabled := false
	config.LoadTestConfig(config.Config{
		Providers: []config.Provider{
			{Name: "disarmed", BaseURL: denySrv.URL, Enabled: &disabled},
			{Name: "blank", BaseURL: "", Enabled: BoolPtr(true)},
			{Name: "bad-url", BaseURL: "http://[::1", Enabled: BoolPtr(true)},
			{Name: "refused", BaseURL: "http://127.0.0.1:1", Enabled: BoolPtr(true)},
			{Name: "implicit", BaseURL: allowSrv.URL},
			{Name: "explicit", BaseURL: allowSrv.URL, Enabled: BoolPtr(true)},
		},
	})

	warmHTTP2Connections()

	if denied.Load() != 0 {
		t.Fatalf("disarmed provider was contacted %d times", denied.Load())
	}
	if allowed.Load() != 2 {
		t.Fatalf("enabled providers contacted %d times, want 2", allowed.Load())
	}
}

func waitForCount(t *testing.T, query string, args ...interface{}) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		var count int
		if err := db.DB.QueryRow(query, args...).Scan(&count); err != nil {
			t.Fatalf("query: %v", err)
		}
		if count > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s %v", query, args)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func assertCount(t *testing.T, want int, query string, args ...interface{}) {
	t.Helper()
	var count int
	if err := db.DB.QueryRow(query, args...).Scan(&count); err != nil {
		t.Fatalf("query: %v", err)
	}
	if count != want {
		t.Fatalf("count = %d, want %d (%s)", count, want, query)
	}
}
