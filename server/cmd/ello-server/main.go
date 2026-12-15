// Command ello-server runs the Ello control-plane HTTP/SSE/WS daemon and
// local direct-SQLite maintenance subcommands (db migrate, offline device list
// and emergency revocation).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/adapters"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/pkg/configs"
)

// Version is injected at release build time via ldflags.
var Version = "0.1.0-m1"

const defaultConfigPath = "conf/dev.yaml"

type globalCLIOptions struct {
	cfgPath string
	dbPath  string
	dataDir string
	asJSON  bool
}

type serveCLIOptions struct {
	addr            string
	internalAddr    string
	token           string
	identityPath    string
	serverName      string
	pairingEndpoint string
	allowPublic     bool
	refusePublic    bool
	maxBodyBytes    int64
	sseHeartbeatMS  int
	readyFile       string
}

func main() {
	root := newRootCmd(os.Stdout, os.Stderr)
	if err := root.Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "ello-server error: %v\n", err)
		os.Exit(1)
	}
}

func newRootCmd(stdout, stderr io.Writer) *cobra.Command {
	opts := &globalCLIOptions{}
	root := &cobra.Command{
		Use:           "ello-server",
		Short:         "Ello control-plane daemon and direct-SQLite maintenance CLI",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetOut(stdout)
	root.SetErr(stderr)

	root.PersistentFlags().StringVar(&opts.cfgPath, "config", envOrDefault("ELLO_CONFIG", defaultConfigPath), "Path to YAML server configuration")
	root.PersistentFlags().StringVar(&opts.dbPath, "db", strings.TrimSpace(os.Getenv("ELLO_DB_PATH")), "Override SQLite database file path")
	root.PersistentFlags().StringVar(&opts.dataDir, "data-dir", firstNonEmpty(os.Getenv("ELLO_DATA_DIR"), os.Getenv("ELLO_HOME")), "Override runtime data directory for api.token and server_identity.json")
	root.PersistentFlags().BoolVar(&opts.asJSON, "json", false, "Emit structured JSON output")

	root.AddCommand(newVersionCmd(opts, stdout))
	root.AddCommand(newServeCmd(opts, stdout, stderr))
	root.AddCommand(newDBCmd(opts, stdout))
	root.AddCommand(newDevicesCmd(opts, stdout))
	return root
}

func newVersionCmd(gopts *globalCLIOptions, stdout io.Writer) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print ello-server build version",
		RunE: func(_ *cobra.Command, _ []string) error {
			if gopts.asJSON {
				return writeJSONOutput(stdout, map[string]any{"ok": true, "version": Version})
			}
			_, err := fmt.Fprintf(stdout, "ello-server %s\n", Version)
			return err
		},
	}
}

func newServeCmd(gopts *globalCLIOptions, stdout, stderr io.Writer) *cobra.Command {
	sopts := &serveCLIOptions{}
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Start the Hertz control-plane server using standard.NewTransporter",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runServe(cmd.Context(), cmd, gopts, sopts, stdout, stderr)
		},
	}
	cmd.Flags().StringVar(&sopts.addr, "addr", strings.TrimSpace(os.Getenv("ELLO_SERVER_ADDR")), "Override listen address (e.g. 127.0.0.1:18421 or 127.0.0.1:0)")
	cmd.Flags().StringVar(&sopts.internalAddr, "internal-addr", strings.TrimSpace(os.Getenv("ELLO_INTERNAL_ADDR")), "Override local-only Internal Agent Bridge address (loopback TCP or unix://)")
	cmd.Flags().StringVar(&sopts.token, "token", strings.TrimSpace(os.Getenv("ELLO_API_TOKEN")), "Override local admin Bearer API token")
	cmd.Flags().StringVar(&sopts.identityPath, "identity", "", "Override path to server_identity.json")
	cmd.Flags().StringVar(&sopts.serverName, "server-name", "", "Override server display name in Ed25519 identity")
	cmd.Flags().StringVar(&sopts.pairingEndpoint, "pairing-endpoint", strings.TrimSpace(os.Getenv("ELLO_PAIRING_ENDPOINT")), "Override endpoint URL embedded in ello://pair URIs")
	cmd.Flags().BoolVar(&sopts.allowPublic, "allow-public", false, "Explicitly permit public IP clients and public bind hosts")
	cmd.Flags().BoolVar(&sopts.refusePublic, "refuse-public", true, "Unconditionally refuse public IP clients and public bind hosts (overrides --allow-public)")
	cmd.Flags().Int64Var(&sopts.maxBodyBytes, "max-body-bytes", 0, "Override global BodyLimit maximum request body size in bytes")
	cmd.Flags().IntVar(&sopts.sseHeartbeatMS, "sse-heartbeat-ms", 0, "Override Global SSE heartbeat interval in milliseconds")
	cmd.Flags().StringVar(&sopts.readyFile, "ready-file", "", "Write server readiness JSON to this path once listening")
	return cmd
}

