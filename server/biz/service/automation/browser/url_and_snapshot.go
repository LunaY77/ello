package browser

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/aymanbagabas/go-udiff"
	lru "github.com/hashicorp/golang-lru/v2"

	"github.com/LunaY77/ello/server/biz/service/automation/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/netguard"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

const (
	defaultMaxTabs      = 256
	defaultMaxChars     = 6000
	defaultMaxLineChars = 200
	defaultMaxDeltaFrac = 0.65
)

var (
	extraRedactedBracketsRe = regexp.MustCompile(`\[REDACTED\]+`)
	refTokenRe              = regexp.MustCompile(`(?:\[ref=[A-Za-z0-9_-]+\]|@e\d+)`)
	unstableLocRe           = regexp.MustCompile(`\s+loc=(?:ambiguous|unstable)\b`)
	emptyContainerRe        = regexp.MustCompile(`(?i)^\s*-?\s*(?:generic|container|group|none|presentation|text)\s*(?:""|'')?\s*$`)
)

// ValidateNavigationURL enforces allowed browser navigation schemes (http,
// https, and workspace-contained file://) while blocking javascript:, data:,
// vbscript:, about: injection, UNC shares, mixed slashes, Windows NT object
// prefixes (\??\, \\?\), ADS, missing workspace roots, and symlink/NTFS
// Junction escapes.
//
// When allowBlankTab is true, the exact literal "about:blank" is accepted for
// initial tab state; goto navigation passes allowBlankTab=false.
func ValidateNavigationURL(rawURL string, allowedRoots []string, allowBlankTab bool) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return errno.ValidationError.WithMessage("Navigation URL must not be empty.")
	}
	if hasControlChar(rawURL) || strings.ContainsRune(rawURL, '\x00') {
		return errno.ValidationError.WithMessage("Navigation URL contains forbidden control or NUL characters.")
	}
	if allowBlankTab && trimmed == "about:blank" {
		return nil
	}

	parsed, err := url.Parse(trimmed)
	if err != nil {
		return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid navigation URL: %v", err))
	}
	scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
	switch scheme {
	case "http", "https":
		return validateHTTPNavigationURL(trimmed, parsed)
	case "file":
		return validateWorkspaceFileURL(trimmed, allowedRoots)
	default:
		return errno.ValidationError.WithMessage(
			fmt.Sprintf("Unsupported or forbidden browser navigation URL scheme %q.", scheme),
		)
	}
}

func validateHTTPNavigationURL(raw string, parsed *url.URL) error {
	if strings.TrimSpace(parsed.Hostname()) == "" {
		return errno.ValidationError.WithMessage("HTTP(S) navigation URL requires a non-empty host.")
	}
	if strings.ContainsRune(parsed.Host, '\\') || strings.ContainsRune(parsed.Path, '\\') {
		return errno.ValidationError.WithMessage("Backslashes are forbidden in HTTP(S) navigation URLs.")
	}
	if strings.ContainsAny(raw, "\r\n\t") {
		return errno.ValidationError.WithMessage("Whitespace control characters are forbidden in navigation URLs.")
	}
	return nil
}

// FileURLAlternativeHint provides an immediately executable loopback HTTP
// server alternative whenever local file:// navigation is rejected.
const FileURLAlternativeHint = "Start a local HTTP server bound to 127.0.0.1 (e.g. python3 -m http.server --bind 127.0.0.1 0) and open http://127.0.0.1:<port>/... instead, or run inside a project worktree session."

