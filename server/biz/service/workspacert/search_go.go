package workspacert

import (
	"context"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/biz/service/workspace"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type goScannedFile struct {
	relPosix     string
	resolvedPath string
}

type goScanQueueItem struct {
	dirPath string
	relDir  string
}

func (s *SearchService) collectFilesGo(ctx context.Context, rootReal string) ([]goScannedFile, bool, error) {
	deadline := time.Now().Add(s.cfg.Timeout)
	visited := map[string]struct{}{rootReal: {}}
	queue := []goScanQueueItem{{dirPath: rootReal, relDir: ""}}
	files := make([]goScannedFile, 0, 64)

	for len(queue) > 0 {
		if err := checkSearchDeadline(ctx, deadline); err != nil {
			return nil, false, err
		}
		cur := queue[0]
		queue = queue[1:]
		capped, err := s.collectDirChildrenGo(ctx, rootReal, cur, deadline, visited, &queue, &files)
		if err != nil {
			return nil, false, err
		}
		if capped {
			return files, true, nil
		}
	}
	return files, false, nil
}

func (s *SearchService) collectDirChildrenGo(
	ctx context.Context,
	rootReal string,
	cur goScanQueueItem,
	deadline time.Time,
	visited map[string]struct{},
	queue *[]goScanQueueItem,
	files *[]goScannedFile,
) (bool, error) {
	children := scanContainedDirEntries(rootReal, cur.dirPath, cur.relDir)
	if len(children) == 0 {
		return false, nil
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return false, errno.SearchTimeout.WithMessage("Workspace search timed out.")
	}
	cands := make([]IgnoreCandidate, 0, len(children))
	for _, ch := range children {
		cands = append(cands, IgnoreCandidate{RelPosix: ch.relPosix, IsDir: ch.isDir})
	}
	ignored := ComputeIgnoredPaths(ctx, rootReal, cands, remaining)
	for _, ch := range children {
		if _, ign := ignored[ch.relPosix]; ign {
			continue
		}
		if ch.isDir {
			if _, seen := visited[ch.resolvedPath]; !seen {
				visited[ch.resolvedPath] = struct{}{}
				*queue = append(*queue, goScanQueueItem{dirPath: ch.resolvedPath, relDir: ch.relPosix})
			}
			continue
		}
		*files = append(*files, goScannedFile{relPosix: ch.relPosix, resolvedPath: ch.resolvedPath})
		if len(*files) >= s.cfg.MaxScannedFiles {
			return true, nil
		}
	}
	return false, nil
}

func checkSearchDeadline(ctx context.Context, deadline time.Time) error {
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return errno.SearchTimeout.WithMessage("Workspace search timed out.")
		}
		return err
	}
	if time.Now().After(deadline) {
		return errno.SearchTimeout.WithMessage("Workspace search timed out.")
	}
	return nil
}

func (s *SearchService) searchContentsGo(
	ctx context.Context,
	rootReal, query string,
	caseSensitive, wholeWord bool,
	limit int,
) ([]SearchMatchItem, bool, error) {
	deadline := time.Now().Add(s.cfg.Timeout)
	matcher := compileQueryMatcher(query, caseSensitive, wholeWord)
	files, scanCapped, err := s.collectFilesGo(ctx, rootReal)
	if err != nil {
		return nil, false, err
	}
	osRoot, err := OpenSafeRoot(rootReal)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = osRoot.Close() }()

	items := make([]SearchMatchItem, 0, min(limit, 32))
	truncated := scanCapped
	for _, f := range files {
		if err := checkSearchDeadline(ctx, deadline); err != nil {
			return nil, false, err
		}
		remaining := limit + 1 - len(items)
		perFileCap := min(s.cfg.MaxCountPerFile, remaining)
		rel, rErr := CanonicalRelFromResolved(rootReal, f.resolvedPath)
		if rErr != nil {
			continue
		}
		hits := searchFileContentsInRoot(osRoot, rel, f.relPosix, matcher, s.cfg.MaxFileBytes, perFileCap, s.cfg.MaxLineChars)
		items = append(items, hits...)
		if len(items) > limit {
			truncated = true
			items = items[:limit]
			break
		}
	}
	return items, truncated, nil
}

