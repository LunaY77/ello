package github

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/service/connector/core"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/proc"
)

const (
	defaultGhAuthTimeout    = 10 * time.Second
	tokenPositiveCacheTTL   = 5 * time.Minute
	tokenNegativeCacheTTL   = 30 * time.Second
	tokenCacheMaxEntries    = 128
	githubAppRefreshMargin  = 5 * time.Minute
	minRSAKeyBits           = 2048
	githubAppJWTTTLSeconds  = 540
	ghCommandOutputCapBytes = 512 * 1024
)

var (
	requiredBaseScopes    = []string{"repo", "read:org"}
	optionalActionsScopes = []string{"workflow"}

	ghHostHeaderRe    = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]*(?::\d+)?)$`)
	ghLoggedInRe      = regexp.MustCompile(`(?i)Logged in to\s+(\S+)\s+account\s+([^\s(]+)(?:\s+\(([^)]+)\))?`)
	ghAltLoggedInRe   = regexp.MustCompile(`(?i)Logged in to\s+(\S+)\s+as\s+([^\s(]+)(?:\s+\(([^)]+)\))?`)
	ghFailedAccountRe = regexp.MustCompile(`(?i)Failed to log in to\s+(\S+)\s+account\s+([^\s(]+)(?:\s+\(([^)]+)\))?`)
	ghActiveAccountRe = regexp.MustCompile(`(?i)Active account:\s*(true|false)`)
	ghScopesRe        = regexp.MustCompile(`(?i)Token scopes:\s*(.+)$`)
)

type tokenCacheKey struct {
	host string
	user string
}

type tokenCacheEntry struct {
	token       string
	notFoundErr bool
	expiresAt   time.Time
}

type appTokenCacheKey struct {
	host           string
	appID          string
	installationID string
}

// ProcCommandRunner executes external CLI binaries under a pkg/proc.TreeGuard
// with strict argv safety validation and bounded output capture.
type ProcCommandRunner struct{}

// Run validates argv, launches the subprocess under proc.NewTreeGuard, enforces
// timeout, and reaps the entire process tree on cancellation.
func (r *ProcCommandRunner) Run(ctx context.Context, argv []string, env []string, timeout time.Duration) (CommandResult, error) {
	if len(argv) == 0 {
		return CommandResult{}, errno.ValidationError.WithMessage("Subprocess argv must not be empty.")
	}
	if err := AssertGitHubCLIArgvAllowed(argv); err != nil {
		return CommandResult{}, err
	}
	if timeout <= 0 {
		timeout = defaultGhAuthTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	guard, guardErr := proc.NewTreeGuard()
	if guardErr == nil {
		defer func() { _ = guard.Close() }()
	}

	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	cmd.Env = env
	var stdoutBuf, stderrBuf cappedBuffer
	stdoutBuf.limit = ghCommandOutputCapBytes
	stderrBuf.limit = ghCommandOutputCapBytes
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf
	if guard != nil {
		guard.ConfigureCmd(cmd)
	}
	if err := cmd.Start(); err != nil {
		return CommandResult{}, err
	}
	if guard != nil && cmd.Process != nil {
		_ = guard.Attach(cmd.Process.Pid)
	}

	doneCh := make(chan struct{})
	watchDone := make(chan struct{})
	if guard != nil {
		gopool.CtxGo(runCtx, func() {
			defer close(watchDone)
			select {
			case <-runCtx.Done():
				termCtx, termCancel := context.WithTimeout(context.WithoutCancel(runCtx), 2*time.Second)
				_, _ = guard.Terminate(termCtx, 2*time.Second)
				termCancel()
			case <-doneCh:
			}
		})
	} else {
		close(watchDone)
	}

	waitErr := cmd.Wait()
	close(doneCh)
	<-watchDone

	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return CommandResult{ExitCode: -1, Stdout: stdoutBuf.String(), Stderr: stderrBuf.String()}, context.DeadlineExceeded
	}
	exitCode := 0
	if waitErr != nil {
		var ee *exec.ExitError
		if errors.As(waitErr, &ee) {
			exitCode = ee.ExitCode()
		} else {
			return CommandResult{}, waitErr
		}
	}
	return CommandResult{ExitCode: exitCode, Stdout: stdoutBuf.String(), Stderr: stderrBuf.String()}, nil
}

type cappedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	rem := b.limit - b.buf.Len()
	if rem > 0 {
		if len(p) <= rem {
			_, _ = b.buf.Write(p)
		} else {
			_, _ = b.buf.Write(p[:rem])
		}
	}
	return len(p), nil
}

func (b *cappedBuffer) String() string { return b.buf.String() }

// GhAuthService probes local `gh` authentication status and resolves short-lived
// tokens for gh_cli, PAT, and GitHub App modes with bounded caching.
type GhAuthService struct {
	runner     CommandRunner
	httpClient *http.Client
	clock      func() time.Time
	timeout    time.Duration
	baseEnv    []string

	mu            sync.Mutex
	tokenCache    map[tokenCacheKey]tokenCacheEntry
	appTokenCache map[appTokenCacheKey]tokenCacheEntry
}

// NewGhAuthService builds a GhAuthService with optional injected runner and HTTP client.
// Redirects are always disabled on the HTTP client to prevent SSRF and App JWT leakage.
func NewGhAuthService(runner CommandRunner, httpClient *http.Client, clock func() time.Time) *GhAuthService {
	if runner == nil {
		runner = &ProcCommandRunner{}
	}
	safeClient := newNoRedirectHTTPClient(httpClient, defaultGhAuthTimeout)
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &GhAuthService{
		runner:        runner,
		httpClient:    safeClient,
		clock:         clock,
		timeout:       defaultGhAuthTimeout,
		tokenCache:    make(map[tokenCacheKey]tokenCacheEntry),
		appTokenCache: make(map[appTokenCacheKey]tokenCacheEntry),
	}
}

// ClearCache purges all cached short-lived tokens.
func (s *GhAuthService) ClearCache() {
	s.mu.Lock()
	clear(s.tokenCache)
	clear(s.appTokenCache)
	s.mu.Unlock()
}

// ProbeInventory runs `gh auth status` with a sanitized environment and parses accounts.
func (s *GhAuthService) ProbeInventory(ctx context.Context, requireWorkflowScope bool) GhAuthInventory {
	env := BuildSafeSubprocessEnv(s.baseEnv, false)
	res, err := s.runner.Run(ctx, []string{"gh", "auth", "status"}, env, s.timeout)
	if err != nil {
		warn := fmt.Sprintf("Failed to execute gh CLI: %v", err)
		installed := !errors.Is(err, exec.ErrNotFound)
		if !installed {
			warn = "gh CLI is not installed on this host."
		}
		checks := make([]GhScopeCheck, 0, len(requiredBaseScopes)+len(optionalActionsScopes))
		for _, sc := range requiredBaseScopes {
			checks = append(checks, GhScopeCheck{Scope: sc, Required: true, Present: false})
		}
		for _, sc := range optionalActionsScopes {
			checks = append(checks, GhScopeCheck{Scope: sc, Required: requireWorkflowScope, Present: false})
		}
		return GhAuthInventory{
			GhInstalled:         installed,
			Accounts:            []GhAccountInfo{},
			ScopeChecks:         checks,
			MissingScopesByHost: map[string][]string{},
			RefreshCommands:     map[string]string{},
			RawWarning:          &warn,
		}
	}
	combined := strings.TrimSpace(res.Stdout + "\n" + res.Stderr)
	return ParseGhAuthStatus(combined, requireWorkflowScope)
}

// GetGhAccountToken retrieves an account-isolated token from `gh auth token`
// (stripping GH_TOKEN/GITHUB_TOKEN from the subprocess environment).
func (s *GhAuthService) GetGhAccountToken(ctx context.Context, host, user string) (string, bool) {
	tok, err := s.GetGhAccountTokenWithErr(ctx, host, user)
	return tok, err == nil && tok != ""
}

// GetGhAccountTokenWithErr retrieves an account-isolated token from `gh auth token`,
// distinguishing a missing `gh` binary (errno.ServiceUnavailable) from an
// unauthenticated session (errno.ConnectorAuthError).
func (s *GhAuthService) GetGhAccountTokenWithErr(ctx context.Context, host, user string) (string, error) {
	normHost := strings.ToLower(strings.TrimSpace(host))
	if normHost == "" {
		normHost = "github.com"
	}
	normUser := strings.TrimSpace(user)
	key := tokenCacheKey{host: normHost, user: normUser}

	now := s.clock()
	s.mu.Lock()
	if entry, ok := s.tokenCache[key]; ok && now.Before(entry.expiresAt) {
		s.mu.Unlock()
		if entry.token != "" {
			return entry.token, nil
		}
		if entry.notFoundErr {
			return "", ghCLINotInstalledErr(normHost)
		}
		return "", ghCLINotAuthenticatedErr(normHost)
	}
	s.mu.Unlock()

	argv := []string{"gh", "auth", "token", "--hostname", normHost}
	if normUser != "" {
		argv = append(argv, "--user", normUser)
	}
	env := BuildSafeSubprocessEnv(s.baseEnv, true)
	res, err := s.runner.Run(ctx, argv, env, s.timeout)
	if errors.Is(err, exec.ErrNotFound) {
		s.storeTokenCache(key, tokenCacheEntry{notFoundErr: true, expiresAt: s.clock().Add(tokenNegativeCacheTTL)})
		return "", ghCLINotInstalledErr(normHost)
	}
	token := strings.TrimSpace(res.Stdout)
	if err != nil || res.ExitCode != 0 || token == "" {
		s.storeTokenCache(key, tokenCacheEntry{expiresAt: s.clock().Add(tokenNegativeCacheTTL)})
		return "", ghCLINotAuthenticatedErr(normHost)
	}
	s.storeTokenCache(key, tokenCacheEntry{token: token, expiresAt: s.clock().Add(tokenPositiveCacheTTL)})
	return token, nil
}

func ghCLINotInstalledErr(host string) error {
	return errno.ServiceUnavailable.
		WithMessage("gh CLI is not installed on this host; install GitHub CLI or switch connector auth_mode to pat/github_app.").
		WithDetails(map[string]string{
			"host":      host,
			"auth_mode": string(GitHubAuthCLI),
			"reason":    "gh_cli_not_installed",
		})
}

func ghCLINotAuthenticatedErr(host string) error {
	return errno.ConnectorAuthError.
		WithMessage(fmt.Sprintf("No active gh CLI token found for host %q.", host)).
		WithDetails(map[string]string{
			"host":      host,
			"auth_mode": string(GitHubAuthCLI),
			"reason":    "gh_cli_not_authenticated",
		})
}

func (s *GhAuthService) storeTokenCache(key tokenCacheKey, entry tokenCacheEntry) {
	s.mu.Lock()
	if len(s.tokenCache) >= tokenCacheMaxEntries {
		clear(s.tokenCache)
	}
	s.tokenCache[key] = entry
	s.mu.Unlock()
}

// ResolveToken resolves a bearer token and account label for the requested auth mode.
func (s *GhAuthService) ResolveToken(
	ctx context.Context,
	authMode AuthMode,
	host string,
	binding *AccountBinding,
	secrets core.SecretStore,
	secretRef *string,
	appID, installationID string,
) (token, account string, err error) {
	effHost := host
	effUser := ""
	if binding != nil {
		effHost = binding.Host
		effUser = binding.User
	}
	if effHost == "" {
		effHost = "github.com"
	}

	switch authMode {
	case "", GitHubAuthCLI:
		tok, tokErr := s.GetGhAccountTokenWithErr(ctx, effHost, effUser)
		if tokErr != nil {
			return "", "", tokErr
		}
		label := effUser
		if label == "" {
			label = "gh-default"
		}
		return tok, label, nil

	case GitHubAuthPAT:
		if secrets == nil || secretRef == nil {
			return "", "", errno.ConnectorAuthError.WithMessage("PAT mode requires a stored secret_ref.")
		}
		val, ok, rErr := secrets.Resolve(ctx, secretRef)
		if rErr != nil {
			return "", "", rErr
		}
		if !ok || strings.TrimSpace(val) == "" {
			return "", "", errno.ConnectorAuthError.WithMessage("Stored GitHub PAT secret could not be resolved.")
		}
		label := effUser
		if label == "" {
			label = "pat"
		}
		return strings.TrimSpace(val), label, nil

	case GitHubAuthApp:
		return s.resolveGitHubAppToken(ctx, effHost, secrets, secretRef, appID, installationID)

	default:
		return "", "", errno.ConnectorAuthError.WithMessage(fmt.Sprintf("Unsupported GitHub auth_mode %q.", authMode))
	}
}

func (s *GhAuthService) resolveGitHubAppToken(
	ctx context.Context,
	host string,
	secrets core.SecretStore,
	secretRef *string,
	appID, installationID string,
) (string, string, error) {
	if secrets == nil || secretRef == nil || strings.TrimSpace(appID) == "" || strings.TrimSpace(installationID) == "" {
		return "", "", errno.ConnectorAuthError.WithMessage("GitHub App mode requires app_id, installation_id, and stored private key.")
	}
	cleanInstall := strings.TrimSpace(installationID)
	if !numericIDRe.MatchString(cleanInstall) {
		return "", "", errno.ValidationError.WithMessage("GitHub App installation_id must be a positive integer.")
	}
	normHost, err := ValidateGitHubHost(host)
	if err != nil {
		return "", "", err
	}
	cacheKey := appTokenCacheKey{host: normHost, appID: strings.TrimSpace(appID), installationID: cleanInstall}
	s.mu.Lock()
	if entry, ok := s.appTokenCache[cacheKey]; ok && s.clock().Add(githubAppRefreshMargin).Before(entry.expiresAt) {
		s.mu.Unlock()
		return entry.token, "app:" + cacheKey.appID, nil
	}
	s.mu.Unlock()

	pemText, ok, err := secrets.Resolve(ctx, secretRef)
	if err != nil {
		return "", "", err
	}
	if !ok || strings.TrimSpace(pemText) == "" {
		return "", "", errno.ConnectorAuthError.WithMessage("Stored GitHub App private key could not be resolved.")
	}
	jwtTok, err := SignGitHubAppJWT(cacheKey.appID, pemText, s.clock())
	if err != nil {
		return "", "", err
	}
	apiBase, err := BuildGitHubAPIBaseURL(normHost)
	if err != nil {
		return "", "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiBase+"/app/installations/"+cleanInstall+"/access_tokens", http.NoBody)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+jwtTok)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", "", errno.ConnectorAuthError.WithMessage("GitHub App installation token exchange failed.").WithCause(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return "", "", errno.ConnectorAuthError.WithMessage(fmt.Sprintf("GitHub App installation token exchange rejected disallowed HTTP %d redirect.", resp.StatusCode))
	}
	if resp.StatusCode >= 400 {
		return "", "", errno.ConnectorAuthError.WithMessage(fmt.Sprintf("GitHub App installation token exchange failed with HTTP %d.", resp.StatusCode))
	}
	var payload struct {
		Token     string `json:"token"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil || payload.Token == "" {
		return "", "", errno.ConnectorAuthError.WithMessage("GitHub App installation token response missing token field.")
	}
	exp := s.clock().Add(time.Hour)
	if parsed, pErr := time.Parse(time.RFC3339, strings.TrimSpace(payload.ExpiresAt)); pErr == nil {
		exp = parsed.UTC()
	}
	s.mu.Lock()
	if len(s.appTokenCache) >= tokenCacheMaxEntries {
		clear(s.appTokenCache)
	}
	s.appTokenCache[cacheKey] = tokenCacheEntry{token: payload.Token, expiresAt: exp}
	s.mu.Unlock()
	return payload.Token, "app:" + cacheKey.appID, nil
}

