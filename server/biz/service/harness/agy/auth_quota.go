package agy

// Google OAuth sign-in state machine (`agy acp --login`), URL/callback
// allowlist validation, and zero-billing `/usage` quota poller with
// `golang.org/x/sync/singleflight` coalescing and Billing Guard enforcement.
//
// Security invariants:
//   - Raw OAuth authorization codes, states, and tokens are NEVER logged,
//     stored in error messages, or returned by Status().
//   - Callback CSRF state is compared in constant time via crypto/subtle.
//   - Any `/usage` response reporting `num_turns > 0` or a non-empty
//     `conversation_id` immediately trips the ToS circuit breaker.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/url"
	"os"
	"regexp"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/singleflight"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

const (
	defaultAgyLoginTimeout  = 5 * time.Minute
	maxAgyOAuthURLLen       = 16384
	maxAgyOAuthStateLen     = 512
	maxAgyLoginOutputLines  = 200
	defaultQuotaDebounce    = 5 * time.Minute
	defaultQuotaForceGuard  = 30 * time.Second
	defaultQuotaStaleAfter  = 30 * time.Minute
	defaultQuotaBackoffBase = 30 * time.Second
	defaultQuotaBackoffMax  = 15 * time.Minute
	agyUsageTimeout         = 30 * time.Second
	agyUsageMaxStdoutBytes  = 512 * 1024
	agyUsageMaxStderrBytes  = 64 * 1024
)

// SignInIntent enumerates `POST /v1/harnesses/agy/auth/login` intents aligned with OpenAPI.
type SignInIntent string

// Canonical SignInIntent values.
const (
	SignInIntentSignIn        SignInIntent = "sign_in"
	SignInIntentChangeAccount SignInIntent = "change_account"
)

// SignInPhase enumerates the `agy acp --login` OAuth state machine phases aligned with OpenAPI.
type SignInPhase string

// Canonical SignInPhase values.
const (
	SignInStarting  SignInPhase = "starting"
	SignInWaiting   SignInPhase = "waiting"
	SignInVerifying SignInPhase = "verifying"
	SignInSignedIn  SignInPhase = "signedIn"
	SignInFailed    SignInPhase = "failed"
	SignInCancelled SignInPhase = "cancelled"
	SignInExpired   SignInPhase = "expired"
)

// AuthLoginRequest is the request payload for `POST /v1/harnesses/agy/auth/login`.
type AuthLoginRequest struct {
	Intent SignInIntent `json:"intent,omitempty"`
}

// AuthCompleteRequest is the request payload for `POST /v1/harnesses/agy/auth/complete`.
type AuthCompleteRequest struct {
	FlowID    string `json:"flow_id"`
	CodeOrURL string `json:"code_or_url"`
}

// AuthCancelRequest is the request payload for `POST /v1/harnesses/agy/auth/cancel`.
type AuthCancelRequest struct {
	FlowID string `json:"flow_id"`
}

// AuthFlowStatus is the secret-free real-time state snapshot of an `agy acp --login` flow.
type AuthFlowStatus struct {
	FlowID           string       `json:"flow_id"`
	Intent           SignInIntent `json:"intent"`
	Phase            SignInPhase  `json:"phase"`
	URL              *string      `json:"url"`
	OpensHostBrowser bool         `json:"opens_host_browser"`
	ExpiresAt        *string      `json:"expires_at"`
	Error            *string      `json:"error"`
}

// AuthStatusResponse is the response payload for `GET /v1/harnesses/agy/auth/status`.
type AuthStatusResponse struct {
	Authenticated *bool           `json:"authenticated"`
	AuthMode      string          `json:"auth_mode"`
	Flow          *AuthFlowStatus `json:"flow"`
}

var (
	agyURLScanRegex     = regexp.MustCompile(`https://accounts\.google\.com/[^\s"'<>` + "`" + `]+`)
	agySecretParamRegex = regexp.MustCompile(`(?i)(code|access_token|refresh_token|id_token|token|state)=[^\s&"'<>]+`)
)

