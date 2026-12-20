package main

import "testing"

func TestEnsureDir(t *testing.T) {
	if err := ensureDir(""); err != nil {
		t.Fatalf("empty dir: %v", err)
	}
	if err := ensureDir("."); err != nil {
		t.Fatalf("dot dir: %v", err)
	}

	dir := t.TempDir() + "/nested/config"
	if err := ensureDir(dir); err != nil {
		t.Fatalf("create nested dir: %v", err)
	}
	if err := ensureDir(dir); err != nil {
		t.Fatalf("existing dir: %v", err)
	}
}
