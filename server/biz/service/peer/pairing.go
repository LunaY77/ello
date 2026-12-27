package peer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	peermodel "github.com/LunaY77/ello/server/biz/model/public/peer"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/logger"
	"github.com/LunaY77/ello/server/pkg/netguard"
	"github.com/LunaY77/ello/server/pkg/pairing"
)

const (
	rolePairedServer = "paired_server"

	policyAlwaysAllow = "always_allow"
	policyAsk         = "ask"
	policyDeny        = "deny"

	statusOnline  = "online"
	statusOffline = "offline"
	statusRevoked = "revoked"

	freshnessLive         = "live"
	freshnessCached       = "cached"
	freshnessUnverifiable = "unverifiable"
)

// CreateInvite generates a one-time paired_server pairing code and returns an
// ello://pair?v=1&...&r=p URI embedding an explicit endpoint or an auto-probed
// local Tailscale (100.64.0.0/10) / LAN address.
func (s *Service) CreateInvite(
	ctx context.Context,
	req *peermodel.CreatePeerInviteRequest,
) (*peermodel.PeerInviteResponse, error) {
	var ttl int32 = 300
	if req != nil && req.TtlSeconds != nil {
		ttl = *req.TtlSeconds
		if ttl < 60 || ttl > 900 {
			return nil, errno.ValidationError.WithMessage("ttl_seconds must be between 60 and 900.")
		}
	}
	hint := "direct"
	if req != nil && req.TransportHint != nil && strings.TrimSpace(*req.TransportHint) != "" {
		hint = strings.TrimSpace(*req.TransportHint)
		if !pairing.IsValidTransportHint(hint) {
			return nil, errno.ValidationError.WithMessage("transport_hint must be 'direct' or 'relay'.")
		}
	}
	var labelPtr *string
	if req != nil && req.Label != nil && strings.TrimSpace(*req.Label) != "" {
		cleaned, err := authsvc.ValidateDeviceName(*req.Label)
		if err != nil {
			return nil, err
		}
		labelPtr = &cleaned
	}

	endpoint, err := s.resolveInviteEndpoint(req.GetEndpoint())
	if err != nil {
		return nil, err
	}
	identity, err := s.ensureIdentity()
	if err != nil {
		return nil, err
	}

	code, err := GenerateChallenge128()
	if err != nil {
		return nil, err
	}
	now := s.nowFunc()
	pairID, err := constants.NewPrefixedIDAt(constants.PrefixPairingSession, now)
	if err != nil {
		return nil, err
	}
	expiresAt := now.Add(time.Duration(ttl) * time.Second)
	expiresISO := dal.FormatISO(expiresAt)

	uri, err := pairing.FormatURI(endpoint, code, identity.ServerFingerprint, rolePairedServer, expiresAt.Unix(), hint)
	if err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid peer invite parameters: %v", err))
	}
	// ParseURI enforces all anti-smuggling and public cleartext HTTP blocks.
	if _, err := pairing.ParseURI(uri); err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid peer invite endpoint: %v", err))
	}

	row := &model.PairingSession{
		ID:            pairID,
		CodeHash:      pairing.ComputeCodeHash(code),
		Role:          rolePairedServer,
		Label:         labelPtr,
		ScopesJSON:    `["peer:tunnel"]`,
		TransportHint: hint,
		ExpiresAt:     expiresISO,
		CreatedAt:     dal.FormatISO(now),
	}
	if err := s.db.PairingSessions().Create(ctx, row); err != nil {
		return nil, err
	}

	return &peermodel.PeerInviteResponse{
		PairId:        pairID,
		Uri:           uri,
		CodePreview:   pairing.FormatCodePreview(code),
		Role:          rolePairedServer,
		Label:         labelPtr,
		Endpoint:      endpoint,
		TransportHint: hint,
		ExpiresAt:     expiresISO,
	}, nil
}

func (s *Service) resolveInviteEndpoint(explicit string) (string, error) {
	port := constants.DefaultListenPort
	if s.cfg.ListenPortProvider != nil {
		if p := s.cfg.ListenPortProvider(); p > 0 {
			port = p
		}
	}
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		norm := pairing.NormalizeEndpoint(trimmed, "", port)
		if err := validateOptionalPeerEndpoint(norm); err != nil {
			return "", err
		}
		return norm, nil
	}
	if s.cfg.AdvertiseEndpointProvider != nil {
		if configured := strings.TrimSpace(s.cfg.AdvertiseEndpointProvider()); configured != "" {
			u, err := url.Parse(configured)
			if err == nil && u.Hostname() != "" && !isLoopbackHostname(u.Hostname()) {
				return strings.TrimRight(configured, "/"), nil
			}
		}
	}
	detectedIP := netguard.DetectPreferredAdvertiseIP()
	return pairing.NormalizeEndpoint("", detectedIP, port), nil
}

func isLoopbackHostname(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" {
		return true
	}
	addr, ok := netguard.NormalizeIP(h)
	return ok && netguard.IsLoopback(addr)
}

func validateOptionalPeerEndpoint(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errno.ValidationError.WithMessage("Invalid peer endpoint URL.")
	}
	if u.Path != "" && u.Path != "/" {
		return errno.ValidationError.WithMessage("Peer endpoint URL must not include a non-root path.")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return errno.ValidationError.WithMessage("Peer endpoint scheme must be http or https.")
	}
	if scheme == "http" {
		host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		allowed := host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".ts.net")
		if !allowed {
			if addr, ok := netguard.NormalizeIP(host); ok {
				allowed = netguard.IsLoopback(addr) || netguard.IsLAN(addr) || netguard.IsTailscale(addr)
			}
		}
		if !allowed {
			return errno.ValidationError.WithMessage("Public cleartext HTTP peer endpoint is forbidden.")
		}
	}
	return nil
}

