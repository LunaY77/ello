package connector

import (
	"fmt"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// GitHubUIDPrefix prefixes immutable numeric GitHub user IDs for ACL comparison.
const GitHubUIDPrefix = "gh_uid:"

const maxURLDecodeRounds = 16

var (
	systemGitHubEvents = map[string]struct{}{
		"github.ci_passed":     {},
		"github.ci_failed":     {},
		"github.ci_finished":   {},
		"github.pr_conflicted": {},
	}
	prMergePathRe     = regexp.MustCompile(`(?i)^/repos/[^/]+/[^/]+/pulls/\d+/merge$`)
	repoDeletePathRe  = regexp.MustCompile(`(?i)^/repos/[^/]+/[^/]+$`)
	repoAdminPathRe   = regexp.MustCompile(`(?i)^/repos/[^/]+/[^/]+/(branches/[^/]+/protection|rulesets|collaborators|actions/secrets|environments)(/.*)?$`)
	gitRefUpdateRe    = regexp.MustCompile(`(?i)^/repos/[^/]+/[^/]+/git/refs/heads/(.+)$`)
	protectedBranchRe = []*regexp.Regexp{
		regexp.MustCompile(`(?i)^(main|master|dev)$`),
		regexp.MustCompile(`(?i)^release/.+$`),
	}
	numericIDRe        = regexp.MustCompile(`^[1-9][0-9]*$`)
	strictRFCHostRe    = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*(?::([1-9][0-9]{0,4}))?$`)
	ownerRepoSegmentRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
	githubURLRefRe     = regexp.MustCompile(`(?i)^https?://([^/]+)/([A-Za-z0-9][A-Za-z0-9._-]*)/([A-Za-z0-9][A-Za-z0-9._-]*)/(pull|issues)/([1-9][0-9]*)(?:[/?#].*)?$`)
	githubShortRefRe   = regexp.MustCompile(`^(?:([A-Za-z0-9._-]+(?::\d+)?)/)?([A-Za-z0-9][A-Za-z0-9._-]*)/([A-Za-z0-9][A-Za-z0-9._-]*)#([1-9][0-9]*)$`)
	scpRemoteRe        = regexp.MustCompile(`^(?:[A-Za-z0-9._-]+@)?([A-Za-z0-9._-]+):([^/].+)$`)
	multiSlashRe       = regexp.MustCompile(`/+`)

	safeSubprocessEnvKeys = map[string]struct{}{
		"PATH": {}, "PATHEXT": {}, "SYSTEMROOT": {}, "WINDIR": {}, "COMSPEC": {},
		"TEMP": {}, "TMP": {}, "TMPDIR": {}, "HOME": {}, "USERPROFILE": {},
		"HOMEDRIVE": {}, "HOMEPATH": {}, "APPDATA": {}, "LOCALAPPDATA": {},
		"XDG_CONFIG_HOME": {}, "XDG_CACHE_HOME": {}, "XDG_DATA_HOME": {},
		"LANG": {}, "LC_ALL": {}, "LC_CTYPE": {}, "TERM": {}, "TZ": {},
		"USER": {}, "USERNAME": {}, "LOGNAME": {}, "OS": {},
		"GH_CONFIG_DIR": {}, "GH_HOST": {}, "SSH_AUTH_SOCK": {},
		"HTTPS_PROXY": {}, "HTTP_PROXY": {}, "NO_PROXY": {},
		"https_proxy": {}, "http_proxy": {}, "no_proxy": {},
	}
	strippedGHTokenEnvKeys = map[string]struct{}{
		"GH_TOKEN":                {},
		"GITHUB_TOKEN":            {},
		"GH_ENTERPRISE_TOKEN":     {},
		"GITHUB_ENTERPRISE_TOKEN": {},
	}
)

// ParsedGitHubRef represents a validated GitHub PR or Issue reference.
type ParsedGitHubRef struct {
	Host   string
	Owner  string
	Repo   string
	Kind   string
	Number int64
}

// ValidateGitHubHost strictly validates a GitHub hostname (RFC host[:port]),
// blocking URL-smuggling characters, control characters, and invalid ports.
func ValidateGitHubHost(host string) (string, error) {
	cleaned := strings.ToLower(strings.TrimSpace(host))
	if cleaned == "" || len(cleaned) > 259 {
		return "", errno.GitHubValidationError.WithMessage(fmt.Sprintf("Invalid GitHub host %q.", host))
	}
	if strings.ContainsAny(cleaned, "/@?#\\") {
		return "", errno.GitHubValidationError.WithMessage(fmt.Sprintf("GitHub host %q contains forbidden URL characters.", host))
	}
	for _, r := range cleaned {
		if r <= 0x20 || r == 0x7F {
			return "", errno.GitHubValidationError.WithMessage(fmt.Sprintf("GitHub host %q contains control or whitespace characters.", host))
		}
	}
	m := strictRFCHostRe.FindStringSubmatch(cleaned)
	if m == nil {
		return "", errno.GitHubValidationError.WithMessage(fmt.Sprintf("Invalid RFC hostname for GitHub host %q.", host))
	}
	hostOnly := strings.SplitN(cleaned, ":", 2)[0]
	if len(hostOnly) > 253 {
		return "", errno.GitHubValidationError.WithMessage(fmt.Sprintf("GitHub hostname exceeds 253 characters: %q.", host))
	}
	if m[1] != "" {
		port, err := strconv.Atoi(m[1])
		if err != nil || port < 1 || port > 65535 {
			return "", errno.GitHubValidationError.WithMessage(fmt.Sprintf("Invalid TCP port in GitHub host %q.", host))
		}
	}
	return cleaned, nil
}

// BuildGitHubAPIBaseURL returns the canonical GitHub REST API root URL for host.
func BuildGitHubAPIBaseURL(host string) (string, error) {
	cleaned, err := ValidateGitHubHost(host)
	if err != nil {
		return "", err
	}
	if cleaned == "github.com" {
		return "https://api.github.com", nil
	}
	return "https://" + cleaned + "/api/v3", nil
}

// ParseGitHubRef parses `owner/repo#123`, `host/owner/repo#123`, or a full
// GitHub PR/Issue URL, strictly rejecting invalid coordinates or non-positive numbers.
func ParseGitHubRef(ref, defaultHost, defaultKind string) (ParsedGitHubRef, error) {
	cleaned := strings.TrimSpace(ref)
	if cleaned == "" {
		return ParsedGitHubRef{}, errno.GitHubValidationError.WithMessage("GitHub reference must not be empty.")
	}
	if defaultHost == "" {
		defaultHost = "github.com"
	}
	if defaultKind == "" {
		defaultKind = "pr"
	}
	if m := githubURLRefRe.FindStringSubmatch(cleaned); m != nil {
		kind := "issue"
		if strings.EqualFold(m[4], "pull") {
			kind = "pr"
		}
		return buildParsedGitHubRef(m[1], m[2], m[3], kind, m[5])
	}
	if m := githubShortRefRe.FindStringSubmatch(cleaned); m != nil {
		rawHost := m[1]
		if rawHost == "" {
			rawHost = defaultHost
		}
		return buildParsedGitHubRef(rawHost, m[2], m[3], defaultKind, m[4])
	}
	return ParsedGitHubRef{}, errno.GitHubValidationError.
		WithMessage(fmt.Sprintf("Invalid GitHub reference %q; expected 'owner/repo#123' or a GitHub PR URL.", ref)).
		WithDetails(map[string]string{"ref": ref})
}

func buildParsedGitHubRef(rawHost, owner, repo, kind, rawNum string) (ParsedGitHubRef, error) {
	host, err := ValidateGitHubHost(rawHost)
	if err != nil {
		return ParsedGitHubRef{}, err
	}
	if err := validateOwnerRepo(owner, repo); err != nil {
		return ParsedGitHubRef{}, err
	}
	num, err := strconv.ParseInt(rawNum, 10, 64)
	if err != nil || num < 1 {
		return ParsedGitHubRef{}, errno.GitHubValidationError.WithMessage("GitHub PR/Issue number must be a positive integer.")
	}
	return ParsedGitHubRef{Host: host, Owner: owner, Repo: repo, Kind: kind, Number: num}, nil
}

func validateOwnerRepo(owner, repo string) error {
	if owner == "." || owner == ".." || repo == "." || repo == ".." ||
		!ownerRepoSegmentRe.MatchString(owner) || !ownerRepoSegmentRe.MatchString(repo) {
		return errno.GitHubValidationError.WithMessage(fmt.Sprintf("Invalid GitHub owner/repo coordinates %q/%q.", owner, repo))
	}
	return nil
}

// IsProtectedBranch reports whether branch is a protected trunk or release branch.
func IsProtectedBranch(branch string) bool {
	norm := strings.TrimPrefix(strings.TrimSpace(branch), "refs/heads/")
	if norm == "" {
		return false
	}
	for _, re := range protectedBranchRe {
		if re.MatchString(norm) {
			return true
		}
	}
	return false
}

// NormalizeGitHubHTTPPath decodes a REST path to fixpoint, strips dot-segments,
// rejects control chars/backslashes, and strips leading /api/v3 prefixes.
func NormalizeGitHubHTTPPath(rawPath string) (string, error) {
	raw, err := extractRawHTTPPath(rawPath)
	if err != nil {
		return "", err
	}
	decoded, err := decodePathToFixpoint(raw)
	if err != nil {
		return "", err
	}
	if err := rejectUnsafePathBytes(decoded); err != nil {
		return "", err
	}
	collapsed := multiSlashRe.ReplaceAllString(decoded, "/")
	if !strings.HasPrefix(collapsed, "/") {
		collapsed = "/" + collapsed
	}
	cleaned := multiSlashRe.ReplaceAllString(path.Clean(collapsed), "/")
	if cleaned != "/" {
		cleaned = strings.TrimRight(cleaned, "/")
	}
	return stripAPIV3Prefix(cleaned), nil
}

func extractRawHTTPPath(rawPath string) (string, error) {
	raw := strings.TrimSpace(rawPath)
	if raw == "" {
		return "/", nil
	}
	if !strings.Contains(raw, "://") {
		raw = strings.SplitN(raw, "#", 2)[0]
		return strings.SplitN(raw, "?", 2)[0], nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errno.GitHubForbiddenOperation.WithMessage("Malformed GitHub API URL.")
	}
	if p := u.EscapedPath(); p != "" {
		return p, nil
	}
	return "/", nil
}

func decodePathToFixpoint(raw string) (string, error) {
	decoded := raw
	for range maxURLDecodeRounds {
		next, err := url.PathUnescape(decoded)
		if err != nil {
			return "", errno.GitHubForbiddenOperation.WithMessage("Malformed percent-encoding in GitHub API path.")
		}
		if next == decoded {
			return decoded, nil
		}
		decoded = next
	}
	return "", errno.GitHubForbiddenOperation.WithMessage("Excessive URL encoding depth in GitHub API path is forbidden.")
}

func rejectUnsafePathBytes(decoded string) error {
	if strings.Contains(decoded, "\\") {
		return errno.GitHubForbiddenOperation.WithMessage("Backslashes in GitHub API path are forbidden.")
	}
	for i := range len(decoded) {
		if decoded[i] < 0x20 || decoded[i] == 0x7F {
			return errno.GitHubForbiddenOperation.WithMessage("Control characters in GitHub API path are forbidden.")
		}
	}
	return nil
}

func stripAPIV3Prefix(cleaned string) string {
	for {
		lower := strings.ToLower(cleaned)
		if lower == "/api/v3" {
			return "/"
		}
		if strings.HasPrefix(lower, "/api/v3/") {
			cleaned = cleaned[len("/api/v3"):]
			continue
		}
		return cleaned
	}
}

// AssertGitHubHTTPOperationAllowed blocks high-risk GitHub REST write operations.
func AssertGitHubHTTPOperationAllowed(method, rawPath string, force bool) error {
	upperMethod := strings.ToUpper(strings.TrimSpace(method))
	cleanPath, err := NormalizeGitHubHTTPPath(rawPath)
	if err != nil {
		return err
	}
	if upperMethod == "PUT" && prMergePathRe.MatchString(cleanPath) {
		return errno.GitHubForbiddenOperation.
			WithMessage("Automatic PR merge via GitHub API is strictly forbidden; merge requires explicit human confirmation.").
			WithDetails(map[string]string{"operation": "merge_pr", "method": upperMethod, "path": cleanPath})
	}
	if upperMethod == "DELETE" && repoDeletePathRe.MatchString(cleanPath) {
		return errno.GitHubForbiddenOperation.
			WithMessage("Deleting GitHub repositories via automation is strictly forbidden.").
			WithDetails(map[string]string{"operation": "delete_repo", "method": upperMethod, "path": cleanPath})
	}
	if (upperMethod == "PUT" || upperMethod == "POST" || upperMethod == "PATCH" || upperMethod == "DELETE") &&
		repoAdminPathRe.MatchString(cleanPath) {
		return errno.GitHubForbiddenOperation.
			WithMessage("Modifying repository branch protection, permissions, or secrets is strictly forbidden.").
			WithDetails(map[string]string{"operation": "modify_repo_security", "method": upperMethod, "path": cleanPath})
	}
	if m := gitRefUpdateRe.FindStringSubmatch(cleanPath); m != nil &&
		(upperMethod == "POST" || upperMethod == "PATCH" || upperMethod == "PUT" || upperMethod == "DELETE") {
		branch := m[1]
		if IsProtectedBranch(branch) || force {
			return errno.GitHubForbiddenOperation.
				WithMessage(fmt.Sprintf("Direct or forced mutation of protected branch %q is strictly forbidden.", branch)).
				WithDetails(map[string]string{"operation": "mutate_protected_branch", "branch": branch})
		}
	}
	return nil
}

// FormatGitHubActorID normalizes an immutable numeric GitHub user ID into `gh_uid:<id>`.
func FormatGitHubActorID(raw string) *string {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return nil
	}
	cleaned = strings.TrimPrefix(cleaned, GitHubUIDPrefix)
	if !numericIDRe.MatchString(cleaned) {
		return nil
	}
	formatted := GitHubUIDPrefix + cleaned
	return &formatted
}