// ParseGhAuthStatus parses combined `gh auth status` stdout and stderr into a
// structured GhAuthInventory, tolerating partial host failures.
func ParseGhAuthStatus(combinedOutput string, requireWorkflowScope bool) GhAuthInventory {
	accounts := collectGhAccounts(combinedOutput)
	activeAcc := selectActiveGhAccount(accounts)

	reqScopes := append([]string(nil), requiredBaseScopes...)
	if requireWorkflowScope {
		reqScopes = append(reqScopes, optionalActionsScopes...)
	}
	missingByHost, refreshCmds := evaluateGhHostScopes(accounts, reqScopes)
	checks := buildGhScopeChecks(activeAcc, requireWorkflowScope)

	var activeHost, activeUser, rawWarning *string
	if activeAcc != nil {
		h, u := activeAcc.Host, activeAcc.User
		activeHost, activeUser = &h, &u
	}
	if failedHosts := collectFailedHosts(accounts); len(failedHosts) > 0 {
		w := "Partial auth failure on hosts: " + strings.Join(failedHosts, ", ")
		rawWarning = &w
	}
	return GhAuthInventory{
		GhInstalled:         true,
		Accounts:            accounts,
		ActiveHost:          activeHost,
		ActiveUser:          activeUser,
		ScopeChecks:         checks,
		MissingScopesByHost: missingByHost,
		RefreshCommands:     refreshCmds,
		RawWarning:          rawWarning,
	}
}