// Join executes the initiator side of mutual Ed25519 peer pairing against the
// remote server advertised in an ello://pair?v=1&...&r=p URI, persists the
// verified PairedServer (plus optional --trust default always_allow rule), and
// activates the outbound full-duplex WebSocket tunnel.
func (s *Service) Join(
	ctx context.Context,
	req *peermodel.JoinPeerRequest,
) (*peermodel.JoinPeerResponse, error) {
	if req == nil || strings.TrimSpace(req.GetUri()) == "" {
		return nil, errno.ValidationError.WithMessage("uri is required.")
	}
	parsed, err := pairing.ParseURI(req.GetUri())
	if err != nil {
		return nil, errno.AuthPairingInvalid.WithMessage(fmt.Sprintf("Invalid peer pairing URI: %v", err))
	}
	if parsed.Role != rolePairedServer {
		return nil, errno.ValidationError.WithMessage(
			fmt.Sprintf("Pairing URI has role %q; expected %q (r=p).", parsed.Role, rolePairedServer),
		)
	}
	now := s.nowFunc()
	if parsed.ExpiresUnix <= now.Unix() {
		return nil, errno.AuthPairingInvalid.WithMessage("Peer pairing URI has expired.")
	}

	identity, err := s.ensureIdentity()
	if err != nil {
		return nil, err
	}
	if parsed.Fingerprint == identity.ServerFingerprint {
		return nil, errno.Conflict.WithMessage("Cannot pair an ello-server instance with itself.")
	}

	var advEndpoint *string
	if req.AdvertiseEndpoint != nil && strings.TrimSpace(*req.AdvertiseEndpoint) != "" {
		port := constants.DefaultListenPort
		if s.cfg.ListenPortProvider != nil {
			if p := s.cfg.ListenPortProvider(); p > 0 {
				port = p
			}
		}
		norm := pairing.NormalizeEndpoint(*req.AdvertiseEndpoint, "", port)
		if vErr := validateOptionalPeerEndpoint(norm); vErr != nil {
			return nil, vErr
		}
		advEndpoint = &norm
	}

	challenge, err := GenerateChallenge128()
	if err != nil {
		return nil, err
	}
	myInboundToken, err := GeneratePeerToken()
	if err != nil {
		return nil, err
	}
	s.registerSecret(myInboundToken)
	myInboundHash := ComputePeerTokenHash(myInboundToken)
	codeHash := pairing.ComputeCodeHash(parsed.Code)

	// Read any existing local trust_revision for this peer fingerprint so both
	// peers negotiate one identical monotonic trust_revision on re-pair after
	// revocation without split-brain.
	var knownLocalRev int64
	if prevPeer, qErr := s.db.ReaderQuery.PairedServer.WithContext(ctx).
		Where(s.db.ReaderQuery.PairedServer.Fingerprint.Eq(parsed.Fingerprint)).
		Order(s.db.ReaderQuery.PairedServer.TrustRevision.Desc()).
		First(); qErr == nil && prevPeer != nil && prevPeer.TrustRevision > 0 {
		knownLocalRev = prevPeer.TrustRevision
	}

	epForSig := ""
	if advEndpoint != nil {
		epForSig = *advEndpoint
	}
	sig := pairing.SignPeerExchangeInit(
		identity.PrivateKey,
		codeHash,
		identity.ServerID,
		identity.ServerPublicKey,
		challenge,
		epForSig,
		myInboundHash,
		knownLocalRev,
	)

	var knownRevPtr *int64
	if knownLocalRev > 0 {
		knownRevPtr = &knownLocalRev
	}
	exReq := &peermodel.PeerExchangeRequest{
		Code:               parsed.Code,
		ServerId:           identity.ServerID,
		ServerName:         identity.ServerName,
		PublicKey:          identity.ServerPublicKey,
		Challenge:          challenge,
		Endpoint:           advEndpoint,
		InboundToken:       myInboundToken,
		Signature:          sig,
		Bots:               s.collectLocalBotSummaries(ctx),
		KnownTrustRevision: knownRevPtr,
	}
	exResp, err := s.postRemotePeerExchange(ctx, parsed.Endpoint, exReq)
	if err != nil {
		return nil, err
	}
	s.registerSecret(exResp.GetInboundToken())

	if strings.TrimSpace(exResp.GetServerId()) == "" || exResp.GetServerId() == identity.ServerID {
		return nil, errno.AuthPairingInvalid.WithMessage("Remote peer returned invalid server_id.")
	}
	if exResp.GetTrustRevision() <= 0 || exResp.GetTrustRevision() <= knownLocalRev {
		return nil, errno.AuthPairingInvalid.WithMessage("Remote peer returned stale or invalid trust_revision.")
	}
	respTokenHash := ComputePeerTokenHash(exResp.GetInboundToken())
	if !pairing.VerifyPeerExchangeResp(
		exResp.GetPublicKey(),
		parsed.Fingerprint,
		codeHash,
		challenge,
		exResp.GetServerId(),
		identity.ServerID,
		identity.ServerFingerprint,
		respTokenHash,
		exResp.GetTrustRevision(),
		exResp.GetSignature(),
	) {
		return nil, errno.AuthPairingInvalid.WithMessage("Remote peer Ed25519 mutual challenge signature verification failed.")
	}

	outboundCipher, err := s.cipher.Encrypt(exResp.GetInboundToken())
	if err != nil {
		return nil, err
	}
	displayName := strings.TrimSpace(exResp.GetServerName())
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		cleaned, nErr := authsvc.ValidateDeviceName(*req.Name)
		if nErr != nil {
			return nil, nErr
		}
		displayName = cleaned
	}
	if displayName == "" {
		displayName = exResp.GetServerId()
	}

	remoteEp := strings.TrimRight(parsed.Endpoint, "/")
	nowISO := dal.FormatISO(s.nowFunc())
	botsJSON := marshalCachedBotsJSON(exResp.GetBots())

	var saved *model.PairedServer
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		row, uErr := s.upsertPairedServerInTx(ctx, tx, upsertPeerParams{
			serverID:            exResp.GetServerId(),
			name:                displayName,
			publicKey:           exResp.GetPublicKey(),
			fingerprint:         parsed.Fingerprint,
			endpoint:            &remoteEp,
			transportHint:       parsed.TransportHint,
			inboundTokenHash:    myInboundHash,
			outboundTokenCipher: outboundCipher,
			exactTrustRevision:  exResp.GetTrustRevision(),
			cachedBotsJSON:      botsJSON,
			nowISO:              nowISO,
		})
		if uErr != nil {
			return nil, uErr
		}
		saved = row
		if req.GetTrust() {
			if _, aErr := s.upsertAllowanceInTx(ctx, tx, parsed.Fingerprint, "*", policyAlwaysAllow, nowISO); aErr != nil {
				return nil, aErr
			}
		}
		rev := saved.TrustRevision
		return []dal.OutboxEvent{{
			Entity:   "paired_server",
			Action:   dal.ChangeActionCreated,
			EntityID: saved.ID,
			Revision: &rev,
			Patch:    map[string]any{"server_id": saved.ServerID, "name": saved.Name, "status": statusOffline},
		}}, nil
	}); err != nil {
		return nil, err
	}

	logger.Info(ctx, "paired peer server joined", "peer_id", saved.ID, "remote_server_id", saved.ServerID, "trusted", req.GetTrust())
	s.transport.EnsurePeerLoop(saved.ID)
	return &peermodel.JoinPeerResponse{
		Ok:      true,
		Peer:    s.toPairedServerView(ctx, saved),
		Trusted: req.GetTrust(),
	}, nil
}

