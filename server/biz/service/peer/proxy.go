package peer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// TargetPeerHeader is the HTTP request header set by `ello --target <peer>` so
// the local control-plane server forwards operator read/admin requests over the
// authenticated Transport WebSocket tunnel (working seamlessly across NATed
// zero-inbound peers without sending host tokens over cleartext HTTP).
const TargetPeerHeader = "X-Ello-Target-Peer"

const rpcMethodProxyHTTP = "peer.proxy.http"

// deniedProxyPathPrefixes enumerates host trust, credential, approval, stream,
// connector, host-bridge, and system-configuration control-plane prefixes that
// a remote peer operator proxy MUST NEVER access (preventing self-approval of
// peer_ask cards, stream-ticket minting, trust escalation, device issuance, or
// settings tampering).
var deniedProxyPathPrefixes = []string{
	"/v1/peers",
	"/v1/pairing",
	"/v1/devices",
	"/v1/inbox",
	"/v1/approvals",
	"/v1/settings",
	"/v1/auth",
	"/v1/ws",
	"/v1/events/stream",
	"/v1/hosts",
	"/v1/connectors",
}

type peerProxyHTTPRequest struct {
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    []byte            `json:"body,omitempty"`
}

type peerProxyHTTPResponse struct {
	StatusCode int               `json:"status_code"`
	Headers    map[string]string `json:"headers,omitempty"`
	Body       []byte            `json:"body,omitempty"`
}

// TargetProxyMiddleware intercepts requests carrying X-Ello-Target-Peer:
//   - Rejects requests while draining with 503 common.service_unavailable.
//   - Authenticated RoleAgentRun (ELLO_RUN_TOKEN / ert_*) callers are blocked
//     fail-closed with structured guidance instructing them to use `--on <peer>`
//     so local tracking and automatic wakeup correlation remain intact.
//   - Authenticated host/operator callers (local_admin / ui_client) must hold
//     api:read (GET/HEAD) or api:write (mutating methods) scope before their
//     /v1/* request is forwarded over the live Transport tunnel to the named
//     paired server (fast-failing with 503 host.unavailable when offline).
func (s *Service) TargetProxyMiddleware(verifier middleware.TokenVerifier, drain middleware.DrainChecker) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		targetPeer := strings.TrimSpace(string(c.Request.Header.Peek(TargetPeerHeader)))
		if targetPeer == "" {
			c.Next(ctx)
			return
		}
		method := strings.ToUpper(strings.TrimSpace(string(c.Request.Header.Method())))
		if method == http.MethodOptions {
			c.Next(ctx)
			return
		}
		if drain != nil && drain.IsDraining() {
			middleware.WriteError(ctx, c, errno.ServiceUnavailable.WithMessage("Server is shutting down."))
			return
		}
		if verifier == nil {
			middleware.WriteError(ctx, c, errno.ServiceUnavailable.WithMessage("Authentication verifier is not configured."))
			return
		}

		rawAuth := strings.TrimSpace(string(c.Request.Header.Peek("Authorization")))
		token, ok := extractBearerToken(rawAuth)
		if !ok {
			middleware.WriteError(ctx, c, errno.AuthUnauthenticated.WithMessage("Missing authentication credentials."))
			return
		}
		clientIP := extractHertzClientIP(c)
		principal, err := verifier.VerifyBearerToken(ctx, token, clientIP)
		if err != nil || principal == nil {
			if err != nil {
				middleware.WriteError(ctx, c, err)
			} else {
				middleware.WriteError(ctx, c, errno.AuthUnauthenticated)
			}
			return
		}

		if principal.IsAgentRun() {
			reqPath := string(c.Request.URI().Path())
			middleware.WriteError(ctx, c, errno.AuthHostTokenRequired.
				WithMessage("Agent runs cannot use --target <peer> to bypass local federation tracking; use --on <peer> on ello mail or ello delegate instead.").
				WithDetails(map[string]string{
					"target_peer": targetPeer,
					"path":        reqPath,
					"guidance":    "Replace global '--target " + targetPeer + "' with '--on " + targetPeer + "' on 'ello mail send|ask' or 'ello delegate start|followup|cancel|status', or run 'ello bots list --all-peers'.",
					"next_action": "ello delegate start --on " + targetPeer + " --to <bot> --title <title> --spec <spec>",
				}))
			return
		}
		if !principal.CanManageControlPlane() {
			middleware.WriteError(ctx, c, errno.AuthForbidden.WithMessage("Caller role is not permitted to proxy requests to a paired server."))
			return
		}
		requiredScope := middleware.ScopeAPIWrite
		if method == http.MethodGet || method == http.MethodHead {
			requiredScope = middleware.ScopeAPIRead
		}
		if !principal.HasScope(requiredScope) {
			middleware.WriteError(ctx, c, errno.AuthForbidden.WithMessage("Caller token lacks required scope '"+requiredScope+"' for peer proxy method "+method+"."))
			return
		}

		// Inspect the raw, un-decoded request path so multi-layer percent
		// encoding (%2525...) cannot be silently stripped before validation.
		rawPath := string(c.Request.URI().PathOriginal())
		if rawPath == "" {
			rawPath = string(c.Request.URI().Path())
		}
		pathAndQuery := rawPath
		if qs := string(c.Request.URI().QueryString()); qs != "" {
			pathAndQuery += "?" + qs
		}
		cleanPathAndQuery, pathErr := ValidateProxyPathAndQuery(pathAndQuery)
		if pathErr != nil {
			middleware.WriteError(ctx, c, pathErr)
			return
		}

		peerRow, err := s.ResolvePeer(ctx, targetPeer, false)
		if err != nil {
			middleware.WriteError(ctx, c, err)
			return
		}
		if !s.IsPeerOnline(peerRow) {
			middleware.WriteError(ctx, c, errno.HostUnavailable.
				WithMessage("Paired server '"+peerRow.Name+"' is offline.").
				WithDetails(map[string]string{"peer_id": peerRow.ID, "peer_name": peerRow.Name}))
			return
		}

		fwdHeaders := make(map[string]string, 4)
		for _, hk := range []string{"Content-Type", "Accept", "Idempotency-Key", "If-Match"} {
			if hv := strings.TrimSpace(string(c.Request.Header.Peek(hk))); hv != "" {
				fwdHeaders[hk] = hv
			}
		}

		reqBytes, err := json.Marshal(peerProxyHTTPRequest{
			Method:  method,
			Path:    cleanPathAndQuery,
			Headers: fwdHeaders,
			Body:    c.Request.Body(),
		})
		if err != nil {
			middleware.WriteError(ctx, c, errno.InternalError.WithCause(err))
			return
		}

		rawResp, rpcErr := s.transport.SendRPC(ctx, peerRow.ID, TunnelChannelPeer, rpcMethodProxyHTTP, reqBytes, s.cfg.RPCTimeout)
		if rpcErr != nil {
			middleware.WriteError(ctx, c, rpcErr)
			return
		}
		var proxyResp peerProxyHTTPResponse
		if err := json.Unmarshal(rawResp, &proxyResp); err != nil {
			middleware.WriteError(ctx, c, errno.UpstreamError.WithCause(err).WithMessage("Malformed peer proxy response."))
			return
		}
		contentType := "application/json; charset=utf-8"
		for hk, hv := range proxyResp.Headers {
			if strings.EqualFold(hk, "Content-Type") && strings.TrimSpace(hv) != "" {
				contentType = hv
				continue
			}
			c.Response.Header.Set(hk, hv)
		}
		c.Data(proxyResp.StatusCode, contentType, proxyResp.Body)
		c.Abort()
	}
}

