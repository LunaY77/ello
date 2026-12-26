package files

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/biz/dal"
	wsgit "github.com/LunaY77/ello/server/biz/service/workspace/git"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/proc"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

// Default search limits and concurrency guardrails.
const (
	DefaultSearchLimit           = 100
	MaxSearchLimit               = 200
	MaxSearchQueryLength         = 256
	DefaultMaxConcurrentSearches = 8
	DefaultMaxConcurrentPerWT    = 2
	DefaultRGMaxCount            = 200
	DefaultSearchTimeout         = 15 * time.Second
	DefaultMaxSearchOutputBytes  = 4 * 1024 * 1024
	DefaultMaxSearchLineChars    = 500
	DefaultMaxScannedFiles       = 20_000
)

// SearchMode distinguishes file-name search from file-content search.
type SearchMode string

// Supported workspace search modes.
const (
	SearchModeNames    SearchMode = "names"
	SearchModeContents SearchMode = "contents"
)

// SearchEngine identifies the backend engine that executed a workspace search.
type SearchEngine string

// Supported search engine identifiers.
const (
	SearchEngineRG SearchEngine = "rg"
	SearchEngineGo SearchEngine = "go"
)

// SearchSubmatch records a rune-indexed match span within a content line.
type SearchSubmatch struct {
	Start int    `json:"start"`
	End   int    `json:"end"`
	Text  string `json:"text"`
}

// SearchMatchItem represents one file-name or file-content search match.
type SearchMatchItem struct {
	Path       string           `json:"path"`
	Kind       string           `json:"kind"`
	Language   string           `json:"language"`
	LineNumber *int             `json:"line_number,omitempty"`
	LineText   *string          `json:"line_text,omitempty"`
	Submatches []SearchSubmatch `json:"submatches"`
}

// SearchInput configures a workspace search query.
type SearchInput struct {
	Mode          SearchMode
	Query         string
	CaseSensitive bool
	WholeWord     bool
	Limit         int
}

// SearchResponse is the response DTO for GET /v1/worktrees/{id}/search.
type SearchResponse struct {
	WorktreeID    *string           `json:"worktree_id,omitempty"`
	Mode          SearchMode        `json:"mode"`
	Query         string            `json:"query"`
	CaseSensitive bool              `json:"case_sensitive"`
	WholeWord     bool              `json:"whole_word"`
	Limit         int               `json:"limit"`
	Truncated     bool              `json:"truncated"`
	Engine        SearchEngine      `json:"engine"`
	Items         []SearchMatchItem `json:"items"`
}

// SearchServiceConfig configures ripgrep and pure-Go fallback search limits.
type SearchServiceConfig struct {
	ElloHome                 string
	DefaultLimit             int
	MaxLimit                 int
	MaxCountPerFile          int
	Timeout                  time.Duration
	MaxOutputBytes           int
	MaxLineChars             int
	MaxFileBytes             int64
	MaxScannedFiles          int
	MaxQueryLength           int
	MaxConcurrentSearches    int
	MaxConcurrentPerWorktree int
	// RGExecutable overrides ripgrep discovery. Set DisableRG=true to force the
	// pure-Go fallback scanner in tests.
	RGExecutable string
	DisableRG    bool
}

type wtSemEntry struct {
	sem  chan struct{}
	refs int
}

// SearchService executes sandboxed workspace file-name and full-text search,
// preferring ripgrep (`rg --json` with strict `--` option termination and
// proc.TreeGuard) and falling back to a bounded pure-Go os.Root scanner.
type SearchService struct {
	db        *dal.DBPair
	cfg       SearchServiceConfig
	globalSem chan struct{}
	wtMu      sync.Mutex
	wtSems    map[string]*wtSemEntry
}

// NewSearchService creates a SearchService with safe defaults.
func NewSearchService(db *dal.DBPair, cfg SearchServiceConfig) *SearchService {
	applySearchDefaults(&cfg)
	return &SearchService{
		db:        db,
		cfg:       cfg,
		globalSem: make(chan struct{}, cfg.MaxConcurrentSearches),
		wtSems:    make(map[string]*wtSemEntry),
	}
}