// ValidateOAuthURL strictly validates an OAuth authorization URL emitted by
// `agy acp --login`.
func ValidateOAuthURL(rawURL string) (string, error) {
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

// ExtractValidOAuthURL scans one subprocess output line and returns the first
// strictly validated Google OAuth URL, if any.
func ExtractValidOAuthURL(line string) string {
	for _, match := range agyURLScanRegex.FindAllString(line, -1) {
		candidate := strings.TrimRight(match, ".,);]")
		if valid, err := ValidateOAuthURL(candidate); err == nil {
			return valid
		}
	}
	return ""
}

// ExtractLoginAnswer parses and validates a user-supplied OAuth callback URL or
// bare authorization code without ever embedding the secret value in errors.
func ExtractLoginAnswer(raw string) (string, error) {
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
	mp *core.ManagedProcess
}

// Stdout returns the subprocess stdout pipe.
func (p *managedLoginProcess) Stdout() io.Reader { return p.mp.Stdout() }

// Stderr returns the subprocess stderr pipe tee'd into the bounded stderr buffer.
func (p *managedLoginProcess) Stderr() io.Reader {
	return io.TeeReader(p.mp.Stderr(), p.mp.StderrBuffer())
}

// WriteLine writes one newline-delimited frame to subprocess stdin.
func (p *managedLoginProcess) WriteLine(b []byte) error { return p.mp.WriteLine(b) }

// CloseStdin closes subprocess stdin idempotently.
func (p *managedLoginProcess) CloseStdin() { p.mp.CloseStdin() }

// StderrText returns captured bounded stderr text.
func (p *managedLoginProcess) StderrText() string { return p.mp.StderrText() }

// Wait waits for the subprocess to exit and reaps it.
func (p *managedLoginProcess) Wait() (int, error) { return p.mp.Wait() }

// Terminate gracefully terminates the subprocess tree within grace.
func (p *managedLoginProcess) Terminate(ctx context.Context, g time.Duration) error {
	return p.mp.Terminate(ctx, g)
}

// ForceKill immediately destroys the subprocess tree.
func (p *managedLoginProcess) ForceKill() error { return p.mp.ForceKill() }

func isAgyFlowActive(p SignInPhase) bool {
	return p == SignInStarting || p == SignInWaiting || p == SignInVerifying
}

// SignInOptions configures SignInManager.
type SignInOptions struct {
	Binary     string
	CmdFactory core.CommandFactory
	LaunchFunc func(ctx context.Context) (LoginProcess, error)
	Timeout    time.Duration
	StopGrace  time.Duration
	Clock      func() time.Time
	Redactor   *eventbus.SecretRedactor
	Breaker    *CircuitBreaker
	OnSignedIn func()
}

// SignInManager orchestrates the single-flight `agy acp --login` OAuth state
// machine (`starting -> waiting -> verifying -> signedIn|failed|cancelled|expired`).
type SignInManager struct {
	binary     string
	cmdFactory core.CommandFactory
	launchFunc func(ctx context.Context) (LoginProcess, error)
	timeout    time.Duration
	stopGrace  time.Duration
	clock      func() time.Time
	redactor   *eventbus.SecretRedactor
	breaker    *CircuitBreaker
	onSignedIn func()

	mu            sync.Mutex
	flow          *AuthFlowStatus
	expectedState string
	authenticated *bool
	authMode      string
	outputLines   []string
	proc          LoginProcess
	timer         *time.Timer
	urlReadyCh    chan struct{}
	doneCh        chan struct{}
	closed        bool
}

// NewSignInManager constructs a SignInManager in idle state.
func NewSignInManager(opts SignInOptions) *SignInManager {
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
		grace = core.DefaultStopGrace
	}
	clk := opts.Clock
	if clk == nil {
		clk = time.Now
	}
	return &SignInManager{
		binary:     bin,
		cmdFactory: opts.CmdFactory,
		launchFunc: opts.LaunchFunc,
		timeout:    timeout,
		stopGrace:  grace,
		clock:      clk,
		redactor:   core.DefaultRedactor(opts.Redactor),
		breaker:    opts.Breaker,
		onSignedIn: opts.OnSignedIn,
		authMode:   string(core.AuthModeUnknown),
	}
}

// Start launches `agy acp --login` (or returns the already-active flow) and waits
// briefly for the validated Google OAuth URL to appear on stdout or stderr.
func (m *SignInManager) Start(ctx context.Context, req ...AuthLoginRequest) (AuthFlowStatus, error) {
	if m.breaker != nil {
		if err := m.breaker.AssertClosed(); err != nil {
			return m.flowSnapshotOrEmpty(), err
		}
	}
	intent := SignInIntentSignIn
	if len(req) > 0 && req[0].Intent == SignInIntentChangeAccount {
		intent = SignInIntentChangeAccount
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return AuthFlowStatus{Phase: SignInCancelled, Intent: intent}, errno.ServiceUnavailable.WithMessage("AGY sign-in manager is closed.")
	}
	if m.flow != nil && isAgyFlowActive(m.flow.Phase) {
		snap := *m.flow
		m.mu.Unlock()
		return snap, nil
	}

	runCtx := context.WithoutCancel(ctx)
	lp, err := m.launchLoginProcess(runCtx)
	now := m.clock().UTC()
	flowID := "agy_login_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	expiresAt := dal.FormatISO(now.Add(m.timeout))
	opensBrowser := DetectOpensHostBrowser()

	if err != nil {
		errMsg := "Failed to start AGY login process."
		m.flow = &AuthFlowStatus{
			FlowID:           flowID,
			Intent:           intent,
			Phase:            SignInFailed,
			OpensHostBrowser: opensBrowser,
			ExpiresAt:        &expiresAt,
			Error:            &errMsg,
		}
		snap := *m.flow
		m.mu.Unlock()
		return snap, errno.HarnessExecutionError.WithMessage(errMsg).WithCause(err)
	}

	urlReady := make(chan struct{})
	doneCh := make(chan struct{})
	m.flow = &AuthFlowStatus{
		FlowID:           flowID,
		Intent:           intent,
		Phase:            SignInStarting,
		OpensHostBrowser: opensBrowser,
		ExpiresAt:        &expiresAt,
	}
	m.expectedState = ""
	m.outputLines = nil
	m.proc = lp
	m.urlReadyCh = urlReady
	m.doneCh = doneCh
	m.timer = time.AfterFunc(m.timeout, func() {
		m.onExpired(flowID)
	})
	m.mu.Unlock()

	spawnLoginGoroutine(runCtx, func() {
		m.watchProcess(runCtx, flowID, lp, urlReady, doneCh)
	})

	waitTimer := time.NewTimer(5 * time.Second)
	defer waitTimer.Stop()
	select {
	case <-urlReady:
	case <-ctx.Done():
	case <-waitTimer.C:
	}
	return m.flowSnapshotOrEmpty(), nil
}

func (m *SignInManager) launchLoginProcess(runCtx context.Context) (LoginProcess, error) {
	if m.launchFunc != nil {
		return m.launchFunc(runCtx)
	}
	env := SanitizeACPEnv(core.BaseHostEnv(), nil)
	mp, err := core.StartManagedProcessWithMode(runCtx, m.cmdFactory, m.binary, []string{"acp", "--login"}, "", env, false)
	if err != nil {
		return nil, err
	}
	return &managedLoginProcess{mp: mp}, nil
}

// Status returns a secret-free OpenAPI-aligned AuthStatusResponse snapshot.
func (m *SignInManager) Status() AuthStatusResponse {
	m.mu.Lock()
	defer m.mu.Unlock()
	var flowCopy *AuthFlowStatus
	if m.flow != nil {
		cp := *m.flow
		flowCopy = &cp
	}
	var authCopy *bool
	if m.authenticated != nil {
		v := *m.authenticated
		authCopy = &v
	}
	mode := m.authMode
	if mode == "" {
		mode = string(core.AuthModeUnknown)
	}
	return AuthStatusResponse{
		Authenticated: authCopy,
		AuthMode:      mode,
		Flow:          flowCopy,
	}
}

