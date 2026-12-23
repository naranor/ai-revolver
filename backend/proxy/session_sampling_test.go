package proxy

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

const mcpSessionIdleTimeout = 30 * time.Minute

func TestSessionCleanupDropsIdleSessionsOnly(t *testing.T) {
	sm := NewSessionManager()

	keep := sm.CreateSession("1")
	drop := sm.CreateSession("1")
	// Just inside the idle window must survive. Just outside must be removed.
	keep.LastActive = time.Now().Add(-mcpSessionIdleTimeout + time.Second)
	drop.LastActive = time.Now().Add(-mcpSessionIdleTimeout - time.Second)

	sm.cleanup()

	if sm.GetSession(drop.ID) != nil {
		t.Fatal("idle session still present")
	}
	select {
	case <-drop.Ctx.Done():
	default:
		t.Fatal("idle session context still active")
	}
	select {
	case _, ok := <-drop.Notifier:
		if ok {
			t.Fatal("idle session notifier delivered a value")
		}
	default:
		t.Fatal("idle session notifier was not closed")
	}
	if sm.GetSession(keep.ID) == nil {
		t.Fatal("session inside the idle window was removed")
	}

	// A read refreshes LastActive, so an old session that was just used stays.
	touched := sm.CreateSession("1")
	touched.LastActive = time.Now().Add(-mcpSessionIdleTimeout - time.Second)
	if sm.GetSession(touched.ID) == nil {
		t.Fatal("session missing before cleanup")
	}
	sm.cleanup()
	if sm.GetSession(touched.ID) == nil {
		t.Fatal("GetSession should refresh LastActive and survive cleanup")
	}

	sm.DeleteSession(drop.ID)
	sm.DeleteSession("missing")
	sm.cleanup()
	if sm.GetSession(keep.ID) == nil {
		t.Fatal("second cleanup removed the active session")
	}
}

func TestPersistentFailureBroadcastRespectsCooldown(t *testing.T) {
	if OnPersistentFailure == nil {
		t.Fatal("OnPersistentFailure should be registered by init")
	}

	samplingMu.Lock()
	prevTimes := lastSamplingTime
	lastSamplingTime = make(map[string]time.Time)
	prevHandler := mcpHandler
	samplingMu.Unlock()
	t.Cleanup(func() {
		samplingMu.Lock()
		lastSamplingTime = prevTimes
		mcpHandler = prevHandler
		samplingMu.Unlock()
	})

	handler := NewStreamableHTTPHandler()
	live := handler.sessions.CreateSession("1")
	full := handler.sessions.CreateSession("1")
	for i := 0; i < cap(full.Notifier); i++ {
		full.Notifier <- SSEEvent{Event: "filler", Data: i}
	}

	mcpHandler = nil
	OnPersistentFailure("prov-nil", errors.New("x"))
	samplingMu.Lock()
	if _, ok := lastSamplingTime["prov-nil"]; !ok {
		samplingMu.Unlock()
		t.Fatal("cooldown timestamp missing when no MCP handler is registered")
	}
	samplingMu.Unlock()

	mcpHandler = handler
	upstreamErr := errors.New("upstream down")
	OnPersistentFailure("prov-a", upstreamErr)
	first := recvSampling(t, live.Notifier)
	assertSamplingText(t, first, "prov-a", "upstream down")

	OnPersistentFailure("prov-a", upstreamErr)
	assertNoSampling(t, live.Notifier)

	OnPersistentFailure("prov-b", errors.New("other"))
	second := recvSampling(t, live.Notifier)
	assertSamplingText(t, second, "prov-b", "other")

	samplingMu.Lock()
	lastSamplingTime["prov-a"] = time.Now().Add(-samplingCooldown - time.Second)
	samplingMu.Unlock()
	OnPersistentFailure("prov-a", nil)
	third := recvSampling(t, live.Notifier)
	assertSamplingText(t, third, "prov-a", "nil")

	assertNotifierUnchanged(t, full)
}

func recvSampling(t *testing.T, ch <-chan SSEEvent) JSONRPCRequest {
	t.Helper()
	select {
	case ev := <-ch:
		req, ok := ev.Data.(JSONRPCRequest)
		if !ok {
			t.Fatalf("event data type %T", ev.Data)
		}
		if ev.Event != "message" || req.Method != "sampling/createMessage" || ev.ID == "" {
			t.Fatalf("event = %+v req = %+v", ev, req)
		}
		return req
	default:
		t.Fatal("expected a sampling event")
	}
	return JSONRPCRequest{}
}

func assertNoSampling(t *testing.T, ch <-chan SSEEvent) {
	t.Helper()
	select {
	case ev := <-ch:
		t.Fatalf("unexpected sampling event: %+v", ev)
	default:
	}
}

func assertSamplingText(t *testing.T, req JSONRPCRequest, provider, errText string) {
	t.Helper()
	var params struct {
		Messages []struct {
			Content struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		t.Fatalf("params: %v", err)
	}
	if len(params.Messages) != 1 {
		t.Fatalf("messages = %+v", params.Messages)
	}
	text := params.Messages[0].Content.Text
	if !strings.Contains(text, "Provider "+provider) || !strings.Contains(text, "Last error: "+errText) {
		t.Fatalf("sampling text = %q", text)
	}
}

func assertNotifierUnchanged(t *testing.T, session *MCPSession) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		OnPersistentFailure("prov-full", errors.New("blocked"))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("broadcast blocked on a full notifier")
	}

	for i := 0; i < cap(session.Notifier); i++ {
		ev := <-session.Notifier
		if ev.Event != "filler" {
			t.Fatalf("full notifier accepted event %+v", ev)
		}
	}
	assertNoSampling(t, session.Notifier)
}
