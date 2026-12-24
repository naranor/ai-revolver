package proxy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"ai-proxy/config"
	"ai-proxy/logger"
)

var mcpLoggerOnce sync.Once

func ensureMCPTestLogger() {
	mcpLoggerOnce.Do(func() {
		logger.Init(false)
	})
}

func withMCPConfig(t *testing.T, cfg config.Config) *StreamableHTTPHandler {
	t.Helper()
	ensureMCPTestLogger()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := os.WriteFile(cfgPath, data, 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if err := config.LoadConfig(cfgPath); err != nil {
		t.Fatalf("load config: %v", err)
	}
	t.Cleanup(func() {
		config.ResetTestConfig()
		config.SetConfigPath("")
	})
	return NewStreamableHTTPHandler()
}

func sampleLoadoutConfig() config.Config {
	return config.Config{
		Providers: []config.Provider{
			{
				Name: "alpha", APIKey: "k-alpha", BaseURL: "http://alpha.example",
				Priority: 1, Enabled: BoolPtr(true),
				Models: []config.Model{{Name: "a1", MaxTokens: 100}},
			},
			{
				Name: "beta", APIKey: "k-beta", BaseURL: "http://beta.example",
				Priority: 2, Enabled: BoolPtr(true),
				Models: []config.Model{
					{Name: "b1", MaxTokens: 10},
					{Name: "b2", MaxTokens: 20},
				},
			},
			{
				Name: "gamma", APIKey: "k-gamma", BaseURL: "http://gamma.example",
				Priority: 3, Enabled: BoolPtr(true),
				Models: []config.Model{{Name: "g1", MaxTokens: 30}},
			},
		},
	}
}

func callMCPTool(t *testing.T, h *StreamableHTTPHandler, id int, name string, args map[string]interface{}) JSONRPCResponse {
	t.Helper()
	params, err := json.Marshal(map[string]interface{}{
		"name":      name,
		"arguments": args,
	})
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	body, err := json.Marshal(JSONRPCRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  "tools/call",
		Params:  params,
	})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	session := h.sessions.CreateSession("test")
	req.Header.Set(HeaderMCPSessionID, session.ID)
	w := httptest.NewRecorder()
	h.Handle(w, req)

	var resp JSONRPCResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response %q: %v", w.Body.String(), err)
	}
	return resp
}

func requireToolOK(t *testing.T, resp JSONRPCResponse) string {
	t.Helper()
	if resp.Error != nil {
		t.Fatalf("unexpected tool error: %+v", resp.Error)
	}
	result, ok := resp.Result.(map[string]interface{})
	if !ok {
		t.Fatalf("result type %T", resp.Result)
	}
	content, ok := result["content"].([]interface{})
	if !ok || len(content) == 0 {
		t.Fatalf("missing content: %#v", result)
	}
	first, ok := content[0].(map[string]interface{})
	if !ok {
		t.Fatalf("content[0] type %T", content[0])
	}
	text, _ := first["text"].(string)
	return text
}

func requireToolError(t *testing.T, resp JSONRPCResponse, code int, dataSubstr string) {
	t.Helper()
	if resp.Error == nil {
		t.Fatal("expected JSON-RPC error")
	}
	if resp.Error.Code != code {
		t.Fatalf("error code = %d, want %d (%+v)", resp.Error.Code, code, resp.Error)
	}
	if dataSubstr != "" && !bytes.Contains([]byte(fmt.Sprint(resp.Error.Data)), []byte(dataSubstr)) {
		t.Fatalf("error data %v, want substring %q", resp.Error.Data, dataSubstr)
	}
}