func selectActiveGhAccount(accounts []GhAccountInfo) *GhAccountInfo {
	firstValidIdx := -1
	for i := range accounts {
		if !accounts[i].TokenValid {
			continue
		}
		if firstValidIdx < 0 {
			firstValidIdx = i
		}
		if accounts[i].Active {
			return &accounts[i]
		}
	}
	if firstValidIdx < 0 {
		return nil
	}
	accounts[firstValidIdx].Active = true
	return &accounts[firstValidIdx]
}

func buildGhScopeChecks(activeAcc *GhAccountInfo, requireWorkflowScope bool) []GhScopeCheck {
	activeScopeSet := make(map[string]struct{})
	if activeAcc != nil {
		for _, s := range activeAcc.Scopes {
			activeScopeSet[s] = struct{}{}
		}
	}
	checks := make([]GhScopeCheck, 0, len(requiredBaseScopes)+len(optionalActionsScopes))
	for _, s := range requiredBaseScopes {
		_, present := activeScopeSet[s]
		checks = append(checks, GhScopeCheck{Scope: s, Required: true, Present: present})
	}
	for _, s := range optionalActionsScopes {
		_, present := activeScopeSet[s]
		checks = append(checks, GhScopeCheck{Scope: s, Required: requireWorkflowScope, Present: present})
	}
	return checks
}

