package node

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
	"github.com/LunaY77/ello/server/pkg/netguard"
	"github.com/LunaY77/ello/server/pkg/pairing"
)

// ParsedPairingURI holds the validated fields decoded from ello://pair?v=1&....
type ParsedPairingURI struct {
	Version       string
	Endpoint      string
	Code          string
	Fingerprint   string
	Role          string
	ExpiresUnix   int64
	TransportHint protocol.TransportKind
}

// JoinNodeOptions configures JoinNode execution.
type JoinNodeOptions struct {
	PairingURI   string
	ConfigPath   string
	DeviceName   string
	HostID       string
	Capabilities []protocol.Capability
	HTTPClient   *http.Client
	NowFunc      func() time.Time
	Timeout      time.Duration
}

type pairingExchangeRequest struct {
	Code       string `json:"code"`
	Challenge  string `json:"challenge"`
	DeviceName string `json:"device_name"`
	Platform   string `json:"platform"`
	HostID     string `json:"host_id"`
}

type pairingExchangeResponse struct {
	DeviceID           string   `json:"device_id"`
	DeviceToken        string   `json:"device_token"`
	Role               string   `json:"role"`
	Scopes             []string `json:"scopes"`
	ServerID           string   `json:"server_id"`
	ServerName         string   `json:"server_name"`
	ServerPublicKey    string   `json:"server_public_key"`
	ServerFingerprint  string   `json:"server_fingerprint"`
	ChallengeSignature string   `json:"challenge_signature"`
}

// ParsePairingURI strictly parses and validates ello://pair?v=1&... via the
// shared server/pkg/pairing parser, rejecting authority smuggling, duplicate
// query keys, malleable base64url, non-root endpoint paths, and public
// cleartext HTTP endpoints.
func ParsePairingURI(rawURI string) (*ParsedPairingURI, error) {
	parsed, err := pairing.ParseURI(rawURI)
	if err != nil {
		return nil, err
	}
	return &ParsedPairingURI{
		Version:       parsed.Version,
		Endpoint:      parsed.Endpoint,
		Code:          parsed.Code,
		Fingerprint:   parsed.Fingerprint,
		Role:          parsed.Role,
		ExpiresUnix:   parsed.ExpiresUnix,
		TransportHint: protocol.TransportKind(parsed.TransportHint),
	}, nil
}

// VerifyPairingExchangeSignature delegates Ed25519 fingerprint and challenge
// signature verification to server/pkg/pairing.
func VerifyPairingExchangeSignature(
	serverPublicKey string,
	expectedFingerprint string,
	challenge string,
	serverID string,
	deviceID string,
	codeSHA256Hex string,
	challengeSignature string,
) bool {
	return pairing.VerifyExchangeSignature(
		serverPublicKey,
		expectedFingerprint,
		challenge,
		serverID,
		deviceID,
		codeSHA256Hex,
		challengeSignature,
	)
}

