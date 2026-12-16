package connector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// GitHubStatusOptions customizes GitHubService.BuildStatus diagnostics.
type GitHubStatusOptions struct {
	AuthMode             GitHubAuthMode
	TransportMode        string
	Host                 string
	AccountBinding       *GitHubAccountBinding
	Secrets              SecretStore
	SecretRef            *string
	AppID                string
	InstallationID       string
	OwnerGitHubID        *string
	ConnectorID          string
	RequireWorkflowScope bool
	FailOnAuthError      bool
}

type githubSnapshotPatch struct {
	Host   string `json:"host"`
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Number int64  `json:"number"`
	State  string `json:"state"`
}

// GitHubService aggregates gh CLI authentication, ETag-revalidating REST calls,
// github_object_snapshots persistence, and one-shot watch-pr orchestration.
type GitHubService struct {
	db       *dal.DBPair
	auth     *GhAuthService
	client   *GitHubHTTPClient
	redactor SecretRedactor
}

// NewGitHubService constructs a GitHubService backed by db.
func NewGitHubService(
	db *dal.DBPair,
	auth *GhAuthService,
	client *GitHubHTTPClient,
	redactor SecretRedactor,
) *GitHubService {
	if auth == nil {
		auth = NewGhAuthService(nil, nil, db.Now)
	}
	if client == nil {
		client = NewGitHubHTTPClient(nil, NewGitHubRateLimitTracker(defaultLowRemainingThreshold, db.Now), nil)
	}
	return &GitHubService{
		db:       db,
		auth:     auth,
		client:   client,
		redactor: redactor,
	}
}

// Auth returns the underlying GhAuthService.
func (s *GitHubService) Auth() *GhAuthService { return s.auth }

// Client returns the underlying GitHubHTTPClient.
func (s *GitHubService) Client() *GitHubHTTPClient { return s.client }

// BuildStatus runs a non-destructive diagnostic covering `gh auth status`,
// scopes, zero-cost `/rate_limit` watermarks, active watches, and project mappings.
func (s *GitHubService) BuildStatus(ctx context.Context, opts GitHubStatusOptions) (GitHubConnectorStatusView, error) {
	authMode := opts.AuthMode
	if authMode == "" {
		authMode = GitHubAuthCLI
	}
	transport := "polling"
	if opts.TransportMode == string(TransportReverse) {
		transport = string(TransportReverse)
	}
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		host = "github.com"
	}

	inventory := s.auth.ProbeInventory(ctx, opts.RequireWorkflowScope)
	activeWatches, err := s.countActiveWatches(ctx)
	if err != nil {
		return GitHubConnectorStatusView{}, err
	}
	mappings, err := s.ListProjectRepoMappings(ctx)
	if err != nil {
		return GitHubConnectorStatusView{}, err
	}

	var webhookPath *string
	if opts.ConnectorID != "" {
		p := fmt.Sprintf("/v1/connectors/%s/webhooks/github", opts.ConnectorID)
		webhookPath = &p
	}

	activeUser := inventory.ActiveUser
	effHost := host
	if inventory.ActiveHost != nil && *inventory.ActiveHost != "" {
		effHost = *inventory.ActiveHost
	}
	if opts.AccountBinding != nil {
		u := opts.AccountBinding.User
		activeUser = &u
		effHost = opts.AccountBinding.Host
	}

	rateLimit, errMsg, ok, err := s.probeStatusRateLimit(ctx, authMode, effHost, opts)
	if err != nil {
		return GitHubConnectorStatusView{}, err
	}

	return GitHubConnectorStatusView{
		OK:              ok,
		AuthMode:        authMode,
		TransportMode:   transport,
		Host:            effHost,
		ActiveUser:      activeUser,
		OwnerGitHubID:   opts.OwnerGitHubID,
		Accounts:        inventory.Accounts,
		ScopeChecks:     inventory.ScopeChecks,
		RefreshCommands: inventory.RefreshCommands,
		RateLimit:       rateLimit,
		RepoMappings:    mappings,
		ActiveWatches:   activeWatches,
		WebhookPath:     webhookPath,
		Error:           errMsg,
	}, nil
}

func (s *GitHubService) probeStatusRateLimit(
	ctx context.Context,
	authMode GitHubAuthMode,
	effHost string,
	opts GitHubStatusOptions,
) (*RateLimitSnapshot, *string, bool, error) {
	token, accountLabel, tokErr := s.auth.ResolveToken(
		ctx, authMode, effHost, opts.AccountBinding, opts.Secrets, opts.SecretRef, opts.AppID, opts.InstallationID,
	)
	if tokErr != nil {
		if opts.FailOnAuthError {
			return nil, nil, false, tokErr
		}
		scrubbed := s.scrub(tokErr.Error())
		return nil, &scrubbed, false, nil
	}
	snap, rlErr := s.client.FetchRateLimit(ctx, effHost, accountLabel, token)
	if rlErr != nil {
		if errors.Is(rlErr, errno.GitHubRateLimited) || (opts.FailOnAuthError && errors.Is(rlErr, errno.GitHubAuthError)) {
			return nil, nil, false, rlErr
		}
		scrubbed := s.scrub(rlErr.Error())
		return nil, &scrubbed, false, nil
	}
	return &snap, nil, true, nil
}