func newDBCmd(gopts *globalCLIOptions, stdout io.Writer) *cobra.Command {
	dbCmd := &cobra.Command{
		Use:   "db",
		Short: "Direct-SQLite maintenance commands",
	}
	dbCmd.AddCommand(&cobra.Command{
		Use:   "migrate",
		Short: "Apply embedded Goose SQL migrations to local SQLite and verify foreign keys",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runDBMigrate(cmd.Context(), cmd, gopts, stdout)
		},
	})
	return dbCmd
}

func newDevicesCmd(gopts *globalCLIOptions, stdout io.Writer) *cobra.Command {
	devicesCmd := &cobra.Command{
		Use:   "devices",
		Short: "Direct-SQLite offline paired device inspection and emergency revocation",
	}

	var includeRevoked bool
	var offlineList bool
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List paired devices directly from local SQLite",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runDevicesList(cmd.Context(), cmd, gopts, includeRevoked, offlineList, stdout)
		},
	}
	listCmd.Flags().BoolVar(&includeRevoked, "all", false, "Include revoked devices")
	listCmd.Flags().BoolVar(&includeRevoked, "include-revoked", false, "Include revoked devices")
	listCmd.Flags().BoolVar(&offlineList, "offline", true, "Read local SQLite directly without contacting a running daemon")

	var offlineRevoke bool
	revokeCmd := &cobra.Command{
		Use:   "revoke <device_id>",
		Short: "Emergency-revoke a paired device directly in local SQLite",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDevicesRevoke(cmd.Context(), cmd, gopts, args[0], offlineRevoke, stdout)
		},
	}
	revokeCmd.Flags().BoolVar(&offlineRevoke, "offline", true, "Write revocation directly to local SQLite")

	devicesCmd.AddCommand(listCmd, revokeCmd)
	return devicesCmd
}

func runServe(
	ctx context.Context,
	cmd *cobra.Command,
	gopts *globalCLIOptions,
	sopts *serveCLIOptions,
	stdout, stderr io.Writer,
) error {
	cfg, err := loadEffectiveConfig(cmd, gopts)
	if err != nil {
		return err
	}
	if sopts.addr != "" {
		cfg.Server.Addr = sopts.addr
	}
	if sopts.maxBodyBytes > 0 {
		cfg.Server.MaxBodyBytes = sopts.maxBodyBytes
	}
	if sopts.sseHeartbeatMS > 0 {
		cfg.Server.SSEHeartbeatIntervalMS = sopts.sseHeartbeatMS
	}

	refusePublic := sopts.refusePublic
	if sopts.allowPublic && !cmd.Flags().Changed("refuse-public") {
		refusePublic = false
	}

	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	rt, err := NewServerRuntime(sigCtx, RuntimeOptions{
		Config:          cfg,
		DataDir:         gopts.dataDir,
		IdentityPath:    sopts.identityPath,
		TokenOverride:   sopts.token,
		InternalAddr:    sopts.internalAddr,
		ServerName:      sopts.serverName,
		PairingEndpoint: sopts.pairingEndpoint,
		AllowPublic:     sopts.allowPublic,
		RefusePublic:    refusePublic,
		ReadyFile:       sopts.readyFile,
		ReadyWriter:     stdout,
		ErrorWriter:     stderr,
	})
	if err != nil {
		return err
	}
	return rt.Serve(sigCtx)
}

func runDBMigrate(ctx context.Context, cmd *cobra.Command, gopts *globalCLIOptions, stdout io.Writer) error {
	cfg, err := loadEffectiveConfig(cmd, gopts)
	if err != nil {
		return err
	}
	pair, err := dal.Open(ctx, dal.Options{
		Path:               cfg.Database.Path,
		ReaderMaxOpenConns: cfg.Database.ReaderMaxOpenConns,
		BusyTimeoutMS:      cfg.Database.BusyTimeoutMS,
		SlowTxWarn:         cfg.Database.SlowTxWarnThreshold(),
	})
	if err != nil {
		return err
	}
	fkErr := dal.VerifyForeignKeys(ctx, pair.WriterSQL())
	closeErr := pair.Close()
	if fkErr != nil {
		return fkErr
	}
	if closeErr != nil {
		return closeErr
	}
	if gopts.asJSON {
		return writeJSONOutput(stdout, map[string]any{
			"ok":                true,
			"database_path":     cfg.Database.Path,
			"foreign_key_check": "ok",
		})
	}
	_, err = fmt.Fprintf(stdout, "SQLite migrations and foreign_key_check passed (%s)\n", cfg.Database.Path)
	return err
}