// Complete validates the callback URL / CSRF state (constant-time comparison)
// and delivers the authorization code to `agy acp --login` stdin without
// leaking the secret anywhere.
func (m *SignInManager) Complete(ctx context.Context, req AuthCompleteRequest) (AuthFlowStatus, error) {
	code, callbackState, isURL, err := parseAgyLoginAnswer(req.CodeOrURL)
	if err != nil {
		return m.flowSnapshotOrEmpty(), err
	}

	mp, doneCh, err := m.prepareComplete(req.FlowID, callbackState, isURL)
	if err != nil {
		return m.flowSnapshotOrEmpty(), err
	}
	if err := mp.WriteLine([]byte(code)); err != nil {
		errMsg := "Failed to deliver verification code to AGY login process."
		m.mu.Lock()
		if m.flow != nil {
			m.flow.Phase = SignInFailed
			m.flow.Error = &errMsg
		}
		m.stopTimerLocked()
		snap := m.flowSnapshotLocked()
		m.mu.Unlock()
		return snap, errno.HarnessExecutionError.WithMessage(errMsg)
	}
	mp.CloseStdin()

	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	select {
	case <-doneCh:
		return m.flowSnapshotOrEmpty(), nil
	case <-ctx.Done():
		return m.flowSnapshotOrEmpty(), ctx.Err()
	case <-deadline.C:
		return m.flowSnapshotOrEmpty(), nil
	}
}

func (m *SignInManager) prepareComplete(flowID, callbackState string, isURL bool) (LoginProcess, chan struct{}, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.flow == nil || (m.flow.Phase != SignInWaiting && m.flow.Phase != SignInStarting) {
		return nil, nil, errno.Conflict.WithMessage("No active AGY login flow is awaiting verification.")
	}
	if flowID != "" && flowID != m.flow.FlowID {
		return nil, nil, errno.Conflict.WithMessage("AGY login flow_id does not match the active flow.")
	}
	if isURL {
		if m.expectedState == "" || callbackState == "" ||
			subtle.ConstantTimeCompare([]byte(callbackState), []byte(m.expectedState)) != 1 {
			return nil, nil, errno.InvalidRequest.WithMessage("OAuth callback state does not match the active login session.")
		}
	}
	if m.proc == nil {
		return nil, nil, errno.Conflict.WithMessage("AGY login process is no longer active.")
	}
	m.flow.Phase = SignInVerifying
	m.flow.Error = nil
	return m.proc, m.doneCh, nil
}

// Cancel terminates any active `agy acp --login` flow and marks it cancelled.
func (m *SignInManager) Cancel(ctx context.Context, flowID ...string) (*AuthFlowStatus, error) {
	targetID := ""
	if len(flowID) > 0 {
		targetID = strings.TrimSpace(flowID[0])
	}
	m.mu.Lock()
	if targetID != "" && (m.flow == nil || m.flow.FlowID != targetID) {
		var snap *AuthFlowStatus
		if m.flow != nil {
			cp := *m.flow
			snap = &cp
		}
		m.mu.Unlock()
		return snap, nil
	}
	mp := m.proc
	if m.flow != nil && isAgyFlowActive(m.flow.Phase) {
		m.flow.Phase = SignInCancelled
		m.flow.Error = nil
		m.proc = nil
		m.stopTimerLocked()
	}
	var snap *AuthFlowStatus
	if m.flow != nil {
		cp := *m.flow
		snap = &cp
	}
	m.mu.Unlock()

	if mp != nil {
		_ = mp.Terminate(ctx, m.stopGrace)
	}
	return snap, nil
}

// Close cancels any running login flow and marks the manager closed.
func (m *SignInManager) Close() error {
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

func (m *SignInManager) watchProcess(runCtx context.Context, flowID string, mp LoginProcess, urlReady, doneCh chan struct{}) {
	defer close(doneCh)
	var urlOnce sync.Once
	signalReady := func() { urlOnce.Do(func() { close(urlReady) }) }
	defer signalReady()

	var wg sync.WaitGroup
	scan := func(r io.Reader) {
		defer wg.Done()
		if r == nil {
			return
		}
		m.scanLoginStream(flowID, r, signalReady)
	}
	wg.Add(2)
	spawnLoginGoroutine(runCtx, func() { scan(mp.Stdout()) })
	spawnLoginGoroutine(runCtx, func() { scan(mp.Stderr()) })
	wg.Wait()

	exitCode, _ := mp.Wait()
	m.finalizeWatchProcess(flowID, exitCode, mp.StderrText())
}

// spawnLoginGoroutine runs fn on a dedicated goroutine with panic recovery
// rather than the process-global gopool. SignInManager is single-flight and
// infrequent (at most one active OAuth login flow), and spawning dedicated
// goroutines keeps stream readers inside the caller's execution domain
// (including Go 1.25 testing/synctest bubbles) instead of reusing pre-warmed
// global pool workers from outside the bubble.
func spawnLoginGoroutine(ctx context.Context, fn func()) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.ErrorContext(ctx, "recovered panic in AGY sign-in goroutine",
					"panic", r,
					"stack", string(debug.Stack()),
				)
			}
		}()
		fn()
	}()
}

func (m *SignInManager) scanLoginStream(flowID string, r io.Reader, signalReady func()) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 16*1024), 256*1024)
	for scanner.Scan() {
		line := scanner.Text()
		m.recordRedactedOutputLine(flowID, line)
		if validURL := ExtractValidOAuthURL(line); validURL != "" {
			parsed, err := url.Parse(validURL)
			if err != nil {
				continue
			}
			state := parsed.Query().Get("state")
			m.mu.Lock()
			if m.flow != nil && m.flow.FlowID == flowID && m.flow.Phase == SignInStarting {
				u := validURL
				m.flow.URL = &u
				m.flow.Phase = SignInWaiting
				m.expectedState = state
			}
			m.mu.Unlock()
			signalReady()
		}
	}
	_, _ = io.Copy(io.Discard, r)
}

