package proxy

import (
	"encoding/json"
	"testing"

	"ai-proxy/config"
)

func TestReasoningEffortProviderAliasesAndNativeObject(t *testing.T) {
	decode := func(t *testing.T, body []byte) map[string]interface{} {
		t.Helper()
		var payload map[string]interface{}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("unmarshal body: %v", err)
		}
		return payload
	}

	effortReq := func(t *testing.T) Request {
		t.Helper()
		raw, err := json.Marshal(map[string]interface{}{"reasoning_effort": "high"})
		if err != nil {
			t.Fatal(err)
		}
		return Request{
			Messages: []Message{{Role: "user", Content: "hi"}},
			RawBody:  raw,
		}
	}

	t.Run("kilo alias maps reasoning_effort", func(t *testing.T) {
		provider := config.Provider{
			Name:   "kilo",
			Models: []config.Model{{Name: "alpha", Reasoning: true}},
		}
		body, err := buildRequestBody(provider, "alpha", effortReq(t))
		if err != nil {
			t.Fatalf("buildRequestBody: %v", err)
		}
		payload := decode(t, body)
		if _, ok := payload["reasoning_effort"]; ok {
			t.Fatal("kilo alias must rewrite reasoning_effort")
		}
		reasoning, _ := payload["reasoning"].(map[string]interface{})
		if reasoning["effort"] != "high" {
			t.Fatalf("reasoning.effort = %v, want high", reasoning["effort"])
		}
	})

	t.Run("capitalized OpenRouter still maps", func(t *testing.T) {
		provider := config.Provider{
			Name:   "OpenRouter",
			Models: []config.Model{{Name: "alpha", Reasoning: true}},
		}
		body, err := buildRequestBody(provider, "alpha", effortReq(t))
		if err != nil {
			t.Fatalf("buildRequestBody: %v", err)
		}
		payload := decode(t, body)
		if _, ok := payload["reasoning_effort"]; ok {
			t.Fatal("OpenRouter name must be matched case-insensitively")
		}
		reasoning, _ := payload["reasoning"].(map[string]interface{})
		if reasoning["effort"] != "high" {
			t.Fatalf("reasoning.effort = %v, want high", reasoning["effort"])
		}
	})

	t.Run("openrouter keeps native reasoning object without top-level effort", func(t *testing.T) {
		raw, err := json.Marshal(map[string]interface{}{
			"reasoning": map[string]interface{}{
				"effort":     "medium",
				"max_tokens": 1024,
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
		payload := decode(t, body)
		if _, ok := payload["reasoning_effort"]; ok {
			t.Fatal("openrouter must not invent top-level reasoning_effort")
		}
		reasoning, ok := payload["reasoning"].(map[string]interface{})
		if !ok {
			t.Fatal("expected reasoning object")
		}
		if reasoning["effort"] != "medium" {
			t.Fatalf("effort = %v, want medium", reasoning["effort"])
		}
		if reasoning["max_tokens"] != float64(1024) {
			t.Fatalf("max_tokens = %v, want 1024", reasoning["max_tokens"])
		}
	})
}
