// Package peer provides thin Hertz HTTP and WebSocket handlers for mutual
// Ed25519 peer pairing, trust revocation, inbound Bot allowances, cross-peer
// Bot directory aggregation, and the full-duplex WebSocket peer tunnel at
// GET /v1/peers/tunnel.
package peer

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/middleware"
	peermodel "github.com/LunaY77/ello/server/biz/model/public/peer"
	"github.com/LunaY77/ello/server/biz/pack"
	peerrouter "github.com/LunaY77/ello/server/biz/router/peer"
	peersvc "github.com/LunaY77/ello/server/biz/service/peer"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Config configures the Peer HTTP and WebSocket Handler via constructor DI.
type Config struct {
	Service      *peersvc.Service
	Verifier     middleware.TokenVerifier
	DrainChecker middleware.DrainChecker
}

// Handler wires PeerService /v1/peers/* routes and GET /v1/peers/tunnel.
type Handler struct {
	svc          *peersvc.Service
	verifier     middleware.TokenVerifier
	drainChecker middleware.DrainChecker
}

var _ peerrouter.TunnelServiceHandler = (*Handler)(nil)

// NewHandler constructs a thin Peer control-plane Handler.
func NewHandler(cfg Config) *Handler {
	return &Handler{
		svc:          cfg.Service,
		verifier:     cfg.Verifier,
		drainChecker: cfg.DrainChecker,
	}
}

func (h *Handler) isDraining() bool {
	return h != nil && h.drainChecker != nil && h.drainChecker.IsDraining()
}

// CreatePeerInvite handles POST /v1/peers/codes (HTTP 201 Created).
func (h *Handler) CreatePeerInvite(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Peer federation service is not configured."))
		return
	}
	var req peermodel.CreatePeerInviteRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.CreateInvite(ctx, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, resp)
}

// JoinPeer handles POST /v1/peers/join.
func (h *Handler) JoinPeer(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *peermodel.JoinPeerRequest) (*peermodel.JoinPeerResponse, error) {
		if h == nil || h.svc == nil {
			return nil, errno.ServiceUnavailable.WithMessage("Peer federation service is not configured.")
		}
		return h.svc.Join(ctx, req)
	})
}

// ExchangePeer handles POST /v1/peers/exchange.
// Cross-machine unauthenticated pairing-code exchanges proceed via Ed25519
// challenge verification, while any RoleAgentRun (ert_*) caller is explicitly
// blocked with 403 auth.host_token_required.
func (h *Handler) ExchangePeer(ctx context.Context, c *app.RequestContext) {
	if h.isAgentRunCaller(ctx, c) {
		pack.Error(c, errno.AuthHostTokenRequired.WithMessage("Agent runs cannot exchange peer pairing codes."))
		return
	}
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *peermodel.PeerExchangeRequest) (*peermodel.PeerExchangeResponse, error) {
		if h == nil || h.svc == nil {
			return nil, errno.ServiceUnavailable.WithMessage("Peer federation service is not configured.")
		}
		clientIP := "127.0.0.1"
		if addr, isUnix, ok := middleware.ExtractRealClientIP(c); !isUnix && ok {
			clientIP = addr.String()
		}
		return h.svc.Exchange(ctx, req, clientIP)
	})
}

func (h *Handler) isAgentRunCaller(ctx context.Context, c *app.RequestContext) bool {
	if p, ok := middleware.PrincipalFromRequest(c); ok && p != nil && p.IsAgentRun() {
		return true
	}
	rawAuth := strings.TrimSpace(string(c.Request.Header.Peek("Authorization")))
	if rawAuth == "" {
		return false
	}
	scheme, tok, ok := strings.Cut(rawAuth, " ")
	if !ok || !strings.EqualFold(strings.TrimSpace(scheme), "Bearer") {
		return false
	}
	tok = strings.TrimSpace(tok)
	if strings.HasPrefix(tok, "ert_") {
		return true
	}
	if h != nil && h.verifier != nil && tok != "" {
		clientIP := "127.0.0.1"
		if addr, isUnix, ipOK := middleware.ExtractRealClientIP(c); !isUnix && ipOK {
			clientIP = addr.String()
		}
		if principal, err := h.verifier.VerifyBearerToken(ctx, tok, clientIP); err == nil && principal != nil && principal.IsAgentRun() {
			return true
		}
	}
	return false
}

// ListPeers handles GET /v1/peers.
func (h *Handler) ListPeers(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *peermodel.ListPeersRequest) (*peermodel.PeerListResponse, error) {
		if h == nil || h.svc == nil {
			return nil, errno.ServiceUnavailable.WithMessage("Peer federation service is not configured.")
		}
		return h.svc.ListPeers(ctx, req.GetIncludeRevoked())
	})
}

// ListPeerBots handles GET /v1/peers/bots.
func (h *Handler) ListPeerBots(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *peermodel.ListPeerBotsRequest) (*peermodel.PeerBotDirectoryResponse, error) {
		if h == nil || h.svc == nil {
			return nil, errno.ServiceUnavailable.WithMessage("Peer federation service is not configured.")
		}
		return h.svc.ListPeerBots(ctx, req.GetIncludeOffline())
	})
}

// RevokePeer handles DELETE /v1/peers/:peer_id.
func (h *Handler) RevokePeer(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *peermodel.RevokePeerRequest) (*peermodel.RevokePeerResponse, error) {
		if h == nil || h.svc == nil {
			return nil, errno.ServiceUnavailable.WithMessage("Peer federation service is not configured.")
		}
		return h.svc.RevokePeer(ctx, req.GetPeerId())
	})
}

// SetPeerAllowance handles POST /v1/peers/:peer_id/allowances.
func (h *Handler) SetPeerAllowance(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *peermodel.SetPeerAllowanceRequest) (*peermodel.PeerAllowanceResponse, error) {
		if h == nil || h.svc == nil {
			return nil, errno.ServiceUnavailable.WithMessage("Peer federation service is not configured.")
		}
		return h.svc.SetAllowance(ctx, req.GetPeerId(), req.Bot, req.GetPolicy())
	})
}