func applySearchDefaults(cfg *SearchServiceConfig) {
	if cfg.DefaultLimit <= 0 {
		cfg.DefaultLimit = DefaultSearchLimit
	}
	if cfg.MaxLimit <= 0 {
		cfg.MaxLimit = MaxSearchLimit
	}
	if cfg.MaxCountPerFile <= 0 {
		cfg.MaxCountPerFile = DefaultRGMaxCount
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultSearchTimeout
	}
	if cfg.MaxOutputBytes <= 0 {
		cfg.MaxOutputBytes = DefaultMaxSearchOutputBytes
	}
	if cfg.MaxLineChars <= 0 {
		cfg.MaxLineChars = DefaultMaxSearchLineChars
	}
	if cfg.MaxFileBytes <= 0 {
		cfg.MaxFileBytes = DefaultMaxFileBytes
	}
	if cfg.MaxScannedFiles <= 0 {
		cfg.MaxScannedFiles = DefaultMaxScannedFiles
	}
	if cfg.MaxQueryLength <= 0 {
		cfg.MaxQueryLength = MaxSearchQueryLength
	}
	if cfg.MaxConcurrentSearches <= 0 {
		cfg.MaxConcurrentSearches = DefaultMaxConcurrentSearches
	}
	if cfg.MaxConcurrentPerWorktree <= 0 {
		cfg.MaxConcurrentPerWorktree = DefaultMaxConcurrentPerWT
	}
}

// acquireSemaphores acquires both the global search semaphore and a
// reference-counted per-worktree semaphore, pruning idle map entries on
// release so ephemeral worktrees never leak memory.
func (s *SearchService) acquireSemaphores(ctx context.Context, rootReal string) (func(), error) {
	select {
	case s.globalSem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	s.wtMu.Lock()
	entry, ok := s.wtSems[rootReal]
	if !ok {
		entry = &wtSemEntry{sem: make(chan struct{}, s.cfg.MaxConcurrentPerWorktree)}
		s.wtSems[rootReal] = entry
	}
	entry.refs++
	s.wtMu.Unlock()

	releaseRef := func() {
		s.wtMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(s.wtSems, rootReal)
		}
		s.wtMu.Unlock()
	}

	select {
	case entry.sem <- struct{}{}:
	case <-ctx.Done():
		releaseRef()
		<-s.globalSem
		return nil, ctx.Err()
	}
	return func() {
		<-entry.sem
		releaseRef()
		<-s.globalSem
	}, nil
}

func (s *SearchService) resolveRGBinary() string {
	if s.cfg.DisableRG {
		return ""
	}
	if s.cfg.RGExecutable != "" {
		return s.cfg.RGExecutable
	}
	found, err := exec.LookPath("rg")
	if err != nil {
		return ""
	}
	return found
}

// Search executes file-name or full-text search inside worktreeID or a managed
// virtual file scope root (botws_<id>, item_<id>, scratch_<id>, or <kind>:<id>).
func (s *SearchService) Search(ctx context.Context, worktreeID string, in SearchInput) (*SearchResponse, error) {
	scope, err := resolveFileScopeDirs(ctx, s.db, s.cfg.ElloHome, worktreeID)
	if err != nil {
		return nil, err
	}
	wtID := worktreeID
	if !scope.ReadOnly {
		res, sErr := s.SearchAt(ctx, scope.Dirs[0], in)
		if sErr != nil {
			return nil, sErr
		}
		res.WorktreeID = &wtID
		return res, nil
	}

	mode, limit, err := s.validateSearchInput(in)
	if err != nil {
		return nil, err
	}
	var merged *SearchResponse
	seen := make(map[string]struct{}, 32)
	for _, dir := range scope.Dirs {
		if _, statErr := os.Stat(dir); errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		res, sErr := s.SearchAt(ctx, dir, in)
		if sErr != nil {
			return nil, sErr
		}
		if merged == nil {
			merged = res
			for _, it := range res.Items {
				seen[searchItemDedupKey(it)] = struct{}{}
			}
			continue
		}
		for _, it := range res.Items {
			if len(merged.Items) >= limit {
				merged.Truncated = true
				break
			}
			k := searchItemDedupKey(it)
			if _, dup := seen[k]; dup {
				continue
			}
			seen[k] = struct{}{}
			merged.Items = append(merged.Items, it)
		}
		merged.Truncated = merged.Truncated || res.Truncated
	}
	if merged != nil {
		merged.WorktreeID = &wtID
		return merged, nil
	}
	engine := SearchEngineGo
	if s.resolveRGBinary() != "" {
		engine = SearchEngineRG
	}
	return &SearchResponse{
		WorktreeID:    &wtID,
		Mode:          mode,
		Query:         in.Query,
		CaseSensitive: in.CaseSensitive,
		WholeWord:     in.WholeWord,
		Limit:         limit,
		Truncated:     false,
		Engine:        engine,
		Items:         []SearchMatchItem{},
	}, nil
}

