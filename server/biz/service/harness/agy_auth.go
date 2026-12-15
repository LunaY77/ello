package harness

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/google/uuid"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

const defaultAgyLoginTimeout = 5 * time.Minute

// AgyAuthState enumerates the AGY Google OAuth state machine phases.
type AgyAuthState string

// Canonical AgyAuthState values.
const (
	AgyAuthIdle      AgyAuthState = "idle"
	AgyAuthStarting  AgyAuthState = "starting"
	AgyAuthWaiting   AgyAuthState = "waiting"
	AgyAuthVerifying AgyAuthState = "verifying"
	AgyAuthSignedIn  AgyAuthState = "signed_in"
	AgyAuthFailed    AgyAuthState = "failed"
	AgyAuthCancelled AgyAuthState = "cancelled"
	AgyAuthExpired   AgyAuthState = "expired"
)

// AgyAuthStatus is the safe, secret-free response payload for HTTP-078/079/080/084.
type AgyAuthStatus struct {
	State       AgyAuthState `json:"state"`
	AttemptID   *string      `json:"attempt_id,omitempty"`
	AuthURL     *string      `json:"auth_url,omitempty"`
	Message     *string      `json:"message,omitempty"`
	StartedAt   *string      `json:"started_at,omitempty"`
	ExpiresAt   *string      `json:"expires_at,omitempty"`
	CompletedAt *string      `json:"completed_at,omitempty"`
}

// AgyAuthCompleteRequest carries the user-pasted callback URL or auth code.
type AgyAuthCompleteRequest struct {
	AttemptID string `json:"attempt_id,omitempty"`
	Answer    string `json:"answer"`
}

var (
	agyURLScanRegex = regexp.MustCompile(`https://accounts\.google\.com/[^\s"'<>]+`)
)

// ValidateAgyOAuthURL strictly validates an OAuth authorization URL emitted by
// `agy --login`, allowing only HTTPS `accounts.google.com` OAuth endpoints with
// valid callback redirects and zero embedded credentials or fragments.
func ValidateAgyOAuthURL(rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", errno.InvalidRequest.WithMessage("OAuth authorization URL is empty.")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", errno.InvalidRequest.WithMessage("OAuth authorization URL is malformed.")
	}
	if !strings.EqualFold(u.Scheme, "https") || !strings.EqualFold(u.Hostname(), "accounts.google.com") {
		return "", errno.InvalidRequest.WithMessage("OAuth authorization URL host is not allowed.")
	}
	if u.User != nil || u.Fragment != "" {
		return "", errno.InvalidRequest.WithMessage("OAuth authorization URL must not include userinfo or fragment.")
	}
	if !strings.HasPrefix(u.Path, "/o/oauth2/") && !strings.HasPrefix(u.Path, "/signin/oauth") && !strings.HasPrefix(u.Path, "/v3/signin") {
		return "", errno.InvalidRequest.WithMessage("OAuth authorization URL path is not an allowed Google OAuth endpoint.")
	}
	if redir := u.Query().Get("redirect_uri"); redir != "" {
		if err := validateAgyRedirectURI(redir); err != nil {
			return "", err
		}
	}
	return u.String(), nil
}

func validateAgyRedirectURI(raw string) error {
	ru, err := url.Parse(raw)
	if err != nil {
		return errno.InvalidRequest.WithMessage("OAuth redirect_uri is malformed.")
	}
	host := strings.ToLower(ru.Hostname())
	if strings.EqualFold(ru.Scheme, "https") && host == "antigravity.google" && strings.HasPrefix(ru.Path, "/oauth-callback") {
		return nil
	}
	if strings.EqualFold(ru.Scheme, "http") && (host == "localhost" || host == "127.0.0.1") {
		return nil
	}
	return errno.InvalidRequest.WithMessage("OAuth redirect_uri is not allowed.")
}