// JoinNode executes the execution-node pairing exchange: validates URI version,
// execution_node role (r=n), and expiration; sends a 128-bit challenge to
// POST /v1/pairing/exchange; verifies the server's public key fingerprint and
// Ed25519 challenge signature; and only then atomically saves node.json.
func JoinNode(ctx context.Context, opts JoinNodeOptions) (Config, error) {
	parsed, err := ParsePairingURI(opts.PairingURI)
	if err != nil {
		return Config{}, err
	}
	if parsed.Role != "execution_node" {
		return Config{}, errors.New("pairing URI role is ui_client (r=u), not execution_node (r=n)")
	}
	nowFn := opts.NowFunc
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	if parsed.ExpiresUnix <= nowFn().UTC().Unix() {
		return Config{}, errors.New("pairing URI has expired")
	}

	deviceName := strings.TrimSpace(opts.DeviceName)
	if deviceName == "" {
		if h, hErr := os.Hostname(); hErr == nil {
			deviceName = strings.TrimSpace(h)
		}
	}
	if deviceName == "" {
		deviceName = "ello-node"
	}
	if len(deviceName) > 128 {
		deviceName = deviceName[:128]
	}

	hostID := strings.TrimSpace(opts.HostID)
	if hostID != "" {
		hostID, err = protocol.ValidateSafeHostID(hostID)
	} else {
		hostID, err = GenerateDefaultHostID(deviceName)
	}
	if err != nil {
		return Config{}, err
	}

	caps := opts.Capabilities
	if len(caps) == 0 {
		caps = DefaultNodeCapabilities()
	} else {
		caps = protocol.DedupCapabilities(caps)
	}

	challengeBytes := make([]byte, 16)
	if _, err := rand.Read(challengeBytes); err != nil {
		return Config{}, fmt.Errorf("generate pairing challenge: %w", err)
	}
	challenge := pairing.B64URLEncodeNoPad(challengeBytes)

	exchange, err := executePairingExchange(ctx, opts, parsed, pairingExchangeRequest{
		Code:       parsed.Code,
		Challenge:  challenge,
		DeviceName: deviceName,
		Platform:   DetectNodePlatform(),
		HostID:     hostID,
	})
	if err != nil {
		return Config{}, err
	}
	if err := verifyExchangeResponse(exchange, parsed.Fingerprint, challenge, parsed.Code); err != nil {
		return Config{}, err
	}

	cfg := Config{
		Version:           1,
		Endpoint:          strings.TrimRight(parsed.Endpoint, "/"),
		DeviceID:          exchange.DeviceID,
		DeviceToken:       exchange.DeviceToken,
		HostID:            hostID,
		DisplayName:       deviceName,
		ServerID:          exchange.ServerID,
		ServerName:        exchange.ServerName,
		ServerPublicKey:   exchange.ServerPublicKey,
		ServerFingerprint: exchange.ServerFingerprint,
		Capabilities:      caps,
		Transport:         parsed.TransportHint,
	}
	if err := SaveNodeConfig(opts.ConfigPath, cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func executePairingExchange(
	ctx context.Context,
	opts JoinNodeOptions,
	parsed *ParsedPairingURI,
	body pairingExchangeRequest,
) (*pairingExchangeResponse, error) {
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal pairing exchange request: %w", err)
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	client := netguard.NewHTTPClient(netguard.HTTPClientOptions{
		Base:                       opts.HTTPClient,
		Policy:                     netguard.DialPolicy{AllowLoopback: true, AllowPrivate: true},
		Timeout:                    timeout,
		PreserveCustomRoundTripper: true,
	})
	reqURL := strings.TrimRight(parsed.Endpoint, "/") + "/v1/pairing/exchange"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, bytes.NewReader(encoded))
	if err != nil {
		return nil, fmt.Errorf("build pairing exchange request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("pairing exchange request failed: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read pairing exchange response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		snippet := string(rawResp)
		if len(snippet) > 300 {
			snippet = snippet[:300]
		}
		return nil, fmt.Errorf("pairing exchange failed (HTTP %d): %s", resp.StatusCode, snippet)
	}
	var out pairingExchangeResponse
	if err := json.Unmarshal(rawResp, &out); err != nil {
		return nil, errors.New("pairing exchange returned invalid JSON")
	}
	return &out, nil
}

func verifyExchangeResponse(resp *pairingExchangeResponse, expectedFP, challenge, code string) error {
	if resp.Role != "execution_node" {
		return fmt.Errorf("server issued unexpected role %q; expected execution_node", resp.Role)
	}
	if resp.ServerFingerprint != expectedFP {
		return errors.New("server fingerprint mismatch between pairing URI and exchange response")
	}
	if resp.DeviceID == "" || resp.DeviceToken == "" || resp.ServerID == "" {
		return errors.New("pairing exchange response missing required fields")
	}
	codeHex := pairing.ComputeCodeHash(code)
	if !VerifyPairingExchangeSignature(
		resp.ServerPublicKey,
		expectedFP,
		challenge,
		resp.ServerID,
		resp.DeviceID,
		codeHex,
		resp.ChallengeSignature,
	) {
		return errors.New("server Ed25519 challenge signature verification failed")
	}
	return nil
}