func searchItemDedupKey(item SearchMatchItem) string {
	if item.LineNumber == nil {
		return item.Kind + ":" + item.Path
	}
	return item.Kind + ":" + item.Path + ":" + strconv.Itoa(*item.LineNumber)
}

// SearchAt executes file-name or full-text search inside root.
func (s *SearchService) SearchAt(ctx context.Context, root string, in SearchInput) (*SearchResponse, error) {
	mode, limit, err := s.validateSearchInput(in)
	if err != nil {
		return nil, err
	}
	rootReal, err := ResolveRootReal(root)
	if err != nil {
		return nil, err
	}
	rgBin := s.resolveRGBinary()
	if mode == SearchModeContents && in.Query == "" {
		engine := SearchEngineGo
		if rgBin != "" {
			engine = SearchEngineRG
		}
		return &SearchResponse{
			Mode:          mode,
			Query:         in.Query,
			CaseSensitive: in.CaseSensitive,
			WholeWord:     in.WholeWord,
			Limit:         limit,
			Truncated:     false,
			Engine:        engine,
			Items:         []SearchMatchItem{},
		}, nil
	}

	release, err := s.acquireSemaphores(ctx, rootReal)
	if err != nil {
		return nil, err
	}
	defer release()

	var (
		items     []SearchMatchItem
		truncated bool
		engine    SearchEngine
	)
	if mode == SearchModeNames {
		items, truncated, engine, err = s.searchNames(ctx, rootReal, in.Query, in.CaseSensitive, in.WholeWord, limit, rgBin)
	} else {
		items, truncated, engine, err = s.searchContents(ctx, rootReal, in.Query, in.CaseSensitive, in.WholeWord, limit, rgBin)
	}
	if err != nil {
		return nil, err
	}
	return &SearchResponse{
		Mode:          mode,
		Query:         in.Query,
		CaseSensitive: in.CaseSensitive,
		WholeWord:     in.WholeWord,
		Limit:         limit,
		Truncated:     truncated,
		Engine:        engine,
		Items:         items,
	}, nil
}

func (s *SearchService) validateSearchInput(in SearchInput) (SearchMode, int, error) {
	if strings.ContainsRune(in.Query, '\x00') {
		return "", 0, errno.InvalidRequest.WithMessage("Search query must not contain NUL bytes.")
	}
	if utf8.RuneCountInString(in.Query) > s.cfg.MaxQueryLength {
		return "", 0, errno.InvalidRequest.WithMessage(
			fmt.Sprintf("Search query length must be <= %d.", s.cfg.MaxQueryLength),
		)
	}
	mode := in.Mode
	if mode == "" {
		mode = SearchModeContents
	}
	if mode != SearchModeNames && mode != SearchModeContents {
		return "", 0, errno.InvalidRequest.WithMessage("Search mode must be 'names' or 'contents'.")
	}
	limit := in.Limit
	if limit == 0 {
		limit = s.cfg.DefaultLimit
	}
	if limit < 1 || limit > s.cfg.MaxLimit {
		return "", 0, errno.InvalidRequest.WithMessage(
			fmt.Sprintf("limit must be between 1 and %d.", s.cfg.MaxLimit),
		)
	}
	return mode, limit, nil
}

