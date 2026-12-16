package hostbridge

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/pkg/netguard"
)

const (
	pairingURIScheme  = "ello"
	pairingURIHost    = "pair"
	pairingURIVersion = "1"
)

// ParsedPairingURI holds the validated fields decoded from ello://pair?v=1&....
type ParsedPairingURI struct {
	Version       string
	Endpoint      string
	Code          string
	Fingerprint   string
	Role          string
	ExpiresUnix   int64
	TransportHint TransportKind
}

// JoinNodeOptions configures JoinNode execution.
type JoinNodeOptions struct {
	PairingURI   string
	ConfigPath   string
	DeviceName   string
	HostID       string
	Capabilities []Capability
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

// ParsePairingURI strictly parses and validates ello://pair?v=1&..., rejecting
// authority smuggling, duplicate query keys, malleable base64url, non-root
// endpoint paths, and public cleartext HTTP endpoints.
func ParsePairingURI(rawURI string) (*ParsedPairingURI, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURI))
	if err != nil {
		return nil, fmt.Errorf("invalid pairing URI: %w", err)
	}
	if parsed.Scheme != pairingURIScheme || parsed.Host != pairingURIHost || parsed.User != nil || parsed.Fragment != "" {
		return nil, errors.New("invalid pairing URI scheme or host")
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return nil, errors.New("invalid pairing URI path")
	}
	params, err := parseStrictUniqueQuery(parsed.RawQuery)
	if err != nil {
		return nil, err
	}
	if params["v"] != pairingURIVersion {
		return nil, fmt.Errorf("unsupported pairing URI version %q", params["v"])
	}
	endpoint, err := decodePairingEndpoint(params["e"])
	if err != nil {
		return nil, err
	}
	code := params["c"]
	if rawCode, ok := b64URLDecodeNoPad(code); !ok || len(rawCode) != 16 {
		return nil, errors.New("invalid pairing code in pairing URI")
	}
	fp := params["fp"]
	if rawFP, ok := b64URLDecodeNoPad(fp); len(fp) != 11 || !ok || len(rawFP) != 8 {
		return nil, errors.New("invalid server fingerprint in pairing URI")
	}
	role, err := parsePairingRole(params["r"])
	if err != nil {
		return nil, err
	}
	exp, err := strconv.ParseInt(params["x"], 10, 64)
	if err != nil || exp < 0 {
		return nil, errors.New("invalid expiration timestamp in pairing URI")
	}
	hint, err := parsePairingTransport(params)
	if err != nil {
		return nil, err
	}
	return &ParsedPairingURI{
		Version:       pairingURIVersion,
		Endpoint:      endpoint,
		Code:          code,
		Fingerprint:   fp,
		Role:          role,
		ExpiresUnix:   exp,
		TransportHint: hint,
	}, nil
}

// VerifyPairingExchangeSignature verifies both that SHA-256(serverPublicKey)[:8]
// matches expectedFingerprint and that challengeSignature is a valid Ed25519
// signature over pairing_exchange_v1|<challenge>|<server_id>|<device_id>|<codeSHA256Hex>.
func VerifyPairingExchangeSignature(
	serverPublicKey string,
	expectedFingerprint string,
	challenge string,
	serverID string,
	deviceID string,
	codeSHA256Hex string,
	challengeSignature string,
) bool {
	rawPub, okPub := b64URLDecodeNoPad(serverPublicKey)
	rawSig, okSig := b64URLDecodeNoPad(challengeSignature)
	if !okPub || len(rawPub) != ed25519.PublicKeySize || !okSig || len(rawSig) != ed25519.SignatureSize {
		return false
	}
	pubSum := sha256.Sum256(rawPub)
	actualFP := base64.RawURLEncoding.EncodeToString(pubSum[:8])
	if actualFP != expectedFingerprint {
		return false
	}
	msg := fmt.Sprintf("pairing_exchange_v1|%s|%s|%s|%s", challenge, serverID, deviceID, codeSHA256Hex)
	return ed25519.Verify(ed25519.PublicKey(rawPub), []byte(msg), rawSig)
}

