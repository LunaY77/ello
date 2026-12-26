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
	"github.com/LunaY77/ello/server/biz/dal/model"
	bridgehandler "github.com/LunaY77/ello/server/biz/handler/agentbridge"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	agentbridgerouter "github.com/LunaY77/ello/server/biz/router/agentbridge"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	sessionprompt "github.com/LunaY77/ello/server/biz/service/session/prompt"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

// MintRunSubprocessEnv mints a single-run token and constructs the isolated
// environment variables passed into external agent CLI subprocesses.
//
// Security invariant: ELLO_URL (loopback public control-plane URL) is injected
// solely so health/discovery checks hit the live server port; ELLO_API_TOKEN
// and local admin credentials are NEVER injected or added to extraPass.
func MintRunSubprocessEnv(
	ctx context.Context,
	pair *dal.DBPair,
	tokens *RunTokenStore,
	internalURL string,
	req scheduler.RunExecRequest,
	publicURLs ...string,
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
			scope.WorktreeID = sRow.WorktreeID
		}
		populateRunSwarmAndDispatchScope(ctx, pair, &scope)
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
	if len(publicURLs) > 0 {
		if pubURL := normalizeLoopbackPublicURL(publicURLs[0]); pubURL != "" {
			env["ELLO_URL"] = pubURL
		}
	}
	if scope.ProjectID != nil && *scope.ProjectID != "" {
		env["ELLO_PROJECT_ID"] = *scope.ProjectID
	}
	if scope.SwarmID != nil && *scope.SwarmID != "" {
		env["ELLO_SWARM_ID"] = *scope.SwarmID
	}
	if scope.DispatchID != nil && *scope.DispatchID != "" {
		env["ELLO_DISPATCH_ID"] = *scope.DispatchID
	}
	if strings.TrimSpace(req.ScratchDir) != "" {
		env["ELLO_CHAT_SCRATCH_DIR"] = strings.TrimSpace(req.ScratchDir)
	}
	if cliPath, ok := resolveBundledElloCLI(os.Getenv, os.Executable, runtime.GOOS); ok {
		applyBundledElloCLIEnv(env, cliPath, os.Environ(), runtime.GOOS)
	}
	extraPass := map[string]struct{}{"ELLO_RUN_TOKEN": {}}
	if tp, ts := tracer.InjectTraceHeaders(ctx); tp != "" {
		env["TRACEPARENT"] = tp
		extraPass["TRACEPARENT"] = struct{}{}
		if ts != "" {
			env["TRACESTATE"] = ts
			extraPass["TRACESTATE"] = struct{}{}
		}
	}
	cleanup := func() { tokens.Revoke(tok) }
	return env, extraPass, cleanup
}

