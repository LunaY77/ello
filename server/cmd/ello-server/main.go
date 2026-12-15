// Command ello-server runs the Ello control-plane HTTP/SSE/WS daemon and
// local direct-SQLite maintenance subcommands (db migrate, telemetry export,
// offline device revocation).
package main

import (
	"context"
	"fmt"
	"net/http"
	"os"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/network/standard"
	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/handler/realtime"
	"github.com/LunaY77/ello/server/biz/mw"
	"github.com/LunaY77/ello/server/biz/router"
	"github.com/LunaY77/ello/server/pkg/configs"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

// Version is injected at release build time via ldflags.
var Version = "0.1.0-m0"

func main() {
	root := newRootCmd()
	if err := root.Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "ello-server error: %v\n", err)
		os.Exit(1)
	}
}

func newRootCmd() *cobra.Command {
	var cfgPath string

	root := &cobra.Command{
		Use:   "ello-server",
		Short: "Ello control-plane daemon and direct-SQLite maintenance CLI",
	}
	root.PersistentFlags().StringVar(&cfgPath, "config", "conf/dev.yaml", "Path to YAML server configuration")

	root.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "Print ello-server build version",
		Run: func(_ *cobra.Command, _ []string) {
			fmt.Printf("ello-server %s\n", Version)
		},
	})

	serveCmd := &cobra.Command{
		Use:   "serve",
		Short: "Start the Hertz control-plane server using standard.NewTransporter",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runServe(cmd.Context(), cfgPath)
		},
	}
	root.AddCommand(serveCmd)

	dbCmd := &cobra.Command{
		Use:   "db",
		Short: "Direct-SQLite maintenance commands",
	}
	dbCmd.AddCommand(&cobra.Command{
		Use:   "migrate",
		Short: "Apply embedded Goose SQL migrations to local SQLite",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := configs.Load(cfgPath)
			if err != nil {
				return err
			}
			pair, err := dal.Open(cmd.Context(), dal.Options{
				Path:               cfg.Database.Path,
				ReaderMaxOpenConns: cfg.Database.ReaderMaxOpenConns,
				BusyTimeoutMS:      cfg.Database.BusyTimeoutMS,
				SlowTxWarn:         cfg.Database.SlowTxWarnThreshold(),
			})
			if err != nil {
				return err
			}
			return pair.Close()
		},
	})
	root.AddCommand(dbCmd)
	return root
}

func runServe(ctx context.Context, cfgPath string) error {
	cfg, err := configs.Load(cfgPath)
	if err != nil {
		return err
	}
	mw.RegisterGoPoolPanicHandler(func(_ context.Context, r any, stack []byte) {
		fmt.Fprintf(os.Stderr, "gopool panic recovered: %v\n%s\n", r, string(stack))
	})
	shutdownTracer, err := tracer.Init(tracer.Config{
		ServiceName:  cfg.Telemetry.ServiceName,
		OTLPEndpoint: cfg.Telemetry.OTLPEndpoint,
	})
	if err != nil {
		return err
	}
	defer func() {
		_ = shutdownTracer(context.WithoutCancel(ctx))
	}()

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

	h := server.Default(
		server.WithHostPorts(cfg.Server.Addr),
		server.WithTransport(standard.NewTransporter),
		server.WithStreamBody(true),
	)
	h.Use(mw.Recovery(), mw.RequestID())
	router.GeneratedRegister(h)

	hub := realtime.NewHub(cfg.Server.SSEHeartbeatInterval())
	h.GET("/healthz", func(_ context.Context, c *app.RequestContext) {
		c.JSON(http.StatusOK, map[string]any{"ok": true, "version": Version})
	})
	h.GET("/v1/events/stream", hub.SSEStreamHandler())
	h.POST("/v1/events/cancel", hub.CancelHandler())
	h.GET("/v1/hosts/bridge", hub.EchoWSHandler())
	h.OnShutdown = append(h.OnShutdown, func(_ context.Context) {
		hub.CancelAllStreams()
	})

	h.Spin()
	return nil
}
