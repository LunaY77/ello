package configs

import (
	"path/filepath"
	"testing"
)

func TestLoadTestConfig(t *testing.T) {
	cfg, err := Load(filepath.Join("..", "..", "conf", "test.yaml"))
	if err != nil {
		t.Fatalf("Load conf/test.yaml failed: %v", err)
	}
	if cfg.Server.Addr != "127.0.0.1:0" {
		t.Fatalf("unexpected addr: %q", cfg.Server.Addr)
	}
	if cfg.Database.WriterMaxOpenConns != 1 || cfg.Database.ReaderMaxOpenConns != 4 {
		t.Fatalf("unexpected db pool sizes: writer=%d reader=%d", cfg.Database.WriterMaxOpenConns, cfg.Database.ReaderMaxOpenConns)
	}
}