func populateRunSwarmAndDispatchScope(ctx context.Context, pair *dal.DBPair, scope *workitem.InternalCallerScope) {
	if pair == nil || scope == nil {
		return
	}
	var dispRow *model.SwarmDispatch
	if runRow, err := pair.ReaderQuery.Run.WithContext(ctx).
		Select(pair.ReaderQuery.Run.DispatchID).
		Where(pair.ReaderQuery.Run.ID.Eq(scope.RunID)).
		First(); err == nil && runRow != nil && runRow.DispatchID != nil && strings.TrimSpace(*runRow.DispatchID) != "" {
		dispID := strings.TrimSpace(*runRow.DispatchID)
		if d, dErr := pair.ReaderQuery.SwarmDispatch.WithContext(ctx).
			Where(pair.ReaderQuery.SwarmDispatch.ID.Eq(dispID)).
			First(); dErr == nil && d != nil {
			dispRow = d
		}
	}
	if dispRow == nil {
		var candidates []*model.SwarmDispatch
		if err := pair.ReaderDB.WithContext(ctx).
			Table("swarm_dispatches").
			Joins("JOIN swarm_tasks ON swarm_tasks.id = swarm_dispatches.task_id AND swarm_tasks.active_dispatch_id = swarm_dispatches.id").
			Where("swarm_dispatches.session_id = ? AND swarm_dispatches.status = ?", scope.SessionID, "running").
			Order("swarm_dispatches.started_at DESC, swarm_dispatches.id DESC").
			Limit(1).
			Find(&candidates).Error; err == nil && len(candidates) > 0 {
			dispRow = candidates[0]
		}
	}
	if dispRow != nil {
		dID := dispRow.ID
		scope.DispatchID = &dID
		if taskRow, err := pair.ReaderQuery.SwarmTask.WithContext(ctx).
			Select(pair.ReaderQuery.SwarmTask.SwarmID).
			Where(pair.ReaderQuery.SwarmTask.ID.Eq(dispRow.TaskID)).
			First(); err == nil && taskRow != nil && strings.TrimSpace(taskRow.SwarmID) != "" {
			swID := strings.TrimSpace(taskRow.SwarmID)
			scope.SwarmID = &swID
		}
	}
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

func resolveBundledSkillPath(dataDir string) string {
	if envPath := strings.TrimSpace(os.Getenv("ELLO_BUNDLED_SKILL_PATH")); envPath != "" {
		if abs, err := filepath.Abs(envPath); err == nil {
			if fi, statErr := os.Stat(abs); statErr == nil && fi.Mode().IsRegular() {
				return abs
			}
		}
	}
	cand := sessionprompt.BundledSkillPath(dataDir)
	if cand == "" || cand == sessionprompt.FallbackBundledSkillPath {
		return ""
	}
	if fi, statErr := os.Lstat(cand); statErr == nil && fi.Mode().IsRegular() {
		return cand
	}
	return ""
}

func buildInternalBridgeServer(
	opts Options,
	pair *dal.DBPair,
	b *domainBundle,
	drain *DrainState,
	redactor *SecretRedactorAdapter,
	idemStore middleware.IdempotencyStore,
	errWriter io.Writer,
) *server.Hertz {
	wtPathResolver := func(ctx context.Context, worktreeID string) (string, error) {
		if pair == nil || strings.TrimSpace(worktreeID) == "" {
			return "", nil
		}
		row, err := pair.ReaderQuery.Worktree.WithContext(ctx).
			Select(pair.ReaderQuery.Worktree.Path).
			Where(pair.ReaderQuery.Worktree.ID.Eq(worktreeID)).
			First()
		if err != nil || row == nil {
			return "", err
		}
		return row.Path, nil
	}
	bh := bridgehandler.NewHandler(
		b.sessionSvc,
		b.memorySvc,
		b.workItemSvc,
		b.inboxSvc,
		b.askWaiters,
		bridgehandler.WithBots(b.botSvc),
		bridgehandler.WithSessions(b.sessionSvc),
		bridgehandler.WithWorktreePathResolver(wtPathResolver),
		bridgehandler.WithPublicURLProvider(b.getPublicURL),
		bridgehandler.WithBundledSkillPath(resolveBundledSkillPath(b.dataDir)),
		bridgehandler.WithRedactor(redactor),
		bridgehandler.WithWorkbench(b.workbenchSvc),
		bridgehandler.WithWorktree(b.internalWorktree),
		bridgehandler.WithSlotReleaser(b.slotCoord),
	)

	maxBody := opts.Config.Server.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = middleware.DefaultMaxBodyBytes
	}
	// Security invariant: the Internal Agent Bridge accepts callbacks exclusively
	// from local agent subprocesses over loopback TCP or Unix domain sockets,
	// rejecting LAN, Tailscale, and public transport peers even if exposed.
	otelOpt, otelMw := middleware.NewOTelTracing()
	ih := server.New(
		server.WithListener(b.internalListener),
		server.WithTransport(standard.NewTransporter),
		server.WithCustomBinder(pack.NewStrictBinder()),
		server.WithHandleMethodNotAllowed(true),
		server.WithExitWaitTime(2*time.Second),
		otelOpt,
	)
	ih.Use(
		middleware.RecoveryWithHook(func(_ context.Context, _ *hertzapp.RequestContext, r any, stack []byte) {
			msg := redactor.RedactText(fmt.Sprintf("internal bridge panic recovered: %v\n%s\n", r, string(stack)))
			_, _ = io.WriteString(errWriter, msg)
		}),
		middleware.RequestID(),
		otelMw,
		requireInternalLoopbackPeer(),
		middleware.BodyLimit(middleware.BodyLimitConfig{DefaultMaxBytes: maxBody}),
	)
	bridgeMWCfg := agentbridgerouter.MiddlewareConfig{
		RunTokens:   b.runTokens,
		Idempotency: idemStore,
	}
	agentbridgerouter.RegisterProtected(ih, bh, bridgeMWCfg)
	mountExtendedInternalRouters(ih, pair, b, drain, redactor, agentbridgerouter.AuthMiddleware(bridgeMWCfg))
	registerJSONRouteErrorHandlers(ih)
	return ih
}

// requireInternalLoopbackPeer rejects requests to the Internal Agent Bridge
// whose transport peer is neither loopback (127.0.0.1 / ::1) nor a Unix domain
// socket, strictly ignoring spoofable proxy headers.
func requireInternalLoopbackPeer() hertzapp.HandlerFunc {
	return func(ctx context.Context, c *hertzapp.RequestContext) {
		if !middleware.IsLoopbackOrUnixPeer(c) {
			middleware.WriteError(c, errno.Forbidden.
				WithMessage("Internal Agent Bridge only accepts loopback or Unix domain socket connections.").
				WithDetails(map[string]string{"reason": "internal_bridge_loopback_required"}))
			return
		}
		c.Next(ctx)
	}
}
