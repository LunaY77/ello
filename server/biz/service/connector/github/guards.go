package github

import (
	"bytes"
	"encoding/json"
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
	graphqlPathRe     = regexp.MustCompile(`(?i)^(?:/api)?/graphql$`)
	graphqlMutationRe = regexp.MustCompile(`(?i)\bmutation\b`)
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

	ghValueFlags = map[string]struct{}{
		"-R": {}, "--repo": {}, "--hostname": {}, "-H": {}, "--header": {},
		"-f": {}, "--raw-field": {}, "-F": {}, "--field": {}, "--input": {},
		"-q": {}, "--jq": {}, "-t": {}, "--template": {}, "-p": {}, "--preview": {}, "--cache": {},
	}
	ghBodyFieldFlags = map[string]struct{}{
		"-f": {}, "--raw-field": {}, "-F": {}, "--field": {}, "--input": {},
	}
	gitGlobalValueFlags = map[string]struct{}{
		"-C": {}, "-c": {}, "--git-dir": {}, "--work-tree": {}, "--namespace": {}, "--super-prefix": {}, "--config-env": {},
	}
	gitPushValueFlags = map[string]struct{}{
		"-o": {}, "--push-option": {}, "--repo": {}, "--receive-pack": {}, "--exec": {},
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
//
// Security invariant: iterative percent-decoding up to maxURLDecodeRounds defeats
// double/triple-encoded path traversal (`%252e%252e`) before any route match runs.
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

// AssertGitHubHTTPOperationAllowed blocks high-risk GitHub REST and GraphQL write
// operations when no request body is supplied (GraphQL POST calls fail closed
// unless verified read-only via AssertGitHubHTTPOperationAllowedWithBody).
func AssertGitHubHTTPOperationAllowed(method, rawPath string, force bool) error {
	return AssertGitHubHTTPOperationAllowedWithBody(method, rawPath, force, nil)
}

// AssertGitHubHTTPOperationAllowedWithBody blocks high-risk GitHub REST and GraphQL
// write operations: PR merges, repository deletion, security/protection changes,
// protected or forced git ref updates, and all GraphQL mutations (failing closed
// when a POST /graphql request lacks an inspectable read-only query).
func AssertGitHubHTTPOperationAllowedWithBody(method, rawPath string, force bool, body []byte) error {
	upperMethod := strings.ToUpper(strings.TrimSpace(method))
	cleanPath, err := NormalizeGitHubHTTPPath(rawPath)
	if err != nil {
		return err
	}
	if graphqlPathRe.MatchString(cleanPath) && upperMethod != "GET" && upperMethod != "HEAD" && upperMethod != "OPTIONS" {
		return assertGraphQLQueryReadOnly(upperMethod, cleanPath, body)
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

// assertGraphQLQueryReadOnly enforces fail-closed read-only inspection on
// GitHub GraphQL endpoints so mutations (mergePullRequest, deleteRepository,
// updateBranchProtectionRule, etc.) cannot bypass REST path guards.
func assertGraphQLQueryReadOnly(method, cleanPath string, body []byte) error {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return errno.GitHubForbiddenOperation.
			WithMessage("GitHub GraphQL POST without an inspectable read-only query body is strictly forbidden.").
			WithDetails(map[string]string{"operation": "graphql_mutation", "method": method, "path": cleanPath})
	}
	queryText := string(trimmed)
	if trimmed[0] == '{' && json.Valid(trimmed) {
		var envelope struct {
			Query string `json:"query"`
		}
		if err := json.Unmarshal(trimmed, &envelope); err != nil || strings.TrimSpace(envelope.Query) == "" {
			return errno.GitHubForbiddenOperation.
				WithMessage("GitHub GraphQL request must contain a non-empty read-only query string.").
				WithDetails(map[string]string{"operation": "graphql_mutation", "method": method, "path": cleanPath})
		}
		queryText = envelope.Query
	}
	stripped := stripGraphQLStringsAndComments(queryText)
	if !strings.Contains(stripped, "{") || graphqlMutationRe.MatchString(stripped) {
		return errno.GitHubForbiddenOperation.
			WithMessage("GitHub GraphQL mutations via automation are strictly forbidden.").
			WithDetails(map[string]string{"operation": "graphql_mutation", "method": method, "path": cleanPath})
	}
	return nil
}

// stripGraphQLStringsAndComments removes GraphQL `#` line comments as well as
// single-quoted (`"..."`) and block (`"""..."""`) string literals while keeping
// structural tokens intact so keyword checks cannot be fooled or false-positived.
func stripGraphQLStringsAndComments(src string) string {
	var b strings.Builder
	b.Grow(len(src))
	for i := 0; i < len(src); {
		switch src[i] {
		case '#':
			for i < len(src) && src[i] != '\n' {
				i++
			}
			b.WriteByte(' ')
		case '"':
			if i+2 < len(src) && src[i+1] == '"' && src[i+2] == '"' {
				i += 3
				for i < len(src) {
					if src[i] == '\\' && i+3 < len(src) && src[i+1] == '"' && src[i+2] == '"' && src[i+3] == '"' {
						i += 4
						continue
					}
					if i+2 < len(src) && src[i] == '"' && src[i+1] == '"' && src[i+2] == '"' {
						i += 3
						break
					}
					i++
				}
			} else {
				i++
				for i < len(src) {
					if src[i] == '\\' && i+1 < len(src) {
						i += 2
						continue
					}
					if src[i] == '"' {
						i++
						break
					}
					i++
				}
			}
			b.WriteByte(' ')
		default:
			b.WriteByte(src[i])
			i++
		}
	}
	return b.String()
}

// AssertGitHubCLIArgvAllowed guards `gh` and `git` subprocess arguments against
// automatic merges, repository deletion, dangerous `gh api` (including GraphQL
// mutations), and direct or implicit pushes to protected branches.
func AssertGitHubCLIArgvAllowed(argv []string) error {
	tokens := make([]string, 0, len(argv))
	for _, tok := range argv {
		if trimmed := strings.TrimSpace(tok); trimmed != "" {
			tokens = append(tokens, trimmed)
		}
	}
	if len(tokens) == 0 {
		return nil
	}
	exe := strings.ToLower(path.Base(strings.ReplaceAll(tokens[0], "\\", "/")))
	exe = strings.TrimSuffix(exe, ".exe")
	switch exe {
	case "gh":
		return checkGHCLIArgv(tokens[1:])
	case "git":
		return checkGitPushArgv(tokens[1:])
	default:
		return nil
	}
}

func checkGHCLIArgv(args []string) error {
	type posArg struct {
		idx int
		val string
	}
	var pos []posArg
	endFlags := false
	for i := 0; i < len(args); {
		tok := args[i]
		if endFlags {
			pos = append(pos, posArg{i, tok})
			i++
			continue
		}
		if tok == "--" {
			endFlags = true
			i++
			continue
		}
		if strings.HasPrefix(tok, "-") {
			if strings.Contains(tok, "=") {
				i++
				continue
			}
			if _, takesVal := ghValueFlags[tok]; takesVal && i+1 < len(args) {
				i += 2
				continue
			}
			i++
			continue
		}
		pos = append(pos, posArg{i, tok})
		i++
	}
	if len(pos) == 0 {
		return nil
	}
	sub := strings.ToLower(pos[0].val)
	if sub == "pr" && len(pos) > 1 && strings.EqualFold(pos[1].val, "merge") {
		return errno.GitHubForbiddenOperation.WithMessage("Executing 'gh pr merge' via automation is strictly forbidden.")
	}
	if sub == "repo" && len(pos) > 1 && strings.EqualFold(pos[1].val, "delete") {
		return errno.GitHubForbiddenOperation.WithMessage("Executing 'gh repo delete' via automation is strictly forbidden.")
	}
	if sub == "api" {
		return checkGHAPIArgs(args[pos[0].idx+1:])
	}
	return nil
}

type ghAPIFlagParsed struct {
	step        int
	method      string
	hasBody     bool
	isForce     bool
	isInputFile bool
	queryValue  string
}

func checkGHAPIArgs(apiArgs []string) error {
	explicitMethod := ""
	hasBody := false
	forceFlag := false
	hasInputFile := false
	queryVal := ""
	endpoint := ""
	endFlags := false
	for i := 0; i < len(apiArgs); {
		cur := apiArgs[i]
		if endFlags || !strings.HasPrefix(cur, "-") {
			if endpoint == "" {
				endpoint = cur
			}
			i++
			continue
		}
		if cur == "--" {
			endFlags = true
			i++
			continue
		}
		parsed := parseGHAPIFlag(apiArgs, i)
		if parsed.method != "" {
			explicitMethod = parsed.method
		}
		hasBody = hasBody || parsed.hasBody
		forceFlag = forceFlag || parsed.isForce
		hasInputFile = hasInputFile || parsed.isInputFile
		if parsed.queryValue != "" {
			queryVal = parsed.queryValue
		}
		i += parsed.step
	}
	if endpoint == "" {
		return nil
	}
	method := explicitMethod
	if method == "" {
		if hasBody {
			method = "POST"
		} else {
			method = "GET"
		}
	}
	// When --input supplies an opaque file to /graphql, pass nil body so the
	// GraphQL guard fails closed instead of trusting uninspected file content.
	var bodyBytes []byte
	if !hasInputFile && queryVal != "" {
		bodyBytes = []byte(queryVal)
	}
	return AssertGitHubHTTPOperationAllowedWithBody(method, endpoint, forceFlag, bodyBytes)
}

func parseGHAPIFlag(args []string, i int) ghAPIFlagParsed {
	cur := args[i]
	if (cur == "-X" || cur == "--method") && i+1 < len(args) {
		return ghAPIFlagParsed{step: 2, method: strings.ToUpper(strings.TrimSpace(args[i+1]))}
	}
	if strings.HasPrefix(cur, "--method=") {
		return ghAPIFlagParsed{step: 1, method: strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(cur, "--method=")))}
	}
	if len(cur) > 2 && strings.HasPrefix(cur, "-X") {
		return ghAPIFlagParsed{step: 1, method: strings.ToUpper(strings.TrimSpace(cur[2:]))}
	}
	if cur == "--input" && i+1 < len(args) {
		return ghAPIFlagParsed{step: 2, hasBody: true, isInputFile: true}
	}
	if strings.HasPrefix(cur, "--input=") {
		return ghAPIFlagParsed{step: 1, hasBody: true, isInputFile: true}
	}
	if _, ok := ghBodyFieldFlags[cur]; ok && i+1 < len(args) {
		return parseGHFieldKV(args[i+1], 2, cur == "-F" || cur == "--field")
	}
	if strings.HasPrefix(cur, "--raw-field=") {
		return parseGHFieldKV(strings.TrimPrefix(cur, "--raw-field="), 1, false)
	}
	if strings.HasPrefix(cur, "--field=") {
		return parseGHFieldKV(strings.TrimPrefix(cur, "--field="), 1, true)
	}
	if len(cur) > 2 && (strings.HasPrefix(cur, "-f") || strings.HasPrefix(cur, "-F")) {
		isTypedField := strings.HasPrefix(cur, "-F")
		rawVal := strings.TrimPrefix(cur[2:], "=")
		return parseGHFieldKV(rawVal, 1, isTypedField)
	}
	if strings.Contains(cur, "=") {
		return ghAPIFlagParsed{step: 1}
	}
	if _, takesVal := ghValueFlags[cur]; takesVal && i+1 < len(args) {
		return ghAPIFlagParsed{step: 2}
	}
	return ghAPIFlagParsed{step: 1}
}

// parseGHFieldKV inspects a single `key=value` payload passed to `gh api`
// `-f/--raw-field` or `-F/--field`.
//
// Security invariant: `-F/--field` interprets values prefixed with `@` (including
// `@-` for stdin) as reading opaque external content. When `query=@...` or
// `force=@...` is supplied via `-F/--field`, mark it as opaque/forced so
// GraphQL mutation guards and forced-ref guards fail closed.
func parseGHFieldKV(rawVal string, step int, isTypedField bool) ghAPIFlagParsed {
	trimmed := strings.TrimSpace(rawVal)
	lower := strings.ToLower(trimmed)
	out := ghAPIFlagParsed{
		step:    step,
		hasBody: true,
		isForce: lower == "force=true" || lower == "force=1",
	}
	if k, v, ok := strings.Cut(trimmed, "="); ok {
		key := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		if isTypedField && strings.HasPrefix(val, "@") {
			if strings.EqualFold(key, "query") {
				out.isInputFile = true
				return out
			}
			if strings.EqualFold(key, "force") {
				out.isForce = true
				return out
			}
		}
		if strings.EqualFold(key, "query") {
			out.queryValue = val
		}
	}
	return out
}

func checkGitPushArgv(args []string) error {
	sub, subArgs := findGitSubcommand(args)
	if sub != "push" {
		return nil
	}
	pos, hasExplicitRepo, hasBulkFlag := parseGitPushArgs(subArgs)
	if hasBulkFlag {
		return errno.GitHubForbiddenOperation.
			WithMessage("Executing 'git push --all/--branches/--mirror' is strictly forbidden because it can push protected branches.").
			WithDetails(map[string]string{"operation": "git_push_bulk_refs"})
	}
	refspecs := pos
	if !hasExplicitRepo && len(pos) > 0 {
		refspecs = pos[1:]
	}
	// Fail closed on bare implicit `git push` or `git push <remote>` without
	// explicit refspecs because upstream tracking could target main/dev.
	if len(refspecs) == 0 {
		return errno.GitHubForbiddenOperation.
			WithMessage("Implicit 'git push' without an explicit non-protected refspec is strictly forbidden.").
			WithDetails(map[string]string{"operation": "git_push_implicit_refspec"})
	}
	for _, spec := range refspecs {
		if err := validateGitPushRefspec(spec); err != nil {
			return err
		}
	}
	return nil
}

// validateGitPushRefspec rejects matching/empty-destination refspecs (`:`),
// glob wildcards (`refs/heads/*:refs/heads/*`), implicit `HEAD`/`@` targets
// whose resolved branch cannot be proven non-protected from argv alone, and
// any direct push targeting a protected branch.
func validateGitPushRefspec(rawSpec string) error {
	spec := strings.TrimLeft(strings.TrimSpace(rawSpec), "+")
	if spec == "" {
		return errno.GitHubForbiddenOperation.
			WithMessage("Empty git push refspec is strictly forbidden.").
			WithDetails(map[string]string{"operation": "git_push_implicit_refspec"})
	}
	if strings.Contains(spec, "*") {
		return errno.GitHubForbiddenOperation.
			WithMessage(fmt.Sprintf("Wildcard git push refspec %q is strictly forbidden because it may match protected branches.", rawSpec)).
			WithDetails(map[string]string{"operation": "git_push_wildcard_refspec", "refspec": rawSpec})
	}
	target := spec
	if _, dst, hasColon := strings.Cut(spec, ":"); hasColon {
		if dst == "" {
			return errno.GitHubForbiddenOperation.
				WithMessage(fmt.Sprintf("Matching or empty-destination git push refspec %q is strictly forbidden.", rawSpec)).
				WithDetails(map[string]string{"operation": "git_push_implicit_refspec", "refspec": rawSpec})
		}
		target = dst
	}
	if strings.EqualFold(target, "HEAD") || target == "@" {
		return errno.GitHubForbiddenOperation.
			WithMessage(fmt.Sprintf("Implicit git push refspec %q is strictly forbidden; specify an explicit non-protected destination branch.", rawSpec)).
			WithDetails(map[string]string{"operation": "git_push_implicit_refspec", "refspec": rawSpec})
	}
	if IsProtectedBranch(target) {
		return errno.GitHubForbiddenOperation.
			WithMessage(fmt.Sprintf("Direct push to protected branch %q is strictly forbidden.", target)).
			WithDetails(map[string]string{"operation": "git_push_protected_branch", "branch": target})
	}
	return nil
}

func parseGitPushArgs(subArgs []string) (pos []string, hasExplicitRepo, hasBulkFlag bool) {
	endFlags := false
	for i := 0; i < len(subArgs); {
		tok := subArgs[i]
		if endFlags || !strings.HasPrefix(tok, "-") {
			pos = append(pos, tok)
			i++
			continue
		}
		if tok == "--" {
			endFlags = true
			i++
			continue
		}
		if tok == "--all" || tok == "--branches" || tok == "--mirror" {
			hasBulkFlag = true
			i++
			continue
		}
		step, isRepo := consumeGitPushFlag(subArgs, i)
		hasExplicitRepo = hasExplicitRepo || isRepo
		i += step
	}
	return pos, hasExplicitRepo, hasBulkFlag
}

func consumeGitPushFlag(subArgs []string, i int) (int, bool) {
	tok := subArgs[i]
	if tok == "--repo" && i+1 < len(subArgs) {
		return 2, true
	}
	if strings.HasPrefix(tok, "--repo=") {
		return 1, true
	}
	if !strings.Contains(tok, "=") {
		if _, takesVal := gitPushValueFlags[tok]; takesVal && i+1 < len(subArgs) {
			return 2, false
		}
	}
	return 1, false
}

func findGitSubcommand(args []string) (string, []string) {
	for i := 0; i < len(args); {
		tok := args[i]
		if tok == "--" {
			if i+1 < len(args) {
				return strings.ToLower(args[i+1]), args[i+2:]
			}
			return "", nil
		}
		if strings.HasPrefix(tok, "-") {
			if strings.Contains(tok, "=") {
				i++
				continue
			}
			if _, takesVal := gitGlobalValueFlags[tok]; takesVal && i+1 < len(args) {
				i += 2
				continue
			}
			i++
			continue
		}
		return strings.ToLower(tok), args[i+1:]
	}
	return "", nil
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
func ClassifyGitHubActorLevel(eventType string, actorID, ownerGitHubID *string, whitelistPeerIDs []string) ActorLevel {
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
