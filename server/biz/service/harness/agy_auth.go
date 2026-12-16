package harness

import (
	"bufio"
	"context"
	"crypto/subtle"
	"fmt"
	"io"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/google/uuid"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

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

// AgySignInManager orchestrates the single-flight `agy acp --login` OAuth state
// machine (`starting -> waiting -> verifying -> signedIn|failed|cancelled|expired`).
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

	mu            sync.Mutex
	flow          *AgyAuthFlowStatus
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
		authMode:   string(AuthModeUnknown),
	}
}

// Start launches `agy acp --login` (or returns the already-active flow) and waits
// briefly for the validated Google OAuth URL to appear on stdout or stderr.
func (m *AgySignInManager) Start(ctx context.Context, req ...AgyAuthLoginRequest) (AgyAuthFlowStatus, error) {
	if m.breaker != nil {
		if err := m.breaker.AssertClosed(); err != nil {
			return m.flowSnapshotOrEmpty(), err
		}
	}
	intent := AgySignInIntentSignIn
	if len(req) > 0 && req[0].Intent == AgySignInIntentChangeAccount {
		intent = AgySignInIntentChangeAccount
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return AgyAuthFlowStatus{Phase: AgySignInCancelled, Intent: intent}, errno.ServiceUnavailable.WithMessage("AGY sign-in manager is closed.")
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
		m.flow = &AgyAuthFlowStatus{
			FlowID:           flowID,
			Intent:           intent,
			Phase:            AgySignInFailed,
			OpensHostBrowser: opensBrowser,
			ExpiresAt:        &expiresAt,
			Error:            &errMsg,
		}
		snap := *m.flow
		m.mu.Unlock()
		return snap, errno.HarnessProcessError.WithMessage(errMsg).WithCause(err)
	}

	urlReady := make(chan struct{})
	doneCh := make(chan struct{})
	m.flow = &AgyAuthFlowStatus{
		FlowID:           flowID,
		Intent:           intent,
		Phase:            AgySignInStarting,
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

	gopool.CtxGo(runCtx, func() {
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

func (m *AgySignInManager) launchLoginProcess(runCtx context.Context) (LoginProcess, error) {
	if m.launchFunc != nil {
		return m.launchFunc(runCtx)
	}
	env := SanitizeAgyACPEnv(baseHostEnv(), nil)
	mp, err := startManagedProcessWithMode(runCtx, m.cmdFactory, m.binary, []string{"acp", "--login"}, "", env, false)
	if err != nil {
		return nil, err
	}
	return &managedLoginProcess{mp: mp}, nil
}

// Status returns a secret-free OpenAPI-aligned AgyAuthStatusResponse snapshot.
func (m *AgySignInManager) Status() AgyAuthStatusResponse {
	m.mu.Lock()
	defer m.mu.Unlock()
	var flowCopy *AgyAuthFlowStatus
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
		mode = string(AuthModeUnknown)
	}
	return AgyAuthStatusResponse{
		Authenticated: authCopy,
		AuthMode:      mode,
		Flow:          flowCopy,
	}
}

// Complete validates the callback URL / CSRF state (constant-time comparison)
// and delivers the authorization code to `agy acp --login` stdin without
// leaking the secret anywhere.
func (m *AgySignInManager) Complete(ctx context.Context, req AgyAuthCompleteRequest) (AgyAuthFlowStatus, error) {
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
			m.flow.Phase = AgySignInFailed
			m.flow.Error = &errMsg
		}
		m.stopTimerLocked()
		snap := m.flowSnapshotLocked()
		m.mu.Unlock()
		return snap, errno.HarnessProcessError.WithMessage(errMsg)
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

func (m *AgySignInManager) prepareComplete(flowID, callbackState string, isURL bool) (LoginProcess, chan struct{}, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.flow == nil || (m.flow.Phase != AgySignInWaiting && m.flow.Phase != AgySignInStarting) {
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
	m.flow.Phase = AgySignInVerifying
	m.flow.Error = nil
	return m.proc, m.doneCh, nil
}

// Cancel terminates any active `agy acp --login` flow and marks it cancelled.
func (m *AgySignInManager) Cancel(ctx context.Context, flowID ...string) (*AgyAuthFlowStatus, error) {
	targetID := ""
	if len(flowID) > 0 {
		targetID = strings.TrimSpace(flowID[0])
	}
	m.mu.Lock()
	if targetID != "" && (m.flow == nil || m.flow.FlowID != targetID) {
		var snap *AgyAuthFlowStatus
		if m.flow != nil {
			cp := *m.flow
			snap = &cp
		}
		m.mu.Unlock()
		return snap, nil
	}
	mp := m.proc
	if m.flow != nil && isAgyFlowActive(m.flow.Phase) {
		m.flow.Phase = AgySignInCancelled
		m.flow.Error = nil
		m.proc = nil
		m.stopTimerLocked()
	}
	var snap *AgyAuthFlowStatus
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

func (m *AgySignInManager) watchProcess(runCtx context.Context, flowID string, mp LoginProcess, urlReady, doneCh chan struct{}) {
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
	gopool.CtxGo(runCtx, func() { scan(mp.Stdout()) })
	gopool.CtxGo(runCtx, func() { scan(mp.Stderr()) })
	wg.Wait()

	exitCode, _ := mp.Wait()
	m.finalizeWatchProcess(flowID, exitCode, mp.StderrText())
}

func (m *AgySignInManager) scanLoginStream(flowID string, r io.Reader, signalReady func()) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 16*1024), 256*1024)
	for scanner.Scan() {
		line := scanner.Text()
		m.recordRedactedOutputLine(flowID, line)
		if validURL := ExtractValidAgyOAuthURL(line); validURL != "" {
			parsed, err := url.Parse(validURL)
			if err != nil {
				continue
			}
			state := parsed.Query().Get("state")
			m.mu.Lock()
			if m.flow != nil && m.flow.FlowID == flowID && m.flow.Phase == AgySignInStarting {
				u := validURL
				m.flow.URL = &u
				m.flow.Phase = AgySignInWaiting
				m.expectedState = state
			}
			m.mu.Unlock()
			signalReady()
		}
	}
	_, _ = io.Copy(io.Discard, r)
}

func (m *AgySignInManager) recordRedactedOutputLine(flowID, rawLine string) {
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

func (m *AgySignInManager) finalizeWatchProcess(flowID string, exitCode int, stderrText string) {
	stderrSafe := m.sanitizeAuthError(stderrText)
	var invokeCallback bool
	m.mu.Lock()
	if m.flow != nil && m.flow.FlowID == flowID {
		m.stopTimerLocked()
		m.proc = nil
		switch m.flow.Phase {
		case AgySignInCancelled, AgySignInExpired:
			// Preserve terminal cancel/expired phase.
		default:
			if exitCode == 0 {
				m.flow.Phase = AgySignInSignedIn
				m.flow.Error = nil
				t := true
				m.authenticated = &t
				m.authMode = string(AuthModePersonalSubscription)
				invokeCallback = true
			} else {
				m.flow.Phase = AgySignInFailed
				joinedOut := strings.Join(m.outputLines, "\n")
				msg := firstNonEmpty(stderrSafe, m.sanitizeAuthError(joinedOut), fmt.Sprintf("AGY sign-in failed (exit code %d).", exitCode))
				m.flow.Error = &msg
			}
		}
	}
	m.mu.Unlock()

	if invokeCallback && m.onSignedIn != nil {
		m.onSignedIn()
	}
}

func (m *AgySignInManager) onExpired(flowID string) {
	m.mu.Lock()
	if m.flow == nil || m.flow.FlowID != flowID || !isAgyFlowActive(m.flow.Phase) {
		m.mu.Unlock()
		return
	}
	mp := m.proc
	m.proc = nil
	msg := "AGY sign-in timed out after 5 minutes."
	m.flow.Phase = AgySignInExpired
	m.flow.Error = &msg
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

func (m *AgySignInManager) flowSnapshotOrEmpty() AgyAuthFlowStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.flowSnapshotLocked()
}

func (m *AgySignInManager) flowSnapshotLocked() AgyAuthFlowStatus {
	if m.flow == nil {
		return AgyAuthFlowStatus{Intent: AgySignInIntentSignIn}
	}
	return *m.flow
}

func (m *AgySignInManager) sanitizeAuthError(raw string) string {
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