func (s *SearchService) searchNames(
	ctx context.Context,
	rootReal, query string,
	caseSensitive, wholeWord bool,
	limit int,
	rgBin string,
) ([]SearchMatchItem, bool, SearchEngine, error) {
	engine := SearchEngineGo
	var filePaths []string
	var scanCapped bool

	if rgBin != "" {
		paths, capped, err := s.listFilesRG(ctx, rootReal, rgBin)
		if err == nil {
			filePaths = paths
			scanCapped = capped
			engine = SearchEngineRG
		} else if errors.Is(err, errno.Timeout) {
			return nil, false, SearchEngineRG, err
		} else {
			slog.Warn("ripgrep file listing failed; falling back to pure-Go scanner",
				"root", rootReal, "rg_bin", rgBin, "err", err)
		}
	}
	if engine == SearchEngineGo {
		collected, capped, err := s.collectFilesGo(ctx, rootReal)
		if err != nil {
			return nil, false, SearchEngineGo, err
		}
		scanCapped = capped
		filePaths = make([]string, 0, len(collected))
		for _, c := range collected {
			filePaths = append(filePaths, c.relPosix)
		}
	}

	var matcher *searchQueryMatcher
	if query != "" {
		matcher = compileQueryMatcher(query, caseSensitive, wholeWord)
	}
	type rankedPath struct {
		rank  int
		lower string
		rel   string
	}
	ranked := make([]rankedPath, 0, min(len(filePaths), limit))
	for _, rel := range filePaths {
		rank, ok := rankNameMatch(rel, query, matcher)
		if ok {
			ranked = append(ranked, rankedPath{rank: rank, lower: strings.ToLower(rel), rel: rel})
		}
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].rank != ranked[j].rank {
			return ranked[i].rank < ranked[j].rank
		}
		return ranked[i].lower < ranked[j].lower
	})

	// For ripgrep candidates, run sandbox verification lazily AFTER in-memory
	// matching and ranking so only top-limit candidates pay Lstat syscalls,
	// with parent directories memoized across verified hits.
	if engine == SearchEngineRG {
		verifier, vErr := newRootPathVerifier(rootReal, s.cfg.ElloHome)
		if vErr != nil {
			return nil, false, SearchEngineRG, vErr
		}
		items := make([]SearchMatchItem, 0, min(len(ranked), limit))
		hasMoreValid := false
		for _, r := range ranked {
			if !verifier.containsRel(r.rel) {
				continue
			}
			if len(items) >= limit {
				hasMoreValid = true
				break
			}
			items = append(items, SearchMatchItem{
				Path:       r.rel,
				Kind:       "name",
				Language:   DetectLanguage(r.rel, false),
				Submatches: []SearchSubmatch{},
			})
		}
		return items, scanCapped || hasMoreValid, SearchEngineRG, nil
	}

	truncated := scanCapped || len(ranked) > limit
	if len(ranked) > limit {
		ranked = ranked[:limit]
	}
	items := make([]SearchMatchItem, 0, len(ranked))
	for _, r := range ranked {
		items = append(items, SearchMatchItem{
			Path:       r.rel,
			Kind:       "name",
			Language:   DetectLanguage(r.rel, false),
			Submatches: []SearchSubmatch{},
		})
	}
	return items, truncated, engine, nil
}

func (s *SearchService) searchContents(
	ctx context.Context,
	rootReal, query string,
	caseSensitive, wholeWord bool,
	limit int,
	rgBin string,
) ([]SearchMatchItem, bool, SearchEngine, error) {
	if rgBin != "" {
		items, truncated, err := s.searchContentsRG(ctx, rootReal, rgBin, query, caseSensitive, wholeWord, limit)
		if err == nil {
			return items, truncated, SearchEngineRG, nil
		}
		if errors.Is(err, errno.Timeout) {
			return nil, false, SearchEngineRG, err
		}
		slog.Warn("ripgrep content search failed; falling back to pure-Go scanner",
			"root", rootReal, "rg_bin", rgBin, "err", err)
	}
	items, truncated, err := s.searchContentsGo(ctx, rootReal, query, caseSensitive, wholeWord, limit)
	if err != nil {
		return nil, false, SearchEngineGo, err
	}
	return items, truncated, SearchEngineGo, nil
}

