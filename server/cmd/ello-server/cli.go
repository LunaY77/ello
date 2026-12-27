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
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/server/biz/app"
	"github.com/LunaY77/ello/server/biz/dal"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/pkg/configs"
)

type globalCLIOptions struct {
	cfgPath string
	dbPath  string
	dataDir string
	asJSON  bool
}

type serveCLIOptions struct {
	addr            string
	token           string
	identityPath    string
	serverName      string
	pairingEndpoint string
	tailscaleWhoIs  bool
	tailscaleSocket string
	allowPublic     bool
	refusePublic    bool
	maxBodyBytes    int64
	sseHeartbeatMS  int
	readyFile       string
}

type telemetryExportOptions struct {
	format string
	output string
	since  string
	until  string
}

type versionOutput struct {
	OK      bool   `json:"ok"`
	Version string `json:"version"`
}

type migrateOutput struct {
	OK              bool   `json:"ok"`
	DatabasePath    string `json:"database_path"`
	ForeignKeyCheck string `json:"foreign_key_check"`
}

type revokeOutput struct {
	OK     bool                  `json:"ok"`
	Mode   string                `json:"mode"`
	Device *authmodel.DeviceView `json:"device"`
}

// newCLI builds the root Cobra command tree for ello-server.
func newCLI(version string, stdout, stderr io.Writer) *cobra.Command {
	opts := &globalCLIOptions{}
	root := &cobra.Command{
		Use:           "ello-server",
		Short:         "Ello control-plane daemon and direct-SQLite maintenance CLI",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetOut(stdout)
	root.SetErr(stderr)

	root.PersistentFlags().StringVar(&opts.cfgPath, "config", envOrDefault("ELLO_CONFIG", app.DefaultConfigPath), "Path to YAML server configuration")
	root.PersistentFlags().StringVar(&opts.dbPath, "db", strings.TrimSpace(os.Getenv("ELLO_DB_PATH")), "Override SQLite database file path")
	root.PersistentFlags().StringVar(&opts.dataDir, "data-dir", firstNonEmpty(os.Getenv("ELLO_DATA_DIR"), os.Getenv("ELLO_HOME")), "Override runtime data directory for api.token and server_identity.json")
	root.PersistentFlags().BoolVar(&opts.asJSON, "json", false, "Emit structured JSON output")

	root.AddCommand(newVersionCmd(version, opts, stdout))
	root.AddCommand(newServeCmd(version, opts, stdout, stderr))
	root.AddCommand(newDBCmd(opts, stdout))
	root.AddCommand(newDevicesCmd(opts, stdout))
	root.AddCommand(newTelemetryCmd(opts, stdout))
	return root
}

func newVersionCmd(version string, gopts *globalCLIOptions, stdout io.Writer) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print ello-server build version",
		RunE: func(_ *cobra.Command, _ []string) error {
			if gopts.asJSON {
				return writeJSONOutput(stdout, versionOutput{OK: true, Version: version})
			}
			_, err := fmt.Fprintf(stdout, "ello-server %s\n", version)
			return err
		},
	}
}

func newServeCmd(version string, gopts *globalCLIOptions, stdout, stderr io.Writer) *cobra.Command {
	sopts := &serveCLIOptions{}
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Start the Hertz control-plane server using standard.NewTransporter",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runServe(cmd.Context(), cmd, version, gopts, sopts, stdout, stderr)
		},
	}
	cmd.Flags().StringVar(&sopts.addr, "addr", strings.TrimSpace(os.Getenv("ELLO_SERVER_ADDR")), "Override listen address (e.g. 127.0.0.1:18421 or 127.0.0.1:0)")
	cmd.Flags().StringVar(&sopts.token, "token", strings.TrimSpace(os.Getenv("ELLO_API_TOKEN")), "Override local admin Bearer API token")
	cmd.Flags().StringVar(&sopts.identityPath, "identity", "", "Override path to server_identity.json")
	cmd.Flags().StringVar(&sopts.serverName, "server-name", "", "Override server display name in Ed25519 identity")
	cmd.Flags().StringVar(&sopts.pairingEndpoint, "pairing-endpoint", strings.TrimSpace(os.Getenv("ELLO_PAIRING_ENDPOINT")), "Override endpoint URL embedded in ello://pair URIs")
	cmd.Flags().BoolVar(&sopts.tailscaleWhoIs, "tailscale-whois", strings.EqualFold(strings.TrimSpace(os.Getenv("ELLO_TAILSCALE_WHOIS")), "true") || strings.TrimSpace(os.Getenv("ELLO_TAILSCALE_WHOIS")) == "1", "Verify incoming Tailscale peer identities via local tailscaled WhoIs API")
	cmd.Flags().StringVar(&sopts.tailscaleSocket, "tailscale-socket", firstNonEmpty(os.Getenv("ELLO_TAILSCALE_SOCKET"), os.Getenv("TAILSCALE_LOCALAPI_SOCK")), "Override local tailscaled LocalAPI Unix socket path")
	cmd.Flags().BoolVar(&sopts.allowPublic, "allow-public", false, "Explicitly permit binding to a public IP listen host")
	cmd.Flags().BoolVar(&sopts.refusePublic, "refuse-public", true, "Unconditionally refuse binding to a public IP listen host (overrides --allow-public)")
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

