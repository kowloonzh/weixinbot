package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPersistAndReload(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, "state.json")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if s.SyncBuf() != "" {
		t.Fatalf("初始 buf 应为空")
	}
	if err := s.SetSyncBuf("buf-1"); err != nil {
		t.Fatalf("SetSyncBuf: %v", err)
	}
	if err := s.SetContextToken("u1", "ctx-1"); err != nil {
		t.Fatalf("SetContextToken: %v", err)
	}

	s2, err := Open(dir, "state.json")
	if err != nil {
		t.Fatalf("re-Open: %v", err)
	}
	if s2.SyncBuf() != "buf-1" {
		t.Fatalf("重载后 buf = %q", s2.SyncBuf())
	}
	if s2.ContextToken("u1") != "ctx-1" {
		t.Fatalf("重载后 token = %q", s2.ContextToken("u1"))
	}

	info, err := os.Stat(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("状态文件权限 = %v，应为 0600", info.Mode().Perm())
	}
}

func TestCorruptStateFallsBackToEmpty(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir, "state.json")
	if err != nil {
		t.Fatalf("坏状态文件不应导致启动失败: %v", err)
	}
	if s.SyncBuf() != "" {
		t.Fatalf("坏状态应回退为空")
	}
}