func validateWorkspaceFileURL(rawURI string, allowedRoots []string) error {
	if len(allowedRoots) == 0 {
		return errno.WorkspacePathForbidden.WithMessage(
			"Local file:// navigation requires configured workspace roots. " + FileURLAlternativeHint,
		).WithDetails(map[string]string{
			"reason":     "FILE_URL_NO_WORKSPACE_ROOT",
			"usage_hint": FileURLAlternativeHint,
		})
	}
	if hasForbiddenRawFilePattern(rawURI) {
		return errno.WorkspacePathForbidden.WithMessage(
			"Local file:// URL contains forbidden prefix or mixed-slash smuggling. " + FileURLAlternativeHint,
		).WithDetails(map[string]string{
			"reason":     "FILE_URL_FORBIDDEN_PATTERN",
			"usage_hint": FileURLAlternativeHint,
		})
	}
	localPath, err := netguard.ValidateFileURI(rawURI, netguard.FileURIOptions{
		AllowRemoteHost: false,
	})
	if err != nil {
		return errno.WorkspacePathForbidden.WithMessage(
			fmt.Sprintf("Unsafe local file:// URL: %v. %s", err, FileURLAlternativeHint),
		).WithDetails(map[string]string{
			"reason":     "FILE_URL_UNSAFE",
			"usage_hint": FileURLAlternativeHint,
		})
	}
	canonRoot, relPath, ok := matchAllowedRoot(localPath, allowedRoots)
	if !ok {
		return errno.WorkspacePathForbidden.WithMessage(
			"Local file:// URL is outside allowed workspace roots. " + FileURLAlternativeHint,
		).WithDetails(map[string]string{
			"reason":     "FILE_URL_OUTSIDE_WORKSPACE_ROOT",
			"usage_hint": FileURLAlternativeHint,
		})
	}
	canonicalTarget := canonRoot
	if relPath != "" && relPath != "." {
		canonicalTarget = filepath.Join(canonRoot, relPath)
	}
	if err := assertNoReparseChain(canonicalTarget, canonRoot); err != nil {
		return err
	}
	return verifyFileContainedInRoot(canonRoot, relPath)
}

func hasForbiddenRawFilePattern(rawURI string) bool {
	lower := strings.ToLower(rawURI)
	if strings.Contains(lower, `\??\`) ||
		strings.Contains(lower, `/??/`) ||
		strings.Contains(lower, `\\?\`) ||
		strings.Contains(lower, `\\.\`) ||
		strings.Contains(lower, `%5c??`) ||
		strings.Contains(lower, `%2f??`) ||
		strings.Contains(rawURI, `\`) {
		return true
	}
	rest := strings.TrimPrefix(lower, "file:")
	return strings.HasPrefix(rest, "////") || strings.HasPrefix(rest, `//\\`) || strings.HasPrefix(rest, `/\`)
}

type normalizedAllowedRoot struct {
	raw   string
	canon string
}

// matchAllowedRoot matches localSlashPath against allowedRoots while normalizing
// OS-level ancestor symlinks (such as macOS /tmp -> /private/tmp and /var -> /private/var).
// Matching always stops at the shallowest ancestor resolving to a canonical root
// so any symlink or junction inside the workspace root remains in relPath and is
// strictly rejected by assertNoReparseChain and verifyFileContainedInRoot.
func matchAllowedRoot(localSlashPath string, roots []string) (string, string, bool) {
	targetNative := filepath.Clean(filepath.FromSlash(localSlashPath))
	normalized := make([]normalizedAllowedRoot, 0, len(roots))
	for _, root := range roots {
		cleanRoot := filepath.Clean(safefs.StripExtendedPrefix(strings.TrimSpace(root)))
		if cleanRoot == "" || cleanRoot == "." {
			continue
		}
		canonRoot := canonicalizeExistingPrefix(cleanRoot)
		normalized = append(normalized, normalizedAllowedRoot{
			raw:   cleanRoot,
			canon: canonRoot,
		})
	}
	for _, entry := range normalized {
		if rel, ok := relativeIfWithinRoot(targetNative, entry.canon); ok {
			return entry.canon, rel, true
		}
		if rel, ok := relativeIfWithinRoot(targetNative, entry.raw); ok {
			return entry.canon, rel, true
		}
	}

	// Top-down ancestor scan: resolves system ancestor symlinks (e.g. /tmp -> /private/tmp)
	// before any interior worktree path component is ever touched.
	for _, prefix := range topDownPathPrefixes(targetNative) {
		if _, err := os.Lstat(prefix); err != nil {
			break
		}
		resolved, ok := resolveCanonicalExistingPath(prefix)
		if !ok {
			continue
		}
		for _, entry := range normalized {
			if !samePathEqual(resolved, entry.canon) {
				continue
			}
			rel, err := filepath.Rel(prefix, targetNative)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				continue
			}
			return entry.canon, rel, true
		}
	}
	return "", "", false
}