func (s *Service) postRemotePeerExchange(
	ctx context.Context,
	baseEndpoint string,
	payload *peermodel.PeerExchangeRequest,
) (*peermodel.PeerExchangeResponse, error) {
	rawReq, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	targetURL := strings.TrimRight(baseEndpoint, "/") + "/v1/peers/exchange"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(rawReq))
	if err != nil {
		return nil, errno.HostUnavailable.WithCause(err).WithMessage("Failed to build peer exchange request.")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := s.httpClient.Do(httpReq)
	if err != nil {
		return nil, errno.HostUnavailable.WithCause(err).
			WithMessage(fmt.Sprintf("Failed to contact remote peer at %s.", baseEndpoint))
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, TunnelMaxFrameBytes))
	if err != nil {
		return nil, errno.UpstreamError.WithCause(err).WithMessage("Failed to read peer exchange response.")
	}
	if resp.StatusCode != http.StatusOK {
		var pd errno.ProblemDetail
		if json.Unmarshal(body, &pd) == nil && pd.Code != "" {
			if pd.Code == errno.AuthPairingInvalid.Code {
				return nil, errno.AuthPairingInvalid.WithMessage(pd.Detail)
			}
			if pd.Code == errno.RateLimited.Code {
				return nil, errno.RateLimited.WithMessage(pd.Detail)
			}
		}
		return nil, errno.AuthPairingInvalid.WithMessage(
			fmt.Sprintf("Remote peer rejected pairing exchange (HTTP %d).", resp.StatusCode),
		)
	}
	var out peermodel.PeerExchangeResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, errno.UpstreamError.WithCause(err).WithMessage("Malformed peer exchange response.")
	}
	return &out, nil
}