func providerByName(t *testing.T, name string) config.Provider {
	t.Helper()
	for _, p := range config.GetConfig().Providers {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("provider %q not found in %+v", name, config.GetConfig().Providers)
	return config.Provider{}
}

func TestMCPAddProviderPersistsFields(t *testing.T) {
	h := withMCPConfig(t, sampleLoadoutConfig())
	resp := callMCPTool(t, h, 1, "add_provider", map[string]interface{}{
		"name":     "delta",
		"base_url": "http://delta.example",
		"api_key":  "k-delta",
		"priority": 4,
	})
	requireToolOK(t, resp)

	cfg := config.GetConfig()
	if len(cfg.Providers) != 4 {
		t.Fatalf("providers = %d, want 4", len(cfg.Providers))
	}
	got := cfg.Providers[3]
	if got.Name != "delta" || got.BaseURL != "http://delta.example" || got.APIKey != "k-delta" || got.Priority != 4 {
		t.Fatalf("added provider = %+v", got)
	}
	if !got.IsEnabled() {
		t.Fatal("added provider should be enabled")
	}
	if len(got.Models) != 0 {
		t.Fatalf("added provider models = %+v, want empty", got.Models)
	}
	if providerByName(t, "beta").APIKey != "k-beta" {
		t.Fatal("add_provider changed an existing provider")
	}
}

func TestMCPRemoveProviderByName(t *testing.T) {
	h := withMCPConfig(t, sampleLoadoutConfig())

	miss := callMCPTool(t, h, 1, "remove_provider", map[string]interface{}{"name": "BETA"})
	requireToolError(t, miss, -32602, "not found")
	if len(config.GetConfig().Providers) != 3 {
		t.Fatal("case-mismatched remove changed the provider list")
	}

	// Non-string names must not be coerced into an index or a provider name.
	num := callMCPTool(t, h, 2, "remove_provider", map[string]interface{}{"name": 1})
	requireToolError(t, num, -32602, "not found")
	if len(config.GetConfig().Providers) != 3 {
		t.Fatal("numeric name removed a provider")
	}

	ok := callMCPTool(t, h, 3, "remove_provider", map[string]interface{}{"name": "beta"})
	requireToolOK(t, ok)

	cfg := config.GetConfig()
	if len(cfg.Providers) != 2 {
		t.Fatalf("providers = %d, want 2", len(cfg.Providers))
	}
	if cfg.Providers[0].Name != "alpha" || cfg.Providers[1].Name != "gamma" {
		t.Fatalf("remaining providers = %s, %s", cfg.Providers[0].Name, cfg.Providers[1].Name)
	}
	if cfg.Providers[0].Models[0].Name != "a1" || cfg.Providers[1].Models[0].Name != "g1" {
		t.Fatal("remove shifted the wrong provider's models")
	}
}

func TestMCPUpdateProvider(t *testing.T) {
	h := withMCPConfig(t, sampleLoadoutConfig())

	empty := callMCPTool(t, h, 1, "update_provider", map[string]interface{}{"name": "alpha"})
	requireToolError(t, empty, -32602, "No updates")
	alpha := providerByName(t, "alpha")
	if !alpha.IsEnabled() || alpha.Priority != 1 {
		t.Fatal("empty update mutated the provider")
	}

	// String "false" is not a bool and must not disable the provider.
	wrongType := callMCPTool(t, h, 2, "update_provider", map[string]interface{}{
		"name":    "alpha",
		"enabled": "false",
	})
	requireToolError(t, wrongType, -32602, "No updates")
	alpha = providerByName(t, "alpha")
	if !alpha.IsEnabled() {
		t.Fatal("string enabled flag disabled the provider")
	}

	missing := callMCPTool(t, h, 3, "update_provider", map[string]interface{}{
		"name":    "missing",
		"enabled": false,
	})
	requireToolError(t, missing, -32602, "not found")

	ok := callMCPTool(t, h, 4, "update_provider", map[string]interface{}{
		"name":     "alpha",
		"enabled":  false,
		"priority": 0,
		"base_url": "http://alpha.updated",
	})
	requireToolOK(t, ok)

	got := providerByName(t, "alpha")
	if got.IsEnabled() {
		t.Fatal("provider should be disabled")
	}
	if got.Priority != 0 {
		t.Fatalf("priority = %d, want 0", got.Priority)
	}
	if got.BaseURL != "http://alpha.updated" {
		t.Fatalf("base_url = %s", got.BaseURL)
	}
	if got.APIKey != "k-alpha" {
		t.Fatal("update cleared api_key")
	}
	if providerByName(t, "beta").Priority != 2 {
		t.Fatal("update changed a different provider")
	}
}

func TestMCPModelMutationsTargetNamedProvider(t *testing.T) {
	h := withMCPConfig(t, sampleLoadoutConfig())

	unknown := callMCPTool(t, h, 1, "add_model", map[string]interface{}{
		"provider":   "nope",
		"name":       "x",
		"max_tokens": 8,
	})
	requireToolError(t, unknown, -32602, "not found")

	added := callMCPTool(t, h, 2, "add_model", map[string]interface{}{
		"provider":   "beta",
		"name":       "b3",
		"max_tokens": 8192,
	})
	requireToolOK(t, added)

	beta := providerByName(t, "beta")
	if len(beta.Models) != 3 || beta.Models[2].Name != "b3" || beta.Models[2].MaxTokens != 8192 {
		t.Fatalf("beta models = %+v", beta.Models)
	}
	if beta.Models[2].Thinking || beta.Models[2].Reasoning || beta.Models[2].Tools {
		t.Fatal("new model should default capability flags to false")
	}
	if providerByName(t, "alpha").Models[0].Name != "a1" {
		t.Fatal("add_model attached the model to the wrong provider")
	}

	missingModel := callMCPTool(t, h, 3, "remove_model", map[string]interface{}{
		"provider": "beta",
		"model":    "nope",
	})
	requireToolError(t, missingModel, -32602, "not found")
	if len(providerByName(t, "beta").Models) != 3 {
		t.Fatal("failed remove_model changed the model list")
	}

	removed := callMCPTool(t, h, 4, "remove_model", map[string]interface{}{
		"provider": "beta",
		"model":    "b1",
	})
	requireToolOK(t, removed)
	beta = providerByName(t, "beta")
	if len(beta.Models) != 2 || beta.Models[0].Name != "b2" || beta.Models[1].Name != "b3" {
		t.Fatalf("beta models after remove = %+v", beta.Models)
	}
	if providerByName(t, "gamma").Models[0].Name != "g1" {
		t.Fatal("remove_model changed another provider")
	}

	noFields := callMCPTool(t, h, 5, "update_model", map[string]interface{}{
		"provider": "beta",
		"model":    "b2",
	})
	requireToolError(t, noFields, -32602, "No updates")

	updated := callMCPTool(t, h, 6, "update_model", map[string]interface{}{
		"provider":   "beta",
		"model":      "b2",
		"reasoning":  true,
		"tools":      true,
		"max_tokens": 0,
	})
	requireToolOK(t, updated)
	beta = providerByName(t, "beta")
	if beta.Models[0].Name != "b2" || !beta.Models[0].Reasoning || !beta.Models[0].Tools || beta.Models[0].MaxTokens != 0 {
		t.Fatalf("updated model = %+v", beta.Models[0])
	}
	if beta.Models[1].Name != "b3" || beta.Models[1].MaxTokens != 8192 {
		t.Fatalf("sibling model changed: %+v", beta.Models[1])
	}
}

func TestMCPProbesRejectDisabledProvider(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"nope"}}]}`))
	}))
	defer srv.Close()

	h := withMCPConfig(t, config.Config{
		Providers: []config.Provider{{
			Name: "disarmed", APIKey: "k", BaseURL: srv.URL,
			Priority: 1, Enabled: BoolPtr(false),
			Models: []config.Model{{Name: "m1", MaxTokens: 8}, {Name: "m2", MaxTokens: 9}},
		}},
	})

	tools := []string{"probe_model", "probe_all_models", "optimize_provider", "test_provider"}
	for i, name := range tools {
		args := map[string]interface{}{"provider": "disarmed"}
		if name == "probe_model" {
			args["model"] = "m1"
		}
		resp := callMCPTool(t, h, i+1, name, args)
		requireToolError(t, resp, -32602, "disabled")
	}

	if atomic.LoadInt32(&hits) != 0 {
		t.Fatalf("disabled provider received %d HTTP calls", hits)
	}
	models := providerByName(t, "disarmed").Models
	if len(models) != 2 || models[0].Name != "m1" || models[1].Name != "m2" {
		t.Fatalf("disabled optimize reordered models: %+v", models)
	}
}

func TestMCPProbeAndOptimizeUseUpstreamResult(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		model, _ := body["model"].(string)
		switch model {
		case "slow":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"down"}`))
		case "tools":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"get_weather","arguments":"{}"}}]}}]}`))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"plain"}}]}`))
		}
	}))
	defer srv.Close()

	h := withMCPConfig(t, config.Config{
		Providers: []config.Provider{{
			Name: "lab", APIKey: "k", BaseURL: srv.URL,
			Priority: 1, Enabled: BoolPtr(true),
			Models: []config.Model{
				{Name: "slow", MaxTokens: 1},
				{Name: "fast", MaxTokens: 2},
				{Name: "tools", MaxTokens: 3},
			},
		}},
	})

	hit := callMCPTool(t, h, 1, "probe_model", map[string]interface{}{
		"provider": "lab",
		"model":    "tools",
	})
	hitText := requireToolOK(t, hit)
	if !bytes.Contains([]byte(hitText), []byte("Status: HIT")) {
		t.Fatalf("probe text = %q", hitText)
	}
	if isErr, _ := hit.Result.(map[string]interface{})["isError"].(bool); isErr {
		t.Fatal("tool-call probe should not be isError")
	}

	plain := callMCPTool(t, h, 2, "probe_model", map[string]interface{}{
		"provider": "lab",
		"model":    "fast",
	})
	plainText := requireToolOK(t, plain)
	if !bytes.Contains([]byte(plainText), []byte("Status: NO TOOLS")) {
		t.Fatalf("probe text = %q", plainText)
	}
	if isErr, _ := plain.Result.(map[string]interface{})["isError"].(bool); !isErr {
		t.Fatal("content-only probe should be isError")
	}

	fail := callMCPTool(t, h, 3, "probe_model", map[string]interface{}{
		"provider": "lab",
		"model":    "slow",
	})
	failText := requireToolOK(t, fail)
	if !bytes.Contains([]byte(failText), []byte("Status: FAIL")) {
		t.Fatalf("probe text = %q", failText)
	}

	optimized := callMCPTool(t, h, 4, "optimize_provider", map[string]interface{}{
		"provider": "lab",
	})
	requireToolOK(t, optimized)

	models := providerByName(t, "lab").Models
	if len(models) != 3 {
		t.Fatalf("models = %+v", models)
	}
	// Failed probe is pinned at latency 999999, so it sorts after successes.
	if models[2].Name != "slow" || models[2].MaxTokens != 1 {
		t.Fatalf("failed model should sort last with its max_tokens preserved, got %+v", models)
	}
	succeeded := map[string]int{}
	for _, m := range models[:2] {
		succeeded[m.Name] = m.MaxTokens
	}
	if succeeded["fast"] != 2 || succeeded["tools"] != 3 {
		t.Fatalf("successful models = %+v", models)
	}
}

func TestMCPOptimizeAndUpdateRejectUnknownTargets(t *testing.T) {
	h := withMCPConfig(t, sampleLoadoutConfig())

	missingOptimize := callMCPTool(t, h, 1, "optimize_provider", map[string]interface{}{
		"provider": "missing",
	})
	requireToolError(t, missingOptimize, -32602, "not found")
	if len(config.GetConfig().Providers) != 3 {
		t.Fatal("unknown optimize_provider changed the provider list")
	}

	missingModel := callMCPTool(t, h, 2, "update_model", map[string]interface{}{
		"provider":  "beta",
		"model":     "nope",
		"reasoning": true,
	})
	requireToolError(t, missingModel, -32602, "not found")
	beta := providerByName(t, "beta")
	if beta.Models[0].Name != "b1" || beta.Models[0].Reasoning {
		t.Fatalf("failed update_model mutated beta: %+v", beta.Models)
	}
}