func collectGhAccounts(combined string) []GhAccountInfo {
	var accounts []GhAccountInfo
	var cur *GhAccountInfo
	flush := func() {
		if cur != nil {
			if cur.Scopes == nil {
				cur.Scopes = []string{}
			}
			accounts = append(accounts, *cur)
			cur = nil
		}
	}
	for _, rawLine := range strings.Split(combined, "\n") {
		stripped := strings.TrimSpace(rawLine)
		if stripped == "" {
			continue
		}
		if !strings.HasPrefix(rawLine, " ") && !strings.HasPrefix(rawLine, "\t") && ghHostHeaderRe.MatchString(stripped) {
			flush()
			continue
		}
		if m := ghLoggedInRe.FindStringSubmatch(stripped); m != nil {
			flush()
			cur = newAccountFromMatch(m, true, "")
			continue
		}
		if m := ghAltLoggedInRe.FindStringSubmatch(stripped); m != nil {
			flush()
			cur = newAccountFromMatch(m, true, "")
			continue
		}
		if m := ghFailedAccountRe.FindStringSubmatch(stripped); m != nil {
			flush()
			cur = newAccountFromMatch(m, false, stripped)
			continue
		}
		if cur != nil {
			applyGhAccountDetailLine(cur, stripped)
		}
	}
	flush()
	if accounts == nil {
		accounts = []GhAccountInfo{}
	}
	return accounts
}