// ClassifyGitHubActorLevel classifies event trust strictly by immutable numeric actor ID.
func ClassifyGitHubActorLevel(eventType string, actorID, ownerGitHubID *string, whitelistPeerIDs []string) GitHubActorLevel {
	if _, isSys := systemGitHubEvents[eventType]; isSys {
		return GitHubActorSystem
	}
	if actorID == nil {
		return GitHubActorOther
	}
	normActor := FormatGitHubActorID(*actorID)
	if normActor == nil {
		return GitHubActorOther
	}
	if ownerGitHubID != nil {
		if normOwner := FormatGitHubActorID(*ownerGitHubID); normOwner != nil && *normOwner == *normActor {
			return GitHubActorOwner
		}
	}
	for _, peer := range whitelistPeerIDs {
		if normPeer := FormatGitHubActorID(peer); normPeer != nil && *normPeer == *normActor {
			return GitHubActorMember
		}
	}
	return GitHubActorOther
}

// BuildSafeSubprocessEnv constructs a strictly allowlisted environment for
// invoking `gh` or `ssh` subprocesses without leaking host secrets or Ello tokens.
func BuildSafeSubprocessEnv(baseEnv []string, stripTokenEnv bool) []string {
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	out := make([]string, 0, len(safeSubprocessEnvKeys)+2)
	for _, kv := range baseEnv {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			continue
		}
		key := kv[:eq]
		upper := strings.ToUpper(key)
		if strings.HasPrefix(upper, "ELLO_") {
			continue
		}
		if stripTokenEnv {
			if _, stripped := strippedGHTokenEnvKeys[upper]; stripped {
				continue
			}
		}
		_, allowExact := safeSubprocessEnvKeys[key]
		_, allowUpper := safeSubprocessEnvKeys[upper]
		if !allowExact && !allowUpper {
			continue
		}
		out = append(out, kv)
	}
	out = append(out, "GH_PROMPT_DISABLED=1", "NO_COLOR=1")
	return out
}