func relativeIfWithinRoot(target, root string) (string, bool) {
	if !sameOrSubPath(target, root) {
		return "", false
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

func resolveCanonicalExistingPath(p string) (string, bool) {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(safefs.StripExtendedPrefix(resolved)), true
	}
	if resolved, ok := safefs.ResolveReparseTarget(p); ok {
		return filepath.Clean(safefs.StripExtendedPrefix(resolved)), true
	}
	return "", false
}

// canonicalizeExistingPrefix resolves symlinks on the deepest existing prefix
// of p and re-attaches any non-existent trailing path segments unchanged.
func canonicalizeExistingPrefix(p string) string {
	cur := filepath.Clean(safefs.StripExtendedPrefix(p))
	var revTail []string
	for cur != "" && cur != "." {
		if _, err := os.Lstat(cur); err == nil {
			if resolved, ok := resolveCanonicalExistingPath(cur); ok {
				slices.Reverse(revTail)
				out := resolved
				for _, seg := range revTail {
					out = filepath.Join(out, seg)
				}
				return filepath.Clean(out)
			}
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		revTail = append(revTail, filepath.Base(cur))
		cur = parent
	}
	return filepath.Clean(safefs.StripExtendedPrefix(p))
}

func topDownPathPrefixes(cleanPath string) []string {
	var prefixes []string
	cur := cleanPath
	for cur != "" && cur != "." {
		prefixes = append(prefixes, cur)
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	slices.Reverse(prefixes)
	return prefixes
}

func sameOrSubPath(target, root string) bool {
	if runtime.GOOS == "windows" {
		tLower := strings.ToLower(target)
		rLower := strings.ToLower(root)
		return tLower == rLower || strings.HasPrefix(tLower, strings.TrimRight(rLower, `\/`)+string(filepath.Separator))
	}
	return target == root || strings.HasPrefix(target, strings.TrimRight(root, "/")+string(filepath.Separator))
}

func assertNoReparseChain(targetPath, stopRoot string) error {
	cur := filepath.Clean(targetPath)
	cleanStop := filepath.Clean(stopRoot)
	for cur != "" && cur != "." {
		if samePathEqual(cur, cleanStop) {
			break
		}
		isLink, err := safefs.IsSymlinkOrReparsePoint(cur)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return errno.WorkspacePathForbidden.WithMessage(fmt.Sprintf("Inspect local file:// path failed: %v", err))
		}
		if isLink {
			return errno.WorkspaceInvalidPath.WithMessage("Symbolic links and NTFS junctions are forbidden in file:// URLs.")
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return nil
}

// verifyFileContainedInRoot opens rootPath via Go 1.25 os.OpenRoot and fails
// closed whenever rootPath does not exist, is inaccessible, or relPath escapes
// the directory sandbox.
func verifyFileContainedInRoot(rootPath, relPath string) error {
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return errno.WorkspacePathForbidden.WithMessage(fmt.Sprintf("Workspace root is inaccessible: %v", err))
	}
	defer func() {
		_ = root.Close()
	}()
	if relPath == "" || relPath == "." {
		return nil
	}
	fi, err := root.Lstat(relPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return errno.WorkspacePathForbidden.WithMessage(fmt.Sprintf("File escapes workspace root sandbox: %v", err))
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return errno.WorkspaceInvalidPath.WithMessage("Symbolic links are forbidden in file:// URLs.")
	}
	return nil
}

func samePathEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// ExtractOrigin returns scheme://host[:port] from rawURL, stripping path,
// query string, fragment, and embedded credentials.
func ExtractOrigin(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "about:blank"
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "about:blank"
	}
	if parsed.Scheme != "" && parsed.Host != "" {
		return strings.ToLower(parsed.Scheme) + "://" + parsed.Host
	}
	if parsed.Scheme != "" {
		opaque := parsed.Opaque
		if opaque == "" {
			opaque = parsed.Path
		}
		if opaque == "" {
			opaque = "blank"
		}
		return strings.ToLower(parsed.Scheme) + ":" + opaque
	}
	return "about:blank"
}

// RedactURL removes embedded URL credentials, sensitive query parameters, and
// registered secrets from rawURL, collapsing repeated redaction placeholders.
func RedactURL(redactor *eventbus.SecretRedactor, rawURL string) string {
	if rawURL == "" {
		return ""
	}
	const sentinel = "__ELLO_ALREADY_REDACTED__"
	prepared := extraRedactedBracketsRe.ReplaceAllString(rawURL, sentinel)
	r := redactor
	if r == nil {
		r = eventbus.NewSecretRedactor()
	}
	redacted := r.RedactText(prepared)
	restored := strings.ReplaceAll(redacted, sentinel, "[REDACTED]")
	collapsed := extraRedactedBracketsRe.ReplaceAllString(restored, "[REDACTED]")
	return ports.NormalizePasswordMasks(collapsed)
}

// SnapshotDiff captures the result of compacting and optionally diffing a page
// accessibility snapshot against the previous baseline for a tab.
type SnapshotDiff struct {
	Text            string
	IsDelta         bool
	ChangedLines    int
	FullCharCount   int
	OutputCharCount int
	SavingsRatio    float64
	PreservedRefs   []string
}

// CompactSnapshotText removes empty anonymous containers and unstable locators,
// normalizes password masks, truncates long lines while preserving interactive
// ref tokens ([ref=eN] / @eN), and caps total output length.
func CompactSnapshotText(raw string, maxChars, maxLineChars int) (string, []string) {
	if strings.TrimSpace(raw) == "" {
		return "", []string{}
	}
	if maxChars <= 0 {
		maxChars = defaultMaxChars
	}
	if maxLineChars <= 0 {
		maxLineChars = defaultMaxLineChars
	}

	cleaned := ports.NormalizePasswordMasks(raw)
	lines := strings.Split(cleaned, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		noLoc := strings.TrimRight(unstableLocRe.ReplaceAllString(line, ""), " \t\r")
		if emptyContainerRe.MatchString(noLoc) && !refTokenRe.MatchString(noLoc) {
			continue
		}
		kept = append(kept, truncateLinePreservingRefs(noLoc, maxLineChars))
	}

	joined := strings.Join(kept, "\n")
	if len([]rune(joined)) > maxChars {
		const marker = "\n... [truncated]"
		runes := []rune(joined)
		cut := max(0, maxChars-len([]rune(marker)))
		joined = strings.TrimRight(string(runes[:cut]), " \t\r\n") + marker
	}
	refs := uniqueMatches(refTokenRe.FindAllString(joined, -1))
	return joined, refs
}

func truncateLinePreservingRefs(line string, maxLineChars int) string {
	runes := []rune(line)
	if len(runes) <= maxLineChars {
		return line
	}
	refs := uniqueMatches(refTokenRe.FindAllString(line, -1))
	suffix := ""
	if len(refs) > 0 {
		suffix = " " + strings.Join(refs, " ")
	}
	budget := max(16, maxLineChars-len([]rune(suffix))-1)
	if budget > len(runes) {
		budget = len(runes)
	}
	head := strings.TrimRight(string(runes[:budget]), " \t")
	if suffix != "" {
		for _, ref := range refs {
			if strings.Contains(head, ref) {
				suffix = strings.ReplaceAll(suffix, " "+ref, "")
			}
		}
		suffix = strings.TrimRight(suffix, " ")
	}
	return head + "\u2026" + suffix
}

func uniqueMatches(items []string) []string {
	if len(items) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}

// SnapshotDeltaTracker maintains bounded LRU snapshot baselines per
// browser_tab_id (backed by hashicorp/golang-lru/v2) and emits ordered
// unified-diff line deltas (backed by aymanbagabas/go-udiff) when economical.
type SnapshotDeltaTracker struct {
	mu            sync.Mutex
	maxChars      int
	maxLineChars  int
	maxDeltaRatio float64
	cache         *lru.Cache[string, string]
}

// NewSnapshotDeltaTracker constructs a SnapshotDeltaTracker with bounded LRU capacity.
func NewSnapshotDeltaTracker(maxTabs, maxChars, maxLineChars int, maxDeltaRatio float64) *SnapshotDeltaTracker {
	if maxTabs < 1 {
		maxTabs = defaultMaxTabs
	}
	if maxChars < 1 {
		maxChars = defaultMaxChars
	}
	if maxLineChars < 1 {
		maxLineChars = defaultMaxLineChars
	}
	if maxDeltaRatio <= 0 || maxDeltaRatio > 1 {
		maxDeltaRatio = defaultMaxDeltaFrac
	}
	cache, err := lru.New[string, string](maxTabs)
	if err != nil {
		// maxTabs is guaranteed >= 1 above; lru.New only fails for size <= 0.
		panic(fmt.Sprintf("init snapshot lru cache: %v", err))
	}
	return &SnapshotDeltaTracker{
		maxChars:      maxChars,
		maxLineChars:  maxLineChars,
		maxDeltaRatio: maxDeltaRatio,
		cache:         cache,
	}
}

// TrackedTabCount returns the number of tabs currently cached in the tracker.
func (t *SnapshotDeltaTracker) TrackedTabCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cache.Len()
}

// Clear evicts any cached baseline for browserTabID.
func (t *SnapshotDeltaTracker) Clear(browserTabID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cache.Remove(browserTabID)
}

// ComputeDelta compacts currentSnapshot and computes an ordered unified-diff
// delta against the tab's prior baseline when delta is true and the delta is
// smaller than the configured threshold.
func (t *SnapshotDeltaTracker) ComputeDelta(browserTabID, currentSnapshot string, delta bool) SnapshotDiff {
	compacted, fullRefs := CompactSnapshotText(currentSnapshot, t.maxChars, t.maxLineChars)
	fullLen := len([]rune(compacted))

	t.mu.Lock()
	prev, hasPrev := t.cache.Get(browserTabID)
	t.cache.Add(browserTabID, compacted)
	t.mu.Unlock()

	if !delta || !hasPrev {
		changed := 0
		if compacted != "" {
			changed = len(strings.Split(compacted, "\n"))
		}
		return SnapshotDiff{
			Text:            compacted,
			IsDelta:         false,
			ChangedLines:    changed,
			FullCharCount:   fullLen,
			OutputCharCount: fullLen,
			SavingsRatio:    0,
			PreservedRefs:   fullRefs,
		}
	}

	if prev == compacted {
		const unchanged = "[delta: no changes]"
		outLen := len([]rune(unchanged))
		return SnapshotDiff{
			Text:            unchanged,
			IsDelta:         true,
			ChangedLines:    0,
			FullCharCount:   fullLen,
			OutputCharCount: outLen,
			SavingsRatio:    calcSavingsRatio(fullLen, outLen),
			PreservedRefs:   []string{},
		}
	}

	deltaText, changed := buildUnifiedLineDelta(prev, compacted)
	deltaLen := len([]rune(deltaText))
	if fullLen > 0 && deltaLen >= int(float64(fullLen)*t.maxDeltaRatio) {
		return SnapshotDiff{
			Text:            compacted,
			IsDelta:         false,
			ChangedLines:    changed,
			FullCharCount:   fullLen,
			OutputCharCount: fullLen,
			SavingsRatio:    0,
			PreservedRefs:   fullRefs,
		}
	}

	return SnapshotDiff{
		Text:            deltaText,
		IsDelta:         true,
		ChangedLines:    changed,
		FullCharCount:   fullLen,
		OutputCharCount: deltaLen,
		SavingsRatio:    calcSavingsRatio(fullLen, deltaLen),
		PreservedRefs:   uniqueMatches(refTokenRe.FindAllString(deltaText, -1)),
	}
}

func calcSavingsRatio(fullLen, outLen int) float64 {
	if fullLen <= 0 {
		return 0
	}
	ratio := 1.0 - float64(outLen)/float64(fullLen)
	if ratio < 0 {
		ratio = 0
	}
	if ratio > 1 {
		ratio = 1
	}
	return math.Round(ratio*10000) / 10000
}

// buildUnifiedLineDelta computes a genuine order-preserving line diff via
// aymanbagabas/go-udiff (zero context lines for token economy) and renders
// ordered hunks under a [delta] header.
func buildUnifiedLineDelta(prev, curr string) (string, int) {
	prevNL := ensureTrailingNewline(prev)
	currNL := ensureTrailingNewline(curr)
	edits := udiff.Lines(prevNL, currNL)
	unified, err := udiff.ToUnified("prev", "curr", prevNL, edits, 0)
	if err != nil || strings.TrimSpace(unified) == "" {
		return "[delta: no changes]", 0
	}

	rawLines := strings.Split(strings.TrimRight(unified, "\n"), "\n")
	out := make([]string, 0, len(rawLines))
	out = append(out, "[delta]")
	changed := 0
	for _, line := range rawLines {
		if strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ") {
			continue
		}
		switch {
		case strings.HasPrefix(line, "-"):
			out = append(out, "- "+line[1:])
			changed++
		case strings.HasPrefix(line, "+"):
			out = append(out, "+ "+line[1:])
			changed++
		default:
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n"), changed
}

func ensureTrailingNewline(s string) string {
	if s == "" || strings.HasSuffix(s, "\n") {
		return s
	}
	return s + "\n"
}
