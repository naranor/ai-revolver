package proxy

import (
	"testing"

	"ai-proxy/config"
)

func TestMCPUpdateProviderRotatesAPIKeyOnly(t *testing.T) {
	h := withMCPConfig(t, sampleLoadoutConfig())

	resp := callMCPTool(t, h, 1, "update_provider", map[string]interface{}{
		"name":    "beta",
		"api_key": "rotated-beta",
	})
	requireToolOK(t, resp)

	beta := providerByName(t, "beta")
	if beta.APIKey != "rotated-beta" {
		t.Fatalf("beta api_key = %q, want rotated-beta", beta.APIKey)
	}
	if beta.BaseURL != "http://beta.example" || beta.Priority != 2 || !beta.IsEnabled() {
		t.Fatalf("api_key rotation changed other beta fields: %+v", beta)
	}
	if providerByName(t, "alpha").APIKey != "k-alpha" {
		t.Fatal("api_key rotation changed another provider")
	}
	if config.GetMaskedConfig().Providers[1].APIKey != "********" {
		t.Fatal("masked config exposed the rotated key")
	}
}

func TestMCPUpdateModelRenamesAndSetsThinking(t *testing.T) {
	h := withMCPConfig(t, sampleLoadoutConfig())

	resp := callMCPTool(t, h, 1, "update_model", map[string]interface{}{
		"provider": "beta",
		"model":    "b1",
		"name":     "b1-renamed",
		"thinking": true,
	})
	requireToolOK(t, resp)

	beta := providerByName(t, "beta")
	if len(beta.Models) != 2 {
		t.Fatalf("beta models = %+v", beta.Models)
	}
	if beta.Models[0].Name != "b1-renamed" || !beta.Models[0].Thinking {
		t.Fatalf("updated model = %+v", beta.Models[0])
	}
	if beta.Models[0].MaxTokens != 10 {
		t.Fatalf("rename changed max_tokens to %d", beta.Models[0].MaxTokens)
	}
	if beta.Models[1].Name != "b2" || beta.Models[1].Thinking {
		t.Fatalf("sibling model changed: %+v", beta.Models[1])
	}
	if providerByName(t, "alpha").Models[0].Name != "a1" {
		t.Fatal("update_model changed another provider")
	}
}