func (m *SignInManager) recordRedactedOutputLine(flowID, rawLine string) {
	clean := m.sanitizeAuthError(rawLine)
	if clean == "" {
		return
	}
	m.mu.Lock()
	if m.flow != nil && m.flow.FlowID == flowID && len(m.outputLines) < maxAgyLoginOutputLines {
		m.outputLines = append(m.outputLines, clean)
	}
	m.mu.Unlock()
}

func (m *SignInManager) finalizeWatchProcess(flowID string, exitCode int, stderrText string) {
	stderrSafe := m.sanitizeAuthError(stderrText)
	var invokeCallback bool
	m.mu.Lock()
	if m.flow != nil && m.flow.FlowID == flowID {
		m.stopTimerLocked()
		m.proc = nil
		switch m.flow.Phase {
		case SignInCancelled, SignInExpired:
		default:
			if exitCode == 0 {
				m.flow.Phase = SignInSignedIn
				m.flow.Error = nil
				t := true
				m.authenticated = &t
				m.authMode = string(core.AuthModePersonalSubscription)
				invokeCallback = true
			} else {
				m.flow.Phase = SignInFailed
				joinedOut := strings.Join(m.outputLines, "\n")
				msg := core.FirstNonEmpty(stderrSafe, m.sanitizeAuthError(joinedOut), fmt.Sprintf("AGY sign-in failed (exit code %d).", exitCode))
				m.flow.Error = &msg
			}
		}
	}
	m.mu.Unlock()

	if invokeCallback && m.onSignedIn != nil {
		m.onSignedIn()
	}
}

func (m *SignInManager) onExpired(flowID string) {
	m.mu.Lock()
	if m.flow == nil || m.flow.FlowID != flowID || !isAgyFlowActive(m.flow.Phase) {
		m.mu.Unlock()
		return
	}
	mp := m.proc
	m.proc = nil
	msg := formatSignInTimeoutMessage(m.timeout)
	m.flow.Phase = SignInExpired
	m.flow.Error = &msg
	m.timer = nil
	m.mu.Unlock()

	if mp != nil {
		_ = mp.ForceKill()
	}
}

func formatSignInTimeoutMessage(d time.Duration) string {
	if d > 0 && d%time.Minute == 0 {
		mins := int(d / time.Minute)
		if mins == 1 {
			return "AGY sign-in timed out after 1 minute."
		}
		return fmt.Sprintf("AGY sign-in timed out after %d minutes.", mins)
	}
	return fmt.Sprintf("AGY sign-in timed out after %s.", d.Round(time.Millisecond))
}

func (m *SignInManager) stopTimerLocked() {
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
}

func (m *SignInManager) flowSnapshotOrEmpty() AuthFlowStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.flowSnapshotLocked()
}

func (m *SignInManager) flowSnapshotLocked() AuthFlowStatus {
	if m.flow == nil {
		return AuthFlowStatus{Intent: SignInIntentSignIn}
	}
	return *m.flow
}

func (m *SignInManager) sanitizeAuthError(raw string) string {
	clean := strings.TrimSpace(m.redactor.RedactText(raw))
	if clean == "" {
		return ""
	}
	clean = agySecretParamRegex.ReplaceAllString(clean, "$1=[REDACTED]")
	if len(clean) > 240 {
		clean = clean[:240]
	}
	return clean
}

// --- Zero-Billing `/usage` Quota Poller & Parser ---

// QuotaWindow enumerates quota reset windows aligned with OpenAPI `AgyQuotaWindow`.
type QuotaWindow string

// Canonical QuotaWindow values.
const (
	QuotaWindow5h      QuotaWindow = "5h"
	QuotaWindowWeekly  QuotaWindow = "weekly"
	QuotaWindowUnknown QuotaWindow = "unknown"
)

// QuotaStatus enumerates AGY quota poll states aligned with OpenAPI `AgyQuotaStatus`.
type QuotaStatus string

// Canonical QuotaStatus values.
const (
	QuotaStatusOK                 QuotaStatus = "ok"
	QuotaStatusMissingCredentials QuotaStatus = "missing_credentials"
	QuotaStatusNoSubscription     QuotaStatus = "no_subscription"
	QuotaStatusRateLimited        QuotaStatus = "rate_limited"
	QuotaStatusUnavailable        QuotaStatus = "unavailable"
	QuotaStatusError              QuotaStatus = "error"
)

var (
	agyLimitRemainingSuffix = regexp.MustCompile(`(?i)\s*limit\s+remaining\s*$`)
	agyWindowMinutesMap     = map[QuotaWindow]int{
		QuotaWindow5h:      300,
		QuotaWindowWeekly:  10080,
		QuotaWindowUnknown: 0,
	}
)

// QuotaBucket describes one Antigravity model-pool quota bucket.
type QuotaBucket struct {
	ID                string      `json:"id"`
	Group             string      `json:"group"`
	Label             string      `json:"label"`
	Window            QuotaWindow `json:"window"`
	WindowMinutes     int         `json:"window_minutes"`
	RemainingFraction float64     `json:"remaining_fraction"`
	UsedPercent       int         `json:"used_percent"`
	ResetsAt          *string     `json:"resets_at"`
}

// QuotaSnapshot is the response payload for AGY quota read and refresh endpoints.
type QuotaSnapshot struct {
	Status                 QuotaStatus   `json:"status"`
	FetchedAt              *string       `json:"fetched_at"`
	Stale                  bool          `json:"stale"`
	ErrorMessage           *string       `json:"error_message"`
	Buckets                []QuotaBucket `json:"buckets"`
	MostConstrainedPercent *int          `json:"most_constrained_percent"`
}