// Exchange handles POST /v1/peers/exchange on the invite-issuing responder:
// rate-limits by clientIP, strictly verifies the initiator's Ed25519 signature
// BEFORE consuming the pairing code in WriteTx, optionally verifies Tailscale
// WhoIs identity, persists mutual credentials, and returns the responder's
// Ed25519 challenge signature.
func (s *Service) Exchange(
	ctx context.Context,
	req *peermodel.PeerExchangeRequest,
	clientIP string,
) (*peermodel.PeerExchangeResponse, error) {
	if err := s.rateLimiter.CheckAndRecord(clientIP); err != nil {
		return nil, err
	}
	if req == nil {
		return nil, errno.ValidationError.WithMessage("Request body is required.")
	}
	code := strings.TrimSpace(req.GetCode())
	challenge := strings.TrimSpace(req.GetChallenge())
	initServerID := strings.TrimSpace(req.GetServerId())
	initPubKey := strings.TrimSpace(req.GetPublicKey())
	initInboundTok := strings.TrimSpace(req.GetInboundToken())
	initSig := strings.TrimSpace(req.GetSignature())
	if !pairing.IsValidCode(code) || !pairing.IsValidChallenge(challenge) ||
		initServerID == "" || initPubKey == "" || len(initInboundTok) < 16 || initSig == "" {
		return nil, errno.AuthPairingInvalid
	}
	s.registerSecret(initInboundTok)

	var initEndpoint *string
	epForSig := ""
	if req.Endpoint != nil && strings.TrimSpace(*req.Endpoint) != "" {
		trimmedEp := strings.TrimRight(strings.TrimSpace(*req.Endpoint), "/")
		if err := validateOptionalPeerEndpoint(trimmedEp); err != nil {
			return nil, err
		}
		initEndpoint = &trimmedEp
		epForSig = trimmedEp
	}

	identity, err := s.ensureIdentity()
	if err != nil {
		return nil, err
	}
	if initServerID == identity.ServerID {
		return nil, errno.AuthPairingInvalid
	}

	knownRemoteRev := req.GetKnownTrustRevision()
	if knownRemoteRev < 0 {
		return nil, errno.AuthPairingInvalid
	}

	codeHash := pairing.ComputeCodeHash(code)
	initTokHash := ComputePeerTokenHash(initInboundTok)
	initFP, validSig := pairing.VerifyPeerExchangeInit(
		codeHash,
		initServerID,
		initPubKey,
		challenge,
		epForSig,
		initTokHash,
		knownRemoteRev,
		initSig,
	)
	if !validSig {
		return nil, errno.AuthPairingInvalid
	}

	tailscaleNodeLabel, err := s.verifyOptionalTailscalePeer(ctx, clientIP)
	if err != nil {
		return nil, err
	}
	var tailscaleNode *string
	if tailscaleNodeLabel != "" {
		tailscaleNode = &tailscaleNodeLabel
	}

	myInboundTok, err := GeneratePeerToken()
	if err != nil {
		return nil, err
	}
	s.registerSecret(myInboundTok)
	myInboundHash := ComputePeerTokenHash(myInboundTok)
	outboundCipher, err := s.cipher.Encrypt(initInboundTok)
	if err != nil {
		return nil, err
	}

	peerName := strings.TrimSpace(req.GetServerName())
	if peerName == "" {
		peerName = initServerID
	} else if cleaned, nErr := authsvc.ValidateDeviceName(peerName); nErr == nil {
		peerName = cleaned
	} else {
		peerName = initServerID
	}

	now := s.nowFunc()
	nowISO := dal.FormatISO(now)
	botsJSON := marshalCachedBotsJSON(req.GetBots())

	var saved *model.PairedServer
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		ps := tx.PairingSession
		sessRow, qErr := ps.WithContext(ctx).Where(ps.CodeHash.Eq(codeHash)).First()
		if qErr != nil {
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				return nil, errno.AuthPairingInvalid
			}
			return nil, qErr
		}
		if sessRow.Role != rolePairedServer || sessRow.ConsumedAt != nil {
			return nil, errno.AuthPairingInvalid
		}
		expTime, pErr := dal.ParseISO(sessRow.ExpiresAt)
		if pErr != nil || !expTime.After(now) {
			return nil, errno.AuthPairingInvalid
		}
		upd, uErr := ps.WithContext(ctx).
			Where(ps.ID.Eq(sessRow.ID), ps.ConsumedAt.IsNull()).
			UpdateSimple(ps.ConsumedAt.Value(nowISO))
		if uErr != nil {
			return nil, uErr
		}
		if upd.RowsAffected == 0 {
			return nil, errno.AuthPairingInvalid
		}

		displayName := peerName
		if sessRow.Label != nil && strings.TrimSpace(*sessRow.Label) != "" {
			displayName = strings.TrimSpace(*sessRow.Label)
		}
		row, saveErr := s.upsertPairedServerInTx(ctx, tx, upsertPeerParams{
			serverID:            initServerID,
			name:                displayName,
			publicKey:           initPubKey,
			fingerprint:         initFP,
			endpoint:            initEndpoint,
			transportHint:       sessRow.TransportHint,
			inboundTokenHash:    myInboundHash,
			outboundTokenCipher: outboundCipher,
			knownRemoteTrustRev: knownRemoteRev,
			cachedBotsJSON:      botsJSON,
			tailscaleNode:       tailscaleNode,
			nowISO:              nowISO,
		})
		if saveErr != nil {
			return nil, saveErr
		}
		saved = row
		rev := saved.TrustRevision
		return []dal.OutboxEvent{{
			Entity:   "paired_server",
			Action:   dal.ChangeActionCreated,
			EntityID: saved.ID,
			Revision: &rev,
			Patch:    map[string]any{"server_id": saved.ServerID, "name": saved.Name, "status": statusOffline},
		}}, nil
	})
	if err != nil {
		return nil, err
	}

	respSig := pairing.SignPeerExchangeResp(
		identity.PrivateKey,
		codeHash,
		challenge,
		identity.ServerID,
		identity.ServerPublicKey,
		initServerID,
		initFP,
		myInboundHash,
		saved.TrustRevision,
	)

	var myEndpointPtr *string
	if ep, epErr := s.resolveInviteEndpoint(""); epErr == nil && ep != "" {
		myEndpointPtr = &ep
	}
	if saved.Endpoint != nil && strings.TrimSpace(*saved.Endpoint) != "" {
		// Give the initiator time to receive this HTTP 200 response and
		// commit our paired_servers row before dialing back.
		s.transport.EnsurePeerLoopAfter(saved.ID, 500*time.Millisecond)
	}
	logger.Info(ctx, "paired peer server exchange completed", "peer_id", saved.ID, "remote_server_id", saved.ServerID)

	return &peermodel.PeerExchangeResponse{
		PeerId:        saved.ID,
		ServerId:      identity.ServerID,
		ServerName:    identity.ServerName,
		PublicKey:     identity.ServerPublicKey,
		Fingerprint:   identity.ServerFingerprint,
		Endpoint:      myEndpointPtr,
		InboundToken:  myInboundTok,
		TrustRevision: saved.TrustRevision,
		Signature:     respSig,
		Bots:          s.collectLocalBotSummaries(ctx),
	}, nil
}

