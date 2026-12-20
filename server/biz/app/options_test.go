package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/LunaY77/ello/server/pkg/constants"
)

func setIsolatedHomeEnv(t *testing.T, homeDir string) {
	t.Helper()
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	t.Setenv("ELLO_DATA_DIR", "")
	t.Setenv("ELLO_HOME", "")
	t.Setenv("ELLO_DB_PATH", "")
}

func TestDefaultConfigAndResolvePathsUnifyHomeElloWithoutCWDDrift(t *testing.T) {
	fakeHome := t.TempDir()
	setIsolatedHomeEnv(t, fakeHome)

	wantDataDir := filepath.Join(fakeHome, ".ello")
	wantDBPath := filepath.Join(wantDataDir, "ello.db")

	cfg := DefaultConfig()
	if cfg.Server.Addr != constants.DefaultListenAddr {
		t.Fatalf("DefaultConfig().Server.Addr = %q, want %q", cfg.Server.Addr, constants.DefaultListenAddr)
	}
	if cfg.Database.Path != wantDBPath {
		t.Fatalf("DefaultConfig().Database.Path = %q, want %q", cfg.Database.Path, wantDBPath)
	}

	dataDir, identityPath, tokenPath := ResolvePaths(Options{Config: cfg})
	if dataDir != wantDataDir {
		t.Fatalf("ResolvePaths dataDir = %q, want %q", dataDir, wantDataDir)
	}
	if identityPath != filepath.Join(wantDataDir, "server_identity.json") {
		t.Fatalf("ResolvePaths identityPath = %q, want %q", identityPath, filepath.Join(wantDataDir, "server_identity.json"))
	}
	if tokenPath != filepath.Join(wantDataDir, "api.token") {
		t.Fatalf("ResolvePaths tokenPath = %q, want %q", tokenPath, filepath.Join(wantDataDir, "api.token"))
	}

	// Even when Database.Path is ":memory:" (e.g. test.yaml) and DataDir is omitted,
	// ResolvePaths must resolve to ~/.ello instead of relative "./data".
	memCfg := DefaultConfig()
	memCfg.Database.Path = ":memory:"
	memDataDir, _, _ := ResolvePaths(Options{Config: memCfg})
	if memDataDir != wantDataDir {
		t.Fatalf("ResolvePaths(:memory:) dataDir = %q, want %q", memDataDir, wantDataDir)
	}

	// ExpandHomePath normalizes forward slashes and redundant dot/slash segments
	// into clean OS-native paths while preserving "" and ":memory:" verbatim.
	slashInput := filepath.ToSlash(filepath.Join(fakeHome, "nested", "sub")) + "//../ello.db"
	wantCleaned := filepath.Join(fakeHome, "nested", "ello.db")
	if got := constants.ExpandHomePath(slashInput); got != wantCleaned {
		t.Fatalf("ExpandHomePath(%q) = %q, want %q", slashInput, got, wantCleaned)
	}
	if got := constants.ExpandHomePath(`~\win-sub\ello.db`); got != filepath.Join(fakeHome, "win-sub", "ello.db") {
		t.Fatalf("ExpandHomePath(win tilde) = %q, want %q", got, filepath.Join(fakeHome, "win-sub", "ello.db"))
	}
	if got := constants.ExpandHomePath(":memory:"); got != ":memory:" {
		t.Fatalf("ExpandHomePath(:memory:) = %q, want :memory:", got)
	}
	if got := constants.ExpandHomePath("   "); got != "" {
		t.Fatalf("ExpandHomePath(blank) = %q, want empty", got)
	}
}