// UsageProbeFunc executes the zero-billing AGY usage probe command and returns
// raw stdout bytes (injectable in unit tests).
type UsageProbeFunc func(ctx context.Context) ([]byte, error)

// QuotaOptions configures QuotaPoller.
type QuotaOptions struct {
	Binary           string
	CmdFactory       core.CommandFactory
	ProbeFunc        UsageProbeFunc
	SkipUnseededFn   func() bool
	Disabled         bool
	Breaker          *CircuitBreaker
	LoginRevisionFn  func() int64
	Redactor         *eventbus.SecretRedactor
	Clock            func() time.Time
	DebounceInterval time.Duration
	ForceGuard       time.Duration
	StaleAfter       time.Duration
	BackoffBase      time.Duration
	BackoffMax       time.Duration
}

// QuotaPoller caches AGY `/usage` quota snapshots with 5m debounce, 30s
// force-refresh guard, 30m stale detection, exponential backoff, billing guard,
// `golang.org/x/sync/singleflight` deduplication, and login-revision race protection.
type QuotaPoller struct {
	probeFn         UsageProbeFunc
	disabled        bool
	breaker         *CircuitBreaker
	loginRevisionFn func() int64
	redactor        *eventbus.SecretRedactor
	clock           func() time.Time
	debounce        time.Duration
	forceGuard      time.Duration
	staleAfter      time.Duration
	backoffBase     time.Duration
	backoffMax      time.Duration

	flight singleflight.Group

	mu             sync.Mutex
	snapshot       QuotaSnapshot
	hasSnapshot    bool
	lastUpdatedAt  time.Time
	lastAttemptAt  time.Time
	failureStreak  int
	nextAllowedAt  time.Time
	cachedLoginRev int64
}

// NewQuotaPoller constructs a QuotaPoller.
func NewQuotaPoller(opts QuotaOptions) *QuotaPoller {
	clk := opts.Clock
	if clk == nil {
		clk = time.Now
	}
	probeFn := opts.ProbeFunc
	if probeFn == nil {
		bin := strings.TrimSpace(opts.Binary)
		if bin == "" {
			bin = "agy"
		}
		skipUnseededFn := opts.SkipUnseededFn
		if skipUnseededFn == nil && opts.CmdFactory == nil {
			skipUnseededFn = func() bool {
				home, err := os.UserHomeDir()
				if err != nil {
					return true
				}
				return !hasLocalAgyAuthSeed(home)
			}
		}
		probeFn = defaultAgyUsageProbe(bin, opts.CmdFactory, skipUnseededFn)
	}
	return &QuotaPoller{
		probeFn:         probeFn,
		disabled:        opts.Disabled,
		breaker:         opts.Breaker,
		loginRevisionFn: opts.LoginRevisionFn,
		redactor:        core.DefaultRedactor(opts.Redactor),
		clock:           clk,
		debounce:        positiveOrDefault(opts.DebounceInterval, defaultQuotaDebounce),
		forceGuard:      positiveOrDefault(opts.ForceGuard, defaultQuotaForceGuard),
		staleAfter:      positiveOrDefault(opts.StaleAfter, defaultQuotaStaleAfter),
		backoffBase:     positiveOrDefault(opts.BackoffBase, defaultQuotaBackoffBase),
		backoffMax:      positiveOrDefault(opts.BackoffMax, defaultQuotaBackoffMax),
		snapshot:        QuotaSnapshot{Status: QuotaStatusUnavailable, Buckets: []QuotaBucket{}},
	}
}

func positiveOrDefault(d, fallback time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return fallback
}

func defaultAgyUsageProbe(binary string, factory core.CommandFactory, skipUnseededFn func() bool) UsageProbeFunc {
	return func(ctx context.Context) ([]byte, error) {
		if skipUnseededFn != nil && skipUnseededFn() {
			return nil, errors.New("unauthenticated: no local AGY auth seed")
		}
		argv := []string{"-p", "/usage", "--output-format", "json", "--print-timeout", "20s"}
		if err := AssertNotToollessProxyArgv(argv); err != nil {
			return nil, err
		}
		env := buildAgyProbeEnv(core.BaseHostEnv())
		probeCtx, cancel := context.WithTimeout(ctx, agyUsageTimeout)
		defer cancel()
		stdout, stderr, code, err := core.RunGuardedCommandOutput(
			probeCtx, factory, binary, argv, env, agyUsageMaxStdoutBytes, agyUsageMaxStderrBytes,
		)
		if err != nil {
			msg := strings.TrimSpace(string(stderr))
			if msg == "" {
				msg = fmt.Sprintf("agy /usage exited with code %d: %v", code, err)
			}
			return nil, fmt.Errorf("%s", msg)
		}
		return stdout, nil
	}
}

// Get returns the cached AGY quota snapshot, coalescing concurrent refreshes
// via singleflight when uncached or past the 5-minute debounce window.
func (p *QuotaPoller) Get(ctx context.Context) (QuotaSnapshot, error) {
	if p.disabled {
		return QuotaSnapshot{Status: QuotaStatusUnavailable, Buckets: []QuotaBucket{}}, nil
	}
	now := p.clock()
	curRev := p.currentLoginRev()

	p.mu.Lock()
	shouldFetch := !p.hasSnapshot || p.cachedLoginRev != curRev || now.Sub(p.lastAttemptAt) >= p.debounce
	if shouldFetch && !p.nextAllowedAt.IsZero() && now.Before(p.nextAllowedAt) && p.cachedLoginRev == curRev {
		shouldFetch = false
	}
	if !shouldFetch {
		cached := p.snapshotWithStaleLocked(now)
		p.mu.Unlock()
		return cached, nil
	}
	p.mu.Unlock()

	return p.doSingleflightFetch(ctx, curRev)
}