// ---------------------------------------------------------------------------
// Ripgrep Engine
// ---------------------------------------------------------------------------

var rgExcludeVCSArgs = []string{
	"--glob", "!.git",
	"--glob", "!.hg",
	"--glob", "!.svn",
	"--glob", "!.jj",
}

// BuildRGContentArgs builds ripgrep arguments with strict `--` separation so
// queries beginning with `-` can never be parsed as flags.
func BuildRGContentArgs(maxCountPerFile int, query string, caseSensitive, wholeWord bool) []string {
	args := make([]string, 0, 20)
	args = append(args,
		"--json",
		"--no-require-git",
		"--max-count", strconv.Itoa(maxCountPerFile),
		"--fixed-strings",
		"--color=never",
		"--no-messages",
	)
	if caseSensitive {
		args = append(args, "--case-sensitive")
	} else {
		args = append(args, "--ignore-case")
	}
	if wholeWord {
		args = append(args, "--word-regexp")
	}
	args = append(args, rgExcludeVCSArgs...)
	args = append(args, "--", query, ".")
	return args
}

// BuildRGFileArgs builds `rg --files` arguments with strict `--` separation.
func BuildRGFileArgs() []string {
	args := make([]string, 0, 14)
	args = append(args, "--files", "--no-require-git", "--color=never")
	args = append(args, rgExcludeVCSArgs...)
	args = append(args, "--", ".")
	return args
}

func (s *SearchService) listFilesRG(ctx context.Context, rootReal, rgBin string) ([]string, bool, error) {
	runCtx, cancel := context.WithTimeout(ctx, s.cfg.Timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, rgBin, BuildRGFileArgs()...)
	cmd.Dir = rootReal
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	guard, gErr := proc.NewTreeGuard()
	if gErr == nil {
		guard.ConfigureCmd(cmd)
		defer func() { _ = guard.Close() }()
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	if guard != nil && cmd.Process != nil {
		_ = guard.Attach(cmd.Process.Pid)
	}

	paths, capped := drainRGFileLines(stdout, s.cfg.MaxOutputBytes, s.cfg.MaxScannedFiles)
	if capped {
		cancel()
	}
	waitErr := cmd.Wait()
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) && !capped {
		return nil, false, errno.Timeout.WithMessage("Workspace search timed out.")
	}
	if !capped && waitErr != nil && !isRGNoMatchExit(waitErr) {
		return nil, false, fmt.Errorf("ripgrep --files failed: %w", waitErr)
	}
	return paths, capped, nil
}

// isRGNoMatchExit reports whether err is ripgrep's normal "no matches" status
// (exit code 1). Exit codes >= 2 or signal/wait errors must be propagated so
// callers log slog.Warn and fall back to the pure-Go search scanner.
func isRGNoMatchExit(err error) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr) && exitErr.ExitCode() == 1
}

func drainRGFileLines(r io.Reader, maxOutputBytes, maxFiles int) ([]string, bool) {
	if maxOutputBytes <= 0 {
		return nil, true
	}
	br := bufio.NewReaderSize(io.LimitReader(r, int64(maxOutputBytes)+1), 64*1024)
	paths := make([]string, 0, 64)
	bytesRead := 0
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			bytesRead += len(line)
			if bytesRead > maxOutputBytes {
				return paths, true
			}
			if rel, ok := normalizeSearchRelPath(strings.TrimSpace(string(line))); ok {
				paths = append(paths, rel)
				if len(paths) >= maxFiles {
					return paths, true
				}
			}
		}
		if err != nil {
			return paths, false
		}
	}
}

type rgRawMatch struct {
	relPath    string
	lineNumber int
	lineText   string
	submatches []SearchSubmatch
}

