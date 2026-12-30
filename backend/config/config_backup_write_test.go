package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateConfigBackupWriteErrorLeavesMemoryAndDisk(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory write bits")
	}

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

	backupDir := filepath.Join(dir, "backups")
	if err := os.Mkdir(backupDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(backupDir, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(backupDir, 0700) })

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
		t.Fatalf("expected backup write error, got %v", err)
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
