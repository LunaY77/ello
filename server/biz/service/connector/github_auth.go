package connector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	defaultGhAuthTimeout   = 10 * time.Second
	tokenPositiveCacheTTL  = 5 * time.Minute
	tokenNegativeCacheTTL  = 30 * time.Second
	tokenCacheMaxEntries   = 128
	githubAppRefreshMargin = 5 * time.Minute
)

var (
	requiredBaseScopes    = []string{"repo", "read:org"}
	optionalActionsScopes = []string{"workflow"}
)

type tokenCacheKey struct {
	host string
	user string
}

type tokenCacheEntry struct {
	token     string
	expiresAt time.Time
}

type appTokenCacheKey struct {
	host           string
	appID          string
	installationID string
}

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
		return entry.token, entry.token != ""
	}
	s.mu.Unlock()

	argv := []string{"gh", "auth", "token", "--hostname", normHost}
	if normUser != "" {
		argv = append(argv, "--user", normUser)
	}
	env := BuildSafeSubprocessEnv(s.baseEnv, true)
	res, err := s.runner.Run(ctx, argv, env, s.timeout)
	token := strings.TrimSpace(res.Stdout)
	if err != nil || res.ExitCode != 0 || token == "" {
		s.storeTokenCache(key, tokenCacheEntry{token: "", expiresAt: s.clock().Add(tokenNegativeCacheTTL)})
		return "", false
	}
	s.storeTokenCache(key, tokenCacheEntry{token: token, expiresAt: s.clock().Add(tokenPositiveCacheTTL)})
	return token, true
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
	authMode GitHubAuthMode,
	host string,
	binding *GitHubAccountBinding,
	secrets SecretStore,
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
		tok, ok := s.GetGhAccountToken(ctx, effHost, effUser)
		if !ok {
			return "", "", errno.GitHubAuthError.
				WithMessage(fmt.Sprintf("No active gh CLI token found for host %q.", effHost)).
				WithDetails(map[string]string{"host": effHost, "auth_mode": string(GitHubAuthCLI)})
		}
		label := effUser
		if label == "" {
			label = "gh-default"
		}
		return tok, label, nil

	case GitHubAuthPAT:
		if secrets == nil || secretRef == nil {
			return "", "", errno.GitHubAuthError.WithMessage("PAT mode requires a stored secret_ref.")
		}
		val, ok, rErr := secrets.Resolve(ctx, secretRef)
		if rErr != nil {
			return "", "", rErr
		}
		if !ok || strings.TrimSpace(val) == "" {
			return "", "", errno.GitHubAuthError.WithMessage("Stored GitHub PAT secret could not be resolved.")
		}
		label := effUser
		if label == "" {
			label = "pat"
		}
		return strings.TrimSpace(val), label, nil

	case GitHubAuthApp:
		return s.resolveGitHubAppToken(ctx, effHost, secrets, secretRef, appID, installationID)

	default:
		return "", "", errno.GitHubAuthError.WithMessage(fmt.Sprintf("Unsupported GitHub auth_mode %q.", authMode))
	}
}

func (s *GhAuthService) resolveGitHubAppToken(
	ctx context.Context,
	host string,
	secrets SecretStore,
	secretRef *string,
	appID, installationID string,
) (string, string, error) {
	if secrets == nil || secretRef == nil || strings.TrimSpace(appID) == "" || strings.TrimSpace(installationID) == "" {
		return "", "", errno.GitHubAuthError.WithMessage("GitHub App mode requires app_id, installation_id, and stored private key.")
	}
	cleanInstall := strings.TrimSpace(installationID)
	if !numericIDRe.MatchString(cleanInstall) {
		return "", "", errno.GitHubValidationError.WithMessage("GitHub App installation_id must be a positive integer.")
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
		return "", "", errno.GitHubAuthError.WithMessage("Stored GitHub App private key could not be resolved.")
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
		return "", "", errno.GitHubAuthError.WithMessage("GitHub App installation token exchange failed.").WithCause(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return "", "", errno.GitHubAuthError.WithMessage(fmt.Sprintf("GitHub App installation token exchange rejected disallowed HTTP %d redirect.", resp.StatusCode))
	}
	if resp.StatusCode >= 400 {
		return "", "", errno.GitHubAuthError.WithMessage(fmt.Sprintf("GitHub App installation token exchange failed with HTTP %d.", resp.StatusCode))
	}
	var payload struct {
		Token     string `json:"token"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil || payload.Token == "" {
		return "", "", errno.GitHubAuthError.WithMessage("GitHub App installation token response missing token field.")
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