// ExtractAgyLoginAnswer parses a user-supplied OAuth callback URL or raw code
// without ever embedding the secret value in returned errors.
func ExtractAgyLoginAnswer(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errno.InvalidRequest.WithMessage("OAuth verification answer is required.")
	}
	if strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", errno.InvalidRequest.WithMessage("OAuth verification answer contains invalid control characters.")
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "http://") || strings.HasPrefix(strings.ToLower(trimmed), "https://") {
		u, err := url.Parse(trimmed)
		if err != nil {
			return "", errno.InvalidRequest.WithMessage("OAuth callback URL is malformed.")
		}
		code := strings.TrimSpace(u.Query().Get("code"))
		if code == "" {
			return "", errno.InvalidRequest.WithMessage("OAuth callback URL is missing the 'code' query parameter.")
		}
		if strings.ContainsAny(code, "\r\n\x00 ") {
			return "", errno.InvalidRequest.WithMessage("OAuth verification code contains invalid characters.")
		}
		return code, nil
	}
	if strings.ContainsAny(trimmed, " \t") {
		return "", errno.InvalidRequest.WithMessage("OAuth verification code must not contain whitespace.")
	}
	return trimmed, nil
}

// LoginProcess abstracts the `agy --login` subprocess stdio lifecycle so unit
// tests can run virtual-clock synctest checks without OS pipe syscalls.
type LoginProcess interface {
	Stdout() io.Reader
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

// AgySignInOptions configures AgySignInManager.
type AgySignInOptions struct {
	Binary     string
	CmdFactory CommandFactory
	LaunchFunc func(ctx context.Context) (LoginProcess, error)
	Timeout    time.Duration
	StopGrace  time.Duration
	Clock      func() time.Time
	Redactor   *eventbus.SecretRedactor
	Breaker    *AgyCircuitBreaker
	OnSignedIn func()
}

// AgySignInManager orchestrates the single-flight `agy --login` OAuth state
// machine (`starting -> waiting -> verifying -> signed_in|failed|cancelled|expired`).
// Raw OAuth codes and tokens are NEVER logged, returned, or included in errors.
type AgySignInManager struct {
	binary     string
	cmdFactory CommandFactory
	launchFunc func(ctx context.Context) (LoginProcess, error)
	timeout    time.Duration
	stopGrace  time.Duration
	clock      func() time.Time
	redactor   *eventbus.SecretRedactor
	breaker    *AgyCircuitBreaker
	onSignedIn func()

	mu          sync.Mutex
	state       AgyAuthState
	attemptID   string
	authURL     string
	message     string
	startedAt   string
	expiresAt   string
	completedAt string
	proc        LoginProcess
	timer       *time.Timer
	urlReadyCh  chan struct{}
	doneCh      chan struct{}
	closed      bool
}

// NewAgySignInManager constructs an AgySignInManager in idle state.
func NewAgySignInManager(opts AgySignInOptions) *AgySignInManager {
	bin := strings.TrimSpace(opts.Binary)
	if bin == "" {
		bin = "agy"
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultAgyLoginTimeout
	}
	grace := opts.StopGrace
	if grace <= 0 {
		grace = defaultStopGrace
	}
	clk := opts.Clock
	if clk == nil {
		clk = time.Now
	}
	return &AgySignInManager{
		binary:     bin,
		cmdFactory: opts.CmdFactory,
		launchFunc: opts.LaunchFunc,
		timeout:    timeout,
		stopGrace:  grace,
		clock:      clk,
		redactor:   defaultRedactor(opts.Redactor),
		breaker:    opts.Breaker,
		onSignedIn: opts.OnSignedIn,
		state:      AgyAuthIdle,
	}
}

// Start launches `agy --login` (or returns the already-active attempt) and waits
// briefly for the validated Google OAuth URL to appear.
func (m *AgySignInManager) Start(ctx context.Context) (AgyAuthStatus, error) {
	if m.breaker != nil {
		if err := m.breaker.AssertClosed(); err != nil {
			return m.Status(), err
		}
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return AgyAuthStatus{State: AgyAuthCancelled}, errno.ServiceUnavailable.WithMessage("AGY sign-in manager is closed.")
	}
	if m.state == AgyAuthStarting || m.state == AgyAuthWaiting || m.state == AgyAuthVerifying {
		st := m.statusLocked()
		m.mu.Unlock()
		return st, nil
	}

	runCtx := context.WithoutCancel(ctx)
	var lp LoginProcess
	var err error
	if m.launchFunc != nil {
		lp, err = m.launchFunc(runCtx)
	} else {
		env := SanitizeAgyACPEnv(baseHostEnv(), nil)
		var mp *managedProcess
		mp, err = startManagedProcess(runCtx, m.cmdFactory, m.binary, []string{"--login"}, "", env)
		if err == nil {
			lp = &managedLoginProcess{mp: mp}
		}
	}
	if err != nil {
		m.state = AgyAuthFailed
		m.message = "Failed to start AGY login process."
		m.completedAt = dal.FormatISO(m.clock().UTC())
		st := m.statusLocked()
		m.mu.Unlock()
		return st, errno.HarnessProcessError.WithMessage(m.message).WithCause(err)
	}

	now := m.clock().UTC()
	attemptID := "agy_auth_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	urlReady := make(chan struct{})
	doneCh := make(chan struct{})
	m.state = AgyAuthStarting
	m.attemptID = attemptID
	m.authURL = ""
	m.message = "Starting Google OAuth sign-in..."
	m.startedAt = dal.FormatISO(now)
	m.expiresAt = dal.FormatISO(now.Add(m.timeout))
	m.completedAt = ""
	m.proc = lp
	m.urlReadyCh = urlReady
	m.doneCh = doneCh
	m.timer = time.AfterFunc(m.timeout, func() {
		m.onExpired(attemptID)
	})
	m.mu.Unlock()

	gopool.CtxGo(runCtx, func() {
		m.watchProcess(attemptID, lp, urlReady, doneCh)
	})

	// Wait briefly for the OAuth URL or early exit so Start() usually returns waiting state directly.
	waitTimer := time.NewTimer(5 * time.Second)
	defer waitTimer.Stop()
	select {
	case <-urlReady:
	case <-ctx.Done():
	case <-waitTimer.C:
	}
	return m.Status(), nil
}

// Status returns a secret-free snapshot of the current OAuth login attempt.
func (m *AgySignInManager) Status() AgyAuthStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.statusLocked()
}