func searchFileContentsInRoot(
	osRoot *os.Root,
	rootRel, relPosix string,
	matcher *searchQueryMatcher,
	maxFileBytes int64,
	maxMatches, maxLineChars int,
) []SearchMatchItem {
	fi, err := osRoot.Stat(rootRel)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 || fi.Size() > maxFileBytes {
		return nil
	}
	f, err := osRoot.Open(rootRel)
	if err != nil {
		return nil
	}
	raw, rErr := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	_ = f.Close()
	if rErr != nil || int64(len(raw)) > maxFileBytes {
		return nil
	}
	sample := raw
	isPartial := false
	if len(sample) > BinarySniffBytes {
		sample = sample[:BinarySniffBytes]
		isPartial = true
	}
	if IsBinarySample(sample, isPartial) || !utf8.Valid(raw) {
		return nil
	}

	lang := DetectLanguage(relPosix, false)
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	hits := make([]SearchMatchItem, 0, 4)
	for idx, rawLine := range lines {
		locs := matcher.findAllIndices(rawLine)
		if len(locs) == 0 {
			continue
		}
		clipped := clipSearchLine(rawLine, maxLineChars)
		clippedRunes := utf8.RuneCountInString(clipped)
		subs := make([]SearchSubmatch, 0, len(locs))
		for _, loc := range locs {
			cs := min(utf8.RuneCountInString(rawLine[:loc[0]]), clippedRunes)
			ce := min(utf8.RuneCountInString(rawLine[:loc[1]]), clippedRunes)
			subs = append(subs, SearchSubmatch{Start: cs, End: ce, Text: rawLine[loc[0]:loc[1]]})
		}
		ln := idx + 1
		lt := clipped
		hits = append(hits, SearchMatchItem{
			Path:       relPosix,
			Kind:       "content",
			Language:   lang,
			LineNumber: &ln,
			LineText:   &lt,
			Submatches: subs,
		})
		if len(hits) >= maxMatches {
			break
		}
	}
	return hits
}

type searchQueryMatcher struct {
	re        *regexp.Regexp
	wholeWord bool
}

func compileQueryMatcher(query string, caseSensitive, wholeWord bool) *searchQueryMatcher {
	pat := regexp.QuoteMeta(query)
	if !caseSensitive {
		pat = `(?i)` + pat
	}
	return &searchQueryMatcher{
		re:        regexp.MustCompile(pat),
		wholeWord: wholeWord,
	}
}

func (m *searchQueryMatcher) findFirstIndex(s string) []int {
	if !m.wholeWord {
		return m.re.FindStringIndex(s)
	}
	for pos := 0; pos <= len(s); {
		loc := m.re.FindStringIndex(s[pos:])
		if loc == nil {
			return nil
		}
		start, end := pos+loc[0], pos+loc[1]
		if hasWholeWordBoundaries(s, start, end) {
			return []int{start, end}
		}
		if start >= len(s) {
			return nil
		}
		_, w := utf8.DecodeRuneInString(s[start:])
		pos = start + max(w, 1)
	}
	return nil
}

func (m *searchQueryMatcher) findAllIndices(s string) [][]int {
	if !m.wholeWord {
		return m.re.FindAllStringIndex(s, -1)
	}
	var matches [][]int
	for pos := 0; pos <= len(s); {
		loc := m.re.FindStringIndex(s[pos:])
		if loc == nil {
			break
		}
		start, end := pos+loc[0], pos+loc[1]
		if hasWholeWordBoundaries(s, start, end) {
			matches = append(matches, []int{start, end})
			if end > start {
				pos = end
				continue
			}
		}
		if start >= len(s) {
			break
		}
		_, w := utf8.DecodeRuneInString(s[start:])
		pos = start + max(w, 1)
	}
	return matches
}

// isSearchWordRune matches Unicode word characters (\w: letters, digits, '_'),
// matching ripgrep --word-regexp and Python (?<!\w)...(?!\w) semantics even
// when a query begins or ends with punctuation such as "--flag" or "foo()".
func isSearchWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func hasWholeWordBoundaries(s string, start, end int) bool {
	if start > 0 {
		prev, _ := utf8.DecodeLastRuneInString(s[:start])
		if isSearchWordRune(prev) {
			return false
		}
	}
	if end < len(s) {
		next, _ := utf8.DecodeRuneInString(s[end:])
		if isSearchWordRune(next) {
			return false
		}
	}
	return true
}

func rankNameMatch(relPath, query string, matcher *searchQueryMatcher) (int, bool) {
	if matcher == nil {
		return 2, true
	}
	base := relPath
	if idx := strings.LastIndex(relPath, "/"); idx >= 0 {
		base = relPath[idx+1:]
	}
	if loc := matcher.findFirstIndex(base); loc != nil {
		if base == query || strings.EqualFold(base, query) {
			return 0, true
		}
		if loc[0] == 0 {
			return 1, true
		}
		return 2, true
	}
	if matcher.findFirstIndex(relPath) != nil {
		return 3, true
	}
	return 0, false
}

func normalizeSearchRelPath(raw string) (string, bool) {
	cleaned := strings.ReplaceAll(raw, `\`, "/")
	for strings.HasPrefix(cleaned, "./") {
		cleaned = cleaned[2:]
	}
	cleaned = strings.Trim(cleaned, "/")
	if cleaned == "" || strings.ContainsRune(cleaned, '\x00') {
		return "", false
	}
	for _, part := range strings.Split(cleaned, "/") {
		if part == "" || part == "." || part == ".." || IsVCSDirName(part) {
			return "", false
		}
	}
	return cleaned, true
}

func filterContainedRelPaths(rootReal string, relPaths []string) []string {
	out := make([]string, 0, len(relPaths))
	for _, rel := range relPaths {
		contained, err := ResolveWorkspacePath(rootReal, rel, false)
		if err != nil {
			continue
		}
		if !workspace.IsWithinRoot(rootReal, contained.Resolved) || ContainsVCSSegment(rootReal, contained.Resolved) {
			continue
		}
		out = append(out, rel)
	}
	return out
}
