package proxy

import (
	"encoding/json"
	"testing"

	"ai-proxy/config"
)

func TestOpenRouterKeepsReasoningObjectWithoutEffort(t *testing.T) {
	raw, err := json.Marshal(map[string]interface{}{
		"reasoning": map[string]interface{}{
			"max_tokens": 512,
			"exclude":    true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	provider := config.Provider{
		Name:   "openrouter",
		Models: []config.Model{{Name: "alpha", Reasoning: true}},
	}
	body, err := buildRequestBody(provider, "alpha", Request{
		Messages: []Message{{Role: "user", Content: "hi"}},
		RawBody:  raw,
	})
	if err != nil {
		t.Fatalf("buildRequestBody: %v", err)
	}

	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if _, ok := payload["reasoning_effort"]; ok {
		t.Fatal("openrouter must not invent top-level reasoning_effort")
	}
	reasoning, ok := payload["reasoning"].(map[string]interface{})
	if !ok {
		t.Fatal("expected native reasoning object to be preserved")
	}
	if _, ok := reasoning["effort"]; ok {
		t.Fatalf("effort was invented: %#v", reasoning)
	}
	if reasoning["max_tokens"] != float64(512) {
		t.Fatalf("max_tokens = %v, want 512", reasoning["max_tokens"])
	}
	if reasoning["exclude"] != true {
		t.Fatalf("exclude = %v, want true", reasoning["exclude"])
	}
}