// Refresh forces a quota refresh subject to the 30-second force-refresh guard
// (bypassed automatically after a login-revision bump) with singleflight deduplication.
func (p *QuotaPoller) Refresh(ctx context.Context) (QuotaSnapshot, error) {
	if p.disabled {
		return QuotaSnapshot{Status: QuotaStatusUnavailable, Buckets: []QuotaBucket{}}, nil
	}
	now := p.clock()
	curRev := p.currentLoginRev()

	p.mu.Lock()
	tooSoon := p.hasSnapshot && p.cachedLoginRev == curRev && now.Sub(p.lastAttemptAt) < p.forceGuard
	if tooSoon {
		cached := p.snapshotWithStaleLocked(now)
		p.mu.Unlock()
		return cached, nil
	}
	p.mu.Unlock()

	return p.doSingleflightFetch(ctx, curRev)
}

func (p *QuotaPoller) doSingleflightFetch(ctx context.Context, startRev int64) (QuotaSnapshot, error) {
	if err := ctx.Err(); err != nil {
		p.mu.Lock()
		snap := p.snapshotWithStaleLocked(p.clock())
		p.mu.Unlock()
		return snap, err
	}
	// Detach the shared singleflight fetch from the first caller's cancellation
	// so one aborted request cannot cancel an in-flight probe (or trigger backoff)
	// for coalesced sibling callers. Bound the detached context by agyUsageTimeout
	// while still honoring each caller's own ctx.Done() in the select below.
	ch := p.flight.DoChan("quota", func() (any, error) {
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agyUsageTimeout)
		defer cancel()
		return p.fetch(fetchCtx, startRev)
	})
	select {
	case res := <-ch:
		snap, _ := res.Val.(QuotaSnapshot)
		return snap, res.Err
	case <-ctx.Done():
		p.mu.Lock()
		snap := p.snapshotWithStaleLocked(p.clock())
		p.mu.Unlock()
		return snap, ctx.Err()
	}
}

// InvalidateOnSignIn clears backoff and forces the next Get/Refresh to re-probe.
func (p *QuotaPoller) InvalidateOnSignIn() {
	p.mu.Lock()
	p.failureStreak = 0
	p.nextAllowedAt = time.Time{}
	p.hasSnapshot = false
	p.mu.Unlock()
	p.flight.Forget("quota")
}

// ToUsageLimits adapts AGY quota buckets into *session.QuotaSnapshotForUsage
// for GET /v1/usage. Unseeded homes and disabled live probes short-circuit
// immediately inside Get without spawning a host subprocess.
func (p *QuotaPoller) ToUsageLimits(ctx context.Context) *session.QuotaSnapshotForUsage {
	if p == nil {
		return nil
	}
	snap, err := p.Get(ctx)
	if err != nil || len(snap.Buckets) == 0 {
		return nil
	}
	out := make([]session.QuotaLimitBucket, 0, len(snap.Buckets))
	for _, b := range snap.Buckets {
		out = append(out, session.QuotaLimitBucket{
			ID:          b.ID,
			Group:       b.Group,
			Label:       b.Label,
			UsedPercent: b.UsedPercent,
			ResetsAt:    b.ResetsAt,
		})
	}
	return &session.QuotaSnapshotForUsage{Buckets: out}
}

func (p *QuotaPoller) fetch(ctx context.Context, startRev int64) (QuotaSnapshot, error) {
	if p.breaker != nil {
		if err := p.breaker.AssertClosed(); err != nil {
			p.mu.Lock()
			snap := p.snapshotWithStaleLocked(p.clock())
			p.mu.Unlock()
			return snap, err
		}
	}

	raw, probeErr := p.probeFn(ctx)
	now := p.clock()
	if p.currentLoginRev() != startRev {
		p.mu.Lock()
		snap := p.snapshotWithStaleLocked(now)
		p.mu.Unlock()
		return snap, nil
	}

	if probeErr != nil {
		return p.recordFailure(now, startRev, probeErr.Error()), nil
	}
	buckets, billingTripped, parseErr := ParseUsageJSON(raw)
	if billingTripped {
		if p.breaker != nil {
			p.breaker.Trip(parseErr.Error(), errno.HarnessPolicyViolation.Code, DefaultAppealURL)
		}
		snap := p.recordFailure(now, startRev, parseErr.Error())
		return snap, parseErr
	}
	if parseErr != nil {
		return p.recordFailure(now, startRev, parseErr.Error()), nil
	}

	ts := dal.FormatISO(now.UTC())
	p.mu.Lock()
	p.snapshot = QuotaSnapshot{
		Status:                 QuotaStatusOK,
		FetchedAt:              &ts,
		Stale:                  false,
		ErrorMessage:           nil,
		Buckets:                buckets,
		MostConstrainedPercent: computeMostConstrainedPercent(buckets),
	}
	p.hasSnapshot = true
	p.lastUpdatedAt = now
	p.lastAttemptAt = now
	p.cachedLoginRev = startRev
	p.failureStreak = 0
	p.nextAllowedAt = time.Time{}
	snap := p.snapshotWithStaleLocked(now)
	p.mu.Unlock()
	return snap, nil
}

func (p *QuotaPoller) recordFailure(now time.Time, rev int64, rawErr string) QuotaSnapshot {
	clean := strings.TrimSpace(p.redactor.RedactText(rawErr))
	if m := DetectToSViolation(clean); m != nil && p.breaker != nil {
		p.breaker.Trip(m.Reason, m.ErrorCode, m.AppealURL)
	}
	status := ClassifyUsageError(clean)

	p.mu.Lock()
	p.lastAttemptAt = now
	p.cachedLoginRev = rev
	p.failureStreak++
	backoff := p.backoffBase << min(p.failureStreak-1, 8)
	if backoff > p.backoffMax {
		backoff = p.backoffMax
	}
	p.nextAllowedAt = now.Add(backoff)
	if !p.hasSnapshot {
		p.snapshot = QuotaSnapshot{
			Status:       status,
			Buckets:      []QuotaBucket{},
			ErrorMessage: core.StrPtr(clean),
		}
		p.hasSnapshot = true
	} else {
		p.snapshot.Status = status
		p.snapshot.ErrorMessage = core.StrPtr(clean)
	}
	snap := p.snapshotWithStaleLocked(now)
	p.mu.Unlock()
	return snap
}

