package harness

import (
	"context"
	"io"
	"net/url"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	defaultAgyLoginTimeout = 5 * time.Minute
	maxAgyOAuthURLLen      = 16384
	maxAgyOAuthStateLen    = 512
	maxAgyLoginOutputLines = 200
)

// AgySignInIntent enumerates `POST /v1/harnesses/agy/auth/login` intents aligned with OpenAPI.
type AgySignInIntent string

// Canonical AgySignInIntent values.
const (
	AgySignInIntentSignIn        AgySignInIntent = "sign_in"
	AgySignInIntentChangeAccount AgySignInIntent = "change_account"
)

// AgySignInPhase enumerates the `agy acp --login` OAuth state machine phases aligned with OpenAPI.
type AgySignInPhase string

// Canonical AgySignInPhase values (matching OpenAPI `AgySignInPhase`).
const (
	AgySignInStarting  AgySignInPhase = "starting"
	AgySignInWaiting   AgySignInPhase = "waiting"
	AgySignInVerifying AgySignInPhase = "verifying"
	AgySignInSignedIn  AgySignInPhase = "signedIn"
	AgySignInFailed    AgySignInPhase = "failed"
	AgySignInCancelled AgySignInPhase = "cancelled"
	AgySignInExpired   AgySignInPhase = "expired"
)

// AgyAuthLoginRequest is the request payload for `POST /v1/harnesses/agy/auth/login`.
type AgyAuthLoginRequest struct {
	Intent AgySignInIntent `json:"intent,omitempty"`
}

// AgyAuthCompleteRequest is the request payload for `POST /v1/harnesses/agy/auth/complete`.
type AgyAuthCompleteRequest struct {
	FlowID    string `json:"flow_id"`
	CodeOrURL string `json:"code_or_url"`
}

// AgyAuthCancelRequest is the request payload for `POST /v1/harnesses/agy/auth/cancel`.
type AgyAuthCancelRequest struct {
	FlowID string `json:"flow_id"`
}

// AgyAuthFlowStatus is the secret-free real-time state snapshot of an `agy acp --login` flow
// aligned 1:1 with OpenAPI `AgyAuthFlowStatus`.
type AgyAuthFlowStatus struct {
	FlowID           string          `json:"flow_id"`
	Intent           AgySignInIntent `json:"intent"`
	Phase            AgySignInPhase  `json:"phase"`
	URL              *string         `json:"url"`
	OpensHostBrowser bool            `json:"opens_host_browser"`
	ExpiresAt        *string         `json:"expires_at"`
	Error            *string         `json:"error"`
}

// AgyAuthStatusResponse is the response payload for `GET /v1/harnesses/agy/auth/status`
// aligned 1:1 with OpenAPI `AgyAuthStatusResponse`.
type AgyAuthStatusResponse struct {
	Authenticated *bool              `json:"authenticated"`
	AuthMode      string             `json:"auth_mode"`
	Flow          *AgyAuthFlowStatus `json:"flow"`
}

var (
	agyURLScanRegex     = regexp.MustCompile(`https://accounts\.google\.com/[^\s"'<>` + "`" + `]+`)
	agySecretParamRegex = regexp.MustCompile(`(?i)(code|access_token|refresh_token|id_token|token|state)=[^\s&"'<>]+`)
)

// ValidateAgyOAuthURL strictly validates an OAuth authorization URL emitted by
// `agy acp --login`, requiring HTTPS `accounts.google.com`, an allowed OAuth
// path, `response_type=code`, a whitelisted `redirect_uri`, a non-empty `state`,
// and zero userinfo, fragments, or control characters.
func ValidateAgyOAuthURL(rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || len(trimmed) > maxAgyOAuthURLLen || containsWhitespaceOrControl(trimmed) {
		return "", errno.InvalidRequest.WithMessage("OAuth authorization URL is empty or contains invalid characters.")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", errno.InvalidRequest.WithMessage("OAuth authorization URL is malformed.")
	}
	if !strings.EqualFold(u.Scheme, "https") || !strings.EqualFold(u.Hostname(), "accounts.google.com") || u.Port() != "" {
		return "", errno.InvalidRequest.WithMessage("OAuth authorization URL host is not allowed.")
	}
	if u.User != nil || u.Fragment != "" {
		return "", errno.InvalidRequest.WithMessage("OAuth authorization URL must not include userinfo or fragment.")
	}
	if u.Path != "/o/oauth2/auth" && u.Path != "/o/oauth2/v2/auth" {
		return "", errno.InvalidRequest.WithMessage("OAuth authorization URL path is not an allowed Google OAuth endpoint.")
	}
	return validateAgyOAuthQuery(u, trimmed)
}

func validateAgyOAuthQuery(u *url.URL, canonical string) (string, error) {
	q := u.Query()
	respTypes := q["response_type"]
	if len(respTypes) != 1 || respTypes[0] != "code" {
		return "", errno.InvalidRequest.WithMessage("OAuth authorization URL must include response_type=code.")
	}
	redirs := q["redirect_uri"]
	if len(redirs) != 1 || strings.TrimSpace(redirs[0]) == "" {
		return "", errno.InvalidRequest.WithMessage("OAuth authorization URL must include a valid redirect_uri.")
	}
	if err := validateAgyCallbackURLString(redirs[0]); err != nil {
		return "", err
	}
	states := q["state"]
	if len(states) != 1 || states[0] == "" || len(states[0]) > maxAgyOAuthStateLen || containsWhitespaceOrControl(states[0]) {
		return "", errno.InvalidRequest.WithMessage("OAuth authorization URL must include a valid non-empty state.")
	}
	return canonical, nil
}

