package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGetConfigWarmupDefaults(t *testing.T) {
	mu.Lock()
	prev := globalConfig
	globalConfig = Config{}
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		globalConfig = prev
		mu.Unlock()
	})

	cfg := GetConfig()
	if cfg.WarmupInterval != 180 {
		t.Fatalf("WarmupInterval = %d, want 180", cfg.WarmupInterval)
	}
	if !cfg.WarmupEnabled {
		t.Fatal("missing warmup interval must default warmup to enabled")
	}
	if cfg.WarmupDebounce != 60 {
		t.Fatalf("WarmupDebounce = %d, want 60", cfg.WarmupDebounce)
	}

	mu.Lock()
	globalConfig = Config{WarmupEnabled: false, WarmupInterval: 180, WarmupDebounce: 15, MaxRetries: 3}
	mu.Unlock()

	cfg = GetConfig()
	if cfg.WarmupEnabled {
		t.Fatal("explicit warmup_enabled=false must stay disabled when interval is set")
	}
	if cfg.WarmupInterval != 180 || cfg.WarmupDebounce != 15 || cfg.MaxRetries != 3 {
		t.Fatalf("explicit warmup settings were overwritten: %+v", cfg)
	}
}

func TestUpdateConfigBackupDirBlockedLeavesMemoryAndDisk(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	initial := Config{Providers: []Provider{{Name: "kept"}}, MaxRetries: 5}
	data, err := json.Marshal(initial)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	// A file named backups makes MkdirAll fail before any rewrite.
	if err := os.WriteFile(filepath.Join(dir, "backups"), []byte("not-a-dir"), 0600); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	prevPath, prevCfg := configPath, globalConfig
	prevWrite, prevRename := writeFile, renameFile
	configPath = cfgPath
	globalConfig = initial
	mu.Unlock()
	t.Cleanup(func() { restoreConfigState(prevPath, prevCfg, prevWrite, prevRename) })

	next := initial
	next.Providers = []Provider{{Name: "changed"}}
	body, err := json.Marshal(next)
	if err != nil {
		t.Fatal(err)
	}
	err = UpdateConfig(body)
	if err == nil || !strings.Contains(err.Error(), "backup") {
		t.Fatalf("expected backup directory error, got %v", err)
	}

	mu.RLock()
	name := globalConfig.Providers[0].Name
	mu.RUnlock()
	if name != "kept" {
		t.Fatalf("in-memory config name = %q, want kept", name)
	}
	onDisk, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(onDisk), "kept") || strings.Contains(string(onDisk), "changed") {
		t.Fatalf("config file changed: %s", onDisk)
	}
}

func TestUpdateConfigFailedPatchLeavesMemory(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	initial := Config{Providers: []Provider{{Name: "kept"}}, MaxRetries: 5}
	data, err := json.Marshal(initial)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, data, 0600); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	prevPath, prevCfg := configPath, globalConfig
	prevWrite, prevRename := writeFile, renameFile
	configPath = cfgPath
	globalConfig = initial
	mu.Unlock()
	t.Cleanup(func() { restoreConfigState(prevPath, prevCfg, prevWrite, prevRename) })

	err = UpdateConfig([]byte(`[{"op":"replace","path":"/providers/9/name","value":"changed"}]`))
	if err == nil {
		t.Fatal("expected patch apply error for missing provider index")
	}

	mu.RLock()
	name := globalConfig.Providers[0].Name
	mu.RUnlock()
	if name != "kept" {
		t.Fatalf("failed patch mutated memory to %q", name)
	}
	onDisk, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(onDisk), "kept") {
		t.Fatalf("failed patch changed disk: %s", onDisk)
	}
}
