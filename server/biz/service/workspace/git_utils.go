package workspace

import (
	"encoding/base64"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
)

var (
	testPathPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)(?:^|/)(?:__tests__|tests?|specs?|e2e)(?:/|$)`),
		regexp.MustCompile(`(?i)(?:^|/)test_[^/]+\.py$`),
		regexp.MustCompile(`(?i)(?:^|/)conftest\.py$`),
		regexp.MustCompile(`(?i)_test\.(?:py|go|rs|ts|tsx|js|jsx|rb|c|cc|cpp|h|hpp)$`),
		regexp.MustCompile(`(?i)\.(?:test|spec|stories)\.(?:ts|tsx|js|jsx|mjs|cjs|py|rb|swift|kt|java)$`),
		regexp.MustCompile(`(?:Test|Tests|Spec|Specs)\.(?:java|kt|scala|swift|cs)$`),
	}

	coauthorLineRe  = regexp.MustCompile(`(?i)^\s*co-authored-by:\s*(.+?)\s*$`)
	agentCoauthorRe = regexp.MustCompile(
		`(?i)(?:` +
			`noreply@anthropic\.com|` +
			`noreply@openai\.com|` +
			`copilot@github\.com|` +
			`noreply@ello|` +
			`@anthropic\.com|` +
			`@openai\.com|` +
			`@cursor\.com|` +
			`@cursor\.sh|` +
			`@windsurf\.|` +
			`@codeium\.|` +
			`@google\.com.*(?:gemini|jules|antigravity)|` +
			`\[bot\]|` +
			`\b(?:claude(?:\s+code)?|anthropic|codex|chatgpt|openai|gemini|antigravity|agy|` +
			`copilot|github\s+copilot|cursor(?:agent)?|windsurf|codeium|aider|cline|devin|` +
			`sweep|factory|jules|ello[\s-]?bot|ai[\s-]?assistant)\b|` +
			`(?:^|[<\s._-])(?:bot|agent)@` +
			`)`,
	)

	scpRemoteRe = regexp.MustCompile(`^(?:[^@\s/:]+@)?(?P<host>[^:\s/]+):(?P<path>.+)$`)
	slugSafeRe  = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
	// urlCredsInTextRe greedily matches embedded userinfo up to the LAST '@' in
	// a URL's authority component (before '/', '?', '#', whitespace, or quotes)
	// so passwords containing '@' are fully stripped without leaking suffixes.
	urlCredsInTextRe = regexp.MustCompile(`(?i)\b(https?|ssh|git)://[^\s/'"><)?#]+@`)
)

// RedactURLCredentialsInText strips embedded user:pass@ credentials from every
// HTTP(S)/SSH/Git URL appearing inside arbitrary text (stderr, stdout, errors),
// correctly handling passwords that themselves contain '@' characters.
func RedactURLCredentialsInText(text string) string {
	if !strings.Contains(text, "://") || !strings.Contains(text, "@") {
		return text
	}
	return urlCredsInTextRe.ReplaceAllString(text, "$1://")
}

// RedactURLCredentials removes embedded user:pass@ credentials from HTTP(S)/SSH URLs.
func RedactURLCredentials(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if !strings.Contains(trimmed, "://") {
		return trimmed
	}
	if parsed, err := url.Parse(trimmed); err == nil {
		if parsed.User != nil {
			parsed.User = nil
			return parsed.String()
		}
		return trimmed
	}
	return RedactURLCredentialsInText(trimmed)
}

// DetectGitProvider infers "github", "gitlab", or "other" from a Git remote URL.
func DetectGitProvider(remoteURL string) *string {
	cleaned := strings.TrimSpace(remoteURL)
	if cleaned == "" {
		return nil
	}
	var host string
	if strings.Contains(cleaned, "://") {
		parsed, err := url.Parse(cleaned)
		if err != nil || strings.EqualFold(parsed.Scheme, "file") {
			return nil
		}
		host = strings.ToLower(parsed.Hostname())
	} else {
		m := scpRemoteRe.FindStringSubmatch(cleaned)
		if len(m) < 2 {
			return nil
		}
		host = strings.ToLower(m[1])
	}
	if host == "" {
		return nil
	}
	var provider string
	switch {
	case host == "github.com" || strings.HasSuffix(host, ".github.com"):
		provider = "github"
	case host == "gitlab.com" || strings.HasSuffix(host, ".gitlab.com") || strings.HasPrefix(host, "gitlab."):
		provider = "gitlab"
	default:
		provider = "other"
	}
	return &provider
}

