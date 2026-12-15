package netguard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"runtime"
	"strings"
	"time"
)

// Default Tailscale LocalAPI connection parameters.
const (
	DefaultTailscaleTimeout   = 2 * time.Second
	DefaultTailscaleUnixSock  = "/var/run/tailscale/tailscaled.sock"
	DefaultTailscaleWinAddr   = "http://127.0.0.1:41112"
	maxTailscaleResponseBytes = 1 << 20
)

// Sentinel errors returned by the pure-stdlib Tailscale LocalAPI WhoIs client.
var (
	// ErrTailscaleUnavailable indicates the local tailscaled daemon could not be reached.
	ErrTailscaleUnavailable = errors.New("tailscale localapi unavailable")
	// ErrWhoIsNotFound indicates tailscaled has no peer identity for the queried address.
	ErrWhoIsNotFound = errors.New("tailscale whois peer not found")
	// ErrInvalidPeerAddr indicates a malformed peer IP or IP:port input.
	ErrInvalidPeerAddr = errors.New("invalid peer address for tailscale whois")
)

// TailscaleConfig configures the pure-stdlib Tailscale LocalAPI WhoIs client.
type TailscaleConfig struct {
	// SocketPath overrides the Unix domain socket path on Linux/macOS.
	SocketPath string
	// BaseURL overrides the HTTP base URL (e.g. http://127.0.0.1:41112 on Windows).
	BaseURL string
	// AuthToken sets optional Basic auth password (Windows SameUserProof token).
	AuthToken string
	// Timeout bounds each LocalAPI HTTP call (default 2s).
	Timeout time.Duration
	// Transport injects a custom http.RoundTripper for unit tests.
	Transport http.RoundTripper
}

// WhoIsResult captures the normalized Tailscale node and user identity.
type WhoIsResult struct {
	NodeID       int64
	StableID     string
	NodeName     string
	ComputedName string
	LoginName    string
	DisplayName  string
	Addresses    []string
	Tags         []string
}

type localAPIWhoIsPayload struct {
	Node struct {
		ID           int64    `json:"ID"`
		StableID     string   `json:"StableID"`
		Name         string   `json:"Name"`
		ComputedName string   `json:"ComputedName"`
		Addresses    []string `json:"Addresses"`
		Tags         []string `json:"Tags"`
	} `json:"Node"`
	UserProfile struct {
		LoginName   string `json:"LoginName"`
		DisplayName string `json:"DisplayName"`
	} `json:"UserProfile"`
}

// TailscaleClient queries tailscaled's /localapi/v0/whois endpoint using only
// Go's standard library (zero tsnet dependency).
type TailscaleClient struct {
	baseURL    string
	authToken  string
	httpClient *http.Client
}

// NewTailscaleClient constructs a pure-stdlib Tailscale LocalAPI client.
func NewTailscaleClient(cfg TailscaleConfig) *TailscaleClient {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTailscaleTimeout
	}
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	tr := cfg.Transport

	if tr == nil && runtime.GOOS != "windows" && baseURL == "" {
		sock := strings.TrimSpace(cfg.SocketPath)
		if sock == "" {
			sock = strings.TrimSpace(os.Getenv("TAILSCALE_LOCALAPI_SOCK"))
		}
		if sock == "" {
			sock = DefaultTailscaleUnixSock
		}
		baseURL = "http://local-tailscaled.sock"
		tr = &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", sock)
			},
		}
	}
	if baseURL == "" {
		baseURL = DefaultTailscaleWinAddr
	}
	return &TailscaleClient{
		baseURL:   baseURL,
		authToken: cfg.AuthToken,
		httpClient: &http.Client{
			Transport: tr,
			Timeout:   timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errors.New("tailscale localapi redirects are forbidden")
			},
		},
	}
}

// WhoIs queries /localapi/v0/whois?addr=... for peerAddr (either "ip" or
// "ip:port") and returns the authenticated Tailscale peer identity.
func (c *TailscaleClient) WhoIs(ctx context.Context, peerAddr string) (*WhoIsResult, error) {
	normalized, err := normalizeWhoIsPeer(peerAddr)
	if err != nil {
		return nil, err
	}
	endpoint := c.baseURL + "/localapi/v0/whois?addr=" + url.QueryEscape(normalized)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: build request", ErrTailscaleUnavailable)
	}
	req.Header.Set("Sec-Tailscale", "localapi")
	req.Header.Set("Accept", "application/json")
	if c.authToken != "" {
		req.SetBasicAuth("", c.authToken)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: localapi request failed", ErrTailscaleUnavailable)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTailscaleResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("%w: read localapi response", ErrTailscaleUnavailable)
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrWhoIsNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: localapi status %d", ErrTailscaleUnavailable, resp.StatusCode)
	}

	var raw localAPIWhoIsPayload
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("%w: decode localapi payload", ErrTailscaleUnavailable)
	}
	return &WhoIsResult{
		NodeID:       raw.Node.ID,
		StableID:     raw.Node.StableID,
		NodeName:     raw.Node.Name,
		ComputedName: raw.Node.ComputedName,
		LoginName:    raw.UserProfile.LoginName,
		DisplayName:  raw.UserProfile.DisplayName,
		Addresses:    raw.Node.Addresses,
		Tags:         raw.Node.Tags,
	}, nil
}

func normalizeWhoIsPeer(raw string) (string, error) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" || hasControlChar(cleaned) {
		return "", fmt.Errorf("%w: empty or control characters", ErrInvalidPeerAddr)
	}
	if ap, err := netip.ParseAddrPort(cleaned); err == nil {
		return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()).String(), nil
	}
	if addr, ok := NormalizeIP(cleaned); ok {
		return addr.String(), nil
	}
	return "", fmt.Errorf("%w: %q", ErrInvalidPeerAddr, cleaned)
}