func runDevicesList(
	ctx context.Context,
	cmd *cobra.Command,
	gopts *globalCLIOptions,
	includeRevoked bool,
	offline bool,
	stdout io.Writer,
) error {
	if !offline {
		return errors.New("ello-server devices list only supports direct-SQLite --offline=true mode; use the ello CLI for online daemon requests")
	}
	cfg, err := loadEffectiveConfig(cmd, gopts)
	if err != nil {
		return err
	}
	pair, err := dal.Open(ctx, dal.Options{
		Path:               cfg.Database.Path,
		ReaderMaxOpenConns: cfg.Database.ReaderMaxOpenConns,
		BusyTimeoutMS:      cfg.Database.BusyTimeoutMS,
		SlowTxWarn:         cfg.Database.SlowTxWarnThreshold(),
	})
	if err != nil {
		return err
	}
	defer func() {
		_ = pair.Close()
	}()

	svc := newOfflineDeviceService(pair, gopts, cfg)
	listing, err := svc.ListDevices(ctx, includeRevoked)
	if err != nil {
		return err
	}
	if gopts.asJSON {
		return writeJSONOutput(stdout, listing)
	}
	_, err = fmt.Fprintln(stdout, formatDevicesTable(listing.GetItems()))
	return err
}

func runDevicesRevoke(
	ctx context.Context,
	cmd *cobra.Command,
	gopts *globalCLIOptions,
	deviceID string,
	offline bool,
	stdout io.Writer,
) error {
	if !offline {
		return errors.New("ello-server devices revoke only supports direct-SQLite --offline=true mode; use the ello CLI for online daemon requests")
	}
	cfg, err := loadEffectiveConfig(cmd, gopts)
	if err != nil {
		return err
	}
	pair, err := dal.Open(ctx, dal.Options{
		Path:               cfg.Database.Path,
		ReaderMaxOpenConns: cfg.Database.ReaderMaxOpenConns,
		BusyTimeoutMS:      cfg.Database.BusyTimeoutMS,
		SlowTxWarn:         cfg.Database.SlowTxWarnThreshold(),
	})
	if err != nil {
		return err
	}
	defer func() {
		_ = pair.Close()
	}()

	svc := newOfflineDeviceService(pair, gopts, cfg)
	revoked, err := svc.RevokeDevice(ctx, deviceID)
	if err != nil {
		return err
	}
	if gopts.asJSON {
		return writeJSONOutput(stdout, map[string]any{
			"ok":     true,
			"mode":   "offline_db",
			"device": revoked,
		})
	}
	_, err = fmt.Fprintf(stdout, "Revoked device %s (offline_db)\n", revoked.GetId())
	return err
}

func newOfflineDeviceService(pair *dal.DBPair, gopts *globalCLIOptions, cfg *configs.Config) *authsvc.DeviceAuthService {
	dataDir := strings.TrimSpace(gopts.dataDir)
	if dataDir == "" {
		if cfg.Database.Path != "" && cfg.Database.Path != ":memory:" {
			dataDir = filepath.Dir(cfg.Database.Path)
		} else {
			dataDir = "./data"
		}
	}
	store := adapters.NewAuthStoreAdapter(pair, nil)
	idStore := authsvc.NewServerIdentityStore(filepath.Join(dataDir, "server_identity.json"), "", nil)
	return authsvc.NewDeviceAuthService(authsvc.DeviceAuthConfig{
		IdentityStore: idStore,
		Devices:       store,
		Pairings:      store,
		Changes:       store.CommittedChangeBridge(),
	})
}

func loadEffectiveConfig(cmd *cobra.Command, gopts *globalCLIOptions) (*configs.Config, error) {
	explicitConfig := cmd.Flags().Changed("config") || strings.TrimSpace(os.Getenv("ELLO_CONFIG")) != ""
	var cfg *configs.Config
	if _, err := os.Stat(gopts.cfgPath); err == nil {
		loaded, loadErr := configs.Load(gopts.cfgPath)
		if loadErr != nil {
			return nil, loadErr
		}
		cfg = loaded
	} else if explicitConfig || !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read config %q: %w", gopts.cfgPath, err)
	} else {
		cfg = defaultServerConfig()
	}

	if gopts.dbPath != "" {
		cfg.Database.Path = gopts.dbPath
	} else if gopts.dataDir != "" && !explicitConfig {
		cfg.Database.Path = filepath.Join(gopts.dataDir, "ello.db")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func defaultServerConfig() *configs.Config {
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

func formatDevicesTable(items []*authmodel.DeviceView) string {
	if len(items) == 0 {
		return "No paired devices."
	}
	var b strings.Builder
	for i, item := range items {
		if i > 0 {
			b.WriteByte('\n')
		}
		status := "offline"
		if item.GetRevokedAt() != "" {
			status = "revoked"
		} else if item.GetOnline() {
			status = "online"
		}
		hostSuffix := ""
		if item.GetHostId() != "" {
			hostSuffix = " host=" + item.GetHostId()
		}
		fmt.Fprintf(&b, "%s  %-14s  %-8s  %-7s  %s%s",
			item.GetId(),
			item.GetRole(),
			item.GetPlatform(),
			status,
			item.GetName(),
			hostSuffix,
		)
	}
	return b.String()
}

func writeJSONOutput(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
