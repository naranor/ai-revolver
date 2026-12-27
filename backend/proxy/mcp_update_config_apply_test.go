package proxy

import (
	"testing"

	"ai-proxy/config"
)

func TestMCPUpdateConfigApplyFailureLeavesConfig(t *testing.T) {
	h := withMCPConfig(t, sampleLoadoutConfig())

	resp := callMCPTool(t, h, 1, "update_config", map[string]interface{}{
		"patch": []interface{}{
			map[string]interface{}{
				"op":    "replace",
				"path":  "/providers/9/name",
				"value": "hijacked",
			},
		},
	})
	requireToolError(t, resp, -32603, "apply")

	cfg := config.GetConfig()
	if len(cfg.Providers) != 3 {
		t.Fatalf("providers = %d, want 3", len(cfg.Providers))
	}
	if cfg.Providers[0].Name != "alpha" || cfg.Providers[1].Name != "beta" || cfg.Providers[2].Name != "gamma" {
		t.Fatalf("failed update_config mutated providers: %+v", cfg.Providers)
	}
}