// Complete submits the user's OAuth callback URL or authorization code to the
// waiting `agy --login` subprocess stdin without leaking the secret anywhere.
func (m *AgySignInManager) Complete(ctx context.Context, req AgyAuthCompleteRequest) (AgyAuthStatus, error) {
	code, err := ExtractAgyLoginAnswer(req.Answer)
	if err != nil {
		return m.Status(), err
	}

	m.mu.Lock()
	if m.state != AgyAuthWaiting && m.state != AgyAuthStarting {
		st := m.statusLocked()
		m.mu.Unlock()
		return st, errno.Conflict.WithMessage("No active AGY login attempt is awaiting verification.")
	}
	if req.AttemptID != "" && req.AttemptID != m.attemptID {
		st := m.statusLocked()
		m.mu.Unlock()
		return st, errno.Conflict.WithMessage("AGY login attempt_id does not match the active attempt.")
	}
	mp := m.proc
	doneCh := m.doneCh
	m.state = AgyAuthVerifying
	m.message = "Verifying Google OAuth authorization..."
	m.mu.Unlock()

	if mp == nil {
		return m.Status(), errno.Conflict.WithMessage("AGY login process is no longer active.")
	}
	if err := mp.WriteLine([]byte(code)); err != nil {
		m.mu.Lock()
		m.state = AgyAuthFailed
		m.message = "Failed to deliver verification code to AGY login process."
		m.completedAt = dal.FormatISO(m.clock().UTC())
		m.stopTimerLocked()
		st := m.statusLocked()
		m.mu.Unlock()
		return st, errno.HarnessProcessError.WithMessage(m.message)
	}
	mp.CloseStdin()

	// Wait deterministically for the login subprocess to finish or timeout.
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	select {
	case <-doneCh:
		return m.Status(), nil
	case <-ctx.Done():
		return m.Status(), ctx.Err()
	case <-deadline.C:
		return m.Status(), nil
	}
}

// Cancel terminates any active `agy --login` attempt and marks it cancelled.
func (m *AgySignInManager) Cancel(ctx context.Context) (AgyAuthStatus, error) {
	m.mu.Lock()
	mp := m.proc
	active := m.state == AgyAuthStarting || m.state == AgyAuthWaiting || m.state == AgyAuthVerifying
	if active {
		m.state = AgyAuthCancelled
		m.message = "AGY sign-in cancelled."
		m.completedAt = dal.FormatISO(m.clock().UTC())
		m.proc = nil
		m.stopTimerLocked()
	}
	st := m.statusLocked()
	m.mu.Unlock()

	if mp != nil {
		_ = mp.Terminate(ctx, m.stopGrace)
	}
	return st, nil
}

