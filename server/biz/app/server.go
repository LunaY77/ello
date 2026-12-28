package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	hertzapp "github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	hertzconfig "github.com/cloudwego/hertz/pkg/common/config"
	"github.com/cloudwego/hertz/pkg/network/standard"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	authhandler "github.com/LunaY77/ello/server/biz/handler/auth"
	bothandler "github.com/LunaY77/ello/server/biz/handler/bot"
	harnesshandler "github.com/LunaY77/ello/server/biz/handler/harness"
	hbhandler "github.com/LunaY77/ello/server/biz/handler/hostbridge"
	"github.com/LunaY77/ello/server/biz/handler/realtime"
	workspacehandler "github.com/LunaY77/ello/server/biz/handler/workspace"
	wsrthandler "github.com/LunaY77/ello/server/biz/handler/workspacert"
	"github.com/LunaY77/ello/server/biz/middleware"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	"github.com/LunaY77/ello/server/biz/pack"
	authrouter "github.com/LunaY77/ello/server/biz/router/auth"
	botrouter "github.com/LunaY77/ello/server/biz/router/bot"
	harnessrouter "github.com/LunaY77/ello/server/biz/router/harness"
	sessionrouter "github.com/LunaY77/ello/server/biz/router/session"
	workspacerouter "github.com/LunaY77/ello/server/biz/router/workspace"
	wsrtrouter "github.com/LunaY77/ello/server/biz/router/workspacert"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	wsCloseForbidden     = 4403
	defaultReadyWaitTime = 5 * time.Second
)

type healthzResponse struct {
	OK            bool   `json:"ok"`
	Version       string `json:"version"`
	DesktopOnline bool   `json:"desktop_online"`
}

func buildPublicServer(
	opts Options,
	version string,
	ln net.Listener,
	pair *dal.DBPair,
	redactor *SecretRedactorAdapter,
	deviceSvc *authsvc.DeviceAuthService,
	settingsSvc *authsvc.SettingsService,
	eventsSvc *authsvc.EventsService,
	bootstrapSvc *authsvc.BootstrapService,
	domains *domainBundle,
	hub *realtime.Hub,
	wsTracker *wsShutdownTracker,
	drain *DrainState,
	idemStore middleware.IdempotencyStore,
	errWriter io.Writer,
) *server.Hertz {
	if domains != nil && ln != nil {
		domains.setPublicURL("http://" + ln.Addr().String())
	}
	warnIfNonLoopbackListen(ln, errWriter)

	maxBody := opts.Config.Server.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = middleware.DefaultMaxBodyBytes
	}

	otelOpt, otelMw := middleware.NewOTelTracing()
	hertzOpts := []hertzconfig.Option{
		server.WithListener(ln),
		server.WithTransport(standard.NewTransporter),
		server.WithCustomBinder(pack.NewStrictBinder()),
		server.WithHandleMethodNotAllowed(true),
		server.WithStreamBody(true),
		server.WithExitWaitTime(2 * time.Second),
		otelOpt,
	}
	// Wire ServerConfig.ReadTimeoutMS to bound slow request headers/bodies
	// without interfering with SSE response streaming or hijacked WebSockets
	// (Hertz resets conn read timeout to 0 on hijack and only applies
	// ReadTimeout while reading incoming HTTP requests).
	if opts.Config.Server.ReadTimeoutMS > 0 {
		hertzOpts = append(hertzOpts, server.WithReadTimeout(time.Duration(opts.Config.Server.ReadTimeoutMS)*time.Millisecond))
	}
	h := server.New(hertzOpts...)
	h.Use(
		middleware.RequestID(),
		otelMw,
		middleware.TraceID(),
		middleware.RecoveryWithHook(func(_ context.Context, _ *hertzapp.RequestContext, r any, stack []byte) {
			msg := redactor.RedactText(fmt.Sprintf("http panic recovered: %v\n%s\n", r, string(stack)))
			_, _ = io.WriteString(errWriter, msg)
		}),
		loopbackCORSMiddleware(),
		middleware.BodyLimit(middleware.BodyLimitConfig{
			DefaultMaxBytes: maxBody,
			RouteOverrides: []middleware.RouteBodyLimit{
				hbhandler.ArtifactBodyLimitOverride(),
			},
		}),
	)

	var runTokens *RunTokenStore
	if domains != nil {
		runTokens = domains.runTokens
	}
	verifier := newCompositeTokenVerifier(deviceSvc, runTokens)
	if domains != nil && domains.peerSvc != nil {
		h.Use(domains.peerSvc.TargetProxyMiddleware(verifier, drain))
	}

	mountPublicDomainRouters(h, pair, verifier, deviceSvc, settingsSvc, eventsSvc, bootstrapSvc, domains, hub, drain, idemStore, redactor)

	h.GET("/healthz", func(_ context.Context, c *hertzapp.RequestContext) {
		desktopOnline := hub != nil && hub.ActiveGUISubscriberCount() > 0
		pack.OK(c, healthzResponse{OK: true, Version: version, DesktopOnline: desktopOnline})
	})
	h.POST(
		"/v1/events/cancel",
		middleware.Auth(verifier),
		middleware.RequireRole(middleware.RoleLocalAdmin, middleware.RoleUIClient),
		middleware.RequireScope(middleware.ScopeAPIWrite),
		hub.CancelHandler(),
	)
	h.GET("/v1/ws", wrapTrackedWSHandler(hub, wsTracker, makeWSAuthenticator(verifier, "events", false)))
	registerJSONRouteErrorHandlers(h)
	return h
}