func newAccountFromMatch(m []string, valid bool, errText string) *GhAccountInfo {
	src := strings.TrimSpace(m[3])
	if src == "" {
		src = "keyring"
	}
	var errPtr *string
	if errText != "" {
		e := errText
		errPtr = &e
	}
	return &GhAccountInfo{
		Host:       strings.ToLower(strings.TrimSpace(m[1])),
		User:       strings.TrimSpace(m[2]),
		Source:     src,
		Scopes:     []string{},
		TokenValid: valid,
		Error:      errPtr,
	}
}

func applyGhAccountDetailLine(cur *GhAccountInfo, stripped string) {
	if m := ghActiveAccountRe.FindStringSubmatch(stripped); m != nil {
		cur.Active = strings.EqualFold(m[1], "true")
		return
	}
	if m := ghScopesRe.FindStringSubmatch(stripped); m != nil {
		cur.Scopes = parseGhScopesList(m[1])
		return
	}
	lower := strings.ToLower(stripped)
	if strings.Contains(lower, "token") && (strings.Contains(lower, "invalid") || strings.Contains(lower, "expired")) {
		cur.TokenValid = false
		e := stripped
		cur.Error = &e
	}
}

func parseGhScopesList(raw string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, part := range strings.Split(raw, ",") {
		cleaned := strings.TrimSpace(strings.Trim(strings.TrimSpace(part), `'"`))
		if cleaned == "" || strings.EqualFold(cleaned, "none") {
			continue
		}
		if _, dup := seen[cleaned]; !dup {
			seen[cleaned] = struct{}{}
			out = append(out, cleaned)
		}
	}
	return out
}