func (p *QuotaPoller) snapshotWithStaleLocked(now time.Time) QuotaSnapshot {
	snap := p.snapshot
	if snap.Buckets == nil {
		snap.Buckets = []QuotaBucket{}
	}
	if !p.lastUpdatedAt.IsZero() && now.Sub(p.lastUpdatedAt) >= p.staleAfter {
		snap.Stale = true
	}
	return snap
}

func (p *QuotaPoller) currentLoginRev() int64 {
	if p.loginRevisionFn == nil {
		return 0
	}
	return p.loginRevisionFn()
}

type agyUsageEnvelope struct {
	NumTurns            json.RawMessage `json:"num_turns"`
	NumTurnsCamel       json.RawMessage `json:"numTurns"`
	ConversationID      json.RawMessage `json:"conversation_id"`
	ConversationIDCamel json.RawMessage `json:"conversationId"`
	Status              json.RawMessage `json:"status"`
	Error               json.RawMessage `json:"error"`
	Message             json.RawMessage `json:"message"`
	Command             json.RawMessage `json:"command"`
}

type agyUsageCommand struct {
	Name json.RawMessage `json:"name"`
	Data json.RawMessage `json:"data"`
}

type agyUsageData struct {
	Groups json.RawMessage `json:"groups"`
}

type agyUsageGroup struct {
	Name    json.RawMessage `json:"name"`
	Buckets json.RawMessage `json:"buckets"`
}

type agyUsageBucketRaw struct {
	Disabled               json.RawMessage `json:"disabled"`
	RemainingFraction      json.RawMessage `json:"remaining_fraction"`
	RemainingFractionCamel json.RawMessage `json:"remainingFraction"`
	Window                 json.RawMessage `json:"window"`
	ID                     json.RawMessage `json:"id"`
	Name                   json.RawMessage `json:"name"`
	Label                  json.RawMessage `json:"label"`
	ResetTime              json.RawMessage `json:"reset_time"`
	ResetsAt               json.RawMessage `json:"resets_at"`
	ResetAt                json.RawMessage `json:"reset_at"`
}

// ParseUsageJSON parses `agy -p /usage --output-format json --print-timeout 20s`
// output, filters disabled buckets, and enforces the Billing Guard.
func ParseUsageJSON(raw []byte) (buckets []QuotaBucket, billingTripped bool, err error) {
	envelope, ok := extractUsageJSONEnvelope(string(raw))
	if !ok {
		return nil, false, fmt.Errorf("parse agy usage json: no valid JSON object envelope found")
	}
	if hasPositiveNonBoolTurns(envelope) {
		return nil, true, errno.HarnessPolicyViolation.WithMessage("AGY /usage probe unexpectedly executed a billed turn (num_turns > 0).")
	}
	cid1, _ := core.ExtractStrictJSONString(envelope.ConversationID)
	cid2, _ := core.ExtractStrictJSONString(envelope.ConversationIDCamel)
	if cid := strings.TrimSpace(core.FirstNonEmpty(cid1, cid2)); cid != "" {
		return nil, true, errno.HarnessPolicyViolation.WithMessage("AGY /usage probe unexpectedly opened a billed conversation_id.")
	}
	statusStr, _ := core.ExtractStrictJSONString(envelope.Status)
	if !strings.EqualFold(strings.TrimSpace(statusStr), "SUCCESS") {
		e1, _ := core.ExtractStrictJSONString(envelope.Error)
		e2, _ := core.ExtractStrictJSONString(envelope.Message)
		errMsg := core.FirstNonEmpty(e1, e2, "agy /usage returned non-SUCCESS status")
		return nil, false, fmt.Errorf("agy /usage status error: %s", errMsg)
	}
	if !core.IsJSONObject(envelope.Command) {
		return nil, false, fmt.Errorf("agy /usage response missing command.name=usage")
	}
	var cmd agyUsageCommand
	if err := json.Unmarshal(envelope.Command, &cmd); err != nil {
		return nil, false, fmt.Errorf("agy /usage response missing command.name=usage")
	}
	cmdName, _ := core.ExtractStrictJSONString(cmd.Name)
	if !strings.EqualFold(strings.TrimSpace(cmdName), "usage") {
		return nil, false, fmt.Errorf("agy /usage response missing command.name=usage")
	}
	if !core.IsJSONObject(cmd.Data) {
		return nil, false, fmt.Errorf("agy /usage response missing command.data")
	}
	var data agyUsageData
	if err := json.Unmarshal(cmd.Data, &data); err != nil {
		return nil, false, fmt.Errorf("agy /usage response missing command.data")
	}
	parsed, ok := parseAgyGroupBuckets(data.Groups)
	if !ok {
		return nil, false, fmt.Errorf("agy /usage response missing command.data.groups array")
	}
	return parsed, false, nil
}

// ClassifyUsageError classifies `/usage` error text into an OpenAPI QuotaStatus.
func ClassifyUsageError(text string) QuotaStatus {
	lower := strings.ToLower(text)
	for _, tok := range []string{"unauthenticated", "authentication required", "401", "not logged in"} {
		if strings.Contains(lower, tok) {
			return QuotaStatusMissingCredentials
		}
	}
	for _, tok := range []string{"permission_denied", "403", "subscription_required", "no subscription"} {
		if strings.Contains(lower, tok) {
			return QuotaStatusNoSubscription
		}
	}
	for _, tok := range []string{"resource_exhausted", "429", "rate limit", "quota exceeded"} {
		if strings.Contains(lower, tok) {
			return QuotaStatusRateLimited
		}
	}
	return QuotaStatusError
}