func validateAgyCallbackURLString(raw string) error {
	ru, err := url.Parse(raw)
	if err != nil {
		return errno.InvalidRequest.WithMessage("OAuth callback URL is malformed.")
	}
	return validateAgyCallbackURL(ru)
}

func validateAgyCallbackURL(ru *url.URL) error {
	if ru == nil || ru.User != nil || ru.Fragment != "" {
		return errno.InvalidRequest.WithMessage("OAuth callback URL must not contain userinfo or fragment.")
	}
	host := strings.ToLower(ru.Hostname())
	if strings.EqualFold(ru.Scheme, "https") && host == "antigravity.google" && ru.Port() == "" && ru.Path == "/oauth-callback" {
		return nil
	}
	if strings.EqualFold(ru.Scheme, "http") && (host == "127.0.0.1" || host == "localhost") {
		if port := ru.Port(); port != "" {
			n, err := strconv.Atoi(port)
			if err != nil || n < 1 || n > 65535 {
				return errno.InvalidRequest.WithMessage("OAuth loopback callback port is invalid.")
			}
		}
		return nil
	}
	return errno.InvalidRequest.WithMessage("OAuth callback URL host is not in the allowed whitelist.")
}

// ExtractValidAgyOAuthURL scans one subprocess output line and returns the
// first strictly validated Google OAuth URL, if any.
func ExtractValidAgyOAuthURL(line string) string {
	for _, match := range agyURLScanRegex.FindAllString(line, -1) {
		candidate := strings.TrimRight(match, ".,);]")
		if valid, err := ValidateAgyOAuthURL(candidate); err == nil {
			return valid
		}
	}
	return ""
}

// ExtractAgyLoginAnswer parses and validates a user-supplied OAuth callback URL
// or bare authorization code without ever embedding the secret value in errors.
func ExtractAgyLoginAnswer(raw string) (string, error) {
	code, _, _, err := parseAgyLoginAnswer(raw)
	return code, err
}

func parseAgyLoginAnswer(raw string) (code, state string, isURL bool, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxAgyOAuthURLLen {
		return "", "", false, errno.InvalidRequest.WithMessage("OAuth verification answer is required.")
	}
	if containsControlChar(trimmed) {
		return "", "", false, errno.InvalidRequest.WithMessage("OAuth verification answer contains invalid control characters.")
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		u, parseErr := url.Parse(trimmed)
		if parseErr != nil {
			return "", "", true, errno.InvalidRequest.WithMessage("OAuth callback URL is malformed.")
		}
		if err := validateAgyCallbackURL(u); err != nil {
			return "", "", true, err
		}
		q := u.Query()
		c := strings.TrimSpace(q.Get("code"))
		if c == "" || containsWhitespaceOrControl(c) {
			return "", "", true, errno.InvalidRequest.WithMessage("OAuth callback URL is missing a valid 'code' query parameter.")
		}
		return c, strings.TrimSpace(q.Get("state")), true, nil
	}
	if containsWhitespaceOrControl(trimmed) {
		return "", "", false, errno.InvalidRequest.WithMessage("OAuth verification code must not contain whitespace.")
	}
	return trimmed, "", false, nil
}

func containsControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func containsWhitespaceOrControl(s string) bool {
	for _, r := range s {
		if r <= 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// DetectOpensHostBrowser reports whether local `agy acp --login` will
// automatically open a host system browser on this host.
func DetectOpensHostBrowser() bool {
	for _, key := range []string{"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"} {
		if os.Getenv(key) != "" {
			return false
		}
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return true
	}
	return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
}

// LoginProcess abstracts the `agy acp --login` subprocess stdio lifecycle so unit
// tests can run virtual-clock synctest checks without OS pipe syscalls.
type LoginProcess interface {
	Stdout() io.Reader
	Stderr() io.Reader
	WriteLine(raw []byte) error
	CloseStdin()
	StderrText() string
	Wait() (int, error)
	Terminate(ctx context.Context, grace time.Duration) error
	ForceKill() error
}

type managedLoginProcess struct {
	mp *managedProcess
}

// Stdout returns the subprocess stdout reader.
func (p *managedLoginProcess) Stdout() io.Reader { return p.mp.stdout }

// Stderr returns the subprocess stderr reader (tee'd into bounded buffer).
func (p *managedLoginProcess) Stderr() io.Reader { return io.TeeReader(p.mp.stderr, p.mp.stderrB) }

// WriteLine writes one line to subprocess stdin.
func (p *managedLoginProcess) WriteLine(raw []byte) error { return p.mp.writeLine(raw) }

// CloseStdin closes subprocess stdin.
func (p *managedLoginProcess) CloseStdin() { p.mp.closeStdin() }

// StderrText returns captured stderr output.
func (p *managedLoginProcess) StderrText() string { return p.mp.stderrText() }

// Wait waits for the subprocess to exit.
func (p *managedLoginProcess) Wait() (int, error) { return p.mp.wait() }

// Terminate gracefully stops the subprocess tree.
func (p *managedLoginProcess) Terminate(ctx context.Context, g time.Duration) error {
	return p.mp.terminate(ctx, g)
}

// ForceKill immediately destroys the subprocess tree.
func (p *managedLoginProcess) ForceKill() error { return p.mp.forceKill() }

func isAgyFlowActive(p AgySignInPhase) bool {
	return p == AgySignInStarting || p == AgySignInWaiting || p == AgySignInVerifying
}
