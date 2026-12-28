package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/connector/core"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Wakeup diagnostic truncation limits to keep agent wakeup prompts compact and
// bounded even on large CI matrices or active pull request discussions.
const (
	MaxWakeupFailedChecks      = 10
	MaxWakeupReviewDigests     = 8
	MaxWakeupPRTitleRunes      = 160
	MaxWakeupCheckNameRunes    = 120
	MaxWakeupCheckSummaryRunes = 200
	MaxWakeupReviewBodyRunes   = 280

	wakeupPageSize = 100
	maxWakeupPages = 5
)

const reviewThreadsGraphQLQuery = `query($owner: String!, $repo: String!, $number: Int!, $cursor: String) {
  repository(owner: $owner, name: $repo) {
    pullRequest(number: $number) {
      reviewThreads(first: 100, after: $cursor) {
        pageInfo {
          hasNextPage
          endCursor
        }
        nodes {
          isResolved
          path
          line
          originalLine
          comments(last: 1) {
            nodes {
              author {
                login
              }
              body
              url
            }
          }
        }
      }
    }
  }
}`

type prTargetCoords struct {
	host   string
	owner  string
	repo   string
	number int64
}

type seededFailedCheck struct {
	check   WakeupFailedCheck
	headSHA string
}

type ghCommitStatusListPayload struct {
	TotalCount int `json:"total_count"`
	Statuses   []struct {
		State       string `json:"state"`
		Context     string `json:"context"`
		Description string `json:"description"`
		TargetURL   string `json:"target_url"`
	} `json:"statuses"`
}

type ghReviewCommentPayload struct {
	ID           int64  `json:"id"`
	InReplyToID  *int64 `json:"in_reply_to_id"`
	Path         string `json:"path"`
	Line         *int64 `json:"line"`
	OriginalLine *int64 `json:"original_line"`
	Body         string `json:"body"`
	HTMLURL      string `json:"html_url"`
	User         struct {
		Login string `json:"login"`
	} `json:"user"`
}

