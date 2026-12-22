// Package prs queries GitHub Pull Requests and CI checks associated with a
// managed Worktree branch using a per-worktree TTL cache, reference-counted
// single-flight locking (via pkg/keylock), project GH_HOST account injection,
// and graceful degradation when `gh` is missing, unauthenticated, or offline.
package prs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"time"

	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	wsgit "github.com/LunaY77/ello/server/biz/service/workspace/git"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/keylock"
)

const (
	// DefaultPRCacheTTL is the 60s per-worktree PR lookup cache window.
	DefaultPRCacheTTL = 60 * time.Second
	// DefaultPRMaxCacheEntries caps cached PR query entries.
	DefaultPRMaxCacheEntries = 256
	// DefaultGHTimeout caps `gh pr list` subprocess execution.
	DefaultGHTimeout = 15 * time.Second
	ghPRJSONFields   = "number,title,state,isDraft,url,headRefName,baseRefName,updatedAt,statusCheckRollup,mergeable,reviewThreads"
)

// RepoContextProvider supplies worktree Git metadata, stored project GitHub
// account bindings, and the subprocess runner without creating a cycle back to
// the root workspace package.
type RepoContextProvider interface {
	GetWorktreeRepoContext(
		ctx context.Context,
		worktreeID string,
		repoPath *string,
	) (repoDir, normRel, branch string, remoteURL, provider *string, err error)
	GetWorktreeGHAccount(ctx context.Context, worktreeID string) (*wsmodel.GitHubAccountBinding, error)
	Git() *wsgit.Runner
}

type prCacheKey struct {
	worktreeID string
	repoRel    string
}

type prCacheEntry struct {
	result    *wsmodel.PrListResult
	expiresAt time.Time
}

// Config configures PR query caching, timeouts, and clock injection.
type Config struct {
	Workspace       RepoContextProvider
	CacheTTL        time.Duration
	MaxCacheEntries int
	Timeout         time.Duration
	Now             func() time.Time
}

// Service queries GitHub Pull Requests and CI checks associated with a
// Worktree branch using a 60s per-worktree TTL cache and graceful degradation
// (never returning HTTP 500 on missing, unauthenticated, or offline `gh`).
type Service struct {
	ws              RepoContextProvider
	cacheTTL        time.Duration
	maxCacheEntries int
	timeout         time.Duration
	now             func() time.Time

	cacheMu    sync.Mutex
	cache      map[prCacheKey]prCacheEntry
	cacheOrder []prCacheKey

	keyLocks *keylock.Map[prCacheKey]
}

// NewService constructs a PR query Service backed by cfg.Workspace.
func NewService(cfg Config) *Service {
	ttl := cfg.CacheTTL
	if ttl <= 0 {
		ttl = DefaultPRCacheTTL
	}
	maxEntries := cfg.MaxCacheEntries
	if maxEntries <= 0 {
		maxEntries = DefaultPRMaxCacheEntries
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultGHTimeout
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Service{
		ws:              cfg.Workspace,
		cacheTTL:        ttl,
		maxCacheEntries: maxEntries,
		timeout:         timeout,
		now:             nowFn,
		cache:           make(map[prCacheKey]prCacheEntry),
		cacheOrder:      make([]prCacheKey, 0, 16),
		keyLocks:        keylock.New[prCacheKey](),
	}
}

func clonePRListResult(src *wsmodel.PrListResult, cached bool) *wsmodel.PrListResult {
	items := make([]*wsmodel.PrItem, len(src.Items))
	for i, it := range src.Items {
		checks := make([]*wsmodel.PrCheckItem, len(it.Checks))
		for j, ch := range it.Checks {
			checks[j] = &wsmodel.PrCheckItem{
				Name:   ch.Name,
				Status: ch.Status,
				Url:    ch.Url,
			}
		}
		items[i] = &wsmodel.PrItem{
			Number:            it.Number,
			Title:             it.Title,
			Status:            it.Status,
			Url:               it.Url,
			HeadBranch:        it.HeadBranch,
			BaseBranch:        it.BaseBranch,
			UpdatedAt:         it.UpdatedAt,
			Checks:            checks,
			Mergeable:         it.Mergeable,
			UnresolvedThreads: it.UnresolvedThreads,
		}
	}
	return &wsmodel.PrListResult{
		Available: src.Available,
		Reason:    src.Reason,
		Items:     items,
		Cached:    cached,
	}
}

func (s *Service) readCache(key prCacheKey) (*wsmodel.PrListResult, bool) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	entry, ok := s.cache[key]
	if !ok {
		return nil, false
	}
	if !s.now().Before(entry.expiresAt) {
		delete(s.cache, key)
		s.removeKeyFromOrderLocked(key)
		return nil, false
	}
	return clonePRListResult(entry.result, true), true
}