func extractUsageJSONEnvelope(stdoutText string) (agyUsageEnvelope, bool) {
	for _, line := range strings.Split(stdoutText, "\n") {
		trimmed := bytes.TrimSpace([]byte(line))
		if len(trimmed) == 0 || trimmed[0] != '{' {
			continue
		}
		var env agyUsageEnvelope
		if err := json.Unmarshal(trimmed, &env); err == nil {
			return env, true
		}
	}
	trimmedAll := bytes.TrimSpace([]byte(stdoutText))
	if len(trimmedAll) > 0 && trimmedAll[0] == '{' {
		var env agyUsageEnvelope
		if err := json.Unmarshal(trimmedAll, &env); err == nil {
			return env, true
		}
	}
	return agyUsageEnvelope{}, false
}

func hasPositiveNonBoolTurns(env agyUsageEnvelope) bool {
	for _, raw := range []json.RawMessage{env.NumTurns, env.NumTurnsCamel} {
		if v, ok := core.ParseStrictJSONNumber(raw); ok && v > 0 {
			return true
		}
	}
	return false
}

func parseAgyGroupBuckets(groupsRaw json.RawMessage) ([]QuotaBucket, bool) {
	trimmed := bytes.TrimSpace(groupsRaw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, false
	}
	var rawGroups []json.RawMessage
	if err := json.Unmarshal(trimmed, &rawGroups); err != nil {
		return nil, false
	}
	buckets := make([]QuotaBucket, 0, len(rawGroups)*2)
	for _, grpRaw := range rawGroups {
		if !core.IsJSONObject(grpRaw) {
			continue
		}
		var grp agyUsageGroup
		if err := json.Unmarshal(grpRaw, &grp); err != nil {
			continue
		}
		gName, _ := core.ExtractStrictJSONString(grp.Name)
		groupName := strings.TrimSpace(gName)
		if groupName == "" {
			groupName = "Antigravity"
		}
		bTrimmed := bytes.TrimSpace(grp.Buckets)
		if len(bTrimmed) == 0 || bTrimmed[0] != '[' {
			continue
		}
		var rawBuckets []json.RawMessage
		if err := json.Unmarshal(bTrimmed, &rawBuckets); err != nil {
			continue
		}
		for _, bRaw := range rawBuckets {
			if parsed, ok := parseSingleAgyBucket(groupName, bRaw); ok {
				buckets = append(buckets, parsed)
			}
		}
	}
	return buckets, true
}

func parseSingleAgyBucket(groupName string, raw json.RawMessage) (QuotaBucket, bool) {
	if !core.IsJSONObject(raw) {
		return QuotaBucket{}, false
	}
	var b agyUsageBucketRaw
	if err := json.Unmarshal(raw, &b); err != nil {
		return QuotaBucket{}, false
	}
	if disabled, ok := core.ParseStrictJSONBool(b.Disabled); ok && disabled {
		return QuotaBucket{}, false
	}
	rem, hasRem := core.ParseStrictJSONNumber(b.RemainingFraction)
	if !hasRem {
		rem, hasRem = core.ParseStrictJSONNumber(b.RemainingFractionCamel)
	}
	if !hasRem {
		return QuotaBucket{}, false
	}
	if rem < 0 {
		rem = 0
	}
	if rem > 1 {
		rem = 1
	}
	usedPct := int(math.Round((1.0 - rem) * 100.0))
	if usedPct < 0 {
		usedPct = 0
	}
	if usedPct > 100 {
		usedPct = 100
	}
	winRaw, _ := core.ExtractStrictJSONString(b.Window)
	win := normalizeAgyQuotaWindow(winRaw)
	bID, _ := core.ExtractStrictJSONString(b.ID)
	bucketID := strings.TrimSpace(core.FirstNonEmpty(bID, fmt.Sprintf("%s-%s", strings.ToLower(groupName), win)))
	bName, _ := core.ExtractStrictJSONString(b.Name)
	bLabel, _ := core.ExtractStrictJSONString(b.Label)
	rawName := core.FirstNonEmpty(bName, bLabel, string(win))
	rt1, _ := core.ExtractStrictJSONString(b.ResetTime)
	rt2, _ := core.ExtractStrictJSONString(b.ResetsAt)
	rt3, _ := core.ExtractStrictJSONString(b.ResetAt)
	return QuotaBucket{
		ID:                bucketID,
		Group:             groupName,
		Label:             normalizeAgyQuotaLabel(rawName, win),
		Window:            win,
		WindowMinutes:     agyWindowMinutesMap[win],
		RemainingFraction: rem,
		UsedPercent:       usedPct,
		ResetsAt:          normalizeAgyResetTime(core.FirstNonEmpty(rt1, rt2, rt3)),
	}, true
}

func normalizeAgyQuotaWindow(raw string) QuotaWindow {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "5h", "5_hour", "five_hour", "five-hour":
		return QuotaWindow5h
	case "weekly", "week", "7d":
		return QuotaWindowWeekly
	default:
		return QuotaWindowUnknown
	}
}

func normalizeAgyQuotaLabel(rawName string, win QuotaWindow) string {
	cleaned := strings.TrimSpace(agyLimitRemainingSuffix.ReplaceAllString(strings.TrimSpace(rawName), ""))
	if cleaned != "" {
		return cleaned
	}
	if win == QuotaWindow5h {
		return "5h"
	}
	if win == QuotaWindowWeekly {
		return "Weekly"
	}
	if s := strings.TrimSpace(rawName); s != "" {
		return s
	}
	return "Quota"
}

func normalizeAgyResetTime(raw string) *string {
	text := strings.TrimSpace(raw)
	if text == "" || strings.HasPrefix(text, "1970-01-01T00:00:00") {
		return nil
	}
	return &text
}

func computeMostConstrainedPercent(buckets []QuotaBucket) *int {
	if len(buckets) == 0 {
		return nil
	}
	maxUsed := buckets[0].UsedPercent
	for _, b := range buckets[1:] {
		if b.UsedPercent > maxUsed {
			maxUsed = b.UsedPercent
		}
	}
	return &maxUsed
}