type ghGraphQLReviewThreadsResponse struct {
	Data struct {
		Repository *struct {
			PullRequest *struct {
				ReviewThreads struct {
					PageInfo struct {
						HasNextPage bool    `json:"hasNextPage"`
						EndCursor   *string `json:"endCursor"`
					} `json:"pageInfo"`
					Nodes []struct {
						IsResolved   bool   `json:"isResolved"`
						Path         string `json:"path"`
						Line         *int64 `json:"line"`
						OriginalLine *int64 `json:"originalLine"`
						Comments     struct {
							Nodes []struct {
								Author *struct {
									Login string `json:"login"`
								} `json:"author"`
								Body string `json:"body"`
								URL  string `json:"url"`
							} `json:"nodes"`
						} `json:"comments"`
					} `json:"nodes"`
				} `json:"reviewThreads"`
			} `json:"pullRequest"`
		} `json:"repository"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

// IsActionableWakeupEvent reports whether ev represents a pull request
// condition that requires session intervention (CI failure, merge conflict,
// review submission, inline review comment, or PR issue comment).
func IsActionableWakeupEvent(ev NormalizedEvent) bool {
	if ev.Number < 1 || strings.TrimSpace(ev.Owner) == "" || strings.TrimSpace(ev.Repo) == "" {
		return false
	}
	switch strings.TrimSpace(ev.EventType) {
	case "github.ci_failed",
		"github.pr_conflicted",
		"github.pr_review_submitted",
		"github.pr_review_comment":
		return true
	case "github.ci_finished":
		return strings.EqualFold(strings.TrimSpace(ev.Extra["ci_status"]), "failed") ||
			isFailingConclusion(ev.Extra["conclusion"])
	case "github.issue_comment":
		return strings.EqualFold(strings.TrimSpace(ev.Extra["is_pr"]), "true")
	default:
		return false
	}
}

// EnrichEventsForWakeup attaches structured pull request status, failing CI
// checks, and actionable review/thread digests onto actionable events in batch.
//
// Fail-open & rate-limit invariants:
//   - Non-actionable events (e.g. github.ci_passed, github.pr_merged, non-PR
//     issue comments) perform zero supplemental GitHub API requests.
//   - Multiple events targeting the same PR in a single webhook or poll share
//     one diagnostic fetch pass and reuse HTTPClient's conditional ETag cache.
//   - If credentials are unavailable, rate limits are active, or any GitHub
//     sub-endpoint errors, enrichment degrades gracefully to existing event
//     and SQLite snapshot fields without ever blocking event dispatch.
func (s *Service) EnrichEventsForWakeup(
	ctx context.Context,
	events []NormalizedEvent,
	opts EnrichWakeupOptions,
) []NormalizedEvent {
	if s == nil || len(events) == 0 {
		return events
	}
	out := make([]NormalizedEvent, len(events))
	copy(out, events)

	sharedByTarget := make(map[prTargetCoords]*WakeupContext)
	for i := range out {
		if !IsActionableWakeupEvent(out[i]) {
			continue
		}
		key := prTargetCoords{
			host:   normalizeWakeupHost(out[i].Host),
			owner:  strings.TrimSpace(out[i].Owner),
			repo:   strings.TrimSpace(out[i].Repo),
			number: out[i].Number,
		}
		baseWake, ok := sharedByTarget[key]
		if !ok {
			baseWake = s.collectPRWakeupContext(ctx, key, out, opts)
			sharedByTarget[key] = baseWake
		}
		merged := cloneAndMergeEventWakeup(baseWake, out[i], s.scrub)
		out[i].Wakeup = merged
		if out[i].HeadSHA == nil && merged.PR.HeadSHA != "" {
			sha := merged.PR.HeadSHA
			out[i].HeadSHA = &sha
		}
		if out[i].BaseBranch == nil && merged.PR.BaseBranch != "" {
			base := merged.PR.BaseBranch
			out[i].BaseBranch = &base
		}
		if strings.TrimSpace(out[i].Title) == "" && merged.PR.Title != "" {
			out[i].Title = merged.PR.Title
		}
	}
	return out
}

func (s *Service) collectPRWakeupContext(
	ctx context.Context,
	target prTargetCoords,
	batch []NormalizedEvent,
	opts EnrichWakeupOptions,
) *WakeupContext {
	subject := fmt.Sprintf("%s/%s#%d", target.owner, target.repo, target.number)
	prURL := fmt.Sprintf("https://%s/%s/%s/pull/%d", target.host, target.owner, target.repo, target.number)

	wake := &WakeupContext{
		PR: WakeupPRSnapshot{
			Subject:   subject,
			URL:       prURL,
			State:     "open",
			Mergeable: "unknown",
		},
	}

	// 1. Seed from persisted github_object_snapshots row if available.
	if s.db != nil {
		if snapRow, err := s.loadSnapshotRow(ctx, target.host, target.owner, target.repo, "pr", target.number); err == nil && snapRow != nil {
			if strings.TrimSpace(snapRow.Title) != "" {
				wake.PR.Title = s.cleanWakeupText(snapRow.Title, MaxWakeupPRTitleRunes)
			}
			if strings.TrimSpace(snapRow.URL) != "" {
				wake.PR.URL = strings.TrimSpace(snapRow.URL)
			}
			if strings.TrimSpace(snapRow.State) != "" {
				wake.PR.State = strings.TrimSpace(snapRow.State)
			}
			if strings.TrimSpace(snapRow.Mergeable) != "" {
				wake.PR.Mergeable = strings.TrimSpace(snapRow.Mergeable)
			}
			if snapRow.HeadSHA != nil && strings.TrimSpace(*snapRow.HeadSHA) != "" {
				wake.PR.HeadSHA = strings.TrimSpace(*snapRow.HeadSHA)
			}
			if snapRow.BaseBranch != nil && strings.TrimSpace(*snapRow.BaseBranch) != "" {
				wake.PR.BaseBranch = strings.TrimSpace(*snapRow.BaseBranch)
			}
		}
	}

	// 2. Overlay fields already carried on batch events for this PR.
	var seedChecks []seededFailedCheck
	var seedReviews []WakeupReviewDigest
	for _, ev := range batch {
		if normalizeWakeupHost(ev.Host) != target.host ||
			!strings.EqualFold(strings.TrimSpace(ev.Owner), target.owner) ||
			!strings.EqualFold(strings.TrimSpace(ev.Repo), target.repo) ||
			ev.Number != target.number {
			continue
		}
		if t := strings.TrimSpace(ev.Title); t != "" && !isSyntheticPRNumberTitle(t, target.number) {
			wake.PR.Title = s.cleanWakeupText(t, MaxWakeupPRTitleRunes)
		}
		evSHA := strings.TrimSpace(core.DerefString(ev.HeadSHA))
		if evSHA != "" {
			wake.PR.HeadSHA = evSHA
		}
		if ev.BaseBranch != nil && strings.TrimSpace(*ev.BaseBranch) != "" {
			wake.PR.BaseBranch = strings.TrimSpace(*ev.BaseBranch)
		}
		if st := strings.TrimSpace(ev.Extra["state"]); st != "" {
			wake.PR.State = st
		}
		if mg := strings.TrimSpace(ev.Extra["mergeable"]); mg != "" {
			wake.PR.Mergeable = mg
		}
		if ev.EventType == "github.pr_conflicted" {
			wake.PR.Mergeable = "conflicted"
		}
		if chk, ok := extractEventFailedCheck(ev, s.scrub); ok {
			seedChecks = append(seedChecks, seededFailedCheck{check: chk, headSHA: evSHA})
		}
		if rev, ok := extractEventReviewDigest(ev, s.scrub); ok {
			seedReviews = append(seedReviews, rev)
		}
	}

	// 3. Resolve credentials fail-open; if unavailable or rate-limited, finalize from seeded data.
	if s.auth == nil || s.client == nil {
		wake.PartialDegraded = true
		finalizeWakeupLists(wake, matchingSeedChecks(seedChecks, wake.PR.HeadSHA), seedReviews)
		return wake
	}
	authMode := opts.AuthMode
	if authMode == "" {
		authMode = GitHubAuthCLI
	}
	token, account, err := s.auth.ResolveToken(
		ctx, authMode, target.host, opts.AccountBinding, opts.Secrets, opts.SecretRef, opts.AppID, opts.InstallationID,
	)
	if err != nil || s.client.RateLimits().RetryAfter(target.host, account) > 0 {
		if err != nil {
			slog.DebugContext(ctx, "github wakeup enrichment degraded: token unavailable", "subject", subject, "err", err)
		}
		wake.PartialDegraded = true
		finalizeWakeupLists(wake, matchingSeedChecks(seedChecks, wake.PR.HeadSHA), seedReviews)
		return wake
	}

	// 4. Refresh authoritative PR snapshot (HEAD SHA, state, mergeable, base branch).
	s.populateLivePRSnapshot(ctx, target, account, token, wake)

	// 5. Collect failing check-runs and commit statuses for the authoritative HEAD SHA.
	// Never mix seeded failures from an older superseded SHA into a force-pushed HEAD.
	liveChecks := s.collectLiveFailedChecks(ctx, target, account, token, wake.PR.HeadSHA, wake)
	allChecks := append(liveChecks, matchingSeedChecks(seedChecks, wake.PR.HeadSHA)...)

	// 6. Collect CHANGES_REQUESTED reviews and unresolved review threads.
	liveReviews := s.collectLiveActionableReviews(ctx, target, account, token, wake)
	allReviews := append(liveReviews, seedReviews...)

	finalizeWakeupLists(wake, allChecks, allReviews)
	return wake
}

func matchingSeedChecks(seeds []seededFailedCheck, authoritativeSHA string) []WakeupFailedCheck {
	if len(seeds) == 0 {
		return nil
	}
	liveSHA := strings.TrimSpace(authoritativeSHA)
	out := make([]WakeupFailedCheck, 0, len(seeds))
	for _, sc := range seeds {
		evSHA := strings.TrimSpace(sc.headSHA)
		if evSHA != "" && liveSHA != "" && !strings.EqualFold(evSHA, liveSHA) {
			continue
		}
		out = append(out, sc.check)
	}
	return out
}

func paginatedGitHubEndpoint(basePath string, page int) string {
	if page <= 1 {
		return fmt.Sprintf("%s?per_page=%d", basePath, wakeupPageSize)
	}
	return fmt.Sprintf("%s?per_page=%d&page=%d", basePath, wakeupPageSize, page)
}

func (s *Service) populateLivePRSnapshot(
	ctx context.Context,
	target prTargetCoords,
	account, token string,
	wake *WakeupContext,
) {
	prEP := fmt.Sprintf("/repos/%s/%s/pulls/%d", target.owner, target.repo, target.number)
	resp, err := s.client.GetJSON(ctx, target.host, account, token, prEP, false)
	if err != nil {
		slog.DebugContext(ctx, "github wakeup PR fetch degraded", "endpoint", prEP, "err", err)
		wake.PartialDegraded = true
		return
	}
	var prObj ghPullRequestPayload
	if uErr := json.Unmarshal(resp.Body, &prObj); uErr != nil {
		slog.DebugContext(ctx, "github wakeup PR decode degraded", "endpoint", prEP, "err", uErr)
		wake.PartialDegraded = true
		return
	}
	if strings.TrimSpace(prObj.Title) != "" {
		wake.PR.Title = s.cleanWakeupText(prObj.Title, MaxWakeupPRTitleRunes)
	}
	if strings.TrimSpace(prObj.HTMLURL) != "" {
		wake.PR.URL = strings.TrimSpace(prObj.HTMLURL)
	}
	wake.PR.State = derivePRState(prObj)
	if mg := derivePRMergeable(prObj); mg != "unknown" || wake.PR.Mergeable == "" {
		wake.PR.Mergeable = mg
	}
	if strings.TrimSpace(prObj.Head.SHA) != "" {
		wake.PR.HeadSHA = strings.TrimSpace(prObj.Head.SHA)
	}
	if strings.TrimSpace(prObj.Base.Ref) != "" {
		wake.PR.BaseBranch = s.cleanWakeupText(prObj.Base.Ref, MaxWakeupCheckNameRunes)
	}
}

func (s *Service) collectLiveFailedChecks(
	ctx context.Context,
	target prTargetCoords,
	account, token, headSHA string,
	wake *WakeupContext,
) []WakeupFailedCheck {
	cleanSHA := strings.TrimSpace(headSHA)
	if cleanSHA == "" {
		return nil
	}
	var failed []WakeupFailedCheck

	checksBase := fmt.Sprintf("/repos/%s/%s/commits/%s/check-runs", target.owner, target.repo, cleanSHA)
	seenRuns := 0
	for page := 1; page <= maxWakeupPages; page++ {
		checksEP := paginatedGitHubEndpoint(checksBase, page)
		checksResp, err := s.client.GetJSON(ctx, target.host, account, token, checksEP, false)
		if err != nil {
			slog.DebugContext(ctx, "github wakeup check-runs fetch degraded", "endpoint", checksEP, "err", err)
			wake.PartialDegraded = true
			break
		}
		var payload struct {
			TotalCount int                 `json:"total_count"`
			CheckRuns  []ghCheckRunPayload `json:"check_runs"`
		}
		if uErr := json.Unmarshal(checksResp.Body, &payload); uErr != nil {
			wake.PartialDegraded = true
			break
		}
		seenRuns += len(payload.CheckRuns)
		for _, run := range payload.CheckRuns {
			if !strings.EqualFold(strings.TrimSpace(run.Status), "completed") {
				continue
			}
			conc := strings.ToLower(strings.TrimSpace(run.Conclusion))
			if !isFailingConclusion(conc) {
				continue
			}
			name := s.cleanWakeupText(firstNonEmpty(run.Name, "check_run"), MaxWakeupCheckNameRunes)
			link := strings.TrimSpace(firstNonEmpty(run.DetailsURL, run.HTMLURL))
			sum := s.cleanWakeupText(firstNonEmpty(run.Output.Title, run.Output.Summary), MaxWakeupCheckSummaryRunes)
			failed = append(failed, WakeupFailedCheck{
				Name:       name,
				Conclusion: conc,
				DetailsURL: s.scrub(link),
				Summary:    sum,
			})
		}
		hasMore := checksResp.HasNextPage ||
			(payload.TotalCount > 0 && seenRuns < payload.TotalCount && len(payload.CheckRuns) > 0) ||
			(payload.TotalCount == 0 && len(payload.CheckRuns) >= wakeupPageSize)
		if !hasMore {
			break
		}
		if page == maxWakeupPages {
			wake.PartialDegraded = true
		}
	}

	statusBase := fmt.Sprintf("/repos/%s/%s/commits/%s/status", target.owner, target.repo, cleanSHA)
	seenStatuses := 0
	for page := 1; page <= maxWakeupPages; page++ {
		statusEP := paginatedGitHubEndpoint(statusBase, page)
		stResp, err := s.client.GetJSON(ctx, target.host, account, token, statusEP, false)
		if err != nil {
			slog.DebugContext(ctx, "github wakeup commit status fetch degraded", "endpoint", statusEP, "err", err)
			wake.PartialDegraded = true
			break
		}
		var stPayload ghCommitStatusListPayload
		if uErr := json.Unmarshal(stResp.Body, &stPayload); uErr != nil {
			wake.PartialDegraded = true
			break
		}
		seenStatuses += len(stPayload.Statuses)
		for _, st := range stPayload.Statuses {
			state := strings.ToLower(strings.TrimSpace(st.State))
			if state != "failure" && state != "error" {
				continue
			}
			failed = append(failed, WakeupFailedCheck{
				Name:       s.cleanWakeupText(firstNonEmpty(st.Context, "commit_status"), MaxWakeupCheckNameRunes),
				Conclusion: state,
				DetailsURL: s.scrub(strings.TrimSpace(st.TargetURL)),
				Summary:    s.cleanWakeupText(st.Description, MaxWakeupCheckSummaryRunes),
			})
		}
		hasMore := stResp.HasNextPage ||
			(stPayload.TotalCount > 0 && seenStatuses < stPayload.TotalCount && len(stPayload.Statuses) > 0) ||
			(stPayload.TotalCount == 0 && len(stPayload.Statuses) >= wakeupPageSize)
		if !hasMore {
			break
		}
		if page == maxWakeupPages {
			wake.PartialDegraded = true
		}
	}
	return failed
}

func (s *Service) collectLiveActionableReviews(
	ctx context.Context,
	target prTargetCoords,
	account, token string,
	wake *WakeupContext,
) []WakeupReviewDigest {
	var out []WakeupReviewDigest

	// 1. Formal reviews: paginate across up to maxWakeupPages so later
	// CHANGES_REQUESTED or superseding APPROVED reviews are never missed.
	reviewsBase := fmt.Sprintf("/repos/%s/%s/pulls/%d/reviews", target.owner, target.repo, target.number)
	var allReviews []ghReviewPayload
	for page := 1; page <= maxWakeupPages; page++ {
		reviewsEP := paginatedGitHubEndpoint(reviewsBase, page)
		revResp, err := s.client.GetJSON(ctx, target.host, account, token, reviewsEP, false)
		if err != nil {
			slog.DebugContext(ctx, "github wakeup reviews fetch degraded", "endpoint", reviewsEP, "err", err)
			wake.PartialDegraded = true
			break
		}
		var pageReviews []ghReviewPayload
		if uErr := json.Unmarshal(revResp.Body, &pageReviews); uErr != nil {
			wake.PartialDegraded = true
			break
		}
		allReviews = append(allReviews, pageReviews...)
		hasMore := revResp.HasNextPage || len(pageReviews) >= wakeupPageSize
		if !hasMore {
			break
		}
		if page == maxWakeupPages {
			wake.PartialDegraded = true
		}
	}
	if len(allReviews) > 0 {
		out = append(out, extractActiveChangesRequestedReviews(allReviews, s.scrub)...)
	}

	// 2. Unresolved inline review threads: try read-only GraphQL first with
	// bounded cursor pagination for exact isResolved filtering, falling back
	// fail-open to paginated REST pull request comments.
	if threads, ok, degraded := s.fetchGraphQLUnresolvedThreads(ctx, target, account, token); ok {
		out = append(out, threads...)
		if degraded {
			wake.PartialDegraded = true
		}
	} else if restThreads, restOK, restDegraded := s.fetchRESTReviewCommentThreads(ctx, target, account, token); restOK {
		out = append(out, restThreads...)
		if restDegraded {
			wake.PartialDegraded = true
		}
	} else {
		wake.PartialDegraded = true
	}
	return out
}

func resolveGitHubGraphQLURL(apiBase string) (targetURL, policyPath string) {
	trimmed := strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if strings.HasSuffix(trimmed, "/api/v3") {
		return strings.TrimSuffix(trimmed, "/api/v3") + "/api/graphql", "/api/graphql"
	}
	return trimmed + "/graphql", "/graphql"
}

func (s *Service) postReadOnlyGraphQL(
	ctx context.Context,
	host, account, token string,
	reqBody []byte,
) (json.RawMessage, error) {
	apiBase, err := s.client.apiBaseFn(host)
	if err != nil {
		return nil, err
	}
	targetURL, policyPath := resolveGitHubGraphQLURL(apiBase)
	if policyPath == "/graphql" {
		return s.client.MutateJSON(ctx, http.MethodPost, host, account, token, "/graphql", reqBody)
	}
	// GHES REST apiBase ends in /api/v3 while GraphQL lives at /api/graphql.
	trimmedPayload := bytes.TrimSpace(reqBody)
	isForce, err := payloadHasForceTrue(trimmedPayload)
	if err != nil {
		return nil, errno.ValidationError.WithMessage("GitHub GraphQL payload must be valid JSON.").WithCause(err)
	}
	if _, err := prepareSafeEndpoint(http.MethodPost, policyPath, isForce, trimmedPayload); err != nil {
		return nil, err
	}
	if retry := s.client.rateLimits.RetryAfter(host, account); retry > 0 {
		return nil, rateLimitedErr(host, account, retry)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(trimmedPayload))
	if err != nil {
		return nil, err
	}
	applyGitHubHeaders(req, token, "")
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.client.httpClient.Do(req)
	if err != nil {
		return nil, errno.ServiceUnavailable.WithMessage("GitHub GraphQL request failed.").WithCause(err)
	}
	defer func() { _ = resp.Body.Close() }()
	snap := s.client.rateLimits.UpdateFromHeaders(host, account, resp.Header, resp.StatusCode)
	if err := checkMutateStatus(host, account, resp, snap, s.client.rateLimits); err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxGitHubResponseBytes))
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return json.RawMessage("{}"), nil
	}
	return json.RawMessage(raw), nil
}

func (s *Service) fetchGraphQLUnresolvedThreads(
	ctx context.Context,
	target prTargetCoords,
	account, token string,
) (digests []WakeupReviewDigest, ok, degraded bool) {
	var cursor *string
	for page := 1; page <= maxWakeupPages; page++ {
		vars := map[string]any{
			"owner":  target.owner,
			"repo":   target.repo,
			"number": target.number,
		}
		if cursor != nil {
			vars["cursor"] = *cursor
		}
		reqBody, err := json.Marshal(struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}{
			Query:     reviewThreadsGraphQLQuery,
			Variables: vars,
		})
		if err != nil {
			if page == 1 {
				return nil, false, false
			}
			return digests, true, true
		}
		raw, err := s.postReadOnlyGraphQL(ctx, target.host, account, token, reqBody)
		if err != nil {
			if page == 1 {
				return nil, false, false
			}
			return digests, true, true
		}
		var resp ghGraphQLReviewThreadsResponse
		if err := json.Unmarshal(raw, &resp); err != nil || len(resp.Errors) > 0 ||
			resp.Data.Repository == nil || resp.Data.Repository.PullRequest == nil {
			if page == 1 {
				return nil, false, false
			}
			return digests, true, true
		}
		rt := resp.Data.Repository.PullRequest.ReviewThreads
		for _, thread := range rt.Nodes {
			if thread.IsResolved || len(thread.Comments.Nodes) == 0 {
				continue
			}
			last := thread.Comments.Nodes[len(thread.Comments.Nodes)-1]
			author := "reviewer"
			if last.Author != nil && strings.TrimSpace(last.Author.Login) != "" {
				author = strings.TrimSpace(last.Author.Login)
			}
			loc := formatPathLine(thread.Path, firstPositiveLine(thread.Line, thread.OriginalLine))
			digests = append(digests, WakeupReviewDigest{
				Author:   s.cleanWakeupText(author, 80),
				State:    "UNRESOLVED_THREAD",
				Location: s.cleanWakeupText(loc, 160),
				URL:      s.scrub(strings.TrimSpace(last.URL)),
				Body:     s.cleanWakeupText(last.Body, MaxWakeupReviewBodyRunes),
			})
		}
		if !rt.PageInfo.HasNextPage {
			break
		}
		nextCursor := strings.TrimSpace(core.DerefString(rt.PageInfo.EndCursor))
		if nextCursor == "" || page == maxWakeupPages {
			degraded = true
			break
		}
		cursor = &nextCursor
	}
	return digests, true, degraded
}

func (s *Service) fetchRESTReviewCommentThreads(
	ctx context.Context,
	target prTargetCoords,
	account, token string,
) (digests []WakeupReviewDigest, ok, degraded bool) {
	commentsBase := fmt.Sprintf("/repos/%s/%s/pulls/%d/comments", target.owner, target.repo, target.number)
	var comments []ghReviewCommentPayload
	for page := 1; page <= maxWakeupPages; page++ {
		commentsEP := paginatedGitHubEndpoint(commentsBase, page)
		resp, err := s.client.GetJSON(ctx, target.host, account, token, commentsEP, false)
		if err != nil {
			if page == 1 {
				return nil, false, false
			}
			degraded = true
			break
		}
		var pageComments []ghReviewCommentPayload
		if err := json.Unmarshal(resp.Body, &pageComments); err != nil {
			if page == 1 {
				return nil, false, false
			}
			degraded = true
			break
		}
		comments = append(comments, pageComments...)
		hasMore := resp.HasNextPage || len(pageComments) >= wakeupPageSize
		if !hasMore {
			break
		}
		if page == maxWakeupPages {
			degraded = true
		}
	}
	type threadAcc struct {
		rootID  int64
		comment ghReviewCommentPayload
	}
	var order []int64
	byRoot := make(map[int64]*threadAcc, len(comments))
	for _, c := range comments {
		// Outdated diff comments where GitHub cleared line to null are skipped
		// when current diff comments exist; active diff comments carry line > 0.
		if c.Line == nil && c.InReplyToID == nil {
			continue
		}
		rootID := c.ID
		if c.InReplyToID != nil && *c.InReplyToID > 0 {
			rootID = *c.InReplyToID
		}
		if existing, ok := byRoot[rootID]; ok {
			existing.comment = c
			continue
		}
		order = append(order, rootID)
		byRoot[rootID] = &threadAcc{rootID: rootID, comment: c}
	}
	digests = make([]WakeupReviewDigest, 0, len(order))
	for _, rootID := range order {
		acc := byRoot[rootID]
		c := acc.comment
		author := firstNonEmpty(strings.TrimSpace(c.User.Login), "reviewer")
		loc := formatPathLine(c.Path, firstPositiveLine(c.Line, c.OriginalLine))
		digests = append(digests, WakeupReviewDigest{
			Author:   s.cleanWakeupText(author, 80),
			State:    "REVIEW_THREAD",
			Location: s.cleanWakeupText(loc, 160),
			URL:      s.scrub(strings.TrimSpace(c.HTMLURL)),
			Body:     s.cleanWakeupText(c.Body, MaxWakeupReviewBodyRunes),
		})
	}
	return digests, true, degraded
}

func extractActiveChangesRequestedReviews(
	reviews []ghReviewPayload,
	scrubFn func(string) string,
) []WakeupReviewDigest {
	type reviewerLatest struct {
		state  string
		review ghReviewPayload
	}
	var order []string
	latestByUser := make(map[string]*reviewerLatest, len(reviews))
	for _, r := range reviews {
		st := strings.ToUpper(strings.TrimSpace(r.State))
		if st != "APPROVED" && st != "CHANGES_REQUESTED" && st != "DISMISSED" {
			continue
		}
		key := ""
		if r.User.ID > 0 {
			key = strconv.FormatInt(r.User.ID, 10)
		} else {
			key = strings.ToLower(strings.TrimSpace(r.User.Login))
		}
		if key == "" {
			continue
		}
		if existing, ok := latestByUser[key]; ok {
			existing.state = st
			existing.review = r
			continue
		}
		order = append(order, key)
		latestByUser[key] = &reviewerLatest{state: st, review: r}
	}
	var out []WakeupReviewDigest
	for _, key := range order {
		entry := latestByUser[key]
		if entry.state != "CHANGES_REQUESTED" {
			continue
		}
		author := firstNonEmpty(strings.TrimSpace(entry.review.User.Login), "reviewer")
		out = append(out, WakeupReviewDigest{
			Author: cleanSingleLineText(scrubFn(author), 80),
			State:  "CHANGES_REQUESTED",
			URL:    scrubFn(strings.TrimSpace(entry.review.HTMLURL)),
			Body:   cleanSingleLineText(scrubFn(entry.review.Body), MaxWakeupReviewBodyRunes),
		})
	}
	return out
}

func extractEventFailedCheck(ev NormalizedEvent, scrubFn func(string) string) (WakeupFailedCheck, bool) {
	switch ev.EventType {
	case "github.ci_failed":
	case "github.ci_finished":
		if !strings.EqualFold(ev.Extra["ci_status"], "failed") && !isFailingConclusion(ev.Extra["conclusion"]) {
			return WakeupFailedCheck{}, false
		}
	default:
		return WakeupFailedCheck{}, false
	}
	conc := strings.ToLower(strings.TrimSpace(ev.Extra["conclusion"]))
	if conc == "" {
		conc = "failure"
	}
	name := strings.TrimSpace(ev.Extra["check_name"])
	if name == "" {
		// Fall back to event body only when no live check name was attached.
		name = strings.TrimSpace(ev.Body)
	}
	if name == "" {
		return WakeupFailedCheck{}, false
	}
	link := strings.TrimSpace(firstNonEmpty(ev.Extra["details_url"], ev.URL))
	sum := strings.TrimSpace(ev.Extra["check_summary"])
	return WakeupFailedCheck{
		Name:       cleanSingleLineText(scrubFn(name), MaxWakeupCheckNameRunes),
		Conclusion: conc,
		DetailsURL: scrubFn(link),
		Summary:    cleanSingleLineText(scrubFn(sum), MaxWakeupCheckSummaryRunes),
	}, true
}

func extractEventReviewDigest(ev NormalizedEvent, scrubFn func(string) string) (WakeupReviewDigest, bool) {
	var state string
	switch ev.EventType {
	case "github.pr_review_submitted":
		state = firstNonEmpty(strings.ToUpper(strings.TrimSpace(ev.Extra["review_state"])), "COMMENTED")
	case "github.pr_review_comment":
		state = "REVIEW_COMMENT"
	case "github.issue_comment":
		if !strings.EqualFold(strings.TrimSpace(ev.Extra["is_pr"]), "true") {
			return WakeupReviewDigest{}, false
		}
		state = "PR_COMMENT"
	default:
		return WakeupReviewDigest{}, false
	}
	author := strings.TrimSpace(core.DerefString(ev.ActorLogin))
	body := strings.TrimSpace(ev.Body)
	if author == "" && body == "" {
		return WakeupReviewDigest{}, false
	}
	if author == "" {
		author = "reviewer"
	}
	var lineNum int64
	if rawLine := strings.TrimSpace(ev.Extra["line"]); rawLine != "" {
		if parsed, err := strconv.ParseInt(rawLine, 10, 64); err == nil && parsed > 0 {
			lineNum = parsed
		}
	}
	loc := formatPathLine(ev.Extra["path"], lineNum)
	return WakeupReviewDigest{
		Author:   cleanSingleLineText(scrubFn(author), 80),
		State:    state,
		Location: cleanSingleLineText(scrubFn(loc), 160),
		URL:      scrubFn(strings.TrimSpace(ev.URL)),
		Body:     cleanSingleLineText(scrubFn(body), MaxWakeupReviewBodyRunes),
	}, true
}

func cloneAndMergeEventWakeup(
	base *WakeupContext,
	ev NormalizedEvent,
	scrubFn func(string) string,
) *WakeupContext {
	if base == nil {
		return nil
	}
	evSHA := strings.TrimSpace(core.DerefString(ev.HeadSHA))
	liveSHA := strings.TrimSpace(base.PR.HeadSHA)
	staleSHA := evSHA != "" && liveSHA != "" && !strings.EqualFold(evSHA, liveSHA)

	cloned := &WakeupContext{
		PR:              base.PR,
		PartialDegraded: base.PartialDegraded,
		StaleEventSHA:   staleSHA,
	}
	if staleSHA {
		cloned.EventHeadSHA = evSHA
	}
	checks := append([]WakeupFailedCheck(nil), base.FailedChecks...)
	if !staleSHA && len(checks) == 0 {
		if chk, ok := extractEventFailedCheck(ev, scrubFn); ok {
			checks = append(checks, chk)
		}
	}
	reviews := make([]WakeupReviewDigest, 0, len(base.Reviews)+1)
	if trigRev, ok := extractEventReviewDigest(ev, scrubFn); ok {
		reviews = append(reviews, trigRev)
	}
	reviews = append(reviews, base.Reviews...)

	finalizeWakeupLists(cloned, checks, reviews)
	if base.TotalFailedChecks > cloned.TotalFailedChecks {
		cloned.TotalFailedChecks = base.TotalFailedChecks
		cloned.FailedChecksOmitted = max(0, cloned.TotalFailedChecks-len(cloned.FailedChecks))
	}
	if base.TotalReviews > cloned.TotalReviews {
		cloned.TotalReviews = base.TotalReviews
		cloned.ReviewsOmitted = max(0, cloned.TotalReviews-len(cloned.Reviews))
	}
	return cloned
}

func finalizeWakeupLists(
	wake *WakeupContext,
	rawChecks []WakeupFailedCheck,
	rawReviews []WakeupReviewDigest,
) {
	dedupedChecks := dedupeFailedChecks(rawChecks)
	wake.TotalFailedChecks = len(dedupedChecks)
	if len(dedupedChecks) > MaxWakeupFailedChecks {
		wake.FailedChecks = dedupedChecks[:MaxWakeupFailedChecks]
		wake.FailedChecksOmitted = len(dedupedChecks) - MaxWakeupFailedChecks
	} else if len(dedupedChecks) > 0 {
		wake.FailedChecks = dedupedChecks
		wake.FailedChecksOmitted = 0
	}

	dedupedReviews := dedupeReviewDigests(rawReviews)
	wake.TotalReviews = len(dedupedReviews)
	if len(dedupedReviews) > MaxWakeupReviewDigests {
		wake.Reviews = dedupedReviews[:MaxWakeupReviewDigests]
		wake.ReviewsOmitted = len(dedupedReviews) - MaxWakeupReviewDigests
	} else if len(dedupedReviews) > 0 {
		wake.Reviews = dedupedReviews
		wake.ReviewsOmitted = 0
	}
}

func dedupeFailedChecks(items []WakeupFailedCheck) []WakeupFailedCheck {
	if len(items) == 0 {
		return nil
	}
	// Drop generic fallback synthetic names (e.g. "check_run: failure") when real
	// named checks were fetched from the Check Runs or Commit Status API.
	hasNamed := false
	for _, it := range items {
		if !isGenericCheckPlaceholder(it.Name) {
			hasNamed = true
			break
		}
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]WakeupFailedCheck, 0, len(items))
	for _, it := range items {
		if strings.TrimSpace(it.Name) == "" {
			continue
		}
		if hasNamed && isGenericCheckPlaceholder(it.Name) {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(it.Name)) + "\x00" + strings.TrimSpace(it.DetailsURL)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, it)
	}
	return out
}

func dedupeReviewDigests(items []WakeupReviewDigest) []WakeupReviewDigest {
	if len(items) == 0 {
		return nil
	}
	seenURL := make(map[string]struct{}, len(items))
	seenSig := make(map[string]struct{}, len(items))
	out := make([]WakeupReviewDigest, 0, len(items))
	for _, it := range items {
		if strings.TrimSpace(it.Author) == "" && strings.TrimSpace(it.Body) == "" {
			continue
		}
		cleanURL := strings.TrimSpace(it.URL)
		// Only deduplicate by URL when it points to a specific review/comment anchor,
		// not the bare pull request URL shared by polling events.
		if cleanURL != "" && strings.Contains(cleanURL, "#") {
			if _, dup := seenURL[cleanURL]; dup {
				continue
			}
			seenURL[cleanURL] = struct{}{}
		}
		sig := strings.ToLower(strings.TrimSpace(it.Author)) + "\x00" +
			strings.TrimSpace(it.Location) + "\x00" +
			strings.TrimSpace(it.Body)
		if _, dup := seenSig[sig]; dup {
			continue
		}
		seenSig[sig] = struct{}{}
		out = append(out, it)
	}
	return out
}

func isFailingConclusion(raw string) bool {
	conc := strings.ToLower(strings.TrimSpace(raw))
	if conc == "" {
		return false
	}
	switch conc {
	case "success", "neutral", "skipped":
		return false
	default:
		return true
	}
}

func isGenericCheckPlaceholder(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.HasPrefix(lower, "check_run:") || strings.HasPrefix(lower, "check_suite:")
}

func isSyntheticPRNumberTitle(title string, num int64) bool {
	return strings.TrimSpace(title) == fmt.Sprintf("PR #%d", num)
}

func normalizeWakeupHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return "github.com"
	}
	return h
}

func formatPathLine(rawPath string, line int64) string {
	cleanPath := strings.TrimSpace(rawPath)
	if cleanPath == "" {
		return ""
	}
	if line > 0 {
		return fmt.Sprintf("%s:%d", cleanPath, line)
	}
	return cleanPath
}

func (s *Service) cleanWakeupText(raw string, maxRunes int) string {
	return cleanSingleLineText(s.scrub(raw), maxRunes)
}

func cleanSingleLineText(raw string, maxRunes int) string {
	collapsed := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	if collapsed == "" || maxRunes <= 0 {
		return collapsed
	}
	runes := []rune(collapsed)
	if len(runes) <= maxRunes {
		return collapsed
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return strings.TrimRight(string(runes[:maxRunes-3]), " ") + "..."
}