// ViewPR validates ref, fetches PR + check-runs + reviews with conditional ETag 304
// caching, persists the snapshot into github_object_snapshots, and returns PRViewResult.
func (s *GitHubService) ViewPR(ctx context.Context, ref, defaultHost string, bypassCache bool) (PRViewResult, error) {
	parsed, err := ParseGitHubRef(ref, defaultHost, "pr")
	if err != nil {
		return PRViewResult{}, err
	}
	token, account, err := s.auth.ResolveToken(ctx, GitHubAuthCLI, parsed.Host, nil, nil, nil, "", "")
	if err != nil {
		return PRViewResult{}, err
	}

	prEndpoint := fmt.Sprintf("/repos/%s/%s/pulls/%d", parsed.Owner, parsed.Repo, parsed.Number)
	prResp, err := s.client.GetJSON(ctx, parsed.Host, account, token, prEndpoint, bypassCache)
	if err != nil {
		return PRViewResult{}, err
	}
	var prObj ghPullRequestPayload
	if uErr := json.Unmarshal(prResp.Body, &prObj); uErr != nil {
		return PRViewResult{}, errno.ServiceUnavailable.WithMessage("Failed to decode GitHub PR payload.").WithCause(uErr)
	}

	ciStatus, ciSummary := s.fetchPRCheckSummary(ctx, parsed, account, token, prObj.Head.SHA, bypassCache)
	unresolved := s.fetchPRUnresolvedReviews(ctx, parsed, account, token, bypassCache)

	state := derivePRState(prObj)
	mergeable := derivePRMergeable(prObj)
	var mergeablePtr *string
	if mergeable != "unknown" {
		mergeablePtr = &mergeable
	}
	htmlURL := prObj.HTMLURL
	if htmlURL == "" {
		htmlURL = fmt.Sprintf("https://%s/%s/%s/pull/%d", parsed.Host, parsed.Owner, parsed.Repo, parsed.Number)
	}
	var headSHAPtr, baseBranchPtr *string
	if prObj.Head.SHA != "" {
		h := prObj.Head.SHA
		headSHAPtr = &h
	}
	if prObj.Base.Ref != "" {
		b := prObj.Base.Ref
		baseBranchPtr = &b
	}

	snapView, err := s.UpsertSnapshot(ctx, SnapshotUpsertInput{
		Host:              parsed.Host,
		Owner:             parsed.Owner,
		Repo:              parsed.Repo,
		Kind:              "pr",
		Number:            parsed.Number,
		Title:             s.scrub(prObj.Title),
		URL:               htmlURL,
		State:             &state,
		Mergeable:         mergeablePtr,
		CIStatus:          ciStatus,
		CISummary:         ciSummary,
		UnresolvedThreads: unresolved,
		HeadSHA:           headSHAPtr,
		BaseBranch:        baseBranchPtr,
		ETag:              prResp.ETag,
	})
	if err != nil {
		return PRViewResult{}, err
	}
	return PRViewResult{
		Snapshot:    snapView,
		NotModified: prResp.NotModified,
		Spend:       prResp.Spend,
		RateLimit:   prResp.RateLimit,
	}, nil
}

func (s *GitHubService) fetchPRCheckSummary(
	ctx context.Context,
	parsed ParsedGitHubRef,
	account, token, headSHA string,
	bypassCache bool,
) (ciStatus, ciSummary *string) {
	if headSHA == "" {
		return nil, nil
	}
	checksEP := fmt.Sprintf("/repos/%s/%s/commits/%s/check-runs", parsed.Owner, parsed.Repo, headSHA)
	checksResp, err := s.client.GetJSON(ctx, parsed.Host, account, token, checksEP, bypassCache)
	if err != nil {
		return nil, nil
	}
	var checksPayload struct {
		CheckRuns []ghCheckRunPayload `json:"check_runs"`
	}
	if json.Unmarshal(checksResp.Body, &checksPayload) != nil {
		return nil, nil
	}
	st, sum := SummarizeCheckRuns(checksPayload.CheckRuns)
	return &st, &sum
}

func (s *GitHubService) fetchPRUnresolvedReviews(
	ctx context.Context,
	parsed ParsedGitHubRef,
	account, token string,
	bypassCache bool,
) *int64 {
	reviewsEP := fmt.Sprintf("/repos/%s/%s/pulls/%d/reviews", parsed.Owner, parsed.Repo, parsed.Number)
	revResp, err := s.client.GetJSON(ctx, parsed.Host, account, token, reviewsEP, bypassCache)
	if err != nil {
		return nil
	}
	var reviews []ghReviewPayload
	if json.Unmarshal(revResp.Body, &reviews) != nil {
		return nil
	}
	cnt := CountUnresolvedReviewThreads(reviews)
	return &cnt
}

func (s *GitHubService) countActiveWatches(ctx context.Context) (int, error) {
	w := s.db.ReaderQuery.OnceWait
	n, err := w.WithContext(ctx).
		Where(w.State.Eq("armed"), w.EventType.Like("github.%")).
		Count()
	return int(n), err
}

func (s *GitHubService) scrub(text string) string {
	if s.redactor == nil || text == "" {
		return text
	}
	return s.redactor.RedactText(text)
}
