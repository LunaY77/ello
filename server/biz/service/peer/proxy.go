package peer

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// TargetPeerHeader is the HTTP request header set by `ello --target <peer>` so
// the local control-plane server forwards operator read/admin requests over the
// authenticated PeerTransport WebSocket tunnel (working seamlessly across NATed
// zero-inbound peers without sending host tokens over cleartext HTTP).
const TargetPeerHeader = "X-Ello-Target-Peer"

const rpcMethodProxyHTTP = "peer.proxy.http"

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
//   - Authenticated RoleAgentRun (ELLO_RUN_TOKEN / ert_*) callers are blocked
//     fail-closed with structured guidance instructing them to use `--on <peer>`
//     so local tracking and automatic wakeup correlation remain intact.
//   - Authenticated host/operator callers (local_admin / ui_client) have their
//     /v1/* request forwarded over the live PeerTransport tunnel to the named
//     paired server (fast-failing with 503 host.unavailable when offline).
func (s *Service) TargetProxyMiddleware(verifier middleware.TokenVerifier) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		targetPeer := strings.TrimSpace(string(c.Request.Header.Peek(TargetPeerHeader)))
		if targetPeer == "" {
			c.Next(ctx)
			return
		}
		if strings.EqualFold(string(c.Request.Header.Method()), http.MethodOptions) {
			c.Next(ctx)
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
			path := string(c.Request.URI().Path())
			middleware.WriteError(ctx, c, errno.AuthHostTokenRequired.
				WithMessage("Agent runs cannot use --target <peer> to bypass local federation tracking; use --on <peer> on ello mail or ello delegate instead.").
				WithDetails(map[string]string{
					"target_peer": targetPeer,
					"path":        path,
					"guidance":    "Replace global '--target " + targetPeer + "' with '--on " + targetPeer + "' on 'ello mail send|ask' or 'ello delegate start|followup|cancel|status', or run 'ello bots list --all-peers'.",
					"next_action": "ello delegate start --on " + targetPeer + " --to <bot> --title <title> --spec <spec>",
				}))
			return
		}
		if !principal.CanManageControlPlane() {
			middleware.WriteError(ctx, c, errno.AuthForbidden.WithMessage("Caller role is not permitted to proxy requests to a paired server."))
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

		pathAndQuery := string(c.Request.URI().Path())
		if qs := string(c.Request.URI().QueryString()); qs != "" {
			pathAndQuery += "?" + qs
		}
		fwdHeaders := make(map[string]string, 4)
		for _, hk := range []string{"Content-Type", "Accept", "Idempotency-Key", "If-Match"} {
			if hv := strings.TrimSpace(string(c.Request.Header.Peek(hk))); hv != "" {
				fwdHeaders[hk] = hv
			}
		}

		reqBytes, err := json.Marshal(peerProxyHTTPRequest{
			Method:  strings.ToUpper(string(c.Request.Header.Method())),
			Path:    pathAndQuery,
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

func (s *Service) handleInboundProxyHTTP(ctx context.Context, raw json.RawMessage) (json.RawMessage, error) {
	if s.cfg.LocalProxy == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Local control-plane proxy dispatcher is not configured.")
	}
	var req peerProxyHTTPRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, errno.InvalidRequest.WithMessage("Malformed peer proxy request.")
	}
	path := strings.TrimSpace(req.Path)
	if !strings.HasPrefix(path, "/v1/") || strings.HasPrefix(path, "/v1/peers/") {
		return nil, errno.AuthForbidden.WithMessage("Peer operator proxy only permits /v1/* non-pairing control-plane routes.")
	}
	// Strip any nested X-Ello-Target-Peer header to enforce 1-hop proxy boundary.
	delete(req.Headers, TargetPeerHeader)
	delete(req.Headers, strings.ToLower(TargetPeerHeader))

	status, headers, body, err := s.cfg.LocalProxy(ctx, req.Method, path, req.Headers, req.Body)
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
