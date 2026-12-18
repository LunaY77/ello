package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	hertzapp "github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/network/standard"

	"github.com/LunaY77/ello/server/biz/dal"
	bridgehandler "github.com/LunaY77/ello/server/biz/handler/agentbridge"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	agentbridgerouter "github.com/LunaY77/ello/server/biz/router/agentbridge"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

// MintRunSubprocessEnv mints a single-run token and constructs the isolated
// environment variables passed into external agent CLI subprocesses.
func MintRunSubprocessEnv(
	ctx context.Context,
	pair *dal.DBPair,
	tokens *RunTokenStore,
	internalURL string,
	req scheduler.RunExecRequest,
) (map[string]string, map[string]struct{}, func()) {
	if tokens == nil || req.RunID == "" || req.SessionID == "" || req.BotID == "" {
		return nil, nil, nil
	}
	scope := workitem.InternalCallerScope{
		RunID:     req.RunID,
		SessionID: req.SessionID,
		BotID:     req.BotID,
	}
	if pair != nil {
		if sRow, err := pair.ReaderQuery.Session.WithContext(ctx).
			Where(pair.ReaderQuery.Session.ID.Eq(req.SessionID)).First(); err == nil && sRow != nil {
			scope.ProjectID = sRow.ProjectID
		}
	}
	tok, err := tokens.Issue(scope, DefaultRunTokenTTL)
	if err != nil {
		return nil, nil, nil
	}
	env := map[string]string{
		"ELLO_RUN_TOKEN":    tok,
		"ELLO_RUN_ID":       req.RunID,
		"ELLO_SESSION_ID":   req.SessionID,
		"ELLO_BOT_ID":       req.BotID,
		"ELLO_INTERNAL_URL": internalURL,
	}
	if scope.ProjectID != nil && *scope.ProjectID != "" {
		env["ELLO_PROJECT_ID"] = *scope.ProjectID
	}
	extraPass := map[string]struct{}{"ELLO_RUN_TOKEN": {}}
	cleanup := func() { tokens.Revoke(tok) }
	return env, extraPass, cleanup
}

// InitInternalBridgeListener binds a strictly local-only (loopback TCP or UDS)
// listener for the Internal Agent Bridge.
func InitInternalBridgeListener(rawAddr string) (ln net.Listener, boundAddr, internalURL, unixPath string, err error) {
	addr := strings.TrimSpace(rawAddr)
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	if strings.HasPrefix(addr, "unix://") {
		sockPath := strings.TrimPrefix(addr, "unix://")
		if strings.TrimSpace(sockPath) == "" {
			return nil, "", "", "", errors.New("internal unix socket path must not be empty")
		}
		if mkErr := os.MkdirAll(filepath.Dir(sockPath), 0o700); mkErr != nil {
			return nil, "", "", "", fmt.Errorf("create internal bridge unix socket dir: %w", mkErr)
		}
		_ = os.Remove(sockPath)
		ln, err = net.Listen("unix", sockPath)
		if err != nil {
			return nil, "", "", "", fmt.Errorf("listen internal bridge unix %q: %w", sockPath, err)
		}
		if runtime.GOOS != "windows" {
			_ = os.Chmod(sockPath, 0o600)
		}
		return ln, sockPath, "unix://" + sockPath, sockPath, nil
	}

	host, _, splitErr := net.SplitHostPort(addr)
	if splitErr != nil {
		return nil, "", "", "", fmt.Errorf("invalid internal bridge address %q: %w", addr, splitErr)
	}
	if !isLoopbackBindHost(host) {
		return nil, "", "", "", fmt.Errorf("refusing non-loopback internal bridge listen host %q", host)
	}
	ln, err = net.Listen("tcp", addr)
	if err != nil {
		return nil, "", "", "", fmt.Errorf("listen internal bridge %q: %w", addr, err)
	}
	boundAddr = ln.Addr().String()
	return ln, boundAddr, "http://" + boundAddr, "", nil
}

func isLoopbackBindHost(host string) bool {
	trimmed := strings.TrimSpace(host)
	if strings.EqualFold(trimmed, "localhost") {
		return true
	}
	ip := net.ParseIP(trimmed)
	return ip != nil && ip.IsLoopback()
}

func buildInternalBridgeServer(
	opts Options,
	b *domainBundle,
	drain *DrainState,
	redactor *SecretRedactorAdapter,
	idemStore middleware.IdempotencyStore,
	errWriter io.Writer,
) *server.Hertz {
	bh := bridgehandler.NewHandler(
		b.sessionSvc,
		b.memorySvc,
		b.workItemSvc,
		b.inboxSvc,
		b.askWaiters,
		bridgehandler.WithRedactor(redactor),
		bridgehandler.WithWorkbench(b.workbenchSvc),
		bridgehandler.WithWorktree(b.internalWorktree),
	)

	maxBody := opts.Config.Server.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = middleware.DefaultMaxBodyBytes
	}
	// Security invariant: the Internal Agent Bridge accepts callbacks exclusively
	// from local agent subprocesses over loopback TCP or Unix domain sockets.
	// BindMode: netguard.BindModeLoopback ensures LAN and Tailscale peers are
	// unconditionally rejected even if a socket is ever exposed beyond loopback.
	loopbackOnly := NewNetGuardPeerClassifier(PeerClassifierConfig{
		BindMode: netguard.BindModeLoopback,
		Policy: netguard.SourcePolicy{
			AllowPublic:  false,
			RefusePublic: true,
		},
	})

	ih := server.New(
		server.WithListener(b.internalListener),
		server.WithTransport(standard.NewTransporter),
		server.WithCustomBinder(pack.NewStrictBinder()),
		server.WithExitWaitTime(2*time.Second),
	)
	ih.Use(
		middleware.RecoveryWithHook(func(_ context.Context, _ *hertzapp.RequestContext, r any, stack []byte) {
			msg := redactor.RedactText(fmt.Sprintf("internal bridge panic recovered: %v\n%s\n", r, string(stack)))
			_, _ = io.WriteString(errWriter, msg)
		}),
		middleware.RequestID(),
		middleware.NetworkBoundary(loopbackOnly),
		middleware.BodyLimit(middleware.BodyLimitConfig{DefaultMaxBytes: maxBody}),
	)
	bridgeMWCfg := agentbridgerouter.MiddlewareConfig{
		RunTokens:   b.runTokens,
		Idempotency: idemStore,
	}
	agentbridgerouter.RegisterProtected(ih, bh, bridgeMWCfg)
	mountExtendedInternalRouters(ih, b, drain, redactor, agentbridgerouter.AuthMiddleware(bridgeMWCfg))
	return ih
}