// ParseGitRemoteGitHub extracts (host, owner, repo) from common Git remote URLs.
func ParseGitRemoteGitHub(remoteURL string) (host, owner, repo string, ok bool) {
	cleaned := strings.TrimSpace(remoteURL)
	if cleaned == "" {
		return "", "", "", false
	}
	var rawHost, rawPath string
	if strings.Contains(cleaned, "://") {
		u, err := url.Parse(cleaned)
		if err != nil || u.Hostname() == "" {
			return "", "", "", false
		}
		rawHost = strings.ToLower(u.Hostname())
		if u.Port() != "" && (u.Scheme == "https" || u.Scheme == "http") {
			rawHost = rawHost + ":" + u.Port()
		}
		rawPath = u.Path
	} else if m := scpRemoteRe.FindStringSubmatch(cleaned); m != nil {
		rawHost = strings.ToLower(m[1])
		rawPath = m[2]
	} else {
		return "", "", "", false
	}
	p := strings.Trim(rawPath, "/")
	p = strings.TrimSuffix(p, ".git")
	parts := strings.Split(p, "/")
	if len(parts) != 2 {
		return "", "", "", false
	}
	if validateOwnerRepo(parts[0], parts[1]) != nil {
		return "", "", "", false
	}
	return rawHost, parts[0], parts[1], true
}