func (s *Service) verifyOptionalTailscalePeer(ctx context.Context, clientIP string) (string, error) {
	if s.cfg.Tailscale == nil {
		return "", nil
	}
	host := strings.TrimSpace(clientIP)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	addr, ok := netguard.NormalizeIP(host)
	if !ok || !netguard.IsTailscale(addr) {
		return "", nil
	}
	who, err := s.cfg.Tailscale.WhoIs(ctx, addr.String())
	if err != nil {
		if errors.Is(err, netguard.ErrWhoIsNotFound) {
			return "", errno.AuthPairingInvalid.WithMessage("Tailscale WhoIs rejected unknown peer address.")
		}
		logger.WarnErr(ctx, "tailscale whois lookup unavailable during peer exchange", err, "client_ip", addr.String())
		return "", nil
	}
	nodeLabel := strings.TrimSpace(who.ComputedName)
	if nodeLabel == "" {
		nodeLabel = strings.TrimSpace(who.NodeName)
	}
	return nodeLabel, nil
}

type upsertPeerParams struct {
	serverID            string
	name                string
	publicKey           string
	fingerprint         string
	endpoint            *string
	transportHint       string
	inboundTokenHash    string
	outboundTokenCipher string
	knownRemoteTrustRev int64
	exactTrustRevision  int64
	cachedBotsJSON      string
	tailscaleNode       *string
	nowISO              string
}

func (s *Service) upsertPairedServerInTx(
	ctx context.Context,
	tx *query.Query,
	p upsertPeerParams,
) (*model.PairedServer, error) {
	ps := tx.PairedServer
	existing, err := ps.WithContext(ctx).Where(ps.ServerID.Eq(p.serverID)).First()
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	hint := p.transportHint
	if hint == "" {
		hint = "direct"
	}
	botsJSON := p.cachedBotsJSON
	if botsJSON == "" {
		botsJSON = "[]"
	}
	var botsAt *string
	if botsJSON != "[]" {
		ts := p.nowISO
		botsAt = &ts
	}
	if existing == nil {
		peerID, idErr := constants.NewPrefixedID(constants.PrefixPairedServer)
		if idErr != nil {
			return nil, idErr
		}
		rev := int64(1)
		switch {
		case p.exactTrustRevision > 0:
			rev = p.exactTrustRevision
		case p.knownRemoteTrustRev > 0:
			rev = p.knownRemoteTrustRev + 1
		}
		row := &model.PairedServer{
			ID:                  peerID,
			ServerID:            p.serverID,
			Name:                p.name,
			PublicKey:           p.publicKey,
			Fingerprint:         p.fingerprint,
			Endpoint:            p.endpoint,
			TransportHint:       hint,
			InboundTokenHash:    p.inboundTokenHash,
			OutboundTokenCipher: p.outboundTokenCipher,
			TrustRevision:       rev,
			CapabilitiesJSON:    `["peer","exec"]`,
			CachedBotsJSON:      botsJSON,
			CachedBotsAt:        botsAt,
			TailscaleNode:       p.tailscaleNode,
			LastSeenAt:          &p.nowISO,
			CreatedAt:           p.nowISO,
			UpdatedAt:           p.nowISO,
		}
		if err := ps.WithContext(ctx).Create(row); err != nil {
			return nil, err
		}
		return row, nil
	}

	nextRev := max(existing.TrustRevision, p.knownRemoteTrustRev) + 1
	if p.exactTrustRevision > 0 {
		if p.exactTrustRevision <= existing.TrustRevision {
			return nil, errno.AuthPairingInvalid.WithMessage("Negotiated trust_revision did not advance past local revision.")
		}
		nextRev = p.exactTrustRevision
	}
	existing.Name = p.name
	existing.PublicKey = p.publicKey
	existing.Fingerprint = p.fingerprint
	existing.Endpoint = p.endpoint
	existing.TransportHint = hint
	existing.InboundTokenHash = p.inboundTokenHash
	existing.OutboundTokenCipher = p.outboundTokenCipher
	existing.TrustRevision = nextRev
	existing.CachedBotsJSON = botsJSON
	if botsAt != nil {
		existing.CachedBotsAt = botsAt
	}
	if p.tailscaleNode != nil {
		existing.TailscaleNode = p.tailscaleNode
	}
	existing.LastSeenAt = &p.nowISO
	existing.DisconnectedAt = nil
	existing.RevokedAt = nil
	existing.UpdatedAt = p.nowISO
	if err := ps.WithContext(ctx).Save(existing); err != nil {
		return nil, err
	}
	return existing, nil
}

// ResolvePeer looks up a paired server by id (psrv_*), server_id (srv_*),
// case-insensitive name, or fingerprint. When allowRevoked is false, revoked
// peers return errno.AuthForbidden.
func (s *Service) ResolvePeer(ctx context.Context, selector string, allowRevoked bool) (*model.PairedServer, error) {
	clean := strings.TrimSpace(selector)
	if clean == "" {
		return nil, errno.ValidationError.WithMessage("peer identifier is required.")
	}
	rows, err := s.db.ReaderQuery.PairedServer.WithContext(ctx).
		Order(s.db.ReaderQuery.PairedServer.CreatedAt.Desc()).
		Find()
	if err != nil {
		return nil, err
	}
	var matched *model.PairedServer
	for _, r := range rows {
		if r.ID == clean || r.ServerID == clean || r.Fingerprint == clean || strings.EqualFold(r.Name, clean) {
			matched = r
			if r.RevokedAt == nil {
				break
			}
		}
	}
	if matched == nil {
		return nil, errno.NotFound.WithMessage(fmt.Sprintf("Paired server %q was not found.", clean))
	}
	if !allowRevoked && matched.RevokedAt != nil {
		return nil, errno.AuthForbidden.WithMessage(fmt.Sprintf("Paired server %q has been revoked.", matched.Name))
	}
	return matched, nil
}

