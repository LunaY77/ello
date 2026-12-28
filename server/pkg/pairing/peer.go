package pairing

import (
	"crypto/ed25519"
	"strconv"
	"strings"
)

const (
	// PeerExchangeInitPrefix is the domain separator signed by the initiating
	// server during mutual Ed25519 peer pairing (POST /v1/peers/exchange).
	PeerExchangeInitPrefix = "peer_exchange_init_v1"
	// PeerExchangeRespPrefix is the domain separator signed by the responding
	// server during mutual Ed25519 peer pairing (POST /v1/peers/exchange).
	PeerExchangeRespPrefix = "peer_exchange_resp_v1"
	// PeerTunnelHelloPrefix is the domain separator signed by a peer dialing
	// GET /v1/peers/tunnel.
	PeerTunnelHelloPrefix = "peer_tunnel_hello_v1"
	// PeerTunnelAckPrefix is the domain separator signed by the accepting peer
	// on GET /v1/peers/tunnel.
	PeerTunnelAckPrefix = "peer_tunnel_ack_v1"
)

// BuildPeerExchangeInitMessage builds the canonical byte payload signed by the
// initiator server's Ed25519 private key when joining a peer:
// peer_exchange_init_v1|<code_sha256_hex>|<server_id>|<public_key>|<challenge>|<endpoint>|<inbound_token_sha256_hex>|<known_trust_revision>.
func BuildPeerExchangeInitMessage(
	codeSHA256Hex string,
	serverID string,
	publicKey string,
	challenge string,
	endpoint string,
	inboundTokenSHA256Hex string,
	knownTrustRevision int64,
) []byte {
	return []byte(strings.Join([]string{
		PeerExchangeInitPrefix,
		codeSHA256Hex,
		strings.TrimSpace(serverID),
		strings.TrimSpace(publicKey),
		strings.TrimSpace(challenge),
		strings.TrimSpace(endpoint),
		strings.TrimSpace(inboundTokenSHA256Hex),
		strconv.FormatInt(knownTrustRevision, 10),
	}, "|"))
}

// SignPeerExchangeInit signs the canonical initiator peer-exchange payload.
func SignPeerExchangeInit(
	privateKey ed25519.PrivateKey,
	codeSHA256Hex string,
	serverID string,
	publicKey string,
	challenge string,
	endpoint string,
	inboundTokenSHA256Hex string,
	knownTrustRevision int64,
) string {
	msg := BuildPeerExchangeInitMessage(codeSHA256Hex, serverID, publicKey, challenge, endpoint, inboundTokenSHA256Hex, knownTrustRevision)
	return B64URLEncodeNoPad(ed25519.Sign(privateKey, msg))
}

// VerifyPeerExchangeInit strictly verifies the initiator's Ed25519 public key
// and challenge signature, returning the initiator's canonical 11-char
// public-key fingerprint on success.
func VerifyPeerExchangeInit(
	codeSHA256Hex string,
	serverID string,
	publicKey string,
	challenge string,
	endpoint string,
	inboundTokenSHA256Hex string,
	knownTrustRevision int64,
	signature string,
) (string, bool) {
	rawPub, okPub := B64URLDecodeNoPad(strings.TrimSpace(publicKey))
	rawSig, okSig := B64URLDecodeNoPad(strings.TrimSpace(signature))
	if !okPub || len(rawPub) != ed25519.PublicKeySize || !okSig || len(rawSig) != ed25519.SignatureSize {
		return "", false
	}
	fp, err := ComputePublicKeyFingerprint(rawPub)
	if err != nil {
		return "", false
	}
	msg := BuildPeerExchangeInitMessage(codeSHA256Hex, serverID, publicKey, challenge, endpoint, inboundTokenSHA256Hex, knownTrustRevision)
	if !ed25519.Verify(ed25519.PublicKey(rawPub), msg, rawSig) {
		return "", false
	}
	return fp, true
}

