package proxy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"ai-proxy/config"
)

func TestMCPAddProviderPersistFailureLeavesConfig(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory write bits")
	}

	ensureMCPTestLogger()
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.json")
	data, err := json.MarshalIndent(sampleLoadoutConfig(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := config.LoadConfig(cfgPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cfgDir, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(cfgDir, 0700)
		config.ResetTestConfig()
		config.SetConfigPath("")
	})

	h := NewStreamableHTTPHandler()
	resp := callMCPTool(t, h, 1, "add_provider", map[string]interface{}{
		"name":     "delta",
		"base_url": "http://delta.example",
		"api_key":  "k-delta",
		"priority": 4,
	})
	requireToolError(t, resp, -32603, "backup")

	cfg := config.GetConfig()
	if len(cfg.Providers) != 3 {
		t.Fatalf("failed add_provider mutated providers: %+v", cfg.Providers)
	}
	if cfg.Providers[0].Name != "alpha" || cfg.Providers[1].Name != "beta" || cfg.Providers[2].Name != "gamma" {
		t.Fatalf("failed add_provider changed provider names: %+v", cfg.Providers)
	}
}
