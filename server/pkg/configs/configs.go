// Package configs loads and validates YAML and environment configuration for
// ello-server and ello-node.
package configs

import (
	"errors"
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// Config is the top-level server configuration loaded from conf/*.yaml.
type Config struct {
	Server    ServerConfig    `yaml:"server"`
	Database  DatabaseConfig  `yaml:"database"`
	Telemetry TelemetryConfig `yaml:"telemetry"`
}

// ServerConfig configures the Hertz HTTP/SSE/WS listener.
type ServerConfig struct {
	Addr                   string `yaml:"addr"`
	Mode                   string `yaml:"mode"`
	SSEHeartbeatIntervalMS int    `yaml:"sse_heartbeat_interval_ms"`
	ReadTimeoutMS          int    `yaml:"read_timeout_ms"`
	WriteTimeoutMS         int    `yaml:"write_timeout_ms"`
	MaxBodyBytes           int64  `yaml:"max_body_bytes"`
}

// DatabaseConfig configures explicit SQLite WAL WriterDB and ReaderDB pools.
type DatabaseConfig struct {
	Path               string `yaml:"path"`
	WriterMaxOpenConns int    `yaml:"writer_max_open_conns"`
	ReaderMaxOpenConns int    `yaml:"reader_max_open_conns"`
	BusyTimeoutMS      int    `yaml:"busy_timeout_ms"`
	SlowTxWarnMS       int    `yaml:"slow_tx_warn_ms"`
}

// TelemetryConfig configures OpenTelemetry span export (none, file, langfuse,
// or both) and span payload content recording policy.
type TelemetryConfig struct {
	ServiceName   string `yaml:"service_name"`
	Exporter      string `yaml:"exporter"`
	ContentPolicy string `yaml:"content_policy"`
	OTLPEndpoint  string `yaml:"otlp_endpoint"`
	FileDir       string `yaml:"file_dir"`
}

// Load reads and validates a YAML configuration file from path.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %q: %w", path, err)
	}
	var cfg Config
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("decode config %q: %w", path, err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// Validate enforces mandatory configuration invariants before server startup.
func (c *Config) Validate() error {
	if c.Server.Addr == "" {
		return errors.New("server.addr is required")
	}
	if c.Server.SSEHeartbeatIntervalMS <= 0 {
		return errors.New("server.sse_heartbeat_interval_ms must be positive")
	}
	if c.Database.Path == "" {
		return errors.New("database.path is required")
	}
	if c.Database.WriterMaxOpenConns != 1 {
		return fmt.Errorf("database.writer_max_open_conns must be 1 for SQLite WAL, got %d", c.Database.WriterMaxOpenConns)
	}
	if c.Database.ReaderMaxOpenConns < 1 {
		return fmt.Errorf("database.reader_max_open_conns must be >= 1, got %d", c.Database.ReaderMaxOpenConns)
	}
	return nil
}

// SSEHeartbeatInterval returns the configured SSE ping interval as time.Duration.
func (c ServerConfig) SSEHeartbeatInterval() time.Duration {
	return time.Duration(c.SSEHeartbeatIntervalMS) * time.Millisecond
}

// SlowTxWarnThreshold returns the configured slow write-transaction warning threshold.
func (c DatabaseConfig) SlowTxWarnThreshold() time.Duration {
	if c.SlowTxWarnMS <= 0 {
		return 100 * time.Millisecond
	}
	return time.Duration(c.SlowTxWarnMS) * time.Millisecond
}