func TestLoadEffectiveConfigPrecedenceAndYAMLTemplates(t *testing.T) {
	fakeHome := t.TempDir()
	setIsolatedHomeEnv(t, fakeHome)

	wantHomeDB := filepath.Join(fakeHome, ".ello", "ello.db")
	devYAML := filepath.Join("..", "..", "conf", "dev.yaml")
	prodYAML := filepath.Join("..", "..", "conf", "prod.yaml")
	testYAML := filepath.Join("..", "..", "conf", "test.yaml")

	customYAML := filepath.Join(t.TempDir(), "custom.yaml")
	customYAMLDB := filepath.Join(t.TempDir(), "custom-dir", "explicit.db")
	if err := os.WriteFile(
		customYAML,
		[]byte("server:\n  addr: \"127.0.0.1:18421\"\n  mode: \"prod\"\n  sse_heartbeat_interval_ms: 15000\ndatabase:\n  path: "+strconvQuoteYAML(customYAMLDB)+"\n  writer_max_open_conns: 1\n  reader_max_open_conns: 4\n"),
		0o600,
	); err != nil {
		t.Fatalf("write custom.yaml: %v", err)
	}

	cases := []struct {
		name           string
		cfgPath        string
		dbPath         string
		dataDir        string
		explicitConfig bool
		elloHomeEnv    string
		elloDataDirEnv string
		elloDBPathEnv  string
		wantAddr       string
		wantDBPath     string
	}{
		{
			name:           "missing implicit config falls back to ~/.ello/ello.db on 18421",
			cfgPath:        filepath.Join(fakeHome, "missing-conf.yaml"),
			explicitConfig: false,
			wantAddr:       "127.0.0.1:18421",
			wantDBPath:     wantHomeDB,
		},
		{
			name:           "conf/dev.yaml expands ~/.ello/ello.db to user home",
			cfgPath:        devYAML,
			explicitConfig: false,
			wantAddr:       "127.0.0.1:18421",
			wantDBPath:     wantHomeDB,
		},
		{
			name:           "conf/prod.yaml expands ~/.ello/ello.db to user home",
			cfgPath:        prodYAML,
			explicitConfig: true,
			wantAddr:       "127.0.0.1:18421",
			wantDBPath:     wantHomeDB,
		},
		{
			name:           "ELLO_HOME overrides ~/.ello/ello.db even when conf/prod.yaml is loaded",
			cfgPath:        prodYAML,
			explicitConfig: true,
			elloHomeEnv:    filepath.Join(fakeHome, "isolated-ello-home"),
			wantAddr:       "127.0.0.1:18421",
			wantDBPath:     filepath.Join(fakeHome, "isolated-ello-home", "ello.db"),
		},
		{
			name:           "ELLO_DATA_DIR takes precedence over ELLO_HOME",
			cfgPath:        devYAML,
			explicitConfig: false,
			elloHomeEnv:    filepath.Join(fakeHome, "ignored-home"),
			elloDataDirEnv: filepath.Join(fakeHome, "preferred-data-dir"),
			wantAddr:       "127.0.0.1:18421",
			wantDBPath:     filepath.Join(fakeHome, "preferred-data-dir", "ello.db"),
		},
		{
			name:           "explicit --data-dir flag overrides ELLO_DATA_DIR",
			cfgPath:        devYAML,
			dataDir:        "~/flag-data-dir",
			explicitConfig: false,
			elloDataDirEnv: filepath.Join(fakeHome, "env-data-dir"),
			wantAddr:       "127.0.0.1:18421",
			wantDBPath:     filepath.Join(fakeHome, "flag-data-dir", "ello.db"),
		},
		{
			name:           "ELLO_DB_PATH overrides dataDir",
			cfgPath:        devYAML,
			dataDir:        filepath.Join(fakeHome, "flag-data-dir"),
			explicitConfig: false,
			elloDBPathEnv:  "~/custom-db/override.db",
			wantAddr:       "127.0.0.1:18421",
			wantDBPath:     filepath.Join(fakeHome, "custom-db", "override.db"),
		},
		{
			name:           "explicit --db flag overrides ELLO_DB_PATH",
			cfgPath:        devYAML,
			dbPath:         filepath.Join(fakeHome, "direct", "cli.db"),
			dataDir:        filepath.Join(fakeHome, "flag-data-dir"),
			explicitConfig: false,
			elloDBPathEnv:  filepath.Join(fakeHome, "env.db"),
			wantAddr:       "127.0.0.1:18421",
			wantDBPath:     filepath.Join(fakeHome, "direct", "cli.db"),
		},
		{
			name:           "conf/test.yaml keeps :memory: isolated even when ELLO_HOME is set",
			cfgPath:        testYAML,
			explicitConfig: true,
			elloHomeEnv:    filepath.Join(fakeHome, "ambient-ello-home"),
			wantAddr:       "127.0.0.1:0",
			wantDBPath:     ":memory:",
		},
		{
			name:           "explicit custom YAML keeps non-default database.path when --db is omitted",
			cfgPath:        customYAML,
			explicitConfig: true,
			elloHomeEnv:    filepath.Join(fakeHome, "ambient-ello-home"),
			wantAddr:       "127.0.0.1:18421",
			wantDBPath:     customYAMLDB,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setIsolatedHomeEnv(t, fakeHome)
			if tc.elloHomeEnv != "" {
				t.Setenv("ELLO_HOME", tc.elloHomeEnv)
			}
			if tc.elloDataDirEnv != "" {
				t.Setenv("ELLO_DATA_DIR", tc.elloDataDirEnv)
			}
			if tc.elloDBPathEnv != "" {
				t.Setenv("ELLO_DB_PATH", tc.elloDBPathEnv)
			}

			cfg, err := LoadEffectiveConfig(tc.cfgPath, tc.dbPath, tc.dataDir, tc.explicitConfig)
			if err != nil {
				t.Fatalf("LoadEffectiveConfig failed: %v", err)
			}
			if cfg.Server.Addr != tc.wantAddr {
				t.Fatalf("Server.Addr = %q, want %q", cfg.Server.Addr, tc.wantAddr)
			}
			if cfg.Database.Path != tc.wantDBPath {
				t.Fatalf("Database.Path = %q, want %q", cfg.Database.Path, tc.wantDBPath)
			}
		})
	}
}

func strconvQuoteYAML(s string) string {
	escaped := filepath.ToSlash(s)
	return `"` + escaped + `"`
}