// IsPeerOnline reports whether peer currently has a live, non-stale tunnel.
func (s *Service) IsPeerOnline(peer *model.PairedServer) bool {
	if peer == nil || peer.RevokedAt != nil || s.transport == nil {
		return false
	}
	return s.transport.IsOnline(peer.ID)
}

func (s *Service) computePeerStatusAndFreshness(ctx context.Context, row *model.PairedServer) (string, string) {
	if row.RevokedAt != nil {
		return statusRevoked, freshnessUnverifiable
	}
	if s.IsPeerOnline(row) {
		return statusOnline, freshnessLive
	}
	now := s.nowFunc()
	// Check whether any active outbound link is currently running/disconnected
	// or whether disconnection exceeded StaleThreshold.
	pl := s.db.ReaderQuery.PeerLink
	inFlightCnt, _ := pl.WithContext(ctx).
		Where(
			pl.PeerID.Eq(row.ID),
			pl.State.In("running", "blocked", "queued_offline"),
		).
		Count()
	if inFlightCnt > 0 || row.CachedBotsAt == nil {
		return statusOffline, freshnessUnverifiable
	}
	if row.DisconnectedAt != nil {
		if discAt, err := dal.ParseISO(*row.DisconnectedAt); err == nil && now.Sub(discAt) >= s.cfg.StaleThreshold {
			return statusOffline, freshnessUnverifiable
		}
	}
	if row.LastSeenAt != nil {
		if seenAt, err := dal.ParseISO(*row.LastSeenAt); err == nil && now.Sub(seenAt) >= s.cfg.StaleThreshold {
			return statusOffline, freshnessUnverifiable
		}
	}
	return statusOffline, freshnessCached
}

func (s *Service) toPairedServerView(ctx context.Context, row *model.PairedServer) *peermodel.PairedServerView {
	st, fresh := s.computePeerStatusAndFreshness(ctx, row)
	return &peermodel.PairedServerView{
		Id:             row.ID,
		ServerId:       row.ServerID,
		Name:           row.Name,
		Fingerprint:    row.Fingerprint,
		PublicKey:      row.PublicKey,
		Endpoint:       row.Endpoint,
		TransportHint:  row.TransportHint,
		Status:         st,
		Freshness:      fresh,
		TrustRevision:  row.TrustRevision,
		LastSeenAt:     row.LastSeenAt,
		DisconnectedAt: row.DisconnectedAt,
		RevokedAt:      row.RevokedAt,
		CreatedAt:      row.CreatedAt,
		CachedBots:     unmarshalCachedBotsJSON(row.CachedBotsJSON),
		CachedBotsAt:   row.CachedBotsAt,
		TailscaleNode:  row.TailscaleNode,
	}
}

// ListPeers returns paired servers with live status, freshness, and cached Bots.
func (s *Service) ListPeers(ctx context.Context, includeRevoked bool) (*peermodel.PeerListResponse, error) {
	ps := s.db.ReaderQuery.PairedServer
	q := ps.WithContext(ctx)
	if !includeRevoked {
		q = q.Where(ps.RevokedAt.IsNull())
	}
	rows, err := q.Order(ps.CreatedAt.Asc(), ps.ID.Asc()).Find()
	if err != nil {
		return nil, err
	}
	items := make([]*peermodel.PairedServerView, len(rows))
	for i, r := range rows {
		items[i] = s.toPairedServerView(ctx, r)
	}
	return &peermodel.PeerListResponse{Items: items}, nil
}

// ListPeerBots aggregates local Bots with all non-revoked paired servers' Bots
// and annotates each entry with live/cached/unverifiable freshness metadata.
func (s *Service) ListPeerBots(ctx context.Context, includeOffline bool) (*peermodel.PeerBotDirectoryResponse, error) {
	identity, err := s.ensureIdentity()
	if err != nil {
		return nil, err
	}
	nowISO := dal.FormatISO(s.nowFunc())
	localBots := s.collectLocalBotSummaries(ctx)
	items := make([]*peermodel.AggregatedPeerBotView, 0, len(localBots)+8)
	for _, b := range localBots {
		items = append(items, &peermodel.AggregatedPeerBotView{
			Id:               b.GetId(),
			Name:             b.GetName(),
			Role:             b.GetRole(),
			Enabled:          b.GetEnabled(),
			Paused:           b.GetPaused(),
			DefaultHarnessId: b.GetDefaultHarnessId(),
			PeerId:           "local",
			ServerId:         identity.ServerID,
			PeerName:         identity.ServerName,
			IsLocal:          true,
			PeerStatus:       statusOnline,
			Freshness:        freshnessLive,
			LastSeenAt:       &nowISO,
		})
	}

	ps := s.db.ReaderQuery.PairedServer
	peers, err := ps.WithContext(ctx).Where(ps.RevokedAt.IsNull()).Order(ps.Name.Asc()).Find()
	if err != nil {
		return nil, err
	}
	for _, p := range peers {
		st, fresh := s.computePeerStatusAndFreshness(ctx, p)
		if st != statusOnline && !includeOffline {
			continue
		}
		for _, rb := range unmarshalCachedBotsJSON(p.CachedBotsJSON) {
			items = append(items, &peermodel.AggregatedPeerBotView{
				Id:               rb.GetId(),
				Name:             rb.GetName(),
				Role:             rb.GetRole(),
				Enabled:          rb.GetEnabled(),
				Paused:           rb.GetPaused(),
				DefaultHarnessId: rb.GetDefaultHarnessId(),
				PeerId:           p.ID,
				ServerId:         p.ServerID,
				PeerName:         p.Name,
				IsLocal:          false,
				PeerStatus:       st,
				Freshness:        fresh,
				LastSeenAt:       p.LastSeenAt,
			})
		}
	}
	return &peermodel.PeerBotDirectoryResponse{Items: items}, nil
}