// ValidateProxyPathAndQuery strictly validates an operator proxy target path
// both before and after single-layer percent-decoding, blocking multi-layer
// encoding (%25), residual '%', traversal, dot segments, control characters,
// smuggling, non-/v1/ paths, and all host-trust/auth/stream/approval/settings
// management endpoints. The returned path is canonical and contains zero '%'
// so downstream Hertz decoding is guaranteed to match the validated path
// identically.
func ValidateProxyPathAndQuery(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "\x00\r\n\\#") {
		return "", errno.AuthForbidden.WithMessage("Invalid peer proxy request path.")
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return "", errno.AuthForbidden.WithMessage("Invalid control character in peer proxy request path.")
		}
	}
	rawPathPart := trimmed
	rawQueryPart := ""
	if idx := strings.IndexByte(trimmed, '?'); idx >= 0 {
		rawPathPart = trimmed[:idx]
		rawQueryPart = trimmed[idx+1:]
	}
	lowerRawPath := strings.ToLower(rawPathPart)
	if !strings.HasPrefix(rawPathPart, "/v1/") ||
		strings.Contains(rawPathPart, "//") ||
		strings.Contains(rawPathPart, "..") ||
		strings.Contains(rawPathPart, "/./") ||
		strings.HasSuffix(rawPathPart, "/.") ||
		strings.Contains(lowerRawPath, "%25") ||
		strings.Contains(lowerRawPath, "%2e") ||
		strings.Contains(lowerRawPath, "%2f") ||
		strings.Contains(lowerRawPath, "%5c") ||
		strings.Contains(lowerRawPath, "%00") ||
		strings.Contains(lowerRawPath, "%0a") ||
		strings.Contains(lowerRawPath, "%0d") ||
		strings.Contains(lowerRawPath, "%3f") ||
		strings.Contains(lowerRawPath, "%23") {
		return "", errno.AuthForbidden.WithMessage("Peer operator proxy rejected unsafe or encoded traversal path.")
	}

	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme != "" || parsed.Host != "" || parsed.User != nil || parsed.Fragment != "" {
		return "", errno.AuthForbidden.WithMessage("Peer operator proxy only permits relative /v1/* paths.")
	}
	decodedPath, err := url.PathUnescape(rawPathPart)
	if err != nil {
		return "", errno.AuthForbidden.WithMessage("Peer operator proxy rejected malformed percent-encoded path.")
	}
	// Reject any residual '%', control char, backslash, double slash, or dot
	// segment after single-layer unescaping so downstream routers can never
	// decode a second layer into a blocked control-plane route.
	if strings.ContainsRune(decodedPath, '%') ||
		strings.ContainsAny(decodedPath, "\x00\r\n\\#?") ||
		strings.Contains(decodedPath, "//") ||
		strings.Contains(decodedPath, "..") ||
		!strings.HasPrefix(decodedPath, "/v1/") {
		return "", errno.AuthForbidden.WithMessage("Peer operator proxy rejected unsafe decoded path.")
	}
	for _, r := range decodedPath {
		if r < 0x20 || r == 0x7f {
			return "", errno.AuthForbidden.WithMessage("Peer operator proxy rejected control character in decoded path.")
		}
	}
	for _, seg := range strings.Split(decodedPath, "/") {
		if seg == "." || seg == ".." {
			return "", errno.AuthForbidden.WithMessage("Peer operator proxy rejected dot path segment.")
		}
	}
	cleaned := path.Clean(decodedPath)
	if !strings.HasPrefix(cleaned, "/v1/") || strings.ContainsRune(cleaned, '%') {
		return "", errno.AuthForbidden.WithMessage("Peer operator proxy only permits canonical /v1/* control-plane routes.")
	}
	trimmedDecoded := strings.TrimRight(decodedPath, "/")
	if cleaned != decodedPath && cleaned != trimmedDecoded {
		return "", errno.AuthForbidden.WithMessage("Peer operator proxy rejected non-canonical path.")
	}
	lowerClean := strings.ToLower(cleaned)
	for _, prefix := range deniedProxyPathPrefixes {
		if lowerClean == prefix || strings.HasPrefix(lowerClean, prefix+"/") {
			return "", errno.AuthForbidden.WithMessage("Peer operator proxy is forbidden on host trust, auth, stream, approval, device, connector, and settings endpoints.")
		}
	}
	if rawQueryPart != "" {
		return cleaned + "?" + rawQueryPart, nil
	}
	return cleaned, nil
}