// JoinNode executes the execution-node pairing exchange: validates URI version,
// execution_node role (r=n), and expiration; sends a 128-bit challenge to
// POST /v1/pairing/exchange; verifies the server's public key fingerprint and
// Ed25519 challenge signature; and only then atomically saves node.json.
func JoinNode(ctx context.Context, opts JoinNodeOptions) (NodeConfig, error) {
	parsed, err := ParsePairingURI(opts.PairingURI)
	if err != nil {
		return NodeConfig{}, err
	}
	if parsed.Role != "execution_node" {
		return NodeConfig{}, errors.New("pairing URI role is ui_client (r=u), not execution_node (r=n)")
	}
	nowFn := opts.NowFunc
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	if parsed.ExpiresUnix <= nowFn().UTC().Unix() {
		return NodeConfig{}, errors.New("pairing URI has expired")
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
		hostID, err = ValidateSafeHostID(hostID)
	} else {
		hostID, err = GenerateDefaultHostID(deviceName)
	}
	if err != nil {
		return NodeConfig{}, err
	}

	caps := opts.Capabilities
	if len(caps) == 0 {
		caps = DefaultNodeCapabilities()
	} else {
		caps = dedupCapabilities(caps)
	}

	challengeBytes := make([]byte, 16)
	if _, err := rand.Read(challengeBytes); err != nil {
		return NodeConfig{}, fmt.Errorf("generate pairing challenge: %w", err)
	}
	challenge := base64.RawURLEncoding.EncodeToString(challengeBytes)

	exchange, err := executePairingExchange(ctx, opts, parsed, pairingExchangeRequest{
		Code:       parsed.Code,
		Challenge:  challenge,
		DeviceName: deviceName,
		Platform:   DetectNodePlatform(),
		HostID:     hostID,
	})
	if err != nil {
		return NodeConfig{}, err
	}
	if err := verifyExchangeResponse(exchange, parsed.Fingerprint, challenge, parsed.Code); err != nil {
		return NodeConfig{}, err
	}

	cfg := NodeConfig{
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
		return NodeConfig{}, err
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
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}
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
	codeHash := sha256.Sum256([]byte(code))
	codeHex := hex.EncodeToString(codeHash[:])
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

func parseStrictUniqueQuery(rawQuery string) (map[string]string, error) {
	params := make(map[string]string, 8)
	if rawQuery == "" {
		return params, nil
	}
	for _, pair := range strings.Split(rawQuery, "&") {
		if pair == "" {
			continue
		}
		rawK, rawV, _ := strings.Cut(pair, "=")
		k, err := url.QueryUnescape(rawK)
		if err != nil {
			return nil, fmt.Errorf("invalid query key: %w", err)
		}
		v, err := url.QueryUnescape(rawV)
		if err != nil {
			return nil, fmt.Errorf("invalid query value: %w", err)
		}
		if _, dup := params[k]; dup {
			return nil, fmt.Errorf("duplicate query parameter %q in pairing URI", k)
		}
		params[k] = v
	}
	return params, nil
}

func decodePairingEndpoint(encoded string) (string, error) {
	raw, ok := b64URLDecodeNoPad(encoded)
	if !ok || !utf8.Valid(raw) {
		return "", errors.New("invalid base64url endpoint in pairing URI")
	}
	endpoint := strings.TrimSpace(string(raw))
	if endpoint == "" {
		return "", errors.New("empty endpoint in pairing URI")
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("invalid endpoint URL in pairing URI")
	}
	if u.Path != "" && u.Path != "/" {
		return "", errors.New("endpoint URL must not contain a non-root path")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("unsupported endpoint scheme %q", u.Scheme)
	}
	if scheme == "http" && !isAllowedCleartextPairingHost(u.Hostname()) {
		return "", errors.New("public cleartext HTTP endpoint is not allowed")
	}
	return endpoint, nil
}

func isAllowedCleartextPairingHost(host string) bool {
	lower := strings.ToLower(strings.TrimSpace(host))
	if lower == "" {
		return false
	}
	if lower == "localhost" || strings.HasSuffix(lower, ".local") || strings.HasSuffix(lower, ".ts.net") {
		return true
	}
	return netguard.NewNetworkClassifier().AllowString(lower, netguard.BindModePrivate)
}

func parsePairingRole(raw string) (string, error) {
	switch raw {
	case "u":
		return "ui_client", nil
	case "n":
		return "execution_node", nil
	default:
		return "", fmt.Errorf("invalid role code %q in pairing URI", raw)
	}
}

func parsePairingTransport(params map[string]string) (TransportKind, error) {
	raw, exists := params["m"]
	if !exists || raw == "d" {
		return TransportDirect, nil
	}
	if raw == "r" {
		return TransportRelay, nil
	}
	return "", fmt.Errorf("invalid transport mode %q in pairing URI", raw)
}

func b64URLDecodeNoPad(s string) ([]byte, bool) {
	if s == "" || strings.ContainsAny(s, "=+/\r\n ") {
		return nil, false
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil {
		return nil, false
	}
	if base64.RawURLEncoding.EncodeToString(decoded) != s {
		return nil, false
	}
	return decoded, true
}