// RevokePeer marks a paired server revoked, increments trust_revision,
// disconnects active WebSocket tunnels immediately with 4401, cancels pending
// peer_outbox rows and peer_ask cards, and fail-closed trips all pending
// peer_links (waking any waiting local sessions).
func (s *Service) RevokePeer(
	ctx context.Context,
	peerSelector string,
) (*peermodel.RevokePeerResponse, error) {
	peer, err := s.ResolvePeer(ctx, peerSelector, true)
	if err != nil {
		return nil, err
	}
	nowISO := dal.FormatISO(s.nowFunc())
	var (
		nextTrustRev  int64
		failedLinks   int32
		resolvedWaits []ports.ResolvedEventWait
	)

	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		ps := tx.PairedServer
		row, qErr := ps.WithContext(ctx).Where(ps.ID.Eq(peer.ID)).First()
		if qErr != nil {
			return nil, qErr
		}
		nextTrustRev = row.TrustRevision + 1
		revokedAt := nowISO
		if row.RevokedAt != nil {
			revokedAt = *row.RevokedAt
		}
		if _, uErr := ps.WithContext(ctx).
			Where(ps.ID.Eq(row.ID)).
			UpdateSimple(
				ps.RevokedAt.Value(revokedAt),
				ps.TrustRevision.Value(nextTrustRev),
				ps.OutboundTokenCipher.Value(""),
				ps.DisconnectedAt.Value(nowISO),
				ps.UpdatedAt.Value(nowISO),
			); uErr != nil {
			return nil, uErr
		}

		// Cancel all non-terminal outbox messages for this peer.
		po := tx.PeerOutbox
		_, _ = po.WithContext(ctx).
			Where(po.PeerID.Eq(row.ID), po.Status.In("pending", "sending", "held")).
			UpdateSimple(
				po.Status.Value("failed"),
				po.LastError.Value("Paired server revoked."),
				po.UpdatedAt.Value(nowISO),
			)

		// Fail-closed trip all non-terminal peer_links for this peer.
		pl := tx.PeerLink
		activeLinks, lErr := pl.WithContext(ctx).
			Where(
				pl.PeerID.Eq(row.ID),
				pl.State.In("pending_approval", "queued_offline", "running", "blocked"),
			).
			Find()
		if lErr != nil {
			return nil, lErr
		}

		events := make([]dal.OutboxEvent, 0, len(activeLinks)+1)
		errCode := errno.AuthForbidden.Code
		errMsg := fmt.Sprintf("Paired server %q trust was revoked.", row.Name)
		var matchRefs []string

		for _, link := range activeLinks {
			failedLinks++
			if _, uErr := pl.WithContext(ctx).
				Where(pl.ID.Eq(link.ID)).
				UpdateSimple(
					pl.State.Value("failed"),
					pl.Freshness.Value(freshnessUnverifiable),
					pl.StopOwed.Value(0),
					pl.ErrorCode.Value(errCode),
					pl.ErrorMessage.Value(errMsg),
					pl.UpdatedAt.Value(nowISO),
				); uErr != nil {
				return nil, uErr
			}
			if link.InboxItemID != nil && *link.InboxItemID != "" {
				_, _ = tx.InboxItem.WithContext(ctx).
					Where(tx.InboxItem.ID.Eq(*link.InboxItemID), tx.InboxItem.State.Eq(string(inbox.StatePending))).
					UpdateSimple(
						tx.InboxItem.State.Value(string(inbox.StateCancelled)),
						tx.InboxItem.ResolvedAt.Value(nowISO),
					)
			}
			if link.Direction == "outbound" && link.Kind == "delegate" && link.LocalRefID != "" {
				resJSON := mustMarshalJSONString(map[string]any{
					"error_code": errCode,
					"summary":    errMsg,
				})
				_, _ = tx.DelegationTask.WithContext(ctx).
					Where(tx.DelegationTask.ID.Eq(link.LocalRefID), tx.DelegationTask.Status.In("pending", "running", "blocked")).
					UpdateSimple(
						tx.DelegationTask.Status.Value("failed"),
						tx.DelegationTask.ResultJSON.Value(resJSON),
						tx.DelegationTask.UpdatedAt.Value(nowISO),
					)
				matchRefs = append(matchRefs, link.LocalRefID)
				if link.LocalDispatchID != nil && *link.LocalDispatchID != "" {
					_, _ = tx.DelegationDispatch.WithContext(ctx).
						Where(tx.DelegationDispatch.ID.Eq(*link.LocalDispatchID)).
						UpdateSimple(
							tx.DelegationDispatch.Status.Value("failed"),
							tx.DelegationDispatch.EndedAt.Value(nowISO),
						)
					matchRefs = append(matchRefs, *link.LocalDispatchID)
				}
			}
			if link.Direction == "outbound" && link.Kind == "mail" && link.LocalRefID != "" {
				matchRefs = append(matchRefs, link.LocalRefID)
			}
		}

		if len(matchRefs) > 0 && s.cfg.EventWaits != nil {
			rw1, ev1, _ := s.cfg.EventWaits.ResolveMatchingInTx(ctx, tx, "delegate_settled", matchRefs, nowISO)
			rw2, ev2, _ := s.cfg.EventWaits.ResolveMatchingInTx(ctx, tx, "mail_reply", matchRefs, nowISO)
			resolvedWaits = append(resolvedWaits, rw1...)
			resolvedWaits = append(resolvedWaits, rw2...)
			events = append(events, ev1...)
			events = append(events, ev2...)
		}

		events = append(events, dal.OutboxEvent{
			Entity:   "paired_server",
			Action:   dal.ChangeActionStateChanged,
			EntityID: row.ID,
			Revision: &nextTrustRev,
			Patch:    map[string]any{"status": statusRevoked, "trust_revision": nextTrustRev},
		})
		return events, nil
	})
	if err != nil {
		return nil, err
	}

	kicked := 0
	if s.transport != nil {
		kicked = s.transport.StopPeerLoop(peer.ID, constants.WSCloseDeviceRevoked, "Peer trust revoked")
	}
	if len(resolvedWaits) > 0 && s.cfg.EventWaits != nil {
		s.cfg.EventWaits.DispatchResolvedWakes(ctx, resolvedWaits, fmt.Sprintf("Paired server %q was revoked; pending federated operation failed closed.", peer.Name))
	}
	logger.Info(ctx, "paired peer server revoked", "peer_id", peer.ID, "trust_revision", nextTrustRev, "kicked", kicked, "failed_links", failedLinks)

	return &peermodel.RevokePeerResponse{
		Ok:                true,
		PeerId:            peer.ID,
		ServerId:          peer.ServerID,
		TrustRevision:     nextTrustRev,
		KickedConnections: int32(kicked),
		FailedLinks:       failedLinks,
	}, nil
}

