package connector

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
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/proc"
)

const (
	minRSAKeyBits           = 2048
	githubAppJWTTTLSeconds  = 540
	ghCommandOutputCapBytes = 512 * 1024
)

var (
	ghHostHeaderRe    = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]*(?::\d+)?)$`)
	ghLoggedInRe      = regexp.MustCompile(`(?i)Logged in to\s+(\S+)\s+account\s+([^\s(]+)(?:\s+\(([^)]+)\))?`)
	ghAltLoggedInRe   = regexp.MustCompile(`(?i)Logged in to\s+(\S+)\s+as\s+([^\s(]+)(?:\s+\(([^)]+)\))?`)
	ghFailedAccountRe = regexp.MustCompile(`(?i)Failed to log in to\s+(\S+)\s+account\s+([^\s(]+)(?:\s+\(([^)]+)\))?`)
	ghActiveAccountRe = regexp.MustCompile(`(?i)Active account:\s*(true|false)`)
	ghScopesRe        = regexp.MustCompile(`(?i)Token scopes:\s*(.+)$`)
)

// ProcCommandRunner executes external CLI binaries under a pkg/proc.TreeGuard
// with strict argv safety validation and bounded output capture.
type ProcCommandRunner struct{}

// Run validates argv, launches the subprocess under proc.NewTreeGuard, enforces
// timeout, and reaps the entire process tree on cancellation.
func (r *ProcCommandRunner) Run(ctx context.Context, argv []string, env []string, timeout time.Duration) (CommandResult, error) {
	if len(argv) == 0 {
		return CommandResult{}, errno.GitHubValidationError.WithMessage("Subprocess argv must not be empty.")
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
		return "", errno.GitHubValidationError.WithMessage("GitHub App app_id is required.")
	}
	block, _ := pem.Decode([]byte(strings.TrimSpace(privateKeyPEM)))
	if block == nil {
		return "", errno.GitHubAuthError.WithMessage("GitHub App private key must be a valid PEM RSA key.")
	}
	var rsaKey *rsa.PrivateKey
	switch block.Type {
	case "RSA PRIVATE KEY":
		k, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return "", errno.GitHubAuthError.WithMessage("Failed to parse PKCS#1 RSA private key.").WithCause(err)
		}
		rsaKey = k
	case "PRIVATE KEY":
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return "", errno.GitHubAuthError.WithMessage("Failed to parse PKCS#8 private key.").WithCause(err)
		}
		k, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return "", errno.GitHubAuthError.WithMessage("GitHub App private key must be an RSA key.")
		}
		rsaKey = k
	default:
		return "", errno.GitHubAuthError.WithMessage("GitHub App private key must be a PKCS#1 or PKCS#8 PEM RSA key.")
	}
	if rsaKey.N.BitLen() < minRSAKeyBits {
		return "", errno.GitHubAuthError.WithMessage(fmt.Sprintf("RSA key size (%d bits) is below minimum %d bits.", rsaKey.N.BitLen(), minRSAKeyBits))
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
		return "", errno.GitHubAuthError.WithMessage("Failed to sign GitHub App JWT.").WithCause(err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}