func evaluateGhHostScopes(accounts []GhAccountInfo, reqScopes []string) (map[string][]string, map[string]string) {
	missing := make(map[string][]string)
	refresh := make(map[string]string)
	seenHosts := make(map[string]struct{})
	for _, acc := range accounts {
		if _, done := seenHosts[acc.Host]; done {
			continue
		}
		seenHosts[acc.Host] = struct{}{}
		target := findPreferredHostAccount(accounts, acc.Host)
		if target == nil {
			continue
		}
		if hostMissing := findMissingScopes(target.Scopes, reqScopes); len(hostMissing) > 0 {
			missing[acc.Host] = hostMissing
			refresh[acc.Host] = fmt.Sprintf("gh auth refresh -h %s -s %s", acc.Host, strings.Join(hostMissing, ","))
		}
	}
	return missing, refresh
}

func findPreferredHostAccount(accounts []GhAccountInfo, host string) *GhAccountInfo {
	var fallback *GhAccountInfo
	for i := range accounts {
		if accounts[i].Host != host || !accounts[i].TokenValid {
			continue
		}
		if accounts[i].Active {
			return &accounts[i]
		}
		if fallback == nil {
			fallback = &accounts[i]
		}
	}
	return fallback
}

func findMissingScopes(presentList, required []string) []string {
	present := make(map[string]struct{}, len(presentList))
	for _, s := range presentList {
		present[s] = struct{}{}
	}
	var out []string
	for _, req := range required {
		if _, ok := present[req]; !ok {
			out = append(out, req)
		}
	}
	return out
}

func collectFailedHosts(accounts []GhAccountInfo) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, acc := range accounts {
		if acc.TokenValid {
			continue
		}
		if _, ok := seen[acc.Host]; !ok {
			seen[acc.Host] = struct{}{}
			out = append(out, acc.Host)
		}
	}
	return out
}

// SignGitHubAppJWT signs an RS256 GitHub App JWT enforcing >= 2048-bit RSA keys.
func SignGitHubAppJWT(appID, privateKeyPEM string, now time.Time) (string, error) {
	cleanID := strings.TrimSpace(appID)
	if cleanID == "" {
		return "", errno.ValidationError.WithMessage("GitHub App app_id is required.")
	}
	block, _ := pem.Decode([]byte(strings.TrimSpace(privateKeyPEM)))
	if block == nil {
		return "", errno.ConnectorAuthError.WithMessage("GitHub App private key must be a valid PEM RSA key.")
	}
	var rsaKey *rsa.PrivateKey
	switch block.Type {
	case "RSA PRIVATE KEY":
		k, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return "", errno.ConnectorAuthError.WithMessage("Failed to parse PKCS#1 RSA private key.").WithCause(err)
		}
		rsaKey = k
	case "PRIVATE KEY":
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return "", errno.ConnectorAuthError.WithMessage("Failed to parse PKCS#8 private key.").WithCause(err)
		}
		k, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return "", errno.ConnectorAuthError.WithMessage("GitHub App private key must be an RSA key.")
		}
		rsaKey = k
	default:
		return "", errno.ConnectorAuthError.WithMessage("GitHub App private key must be a PKCS#1 or PKCS#8 PEM RSA key.")
	}
	if rsaKey.N.BitLen() < minRSAKeyBits {
		return "", errno.ConnectorAuthError.WithMessage(fmt.Sprintf("RSA key size (%d bits) is below minimum %d bits.", rsaKey.N.BitLen(), minRSAKeyBits))
	}

	headerBytes, _ := json.Marshal(struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
	}{Alg: "RS256", Typ: "JWT"})
	epoch := now.UTC().Unix()
	payloadBytes, _ := json.Marshal(struct {
		IAT int64  `json:"iat"`
		EXP int64  `json:"exp"`
		ISS string `json:"iss"`
	}{IAT: epoch - 60, EXP: epoch + githubAppJWTTTLSeconds, ISS: cleanID})

	signingInput := base64.RawURLEncoding.EncodeToString(headerBytes) + "." + base64.RawURLEncoding.EncodeToString(payloadBytes)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, rsaKey, crypto.SHA256, digest[:])
	if err != nil {
		return "", errno.ConnectorAuthError.WithMessage("Failed to sign GitHub App JWT.").WithCause(err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}
