package app

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/LunaY77/ello/server/pkg/configs"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

// DefaultConfigPath is the default YAML configuration path when --config is omitted.
const DefaultConfigPath = "conf/dev.yaml"

// DrainState tracks whether the server is draining write traffic during shutdown.
type DrainState struct {
	draining atomic.Bool
}

// IsDraining reports whether the server is currently draining.
func (d *DrainState) IsDraining() bool {
	return d != nil && d.draining.Load()
}

// SetDraining updates the draining flag.
func (d *DrainState) SetDraining(v bool) {
	if d != nil {
		d.draining.Store(v)
	}
}

// Options configures full assembly of the ello-server control-plane daemon.
type Options struct {
	Version                  string
	Config                   *configs.Config
	DataDir                  string
	IdentityPath             string
	TokenPath                string
	ConnectorKeyPath         string
	TokenOverride            string
	ServerName               string
	PairingEndpoint          string
	TailscaleWhoIs           bool
	TailscaleSocket          string
	PeerHeartbeatInterval    time.Duration
	PeerReadTimeout          time.Duration
	PeerReconnectGracePeriod time.Duration
	PeerStaleThreshold       time.Duration
	AllowPublic              bool
	RefusePublic             bool
	ReadyFile                string
	ReadyWriter              io.Writer
	ErrorWriter              io.Writer
}

// ReadyEvent is emitted to stdout / ready-file once ello-server is accepting requests.
type ReadyEvent struct {
	Event        string `json:"event"`
	Addr         string `json:"addr"`
	URL          string `json:"url"`
	APITokenPath string `json:"api_token_path,omitempty"`
	DatabasePath string `json:"database_path"`
	Version      string `json:"version"`
}

// DefaultConfig returns a valid baseline server configuration listening on
// 127.0.0.1:18421 and persisting SQLite state under ~/.ello/ello.db (or
// ELLO_DATA_DIR / ELLO_HOME when configured).
func DefaultConfig() *configs.Config {
	return &configs.Config{
		Server: configs.ServerConfig{
			Addr:                   constants.DefaultListenAddr,
			Mode:                   "dev",
			SSEHeartbeatIntervalMS: 15000,
			ReadTimeoutMS:          30000,
			WriteTimeoutMS:         0,
			MaxBodyBytes:           10 * 1024 * 1024,
		},
		Database: configs.DatabaseConfig{
			Path:               constants.DefaultDatabasePath(),
			WriterMaxOpenConns: 1,
			ReaderMaxOpenConns: 4,
			BusyTimeoutMS:      5000,
			SlowTxWarnMS:       100,
		},
		Telemetry: configs.TelemetryConfig{
			ServiceName: "ello-server",
		},
	}
}

func isDefaultHomeDBPlaceholder(rawPath string) bool {
	trimmed := strings.TrimSpace(rawPath)
	return trimmed == constants.DefaultHomeDatabasePath || trimmed == `~\.ello\ello.db`
}

func firstNonEmptyOptionEnv(keys ...string) string {
	for _, key := range keys {
		if val := strings.TrimSpace(os.Getenv(key)); val != "" {
			return val
		}
	}
	return ""
}

// LoadEffectiveConfig loads cfgPath if present (or falls back to DefaultConfig
// when not explicitly required), resolves home-relative paths (~/.ello/ello.db),
// and applies explicit or environment dbPath / dataDir overrides.
func LoadEffectiveConfig(cfgPath, dbPath, dataDir string, explicitConfig bool) (*configs.Config, error) {
	var cfg *configs.Config
	if _, err := os.Stat(cfgPath); err == nil {
		loaded, loadErr := configs.Load(cfgPath)
		if loadErr != nil {
			return nil, loadErr
		}
		cfg = loaded
	} else if explicitConfig || !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read config %q: %w", cfgPath, err)
	} else {
		cfg = DefaultConfig()
	}

	rawCfgDBPath := strings.TrimSpace(cfg.Database.Path)
	effectiveDBPath := strings.TrimSpace(dbPath)
	if effectiveDBPath == "" {
		effectiveDBPath = strings.TrimSpace(os.Getenv("ELLO_DB_PATH"))
	}
	effectiveDataDir := strings.TrimSpace(dataDir)
	if effectiveDataDir == "" {
		effectiveDataDir = firstNonEmptyOptionEnv("ELLO_DATA_DIR", "ELLO_HOME")
	}

	switch {
	case effectiveDBPath != "":
		cfg.Database.Path = constants.ExpandHomePath(effectiveDBPath)
	case effectiveDataDir != "" && (!explicitConfig || isDefaultHomeDBPlaceholder(rawCfgDBPath)):
		cfg.Database.Path = filepath.Join(
			constants.ExpandHomePath(effectiveDataDir),
			constants.DefaultDatabaseFileName,
		)
	default:
		cfg.Database.Path = constants.ExpandHomePath(rawCfgDBPath)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// ValidateListenAddress validates the bind host before opening the public
// listener, refusing direct public IP bind hosts unless explicitly opted in
// via --allow-public (and not overridden by --refuse-public).
func ValidateListenAddress(addr string, allowPublic, refusePublic bool) error {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return fmt.Errorf("invalid server.addr %q: %w", addr, err)
	}
	if host == "" {
		host = "0.0.0.0"
	}
	classifier := netguard.NewNetworkClassifier()
	if !classifier.AllowListenHost(host, netguard.ListenPolicy{
		AllowRemote:  false,
		AllowPublic:  allowPublic,
		RefusePublic: refusePublic,
	}) {
		return fmt.Errorf("refusing to bind public listen host %q without --allow-public (or while --refuse-public is active)", host)
	}
	return nil
}

// ResolvePaths computes dataDir, identityPath, and tokenPath from opts,
// defaulting to ~/.ello (or ELLO_DATA_DIR / ELLO_HOME) without CWD drift.
func ResolvePaths(opts Options) (dataDir, identityPath, tokenPath string) {
	dataDir = constants.ExpandHomePath(strings.TrimSpace(opts.DataDir))
	if dataDir == "" {
		if opts.Config != nil {
			if dbPath := constants.ExpandHomePath(opts.Config.Database.Path); dbPath != "" && dbPath != ":memory:" {
				dataDir = filepath.Dir(dbPath)
			}
		}
		if dataDir == "" {
			dataDir = constants.DefaultDataDir()
		}
	}
	identityPath = constants.ExpandHomePath(strings.TrimSpace(opts.IdentityPath))
	if identityPath == "" {
		identityPath = filepath.Join(dataDir, "server_identity.json")
	}
	tokenPath = constants.ExpandHomePath(strings.TrimSpace(opts.TokenPath))
	if tokenPath == "" {
		tokenPath = filepath.Join(dataDir, "api.token")
	}
	return dataDir, identityPath, tokenPath
}