func (s *Service) writeCache(key prCacheKey, res *wsmodel.PrListResult) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if _, exists := s.cache[key]; !exists {
		s.cacheOrder = append(s.cacheOrder, key)
	}
	s.cache[key] = prCacheEntry{
		result:    clonePRListResult(res, false),
		expiresAt: s.now().Add(s.cacheTTL),
	}
	for len(s.cache) > s.maxCacheEntries && len(s.cacheOrder) > 0 {
		oldest := s.cacheOrder[0]
		s.cacheOrder = s.cacheOrder[1:]
		delete(s.cache, oldest)
	}
}

func (s *Service) removeKeyFromOrderLocked(target prCacheKey) {
	kept := s.cacheOrder[:0]
	for _, k := range s.cacheOrder {
		if k != target {
			kept = append(kept, k)
		}
	}
	s.cacheOrder = kept
}

// Invalidate evicts all cached PR entries for worktreeID and compacts the FIFO
// eviction slice so invalidated keys do not linger in memory.
func (s *Service) Invalidate(worktreeID string) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	for k := range s.cache {
		if k.worktreeID == worktreeID {
			delete(s.cache, k)
		}
	}
	kept := s.cacheOrder[:0]
	for _, k := range s.cacheOrder {
		if k.worktreeID != worktreeID {
			kept = append(kept, k)
		}
	}
	s.cacheOrder = kept
}