// SetAllowance sets or updates an inbound allowance rule (always_allow, ask,
// deny) for a paired peer across all local Bots ("*") or a specific local Bot.
func (s *Service) SetAllowance(
	ctx context.Context,
	peerSelector string,
	botSelector *string,
	rawPolicy string,
) (*peermodel.PeerAllowanceResponse, error) {
	policy := strings.ToLower(strings.TrimSpace(rawPolicy))
	switch policy {
	case policyAlwaysAllow, policyAsk, policyDeny:
	default:
		return nil, errno.ValidationError.WithMessage("policy must be one of 'always_allow', 'ask', or 'deny'.")
	}

	peer, err := s.ResolvePeer(ctx, peerSelector, false)
	if err != nil {
		return nil, err
	}

	localBotID := "*"
	if botSelector != nil && strings.TrimSpace(*botSelector) != "" && strings.TrimSpace(*botSelector) != "*" {
		target := strings.TrimSpace(*botSelector)
		b := s.db.ReaderQuery.Bot
		botRow, bErr := b.WithContext(ctx).
			Where(b.ArchivedAt.IsNull()).
			Where(b.ID.Eq(target)).
			First()
		if errors.Is(bErr, gorm.ErrRecordNotFound) {
			botRow, bErr = b.WithContext(ctx).
				Where(b.ArchivedAt.IsNull()).
				Where(b.NameKey.Eq(strings.ToLower(target))).
				First()
		}
		if bErr != nil || botRow == nil {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Local Bot %q was not found.", target))
		}
		localBotID = botRow.ID
	}

	nowISO := dal.FormatISO(s.nowFunc())
	var saved *model.PeerAllowance
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		row, uErr := s.upsertAllowanceInTx(ctx, tx, peer.Fingerprint, localBotID, policy, nowISO)
		if uErr != nil {
			return nil, uErr
		}
		saved = row
		return nil, nil
	}); err != nil {
		return nil, err
	}

	return &peermodel.PeerAllowanceResponse{
		Ok: true,
		Allowance: &peermodel.PeerAllowanceView{
			Id:              saved.ID,
			PeerId:          peer.ID,
			PeerFingerprint: saved.PeerFingerprint,
			LocalBotId:      saved.LocalBotID,
			Policy:          saved.Policy,
			CreatedAt:       saved.CreatedAt,
			UpdatedAt:       saved.UpdatedAt,
		},
	}, nil
}

func (s *Service) upsertAllowanceInTx(
	ctx context.Context,
	tx *query.Query,
	fingerprint string,
	localBotID string,
	policy string,
	nowISO string,
) (*model.PeerAllowance, error) {
	pa := tx.PeerAllowance
	existing, err := pa.WithContext(ctx).
		Where(pa.PeerFingerprint.Eq(fingerprint), pa.LocalBotID.Eq(localBotID)).
		First()
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if existing == nil {
		alwID, idErr := constants.NewPrefixedID(constants.PrefixPeerAllowance)
		if idErr != nil {
			return nil, idErr
		}
		row := &model.PeerAllowance{
			ID:              alwID,
			PeerFingerprint: fingerprint,
			LocalBotID:      localBotID,
			Policy:          policy,
			CreatedAt:       nowISO,
			UpdatedAt:       nowISO,
		}
		if err := pa.WithContext(ctx).Create(row); err != nil {
			return nil, err
		}
		return row, nil
	}
	existing.Policy = policy
	existing.UpdatedAt = nowISO
	if err := pa.WithContext(ctx).Save(existing); err != nil {
		return nil, err
	}
	return existing, nil
}

func mustMarshalJSONString(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(raw)
}