// BuildPeerExchangeRespMessage builds the canonical byte payload signed by the
// responder server's Ed25519 private key during mutual peer pairing:
// peer_exchange_resp_v1|<code_sha256_hex>|<initiator_challenge>|<responder_server_id>|<responder_public_key>|<initiator_server_id>|<initiator_fingerprint>|<responder_token_sha256_hex>|<trust_revision>.
func BuildPeerExchangeRespMessage(
	codeSHA256Hex string,
	initiatorChallenge string,
	responderServerID string,
	responderPublicKey string,
	initiatorServerID string,
	initiatorFingerprint string,
	responderTokenSHA256Hex string,
	trustRevision int64,
) []byte {
	return []byte(strings.Join([]string{
		PeerExchangeRespPrefix,
		codeSHA256Hex,
		strings.TrimSpace(initiatorChallenge),
		strings.TrimSpace(responderServerID),
		strings.TrimSpace(responderPublicKey),
		strings.TrimSpace(initiatorServerID),
		strings.TrimSpace(initiatorFingerprint),
		strings.TrimSpace(responderTokenSHA256Hex),
		strconv.FormatInt(trustRevision, 10),
	}, "|"))
}

// SignPeerExchangeResp signs the canonical responder peer-exchange payload.
func SignPeerExchangeResp(
	privateKey ed25519.PrivateKey,
	codeSHA256Hex string,
	initiatorChallenge string,
	responderServerID string,
	responderPublicKey string,
	initiatorServerID string,
	initiatorFingerprint string,
	responderTokenSHA256Hex string,
	trustRevision int64,
) string {
	msg := BuildPeerExchangeRespMessage(
		codeSHA256Hex,
		initiatorChallenge,
		responderServerID,
		responderPublicKey,
		initiatorServerID,
		initiatorFingerprint,
		responderTokenSHA256Hex,
		trustRevision,
	)
	return B64URLEncodeNoPad(ed25519.Sign(privateKey, msg))
}

// VerifyPeerExchangeResp verifies both that responderPublicKey matches
// expectedFingerprint from the invite URI and that signature is a valid
// Ed25519 signature over the mutual peer-exchange response payload.
func VerifyPeerExchangeResp(
	responderPublicKey string,
	expectedFingerprint string,
	codeSHA256Hex string,
	initiatorChallenge string,
	responderServerID string,
	initiatorServerID string,
	initiatorFingerprint string,
	responderTokenSHA256Hex string,
	trustRevision int64,
	signature string,
) bool {
	rawPub, okPub := B64URLDecodeNoPad(strings.TrimSpace(responderPublicKey))
	rawSig, okSig := B64URLDecodeNoPad(strings.TrimSpace(signature))
	if !okPub || len(rawPub) != ed25519.PublicKeySize || !okSig || len(rawSig) != ed25519.SignatureSize {
		return false
	}
	actualFP, err := ComputePublicKeyFingerprint(rawPub)
	if err != nil || actualFP != expectedFingerprint {
		return false
	}
	msg := BuildPeerExchangeRespMessage(
		codeSHA256Hex,
		initiatorChallenge,
		responderServerID,
		responderPublicKey,
		initiatorServerID,
		initiatorFingerprint,
		responderTokenSHA256Hex,
		trustRevision,
	)
	return ed25519.Verify(ed25519.PublicKey(rawPub), msg, rawSig)
}

// BuildPeerTunnelHelloMessage builds the mutual WebSocket tunnel dialer payload:
// peer_tunnel_hello_v1|<dialer_server_id>|<target_server_id>|<trust_revision>|<timestamp_unix_ms>|<dialer_nonce>.
func BuildPeerTunnelHelloMessage(
	dialerServerID string,
	targetServerID string,
	trustRevision int64,
	timestampUnixMS int64,
	dialerNonce string,
) []byte {
	return []byte(strings.Join([]string{
		PeerTunnelHelloPrefix,
		strings.TrimSpace(dialerServerID),
		strings.TrimSpace(targetServerID),
		strconv.FormatInt(trustRevision, 10),
		strconv.FormatInt(timestampUnixMS, 10),
		strings.TrimSpace(dialerNonce),
	}, "|"))
}