func (s *SearchService) searchContentsRG(
	ctx context.Context,
	rootReal, rgBin, query string,
	caseSensitive, wholeWord bool,
	limit int,
) ([]SearchMatchItem, bool, error) {
	runCtx, cancel := context.WithTimeout(ctx, s.cfg.Timeout)
	defer cancel()

	args := BuildRGContentArgs(s.cfg.MaxCountPerFile, query, caseSensitive, wholeWord)
	cmd := exec.CommandContext(runCtx, rgBin, args...)
	cmd.Dir = rootReal
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	guard, gErr := proc.NewTreeGuard()
	if gErr == nil {
		guard.ConfigureCmd(cmd)
		defer func() { _ = guard.Close() }()
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	if guard != nil && cmd.Process != nil {
		_ = guard.Attach(cmd.Process.Pid)
	}

	collectCap := limit + 32
	rawMatches, truncated := drainRGContentLines(stdout, collectCap, s.cfg.MaxOutputBytes, s.cfg.MaxLineChars)
	if truncated {
		cancel()
	}
	waitErr := cmd.Wait()
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) && !truncated {
		return nil, false, errno.Timeout.WithMessage("Workspace search timed out.")
	}
	if !truncated && waitErr != nil && !isRGNoMatchExit(waitErr) {
		return nil, false, fmt.Errorf("ripgrep content search failed: %w", waitErr)
	}

	verifier, vErr := newRootPathVerifier(rootReal, s.cfg.ElloHome)
	if vErr != nil {
		return nil, false, vErr
	}
	checked := make(map[string]bool, min(len(rawMatches), limit))
	items := make([]SearchMatchItem, 0, min(len(rawMatches), limit))
	for _, m := range rawMatches {
		ok, seen := checked[m.relPath]
		if !seen {
			ok = verifier.containsRel(m.relPath)
			checked[m.relPath] = ok
		}
		if !ok {
			continue
		}
		if len(items) >= limit {
			truncated = true
			break
		}
		ln := m.lineNumber
		lt := m.lineText
		items = append(items, SearchMatchItem{
			Path:       m.relPath,
			Kind:       "content",
			Language:   DetectLanguage(m.relPath, false),
			LineNumber: &ln,
			LineText:   &lt,
			Submatches: m.submatches,
		})
	}
	return items, truncated, nil
}

func drainRGContentLines(r io.Reader, collectCap, maxOutputBytes, maxLineChars int) ([]rgRawMatch, bool) {
	if maxOutputBytes <= 0 {
		return nil, true
	}
	br := bufio.NewReaderSize(io.LimitReader(r, int64(maxOutputBytes)+1), 64*1024)
	matches := make([]rgRawMatch, 0, min(collectCap, 64))
	bytesRead := 0
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			bytesRead += len(line)
			if bytesRead > maxOutputBytes {
				return matches, true
			}
			if parsed, ok := parseRGMatchLine(line, maxLineChars); ok {
				matches = append(matches, parsed)
				if len(matches) >= collectCap {
					return matches, true
				}
			}
		}
		if err != nil {
			return matches, false
		}
	}
}

type rgJSONEnvelope struct {
	Type string `json:"type"`
	Data struct {
		Path       rgTextField `json:"path"`
		Lines      rgTextField `json:"lines"`
		LineNumber int         `json:"line_number"`
		Submatches []struct {
			Match rgTextField `json:"match"`
			Start int         `json:"start"`
			End   int         `json:"end"`
		} `json:"submatches"`
	} `json:"data"`
}

type rgTextField struct {
	Text  *string `json:"text"`
	Bytes *string `json:"bytes"`
}

func (f rgTextField) toBytes() []byte {
	if f.Text != nil {
		return []byte(*f.Text)
	}
	if f.Bytes != nil {
		if decoded, err := base64.StdEncoding.DecodeString(*f.Bytes); err == nil {
			return decoded
		}
	}
	return nil
}

func (f rgTextField) toString() string {
	if f.Text != nil {
		return *f.Text
	}
	return strings.ToValidUTF8(string(f.toBytes()), "\uFFFD")
}