func isAllowedProxyHTTPMethod(method string) bool {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func sanitizeInboundProxyHeaders(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		lower := strings.ToLower(strings.TrimSpace(k))
		if lower == "" {
			continue
		}
		if lower == "authorization" ||
			lower == strings.ToLower(TargetPeerHeader) ||
			lower == "cookie" ||
			lower == "host" ||
			lower == "x-real-ip" ||
			strings.HasPrefix(lower, "x-forwarded-") ||
			strings.HasPrefix(lower, "x-ello-") {
			continue
		}
		out[k] = v
	}
	return out
}

func (s *Service) handleInboundProxyHTTP(
	ctx context.Context,
	peerRow *model.PairedServer,
	raw json.RawMessage,
) (json.RawMessage, error) {
	if s.cfg.LocalProxy == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Local control-plane proxy dispatcher is not configured.")
	}
	if peerRow == nil || peerRow.RevokedAt != nil {
		return nil, errno.AuthForbidden.WithMessage("Paired server is unknown or revoked.")
	}
	// Require explicit host-wide ("*") always_allow trust before permitting
	// remote operator --target proxy execution against local /v1/* routes.
	if !s.hasGlobalAlwaysAllow(ctx, peerRow.Fingerprint) {
		return nil, errno.AuthForbidden.WithMessage(
			"Paired server lacks global always_allow trust required for --target operator proxy; grant with 'ello peer allow <peer> --policy always_allow'.",
		)
	}

	var req peerProxyHTTPRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, errno.InvalidRequest.WithMessage("Malformed peer proxy request.")
	}
	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if !isAllowedProxyHTTPMethod(method) {
		return nil, errno.AuthForbidden.WithMessage("Unsupported HTTP method for peer operator proxy.")
	}
	cleanPath, err := ValidateProxyPathAndQuery(req.Path)
	if err != nil {
		return nil, err
	}
	safeHeaders := sanitizeInboundProxyHeaders(req.Headers)

	status, headers, body, err := s.cfg.LocalProxy(ctx, method, cleanPath, safeHeaders, req.Body)
	if err != nil {
		return nil, err
	}
	out, err := json.Marshal(peerProxyHTTPResponse{
		StatusCode: status,
		Headers:    headers,
		Body:       body,
	})
	if err != nil {
		return nil, err
	}
	return json.RawMessage(out), nil
}

func extractHertzClientIP(c *app.RequestContext) string {
	addr, isUnix, ok := middleware.ExtractRealClientIP(c)
	if isUnix {
		return "127.0.0.1"
	}
	if !ok {
		return "127.0.0.1"
	}
	return addr.String()
}