func mountPublicDomainRouters(
	h *server.Hertz,
	pair *dal.DBPair,
	verifier middleware.TokenVerifier,
	deviceSvc *authsvc.DeviceAuthService,
	settingsSvc *authsvc.SettingsService,
	eventsSvc *authsvc.EventsService,
	bootstrapSvc *authsvc.BootstrapService,
	domains *domainBundle,
	hub *realtime.Hub,
	drain *DrainState,
	idemStore middleware.IdempotencyStore,
	redactor *SecretRedactorAdapter,
) {
	// Mount all 10 unified control-plane domains via explicit constructor
	// injection, declarative (ello.auth.route_auth) RBAC + Scope middleware,
	// and a single shared Idempotency middleware instance across route groups.
	authHandler := authhandler.NewHandler(
		deviceSvc,
		settingsSvc,
		eventsSvc,
		bootstrapSvc,
		hub,
		authhandler.WithWhoAmIContext(
			makeWhoAmIAgentResolver(domains),
			domains.getPublicURL,
			resolveBundledSkillPath(domains.dataDir),
		),
	)
	mwCfg := middleware.NewRouteMiddlewareConfig(verifier, drain, idemStore)
	authrouter.RegisterProtected(h, authHandler, mwCfg)
	wsHandler := workspacehandler.NewHandler(
		domains.dirBrowser,
		domains.workspaceSvc,
		domains.prSvc,
		workspacehandler.WithInternalWorktrees(domains.internalWorktree),
	)
	workspacerouter.RegisterProtected(h, wsHandler, mwCfg)
	wsrtHandler := wsrthandler.NewHandler(
		domains.codeComments, domains.fileSvc, domains.searchSvc, domains.terminalSvc, domains.portScanner, domains.workbenchSvc,
	)
	wsrtrouter.RegisterProtected(h, wsrtHandler, mwCfg)
	hHandler := harnesshandler.NewHandler(
		domains.harnessRegistry,
		harnesshandler.WithSkillService(domains.skillSvc),
		harnesshandler.WithObservabilityService(domains.observabilitySvc),
	)
	harnessrouter.RegisterProtected(h, hHandler, mwCfg)
	botHandler := bothandler.NewHandler(
		domains.botSvc,
		domains.folderSvc,
		domains.memorySvc,
		domains.workItemSvc,
		domains.inboxSvc,
		domains.askWaiters,
		bothandler.WithBotOfferResolver(domains.sessionSvc),
		bothandler.WithPeerAskResolver(domains.peerSvc),
		bothandler.WithSlotReleaser(domains.slotCoord),
		bothandler.WithProjectVisibility(domains.isAgentProjectVisible),
		bothandler.WithSecretRedactor(redactor.Redactor()),
	)
	botrouter.RegisterProtected(h, botHandler, mwCfg)
	sessionrouter.RegisterProtected(h, domains.sessionHandler, mwCfg)
	domains.ptyWSGateway = realtime.NewPTYWSGateway(realtime.PTYWSGatewayConfig{
		Hub: hub,
		LookupSession: func(terminalID string) (realtime.PTYSessionHandle, error) {
			return domains.terminalSvc.GetManagedTerminal(terminalID)
		},
		Authenticator: makePTYWSAuthenticator(verifier),
	})
	h.GET("/v1/terminals/:tid/ws", domains.ptyWSGateway.HertzHandler())
	mountExtendedPublicRouters(h, pair, verifier, domains, drain, mwCfg, redactor)
}