func parseRGMatchLine(rawLine []byte, maxLineChars int) (rgRawMatch, bool) {
	var env rgJSONEnvelope
	if err := json.Unmarshal(rawLine, &env); err != nil || env.Type != "match" {
		return rgRawMatch{}, false
	}
	rel, ok := normalizeSearchRelPath(env.Data.Path.toString())
	if !ok || env.Data.LineNumber < 1 {
		return rgRawMatch{}, false
	}
	lineBytes := env.Data.Lines.toBytes()
	clipped := clipSearchLine(env.Data.Lines.toString(), maxLineChars)
	clippedRunes := utf8.RuneCountInString(clipped)
	subs := make([]SearchSubmatch, 0, len(env.Data.Submatches))
	for _, sm := range env.Data.Submatches {
		if sm.Start < 0 || sm.End < sm.Start {
			continue
		}
		cs := min(byteOffsetToRuneIndex(lineBytes, sm.Start), clippedRunes)
		ce := min(byteOffsetToRuneIndex(lineBytes, sm.End), clippedRunes)
		if ce < cs {
			ce = cs
		}
		subs = append(subs, SearchSubmatch{
			Start: cs,
			End:   ce,
			Text:  sm.Match.toString(),
		})
	}
	return rgRawMatch{
		relPath:    rel,
		lineNumber: env.Data.LineNumber,
		lineText:   clipped,
		submatches: subs,
	}, true
}

func byteOffsetToRuneIndex(raw []byte, offset int) int {
	if offset <= 0 {
		return 0
	}
	if offset > len(raw) {
		offset = len(raw)
	}
	return utf8.RuneCount(raw[:offset])
}

func clipSearchLine(line string, maxChars int) string {
	stripped := strings.TrimRight(line, "\r\n")
	if utf8.RuneCountInString(stripped) <= maxChars {
		return stripped
	}
	runes := []rune(stripped)
	return string(runes[:maxChars])
}

// ---------------------------------------------------------------------------
// Pure-Go Fallback Scanner (using cached in-memory go-gitignore evaluator)
// ---------------------------------------------------------------------------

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
	ignEval := newIgnoreEvaluator(rootReal)
	defer ignEval.close()

	visited := map[string]struct{}{rootReal: {}}
	queue := []goScanQueueItem{{dirPath: rootReal, relDir: ""}}
	files := make([]goScannedFile, 0, 64)

	for len(queue) > 0 {
		if err := checkSearchDeadline(ctx, deadline); err != nil {
			return nil, false, err
		}
		cur := queue[0]
		queue = queue[1:]
		children := scanContainedDirEntries(rootReal, cur.dirPath, cur.relDir, CollectSensitiveElloHomes(s.cfg.ElloHome))
		for _, ch := range children {
			if ignEval.IsIgnored(ch.relPosix, ch.isDir) {
				continue
			}
			if ch.isDir {
				if _, seen := visited[ch.resolvedPath]; !seen {
					visited[ch.resolvedPath] = struct{}{}
					queue = append(queue, goScanQueueItem{dirPath: ch.resolvedPath, relDir: ch.relPosix})
				}
				continue
			}
			files = append(files, goScannedFile{relPosix: ch.relPosix, resolvedPath: ch.resolvedPath})
			if len(files) >= s.cfg.MaxScannedFiles {
				return files, true, nil
			}
		}
	}
	return files, false, nil
}