// ListPRs queries PRs and CI checks for a Worktree branch with 60s caching and
// graceful degradation.
func (s *Service) ListPRs(
	ctx context.Context,
	worktreeID string,
	repoPath *string,
	refresh bool,
) (*wsmodel.PrListResult, error) {
	normRel := ""
	if repoPath != nil {
		normRel = strings.Trim(strings.ReplaceAll(strings.TrimSpace(*repoPath), `\`, "/"), "/")
	}
	key := prCacheKey{worktreeID: worktreeID, repoRel: normRel}
	if !refresh {
		if cached, ok := s.readCache(key); ok {
			return cached, nil
		}
	}

	unlock := s.keyLocks.Lock(key)
	defer unlock()
	if !refresh {
		if cached, ok := s.readCache(key); ok {
			return cached, nil
		}
	}

	res, err := s.fetchPRs(ctx, worktreeID, repoPath)
	if err != nil {
		return nil, err
	}
	s.writeCache(key, res)
	return res, nil
}

func unavailablePRResult(reason string) *wsmodel.PrListResult {
	r := reason
	return &wsmodel.PrListResult{
		Available: false,
		Reason:    &r,
		Items:     make([]*wsmodel.PrItem, 0),
		Cached:    false,
	}
}

func (s *Service) fetchPRs(ctx context.Context, worktreeID string, repoPath *string) (*wsmodel.PrListResult, error) {
	repoDir, _, branch, remoteURL, provider, err := s.ws.GetWorktreeRepoContext(ctx, worktreeID, repoPath)
	if err != nil {
		var appErr errno.ErrNo
		if errors.As(err, &appErr) && appErr.Key == errno.NotAGitRepo.Key {
			return unavailablePRResult("unsupported_provider"), nil
		}
		return nil, err
	}
	ghAccount, err := s.ws.GetWorktreeGHAccount(ctx, worktreeID)
	if err != nil {
		return nil, err
	}

	isGitHub := provider != nil && *provider == "github"
	if !isGitHub && ghAccount != nil && remoteURL != nil {
		remoteHost := wsgit.ExtractRemoteHost(*remoteURL)
		if remoteHost != "" && strings.EqualFold(remoteHost, strings.TrimSpace(ghAccount.Host)) {
			isGitHub = true
		}
	}
	if !isGitHub {
		return unavailablePRResult("unsupported_provider"), nil
	}

	var envExtra map[string]string
	if ghAccount != nil {
		host := strings.TrimSpace(ghAccount.Host)
		if host != "" {
			envExtra = map[string]string{"GH_HOST": host}
		}
	}

	argv := buildGHPRListArgs(branch)
	res, runErr := s.ws.Git().RunRaw(ctx, argv, repoDir, envExtra, nil, s.timeout)
	if runErr != nil {
		return classifyGHRunError(runErr), nil
	}
	if res.ReturnCode != 0 {
		return unavailablePRResult(classifyGHError(firstNonBlank(res.StderrText(), res.StdoutText()))), nil
	}
	return parseGHPRListOutput(res.StdoutText()), nil
}

func buildGHPRListArgs(branch string) []string {
	argv := []string{"gh", "pr", "list", "--state", "all", "--limit", "20"}
	if branch != "" {
		if safeBranch, err := wsgit.ValidateGitRefArg(branch, "branch"); err == nil {
			argv = append(argv, "--head", safeBranch)
		}
	}
	return append(argv, "--json", ghPRJSONFields)
}

func classifyGHRunError(runErr error) *wsmodel.PrListResult {
	if errors.Is(runErr, context.DeadlineExceeded) {
		return unavailablePRResult("offline")
	}
	var execErr *exec.Error
	if errors.Is(runErr, exec.ErrNotFound) || errors.As(runErr, &execErr) {
		return unavailablePRResult("gh_not_installed")
	}
	return unavailablePRResult("gh_not_authenticated")
}

// --- GitHub CLI JSON payload parsing ---

type ghPRPayload struct {
	Number            int32               `json:"number"`
	Title             string              `json:"title"`
	State             string              `json:"state"`
	IsDraft           bool                `json:"isDraft"`
	URL               string              `json:"url"`
	HeadRefName       string              `json:"headRefName"`
	BaseRefName       string              `json:"baseRefName"`
	UpdatedAt         string              `json:"updatedAt"`
	StatusCheckRollup []ghStatusCheckItem `json:"statusCheckRollup"`
	Mergeable         json.RawMessage     `json:"mergeable"`
	ReviewThreads     json.RawMessage     `json:"reviewThreads"`
}

type ghStatusCheckItem struct {
	Name         string `json:"name"`
	Context      string `json:"context"`
	WorkflowName string `json:"workflowName"`
	DetailsURL   string `json:"detailsUrl"`
	TargetURL    string `json:"targetUrl"`
	Conclusion   string `json:"conclusion"`
	State        string `json:"state"`
	Status       string `json:"status"`
}

type ghReviewThreadNode struct {
	IsResolved bool `json:"isResolved"`
}

type ghReviewThreadConnection struct {
	Nodes []ghReviewThreadNode `json:"nodes"`
}

func firstNonBlank(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func parseGHPRListOutput(stdout string) *wsmodel.PrListResult {
	rawOut := strings.TrimSpace(stdout)
	if rawOut == "" {
		rawOut = "[]"
	}
	var rawItems []ghPRPayload
	if err := json.Unmarshal([]byte(rawOut), &rawItems); err != nil {
		return unavailablePRResult("invalid_response")
	}
	items := make([]*wsmodel.PrItem, 0, len(rawItems))
	for _, raw := range rawItems {
		if parsed := parseGHPRItem(raw); parsed != nil {
			items = append(items, parsed)
		}
	}
	return &wsmodel.PrListResult{
		Available: true,
		Items:     items,
		Cached:    false,
	}
}

func classifyGHError(stderr string) string {
	lower := strings.ToLower(stderr)
	authTokens := []string{
		"not logged into",
		"gh auth login",
		"authentication",
		"bad credentials",
		"no oauth token",
		"http 401",
		"http 403",
		"token",
		"unauthorized",
	}
	for _, tok := range authTokens {
		if strings.Contains(lower, tok) {
			return "gh_not_authenticated"
		}
	}
	unsupportedTokens := []string{
		"none of the git remotes",
		"not a git repository",
		"could not determine base repository",
		"unsupported",
		"no git remotes",
	}
	for _, tok := range unsupportedTokens {
		if strings.Contains(lower, tok) {
			return "unsupported_provider"
		}
	}
	return "offline"
}

func parseGHPRItem(raw ghPRPayload) *wsmodel.PrItem {
	if raw.Number < 1 || strings.TrimSpace(raw.URL) == "" {
		return nil
	}
	return &wsmodel.PrItem{
		Number:            raw.Number,
		Title:             raw.Title,
		Status:            normalizePRStatus(raw.State, raw.IsDraft),
		Url:               strings.TrimSpace(raw.URL),
		HeadBranch:        raw.HeadRefName,
		BaseBranch:        raw.BaseRefName,
		UpdatedAt:         wsgit.NormalizeUTCISO(raw.UpdatedAt),
		Checks:            parseGHChecks(raw.StatusCheckRollup),
		Mergeable:         parseGHMergeable(raw.Mergeable),
		UnresolvedThreads: parseGHUnresolvedThreads(raw.ReviewThreads),
	}
}

func normalizePRStatus(state string, isDraft bool) string {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "MERGED":
		return "merged"
	case "CLOSED":
		return "closed"
	default:
		if isDraft {
			return "draft"
		}
		return "open"
	}
}

func parseGHChecks(list []ghStatusCheckItem) []*wsmodel.PrCheckItem {
	out := make([]*wsmodel.PrCheckItem, 0, len(list))
	for _, item := range list {
		name := firstNonBlank(item.Name, item.Context, item.WorkflowName)
		if name == "" {
			name = "check"
		}
		var urlPtr *string
		if u := firstNonBlank(item.DetailsURL, item.TargetURL); u != "" {
			urlPtr = &u
		}
		out = append(out, &wsmodel.PrCheckItem{
			Name:   name,
			Status: normalizeGHCheckStatus(item),
			Url:    urlPtr,
		})
	}
	return out
}

func normalizeGHCheckStatus(item ghStatusCheckItem) string {
	conclusion := strings.ToUpper(strings.TrimSpace(item.Conclusion))
	state := strings.ToUpper(strings.TrimSpace(item.State))
	status := strings.ToUpper(strings.TrimSpace(item.Status))

	terminal := conclusion
	if terminal == "" {
		terminal = state
	}
	switch terminal {
	case "SUCCESS", "PASS":
		return "passed"
	case "FAILURE", "ERROR", "TIMED_OUT", "ACTION_REQUIRED", "STARTUP_FAILURE", "FAIL":
		return "failed"
	case "SKIPPED":
		return "skipped"
	case "NEUTRAL", "STALE":
		return "neutral"
	case "CANCELLED":
		return "cancelled"
	default:
		if status == "COMPLETED" {
			return "passed"
		}
		return "pending"
	}
}

// parseGHMergeable normalizes GitHub's boolean or enum mergeable payload into
// "mergeable", "conflicted", or "unknown". JSON null and empty tokens explicitly
// map to "unknown" rather than decoding into bool false ("conflicted").
func parseGHMergeable(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "unknown"
	}
	switch trimmed[0] {
	case 't', 'f':
		var b bool
		if err := json.Unmarshal(trimmed, &b); err == nil {
			if b {
				return "mergeable"
			}
			return "conflicted"
		}
	case '"':
		var s string
		if err := json.Unmarshal(trimmed, &s); err == nil {
			switch strings.ToUpper(strings.TrimSpace(s)) {
			case "MERGEABLE":
				return "mergeable"
			case "CONFLICTING", "DIRTY":
				return "conflicted"
			}
		}
	}
	return "unknown"
}

// parseGHUnresolvedThreads extracts the count of unresolved review threads from
// GitHub's GraphQL connection, flat node array, or numeric count payloads.
func parseGHUnresolvedThreads(raw json.RawMessage) int32 {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0
	}
	switch trimmed[0] {
	case '[':
		var nodes []ghReviewThreadNode
		if err := json.Unmarshal(trimmed, &nodes); err == nil {
			return countUnresolvedThreadNodes(nodes)
		}
	case '{':
		var conn ghReviewThreadConnection
		if err := json.Unmarshal(trimmed, &conn); err == nil {
			return countUnresolvedThreadNodes(conn.Nodes)
		}
	default:
		var countFloat float64
		if err := json.Unmarshal(trimmed, &countFloat); err == nil && countFloat > 0 {
			return int32(countFloat)
		}
	}
	return 0
}

func countUnresolvedThreadNodes(nodes []ghReviewThreadNode) int32 {
	var count int32
	for _, node := range nodes {
		if !node.IsResolved {
			count++
		}
	}
	return count
}
