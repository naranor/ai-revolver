package proxy

import (
	"encoding/json"
	"testing"

	"ai-proxy/config"
)

func TestOpenCodeDropsReasoningSiblingKeys(t *testing.T) {
	rawBody, err := json.Marshal(map[string]interface{}{
		"reasoning": map[string]interface{}{
			"effort":     "high",
			"max_tokens": 2048,
			"exclude":    true,
		},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	provider := config.Provider{
		Name:   "opencode",
		Models: []config.Model{{Name: "alpha", Reasoning: true}},
	}
	body, err := buildRequestBody(provider, "alpha", Request{
		Messages: []Message{{Role: "user", Content: "hi"}},
		RawBody:  rawBody,
	})
	if err != nil {
		t.Fatalf("buildRequestBody: %v", err)
	}

	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if payload["reasoning_effort"] != "high" {
		t.Fatalf("reasoning_effort = %v, want high", payload["reasoning_effort"])
	}
	if _, ok := payload["reasoning"]; ok {
		t.Fatalf("opencode must drop OpenRouter reasoning object, got %#v", payload["reasoning"])
	}
}