func makeWhoAmIAgentResolver(domains *domainBundle) authhandler.WhoAmIAgentContextResolver {
	return func(ctx context.Context, scope *middleware.AgentScope) (*authmodel.WhoAmIBotSummary, *authmodel.WhoAmISessionSummary, error) {
		if domains == nil || scope == nil {
			return nil, nil, nil
		}
		var botView *authmodel.WhoAmIBotSummary
		if domains.botSvc != nil && strings.TrimSpace(scope.BotID) != "" {
			b, err := domains.botSvc.GetDetail(ctx, scope.BotID)
			if err != nil {
				return nil, nil, err
			}
			botView = &authmodel.WhoAmIBotSummary{
				Id:                    b.ID,
				Name:                  b.Name,
				Role:                  b.Role,
				DefaultHarnessId:      b.DefaultHarnessID,
				DefaultModel:          b.DefaultModel,
				DefaultPermissionMode: b.DefaultPermissionMode,
			}
		}
		var sessView *authmodel.WhoAmISessionSummary
		if domains.sessionSvc != nil && strings.TrimSpace(scope.SessionID) != "" {
			s, err := domains.sessionSvc.GetSession(ctx, scope.SessionID)
			if err != nil {
				return nil, nil, err
			}
			sessView = &authmodel.WhoAmISessionSummary{
				Id:           s.ID,
				Kind:         string(s.SessionKind),
				Title:        s.Title,
				ProjectId:    s.ProjectID,
				WorktreeId:   s.WorktreeID,
				WorktreePath: s.WorktreePath,
				Branch:       s.Branch,
			}
		}
		return botView, sessView, nil
	}
}

func makeHubPublisher(
	hub *realtime.Hub,
	revNotifier *multiRevocationNotifier,
	redactor *SecretRedactorAdapter,
) func(*model.ChangeEvent) {
	return func(row *model.ChangeEvent) {
		if row == nil {
			return
		}
		if row.Entity == "device" && row.Action == dal.ChangeActionDeleted && row.EntityID != "" {
			if revNotifier != nil {
				revNotifier.KickDevice(row.EntityID, constants.WSCloseDeviceRevoked, "Device revoked")
			} else {
				hub.KickDevice(row.EntityID, constants.WSCloseDeviceRevoked, "Device revoked")
			}
		}
		payload := decodePatchPayload(row.PatchJSON)
		payload["db_seq"] = row.Seq
		scrubbed := redactor.RedactMap(payload)
		scope := decodeScopeStringMap(row.ScopeJSON)
		eventName := resolveGlobalSSEEventName(row.Entity, row.Action)
		hub.Bus().PublishNamed(eventName, row.Entity, row.EntityID, row.Action, row.Revision, scrubbed, scope, row.Seq)
	}
}