func checkSearchDeadline(ctx context.Context, deadline time.Time) error {
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return errno.Timeout.WithMessage("Workspace search timed out.")
		}
		return err
	}
	if time.Now().After(deadline) {
		return errno.Timeout.WithMessage("Workspace search timed out.")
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

// rootPathVerifier enforces the full workspace sandbox containment rules
// (syntax, VCS metadata segments, symlinks/NTFS junctions, sensitive paths,
// and custom ELLO_HOME subtrees) across many candidate paths while resolving
// the canonical root and sensitive homes once and memoizing verified parent
// directories so repeated files under the same directory tree never repeat
// ancestor Lstat calls.
type rootPathVerifier struct {
	canonRoot          string
	sensitiveHomes     []string
	safeDirs           map[string]string
	unsafeDirs         map[string]struct{}
	isSymlinkOrReparse func(string) (bool, error)
}

func newRootPathVerifier(rootReal, elloHome string) (*rootPathVerifier, error) {
	canonRoot, err := ResolveRootReal(rootReal)
	if err != nil {
		return nil, err
	}
	return &rootPathVerifier{
		canonRoot:          canonRoot,
		sensitiveHomes:     CollectSensitiveElloHomes(elloHome),
		safeDirs:           map[string]string{"": canonRoot},
		unsafeDirs:         make(map[string]struct{}),
		isSymlinkOrReparse: safefs.IsSymlinkOrReparsePoint,
	}, nil
}

// containsRel verifies that relPath stays strictly inside v.canonRoot and
// does not traverse VCS directories, sensitive files, or escaping links.
func (v *rootPathVerifier) containsRel(relPath string) bool {
	segments, err := ValidateWorkspaceRelSegments(relPath, false)
	if err != nil || len(segments) == 0 {
		return false
	}
	if IsSensitivePath(strings.Join(segments, "/"), nil) {
		return false
	}

	resolvedCur := v.canonRoot
	prefix := ""
	for i := 0; i < len(segments)-1; i++ {
		seg := segments[i]
		if prefix == "" {
			prefix = seg
		} else {
			prefix += "/" + seg
		}
		if _, bad := v.unsafeDirs[prefix]; bad {
			return false
		}
		if cached, ok := v.safeDirs[prefix]; ok {
			resolvedCur = cached
			continue
		}
		next, ok, done := v.verifyStep(resolvedCur, segments, i, true, prefix)
		if !ok {
			return false
		}
		if done {
			return true
		}
		resolvedCur = next
	}

	resolvedLeaf, ok, done := v.verifyStep(resolvedCur, segments, len(segments)-1, false, "")
	if !ok {
		return false
	}
	if done {
		return true
	}
	return !IsSensitivePath(resolvedLeaf, v.sensitiveHomes) &&
		wsgit.IsWithinRoot(v.canonRoot, resolvedLeaf) &&
		!ContainsVCSSegment(v.canonRoot, resolvedLeaf)
}

func (v *rootPathVerifier) verifyStep(
	resolvedCur string,
	segments []string,
	idx int,
	isParent bool,
	dirKey string,
) (resolvedNext string, ok bool, finished bool) {
	stepPath := filepath.Join(resolvedCur, segments[idx])
	isLink, lErr := v.isSymlinkOrReparse(stepPath)
	if lErr != nil {
		if errors.Is(lErr, os.ErrNotExist) {
			rem := make([]string, 0, len(segments)-idx+1)
			rem = append(rem, resolvedCur)
			rem = append(rem, segments[idx:]...)
			resolvedMissing := filepath.Clean(filepath.Join(rem...))
			if IsSensitivePath(resolvedMissing, v.sensitiveHomes) ||
				!wsgit.IsWithinRoot(v.canonRoot, resolvedMissing) ||
				ContainsVCSSegment(v.canonRoot, resolvedMissing) {
				return "", false, false
			}
			return resolvedMissing, true, true
		}
		return "", false, false
	}
	if isLink {
		targetReal, rErr := wsgit.ResolveLinkOrJunctionTarget(stepPath)
		if rErr != nil ||
			!wsgit.IsWithinRoot(v.canonRoot, targetReal) ||
			ContainsVCSSegment(v.canonRoot, targetReal) ||
			IsSensitivePath(targetReal, v.sensitiveHomes) {
			if isParent {
				v.unsafeDirs[dirKey] = struct{}{}
			}
			return "", false, false
		}
		if isParent {
			v.safeDirs[dirKey] = targetReal
		}
		return targetReal, true, false
	}
	if !wsgit.IsWithinRoot(v.canonRoot, stepPath) || IsSensitivePath(stepPath, v.sensitiveHomes) {
		if isParent {
			v.unsafeDirs[dirKey] = struct{}{}
		}
		return "", false, false
	}
	if isParent {
		v.safeDirs[dirKey] = stepPath
	}
	return stepPath, true, false
}