// Close cancels any running login attempt and marks the manager closed.
func (m *AgySignInManager) Close() error {
	m.mu.Lock()
	m.closed = true
	mp := m.proc
	m.proc = nil
	m.stopTimerLocked()
	m.mu.Unlock()
	if mp != nil {
		_ = mp.ForceKill()
	}
	return nil
}

func (m *AgySignInManager) watchProcess(attemptID string, mp LoginProcess, urlReady, doneCh chan struct{}) {
	defer close(doneCh)
	var urlOnce sync.Once
	signalReady := func() { urlOnce.Do(func() { close(urlReady) }) }
	defer signalReady()

	scanner := bufio.NewScanner(mp.Stdout())
	scanner.Buffer(make([]byte, 0, 16*1024), 256*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if rawURL := agyURLScanRegex.FindString(line); rawURL != "" {
			if validURL, err := ValidateAgyOAuthURL(rawURL); err == nil {
				m.mu.Lock()
				if m.attemptID == attemptID && m.state == AgyAuthStarting {
					m.authURL = validURL
					m.state = AgyAuthWaiting
					m.message = "Open the Google OAuth URL in your browser and submit the verification code."
				}
				m.mu.Unlock()
				signalReady()
			}
		}
	}
	_, _ = io.Copy(io.Discard, mp.Stdout())
	exitCode, _ := mp.Wait()
	stderrSafe := m.sanitizeAuthError(mp.StderrText())

	var invokeCallback bool
	m.mu.Lock()
	if m.attemptID == attemptID {
		m.stopTimerLocked()
		m.proc = nil
		switch m.state {
		case AgyAuthCancelled, AgyAuthExpired:
			// Preserve terminal cancel/expired state.
		default:
			m.completedAt = dal.FormatISO(m.clock().UTC())
			if exitCode == 0 {
				m.state = AgyAuthSignedIn
				m.message = "Signed in to Google Antigravity."
				invokeCallback = true
			} else {
				m.state = AgyAuthFailed
				m.message = firstNonEmpty(stderrSafe, fmt.Sprintf("AGY sign-in failed (exit code %d).", exitCode))
			}
		}
	}
	m.mu.Unlock()

	if invokeCallback && m.onSignedIn != nil {
		m.onSignedIn()
	}
}

func (m *AgySignInManager) onExpired(attemptID string) {
	m.mu.Lock()
	if m.attemptID != attemptID || (m.state != AgyAuthStarting && m.state != AgyAuthWaiting && m.state != AgyAuthVerifying) {
		m.mu.Unlock()
		return
	}
	mp := m.proc
	m.proc = nil
	m.state = AgyAuthExpired
	m.message = "AGY sign-in timed out after 5 minutes."
	m.completedAt = dal.FormatISO(m.clock().UTC())
	m.timer = nil
	m.mu.Unlock()

	if mp != nil {
		_ = mp.ForceKill()
	}
}

func (m *AgySignInManager) stopTimerLocked() {
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
}

func (m *AgySignInManager) statusLocked() AgyAuthStatus {
	return AgyAuthStatus{
		State:       m.state,
		AttemptID:   strPtr(m.attemptID),
		AuthURL:     strPtr(m.authURL),
		Message:     strPtr(m.message),
		StartedAt:   strPtr(m.startedAt),
		ExpiresAt:   strPtr(m.expiresAt),
		CompletedAt: strPtr(m.completedAt),
	}
}

func (m *AgySignInManager) sanitizeAuthError(raw string) string {
	clean := strings.TrimSpace(m.redactor.RedactText(raw))
	if clean == "" {
		return ""
	}
	// Strip any query string tokens/codes that could appear in CLI diagnostics.
	if idx := strings.Index(clean, "code="); idx >= 0 {
		clean = clean[:idx] + "code=[REDACTED]"
	}
	if len(clean) > 240 {
		clean = clean[:240]
	}
	return clean
}