func decodeScopeStringMap(raw string) map[string]string {
	out := make(map[string]string)
	if strings.TrimSpace(raw) == "" || raw == "{}" {
		return out
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		return out
	}
	for k, v := range fields {
		var s string
		if err := json.Unmarshal(v, &s); err == nil {
			out[k] = s
		}
	}
	return out
}

// decodePatchPayload parses a ChangeEvent PatchJSON object while preserving
// native JSON types (strings, booleans, int64/uint64/float64 numbers, arrays,
// and nested objects) and dropping explicit null keys so Global SSE payloads
// keep exact structured types across downstream secret redaction.
func decodePatchPayload(raw *string) map[string]any {
	out := make(map[string]any)
	if raw == nil {
		return out
	}
	trimmed := strings.TrimSpace(*raw)
	if trimmed == "" || trimmed == "{}" {
		return out
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil || out == nil {
		return make(map[string]any)
	}
	maps.DeleteFunc(out, func(_ string, v any) bool { return v == nil })
	for k, v := range out {
		out[k] = normalizeJSONValue(v)
	}
	return out
}

// normalizeJSONValue converts json.Number tokens into native int64/uint64/float64
// primitives recursively so SecretRedactor treats numbers as native scalars
// instead of stringifying custom string-backed types.
func normalizeJSONValue(v any) any {
	switch tv := v.(type) {
	case json.Number:
		raw := string(tv)
		if !strings.ContainsAny(raw, ".eE") {
			if i, err := tv.Int64(); err == nil {
				return i
			}
			if u, err := strconv.ParseUint(raw, 10, 64); err == nil {
				return u
			}
		}
		if f, err := tv.Float64(); err == nil {
			return f
		}
		return raw
	case map[string]any:
		for k, elem := range tv {
			tv[k] = normalizeJSONValue(elem)
		}
		return tv
	case []any:
		for i, elem := range tv {
			tv[i] = normalizeJSONValue(elem)
		}
		return tv
	default:
		return v
	}
}

func resolveGlobalSSEEventName(entity, action string) string {
	switch entity {
	case "device":
		switch action {
		case dal.ChangeActionCreated:
			return "device.created"
		case dal.ChangeActionDeleted:
			return "device.revoked"
		default:
			return "device.updated"
		}
	case "swarm_task":
		return "swarm.task_updated"
	case "swarm_dispatch":
		return "swarm.dispatch_updated"
	case "bot_message":
		if action == dal.ChangeActionCreated {
			return "bot.message_created"
		}
		return "bot.message_consumed"
	default:
		return "entity.changed"
	}
}

func makeWSAuthenticator(verifier middleware.TokenVerifier, channel string, requireHostBridge bool) realtime.WSAuthenticator {
	return func(r *http.Request) (string, int, string) {
		principal, err := authenticateWSRequest(r, verifier, channel)
		if err != nil {
			if errors.Is(err, errno.AuthForbidden) {
				return "", wsCloseForbidden, "Forbidden"
			}
			return "", constants.WSCloseDeviceRevoked, "Unauthorized"
		}
		if principal == nil {
			return "", constants.WSCloseDeviceRevoked, "Unauthorized"
		}
		if requireHostBridge && !principal.CanConnectHostBridge() {
			return "", wsCloseForbidden, "Forbidden"
		}
		if !requireHostBridge && !principal.CanManageControlPlane() {
			return "", wsCloseForbidden, "Forbidden"
		}
		return principal.DeviceID, constants.WSCloseNormal, ""
	}
}

func makePTYWSAuthenticator(verifier middleware.TokenVerifier) realtime.PTYWSAuthenticator {
	return func(r *http.Request) realtime.PTYWSAuthResult {
		principal, err := authenticateWSRequest(r, verifier, "terminal")
		if err != nil {
			if errors.Is(err, errno.AuthForbidden) {
				return realtime.PTYWSAuthResult{CloseCode: wsCloseForbidden, Reason: "Forbidden"}
			}
			return realtime.PTYWSAuthResult{CloseCode: constants.WSCloseDeviceRevoked, Reason: "Unauthorized"}
		}
		if principal == nil {
			return realtime.PTYWSAuthResult{CloseCode: constants.WSCloseDeviceRevoked, Reason: "Unauthorized"}
		}
		if !principal.CanManageControlPlane() {
			return realtime.PTYWSAuthResult{CloseCode: wsCloseForbidden, Reason: "Forbidden"}
		}
		return realtime.PTYWSAuthResult{
			DeviceID:  principal.DeviceID,
			Role:      string(principal.Role),
			CloseCode: constants.WSCloseNormal,
		}
	}
}

func authenticateWSRequest(r *http.Request, verifier middleware.TokenVerifier, channel string) (*middleware.Principal, error) {
	if rawAuth := strings.TrimSpace(r.Header.Get("Authorization")); rawAuth != "" {
		parts := strings.SplitN(rawAuth, " ", 2)
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || strings.TrimSpace(parts[1]) == "" {
			return nil, errors.New("invalid authorization header")
		}
		return verifier.VerifyBearerToken(r.Context(), strings.TrimSpace(parts[1]), extractHTTPPeerIP(r.RemoteAddr))
	}
	if ticket := strings.TrimSpace(r.URL.Query().Get("ticket")); ticket != "" {
		return verifier.VerifyStreamTicket(r.Context(), ticket, channel)
	}
	return nil, errors.New("missing credentials")
}

func extractHTTPPeerIP(remoteAddr string) string {
	if host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr)); err == nil && host != "" {
		return host
	}
	if trimmed := strings.TrimSpace(remoteAddr); trimmed != "" {
		return trimmed
	}
	return "127.0.0.1"
}