// IsTestFilePath reports whether relPath matches common test or Storybook file patterns.
func IsTestFilePath(relPath string) bool {
	normalized := strings.TrimPrefix(strings.ReplaceAll(relPath, `\`, "/"), "./")
	for _, p := range testPathPatterns {
		if p.MatchString(normalized) {
			return true
		}
	}
	return false
}

// StripAgentCoauthors removes AI-generated Co-Authored-By trailer lines while
// preserving human co-author trailers.
func StripAgentCoauthors(message string) (string, int) {
	lines := strings.Split(strings.ReplaceAll(message, "\r\n", "\n"), "\n")
	kept := make([]string, 0, len(lines))
	stripped := 0
	for _, line := range lines {
		m := coauthorLineRe.FindStringSubmatch(line)
		if len(m) >= 2 && agentCoauthorRe.MatchString(m[1]) {
			stripped++
			continue
		}
		kept = append(kept, line)
	}
	for len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
		kept = kept[:len(kept)-1]
	}
	return strings.Join(kept, "\n"), stripped
}

// SlugifySegment converts a branch or relative path into a safe directory segment.
func SlugifySegment(value string) string {
	cleaned := strings.Trim(slugSafeRe.ReplaceAllString(strings.TrimSpace(value), "-"), "-.")
	if cleaned == "" {
		return "worktree"
	}
	return cleaned
}

// EncodeCursor encodes ordered pagination tuple components as URL-safe Base64.
func EncodeCursor(parts ...string) string {
	return base64.URLEncoding.EncodeToString([]byte(strings.Join(parts, "|")))
}

// DecodeCursorParts strictly decodes a URL-safe Base64 pagination cursor.
func DecodeCursorParts(cursor string, expectedCount int) ([]string, error) {
	if cursor == "" {
		return nil, nil
	}
	if len(cursor) > 512 {
		return nil, errno.InvalidRequest.WithMessage("Invalid cursor")
	}
	decoded, err := base64.URLEncoding.DecodeString(cursor)
	if err != nil {
		return nil, errno.InvalidRequest.WithMessage("Invalid cursor")
	}
	parts := strings.Split(string(decoded), "|")
	if len(parts) != expectedCount {
		return nil, errno.InvalidRequest.WithMessage("Invalid cursor")
	}
	return parts, nil
}

// DetectGitMarker inspects dirPath via Go 1.25 os.Root + Lstat to detect a
// `.git` directory (regular repository) or `.git` file starting with `gitdir:`
// (linked worktree / submodule).
func DetectGitMarker(dirPath string) (isGitRepo bool, isWorktree bool) {
	root, err := OpenDirRoot(dirPath)
	if err != nil {
		return false, false
	}
	defer func() { _ = root.Close() }()

	fi, err := root.Lstat(".git")
	if err != nil {
		return false, false
	}
	if fi.IsDir() {
		return true, false
	}
	if !fi.Mode().IsRegular() {
		return false, false
	}
	f, err := root.Open(".git")
	if err != nil {
		return false, false
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, 256)
	n, _ := f.Read(buf)
	trimmed := strings.TrimSpace(strings.ToLower(string(buf[:n])))
	if strings.HasPrefix(trimmed, "gitdir:") {
		return true, true
	}
	return false, false
}

// FormatUTCNow returns the current UTC timestamp formatted with millisecond
// precision matching SQLite ISO-8601 columns.
func FormatUTCNow() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
}

// NormalizeUTCISO normalizes RFC3339 / ISO8601 timestamps to UTC millisecond ISO8601.
func NormalizeUTCISO(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return FormatUTCNow()
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.999999",
		"2006-01-02T15:04:05",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, trimmed); err == nil {
			return t.UTC().Format("2006-01-02T15:04:05.000Z")
		}
	}
	return FormatUTCNow()
}
