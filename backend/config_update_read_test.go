package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type failingBody struct{}

func (failingBody) Read([]byte) (int, error) { return 0, errors.New("read failed") }
func (failingBody) Close() error             { return nil }

func TestHandleConfigUpdateRejectsUnreadableBody(t *testing.T) {
	req := httptest.NewRequest(http.MethodPut, "/api/v1/config", nil)
	req.Body = failingBody{}
	rr := httptest.NewRecorder()

	handleConfigUpdate(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "Failed to read request body") {
		t.Fatalf("body = %q", rr.Body.String())
	}
}

var _ io.ReadCloser = failingBody{}