// SignPeerTunnelHello signs a peer WebSocket tunnel hello challenge.
func SignPeerTunnelHello(
	privateKey ed25519.PrivateKey,
	dialerServerID string,
	targetServerID string,
	trustRevision int64,
	timestampUnixMS int64,
	dialerNonce string,
) string {
	msg := BuildPeerTunnelHelloMessage(dialerServerID, targetServerID, trustRevision, timestampUnixMS, dialerNonce)
	return B64URLEncodeNoPad(ed25519.Sign(privateKey, msg))
}

// VerifyPeerTunnelHello verifies a peer WebSocket tunnel hello signature against
// the paired server's pinned Ed25519 public key.
func VerifyPeerTunnelHello(
	pinnedPublicKey string,
	dialerServerID string,
	targetServerID string,
	trustRevision int64,
	timestampUnixMS int64,
	dialerNonce string,
	signature string,
) bool {
	rawPub, okPub := B64URLDecodeNoPad(strings.TrimSpace(pinnedPublicKey))
	rawSig, okSig := B64URLDecodeNoPad(strings.TrimSpace(signature))
	if !okPub || len(rawPub) != ed25519.PublicKeySize || !okSig || len(rawSig) != ed25519.SignatureSize {
		return false
	}
	msg := BuildPeerTunnelHelloMessage(dialerServerID, targetServerID, trustRevision, timestampUnixMS, dialerNonce)
	return ed25519.Verify(ed25519.PublicKey(rawPub), msg, rawSig)
}

// BuildPeerTunnelAckMessage builds the mutual WebSocket tunnel responder ack payload:
// peer_tunnel_ack_v1|<responder_server_id>|<dialer_server_id>|<trust_revision>|<dialer_nonce>|<responder_nonce>.
func BuildPeerTunnelAckMessage(
	responderServerID string,
	dialerServerID string,
	trustRevision int64,
	dialerNonce string,
	responderNonce string,
) []byte {
	return []byte(strings.Join([]string{
		PeerTunnelAckPrefix,
		strings.TrimSpace(responderServerID),
		strings.TrimSpace(dialerServerID),
		strconv.FormatInt(trustRevision, 10),
		strings.TrimSpace(dialerNonce),
		strings.TrimSpace(responderNonce),
	}, "|"))
}

// SignPeerTunnelAck signs a peer WebSocket tunnel responder challenge-ack.
func SignPeerTunnelAck(
	privateKey ed25519.PrivateKey,
	responderServerID string,
	dialerServerID string,
	trustRevision int64,
	dialerNonce string,
	responderNonce string,
) string {
	msg := BuildPeerTunnelAckMessage(responderServerID, dialerServerID, trustRevision, dialerNonce, responderNonce)
	return B64URLEncodeNoPad(ed25519.Sign(privateKey, msg))
}

// VerifyPeerTunnelAck verifies a peer WebSocket tunnel responder challenge-ack
// against the target peer's pinned Ed25519 public key.
func VerifyPeerTunnelAck(
	pinnedPublicKey string,
	responderServerID string,
	dialerServerID string,
	trustRevision int64,
	dialerNonce string,
	responderNonce string,
	signature string,
) bool {
	rawPub, okPub := B64URLDecodeNoPad(strings.TrimSpace(pinnedPublicKey))
	rawSig, okSig := B64URLDecodeNoPad(strings.TrimSpace(signature))
	if !okPub || len(rawPub) != ed25519.PublicKeySize || !okSig || len(rawSig) != ed25519.SignatureSize {
		return false
	}
	msg := BuildPeerTunnelAckMessage(responderServerID, dialerServerID, trustRevision, dialerNonce, responderNonce)
	return ed25519.Verify(ed25519.PublicKey(rawPub), msg, rawSig)
}