func newTelemetryCmd(gopts *globalCLIOptions, stdout io.Writer) *cobra.Command {
	telCmd := &cobra.Command{
		Use:   "telemetry",
		Short: "Direct read-only SQLite telemetry export commands",
	}
	topts := &telemetryExportOptions{format: "json"}
	exportCmd := &cobra.Command{
		Use:   "export",
		Short: "Export redacted Run, Usage, Cost, and Score telemetry from local SQLite",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runTelemetryExport(cmd.Context(), cmd, gopts, topts, stdout)
		},
	}
	exportCmd.Flags().StringVar(&topts.format, "format", "json", "Export format: json|jsonl|csv")
	exportCmd.Flags().StringVar(&topts.output, "output", "-", "Output file path, or '-' for stdout")
	exportCmd.Flags().StringVar(&topts.since, "since", "", "Include records at or after RFC3339 or YYYY-MM-DD")
	exportCmd.Flags().StringVar(&topts.until, "until", "", "Include records at or before RFC3339 or YYYY-MM-DD")
	telCmd.AddCommand(exportCmd)
	return telCmd
}

type timeWindow struct{ since, until *time.Time }

func (w timeWindow) matches(raw string) bool {
	if w.since == nil && w.until == nil {
		return true
	}
	ts, err := dal.ParseISO(strings.TrimSpace(raw))
	return err == nil && (w.since == nil || !ts.Before(*w.since)) && (w.until == nil || !ts.After(*w.until))
}

func parseTelemetryWindow(sinceRaw, untilRaw string) (timeWindow, error) {
	var w timeWindow
	for _, s := range []struct {
		flag, raw string
		eod       bool
		dst       **time.Time
	}{{"--since", strings.TrimSpace(sinceRaw), false, &w.since}, {"--until", strings.TrimSpace(untilRaw), true, &w.until}} {
		if s.raw == "" {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, s.raw); err == nil {
			u := t.UTC()
			*s.dst = &u
			continue
		}
		d, err := time.Parse("2006-01-02", s.raw)
		if err != nil {
			return timeWindow{}, fmt.Errorf("invalid %s %q: expected RFC3339 timestamp or YYYY-MM-DD date", s.flag, s.raw)
		}
		u := d.UTC()
		if s.eod {
			u = u.Add(24*time.Hour - time.Nanosecond)
		}
		*s.dst = &u
	}
	if w.since != nil && w.until != nil && w.since.After(*w.until) {
		return timeWindow{}, errors.New("--since must not be after --until")
	}
	return w, nil
}