// warnIfNonLoopbackListen emits a single structured startup warning when the
// public HTTP listener binds beyond local loopback (127.0.0.1 / ::1) or Unix
// domain sockets. It never logs credentials or token values.
func warnIfNonLoopbackListen(ln net.Listener, errWriter io.Writer) {
	if ln == nil {
		return
	}
	addr := ln.Addr()
	if addr == nil || isLoopbackOrUnixListenAddr(addr) {
		return
	}
	const warnMsg = "public HTTP listener is bound to a non-loopback address; ensure a host firewall or TLS reverse proxy is in place; all protected endpoints enforce Bearer token authentication"
	if errWriter != nil {
		logger := slog.New(slog.NewTextHandler(errWriter, &slog.HandlerOptions{Level: slog.LevelWarn}))
		logger.Warn(warnMsg,
			"event", "non_loopback_listen_warning",
			"listen_addr", addr.String(),
			"network", addr.Network(),
		)
		return
	}
	slog.Warn(warnMsg,
		"event", "non_loopback_listen_warning",
		"listen_addr", addr.String(),
		"network", addr.Network(),
	)
}

func isLoopbackOrUnixListenAddr(addr net.Addr) bool {
	if addr == nil {
		return false
	}
	if unixAddr, ok := addr.(*net.UnixAddr); ok {
		return unixAddr != nil
	}
	netName := strings.ToLower(strings.TrimSpace(addr.Network()))
	if netName == "unix" || netName == "unixpacket" {
		return true
	}
	if tcpAddr, ok := addr.(*net.TCPAddr); ok {
		if tcpAddr == nil {
			return false
		}
		if parsed, valid := netip.AddrFromSlice(tcpAddr.IP); valid {
			return parsed.Unmap().IsLoopback()
		}
		return false
	}
	raw := strings.TrimSpace(addr.String())
	if raw == "" {
		return false
	}
	if host, _, err := net.SplitHostPort(raw); err == nil {
		raw = host
	}
	raw = strings.TrimPrefix(raw, "[")
	raw = strings.TrimSuffix(raw, "]")
	if idx := strings.IndexByte(raw, '%'); idx >= 0 {
		raw = raw[:idx]
	}
	if strings.EqualFold(raw, "localhost") {
		return true
	}
	parsed, err := netip.ParseAddr(raw)
	if err != nil {
		return false
	}
	return parsed.Unmap().IsLoopback()
}
