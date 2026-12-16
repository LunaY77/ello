package workspacert

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// SearchServiceConfig configures ripgrep and fallback search limits.
type SearchServiceConfig struct {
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

// SearchService executes sandboxed workspace file-name and full-text search,
// preferring ripgrep (`rg --json` with strict `--` option termination and
// proc.TreeGuard) and falling back to a bounded pure-Go os.Root scanner.
type SearchService struct {
	db        *dal.DBPair
	cfg       SearchServiceConfig
	globalSem chan struct{}
	wtMu      sync.Mutex
	wtSems    map[string]chan struct{}
}

// NewSearchService creates a SearchService with safe defaults.
func NewSearchService(db *dal.DBPair, cfg SearchServiceConfig) *SearchService {
	applySearchDefaults(&cfg)
	return &SearchService{
		db:        db,
		cfg:       cfg,
		globalSem: make(chan struct{}, cfg.MaxConcurrentSearches),
		wtSems:    make(map[string]chan struct{}),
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

func (s *SearchService) acquireSemaphores(ctx context.Context, rootReal string) (func(), error) {
	select {
	case s.globalSem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	s.wtMu.Lock()
	wtSem, ok := s.wtSems[rootReal]
	if !ok {
		wtSem = make(chan struct{}, s.cfg.MaxConcurrentPerWorktree)
		s.wtSems[rootReal] = wtSem
	}
	s.wtMu.Unlock()

	select {
	case wtSem <- struct{}{}:
	case <-ctx.Done():
		<-s.globalSem
		return nil, ctx.Err()
	}
	return func() {
		<-wtSem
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

func (s *SearchService) resolveWorktreeRoot(ctx context.Context, worktreeID string) (string, error) {
	if s.db == nil {
		return "", errno.ResourceNotFound.WithMessage("Worktree not found.").
			WithDetails(map[string]string{"entity": "worktree", "entity_id": worktreeID})
	}
	w := s.db.ReaderQuery.Worktree
	row, err := w.WithContext(ctx).Where(w.ID.Eq(worktreeID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", errno.ResourceNotFound.WithMessage("Worktree not found.").
				WithDetails(map[string]string{"entity": "worktree", "entity_id": worktreeID})
		}
		return "", fmt.Errorf("load worktree %q: %w", worktreeID, err)
	}
	return row.Path, nil
}

// Search executes file-name or full-text search inside worktreeID.
func (s *SearchService) Search(ctx context.Context, worktreeID string, in SearchInput) (*SearchResponse, error) {
	root, err := s.resolveWorktreeRoot(ctx, worktreeID)
	if err != nil {
		return nil, err
	}
	res, err := s.SearchAt(ctx, root, in)
	if err != nil {
		return nil, err
	}
	wtID := worktreeID
	res.WorktreeID = &wtID
	return res, nil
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
		return "", 0, errno.InvalidSearchQuery.WithMessage("Search query must not contain NUL bytes.")
	}
	if utf8.RuneCountInString(in.Query) > s.cfg.MaxQueryLength {
		return "", 0, errno.InvalidSearchQuery.WithMessage(
			fmt.Sprintf("Search query length must be <= %d.", s.cfg.MaxQueryLength),
		)
	}
	mode := in.Mode
	if mode == "" {
		mode = SearchModeContents
	}
	if mode != SearchModeNames && mode != SearchModeContents {
		return "", 0, errno.InvalidSearchQuery.WithMessage("Search mode must be 'names' or 'contents'.")
	}
	limit := in.Limit
	if limit == 0 {
		limit = s.cfg.DefaultLimit
	}
	if limit < 1 || limit > s.cfg.MaxLimit {
		return "", 0, errno.InvalidSearchQuery.WithMessage(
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
		} else if errors.Is(err, errno.SearchTimeout) {
			return nil, false, SearchEngineRG, err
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
		if errors.Is(err, errno.SearchTimeout) {
			return nil, false, SearchEngineRG, err
		}
	}
	items, truncated, err := s.searchContentsGo(ctx, rootReal, query, caseSensitive, wholeWord, limit)
	if err != nil {
		return nil, false, SearchEngineGo, err
	}
	return items, truncated, SearchEngineGo, nil
}