func runServe(ctx context.Context, cmd *cobra.Command, version string, gopts *globalCLIOptions, sopts *serveCLIOptions, stdout, stderr io.Writer) error {
	cfg, err := loadCLIConfig(cmd, gopts)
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
	if cmd.Flags().Changed("tailscale-whois") || sopts.tailscaleWhoIs {
		cfg.Server.TailscaleWhoIs = sopts.tailscaleWhoIs
	}
	if sopts.tailscaleSocket != "" {
		cfg.Server.TailscaleSocket = sopts.tailscaleSocket
	}

	refusePublic := sopts.refusePublic
	if sopts.allowPublic && !cmd.Flags().Changed("refuse-public") {
		refusePublic = false
	}

	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	dataDir, _, tokenPath := app.ResolvePaths(app.Options{
		Config:  cfg,
		DataDir: gopts.dataDir,
	})
	logHandle, err := initServeLogger(sigCtx, cfg, version, dataDir, tokenPath, sopts.token, stderr)
	if err != nil {
		return err
	}
	defer func() {
		_ = logHandle.Shutdown(sigCtx)
	}()

	a, err := app.New(sigCtx, app.Options{
		Version:         version,
		Config:          cfg,
		DataDir:         gopts.dataDir,
		IdentityPath:    sopts.identityPath,
		TokenOverride:   sopts.token,
		ServerName:      sopts.serverName,
		PairingEndpoint: sopts.pairingEndpoint,
		TailscaleWhoIs:  cfg.Server.TailscaleWhoIs,
		TailscaleSocket: cfg.Server.TailscaleSocket,
		AllowPublic:     sopts.allowPublic,
		RefusePublic:    refusePublic,
		ReadyFile:       sopts.readyFile,
		ReadyWriter:     stdout,
		ErrorWriter:     stderr,
	})
	if err != nil {
		logHandle.RegisterTokenFile(tokenPath)
		logHandle.logger.ErrorErr(sigCtx, "ello-server initialization failed", err)
		return err
	}
	logHandle.RegisterTokenFile(tokenPath)
	logHandle.logger.Info(sigCtx, "ello-server logging initialized",
		"log_dir", logHandle.logDir,
		"level", logHandle.level,
		"otlp_enabled", logHandle.otlpEnabled,
	)
	return a.Serve(sigCtx)
}

func runDBMigrate(ctx context.Context, cmd *cobra.Command, gopts *globalCLIOptions, stdout io.Writer) error {
	cfg, err := loadCLIConfig(cmd, gopts)
	if err != nil {
		return err
	}
	pair, err := openCLIDB(ctx, cfg)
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
		return writeJSONOutput(stdout, migrateOutput{
			OK:              true,
			DatabasePath:    cfg.Database.Path,
			ForeignKeyCheck: "ok",
		})
	}
	_, err = fmt.Fprintf(stdout, "SQLite migrations and foreign_key_check passed (%s)\n", cfg.Database.Path)
	return err
}

func runDevicesList(ctx context.Context, cmd *cobra.Command, gopts *globalCLIOptions, includeRevoked, offline bool, stdout io.Writer) error {
	if !offline {
		return errors.New("ello-server devices list only supports direct-SQLite --offline=true mode; use the ello CLI for online daemon requests")
	}
	cfg, err := loadCLIConfig(cmd, gopts)
	if err != nil {
		return err
	}
	pair, err := openCLIDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { _ = pair.Close() }()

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

func runDevicesRevoke(ctx context.Context, cmd *cobra.Command, gopts *globalCLIOptions, deviceID string, offline bool, stdout io.Writer) error {
	if !offline {
		return errors.New("ello-server devices revoke only supports direct-SQLite --offline=true mode; use the ello CLI for online daemon requests")
	}
	cfg, err := loadCLIConfig(cmd, gopts)
	if err != nil {
		return err
	}
	pair, err := openCLIDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { _ = pair.Close() }()

	svc := newOfflineDeviceService(pair, gopts, cfg)
	revoked, err := svc.RevokeDevice(ctx, deviceID)
	if err != nil {
		return err
	}
	if gopts.asJSON {
		return writeJSONOutput(stdout, revokeOutput{
			OK:     true,
			Mode:   "offline_db",
			Device: revoked,
		})
	}
	_, err = fmt.Fprintf(stdout, "Revoked device %s (offline_db)\n", revoked.GetId())
	return err
}

func openCLIDB(ctx context.Context, cfg *configs.Config) (*dal.DBPair, error) {
	return dal.Open(ctx, dal.Options{
		Path:               cfg.Database.Path,
		ReaderMaxOpenConns: cfg.Database.ReaderMaxOpenConns,
		BusyTimeoutMS:      cfg.Database.BusyTimeoutMS,
		SlowTxWarn:         cfg.Database.SlowTxWarnThreshold(),
	})
}

func loadCLIConfig(cmd *cobra.Command, gopts *globalCLIOptions) (*configs.Config, error) {
	explicit := cmd.Flags().Changed("config") || strings.TrimSpace(os.Getenv("ELLO_CONFIG")) != ""
	return app.LoadEffectiveConfig(gopts.cfgPath, gopts.dbPath, gopts.dataDir, explicit)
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
	idStore := authsvc.NewServerIdentityStore(filepath.Join(dataDir, "server_identity.json"), "", nil)
	return authsvc.NewDeviceAuthService(authsvc.DeviceAuthConfig{
		DB:            pair,
		IdentityStore: idStore,
	})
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
