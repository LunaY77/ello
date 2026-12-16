// Package app assembles the Ello control-plane daemon, public/internal Hertz
// servers, real SQLite WAL persistence, graceful shutdown, local API token
// management, and direct-SQLite maintenance operations.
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

	"github.com/LunaY77/ello/server/pkg/configs"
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
	Version               string
	Config                *configs.Config
	DataDir               string
	IdentityPath          string
	TokenPath             string
	ConnectorKeyPath      string
	TokenOverride         string
	InternalAddr          string
	ServerName            string
	PairingEndpoint       string
	AllowPublic           bool
	RefusePublic          bool
	RequireTailscaleWhoIs bool
	TailscaleClient       *netguard.TailscaleClient
	ReadyFile             string
	ReadyWriter           io.Writer
	ErrorWriter           io.Writer
}

// ReadyEvent is emitted to stdout / ready-file once ello-server is accepting requests.
type ReadyEvent struct {
	Event        string `json:"event"`
	Addr         string `json:"addr"`
	URL          string `json:"url"`
	InternalAddr string `json:"internal_addr,omitempty"`
	InternalURL  string `json:"internal_url,omitempty"`
	APITokenPath string `json:"api_token_path,omitempty"`
	DatabasePath string `json:"database_path"`
	Version      string `json:"version"`
}

// DefaultConfig returns a valid baseline server configuration.
func DefaultConfig() *configs.Config {
	return &configs.Config{
		Server: configs.ServerConfig{
			Addr:                   "127.0.0.1:18421",
			Mode:                   "dev",
			SSEHeartbeatIntervalMS: 15000,
			ReadTimeoutMS:          30000,
			WriteTimeoutMS:         0,
			MaxBodyBytes:           10 * 1024 * 1024,
		},
		Database: configs.DatabaseConfig{
			Path:               "./data/ello.db",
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

// LoadEffectiveConfig loads cfgPath if present (or falls back to DefaultConfig
// when not explicitly required) and applies dbPath/dataDir overrides.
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

	if dbPath != "" {
		cfg.Database.Path = dbPath
	} else if dataDir != "" && !explicitConfig {
		cfg.Database.Path = filepath.Join(dataDir, "ello.db")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// ValidateListenAddress enforces Ello's network boundary policy on the bind host.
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

// ResolvePaths computes dataDir, identityPath, and tokenPath from opts.
func ResolvePaths(opts Options) (dataDir, identityPath, tokenPath string) {
	dataDir = strings.TrimSpace(opts.DataDir)
	if dataDir == "" {
		if opts.Config != nil {
			if dbPath := strings.TrimSpace(opts.Config.Database.Path); dbPath != "" && dbPath != ":memory:" {
				dataDir = filepath.Dir(dbPath)
			}
		}
		if dataDir == "" {
			dataDir = "./data"
		}
	}
	identityPath = strings.TrimSpace(opts.IdentityPath)
	if identityPath == "" {
		identityPath = filepath.Join(dataDir, "server_identity.json")
	}
	tokenPath = strings.TrimSpace(opts.TokenPath)
	if tokenPath == "" {
		tokenPath = filepath.Join(dataDir, "api.token")
	}
	return dataDir, identityPath, tokenPath
}
