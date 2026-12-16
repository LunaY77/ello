package connector

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ComputeGitHubSignature256 computes the canonical GitHub `sha256=<hex>` HMAC signature.
func ComputeGitHubSignature256(secret string, rawBody []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(rawBody)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// VerifyGitHubWebhookSignature performs constant-time HMAC-SHA256 verification
// of X-Hub-Signature-256. Missing/blank secrets or malformed/mismatched
// signatures always fail closed with errno.GitHubWebhookSignatureInvalid.
func VerifyGitHubWebhookSignature(secret string, rawBody []byte, signatureHeader string) error {
	cleanSecret := strings.TrimSpace(secret)
	if cleanSecret == "" {
		return errno.GitHubWebhookSignatureInvalid.WithMessage("Webhook secret is not configured on this GitHub connector.")
	}
	sig := strings.TrimSpace(signatureHeader)
	if !strings.HasPrefix(sig, "sha256=") {
		return errno.GitHubWebhookSignatureInvalid.WithMessage("Missing or malformed X-Hub-Signature-256 header.")
	}
	providedHex := sig[len("sha256="):]
	if !isLowerHex64(providedHex) {
		return errno.GitHubWebhookSignatureInvalid.WithMessage("Malformed X-Hub-Signature-256 digest.")
	}
	providedMAC, err := hex.DecodeString(providedHex)
	if err != nil || len(providedMAC) != sha256.Size {
		return errno.GitHubWebhookSignatureInvalid.WithMessage("Malformed X-Hub-Signature-256 digest.")
	}
	mac := hmac.New(sha256.New, []byte(cleanSecret))
	_, _ = mac.Write(rawBody)
	expectedMAC := mac.Sum(nil)
	if !hmac.Equal(expectedMAC, providedMAC) {
		return errno.GitHubWebhookSignatureInvalid.WithMessage("GitHub webhook signature verification failed.")
	}
	return nil
}

func isLowerHex64(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isDigit := c >= '0' && c <= '9'
		isLowerHex := c >= 'a' && c <= 'f'
		if !isDigit && !isLowerHex {
			return false
		}
	}
	return true
}

type webhookUser struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
}

type webhookRepository struct {
	FullName string `json:"full_name"`
	HTMLURL  string `json:"html_url"`
}

type webhookPullRequest struct {
	Number         int64  `json:"number"`
	Title          string `json:"title"`
	Body           string `json:"body"`
	HTMLURL        string `json:"html_url"`
	State          string `json:"state"`
	Draft          bool   `json:"draft"`
	Merged         bool   `json:"merged"`
	MergedAt       string `json:"merged_at"`
	Mergeable      *bool  `json:"mergeable"`
	MergeableState string `json:"mergeable_state"`
	Head           struct {
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

type webhookCheckObj struct {
	Status       string `json:"status"`
	Conclusion   string `json:"conclusion"`
	HeadSHA      string `json:"head_sha"`
	PullRequests []struct {
		Number int64 `json:"number"`
	} `json:"pull_requests"`
}

type webhookReview struct {
	State   string `json:"state"`
	Body    string `json:"body"`
	HTMLURL string `json:"html_url"`
}

type webhookComment struct {
	Body    string `json:"body"`
	HTMLURL string `json:"html_url"`
	Path    string `json:"path"`
}

type webhookIssue struct {
	Number      int64           `json:"number"`
	Title       string          `json:"title"`
	HTMLURL     string          `json:"html_url"`
	PullRequest json.RawMessage `json:"pull_request"`
}

type webhookPayload struct {
	Action      string              `json:"action"`
	Repository  *webhookRepository  `json:"repository"`
	Sender      *webhookUser        `json:"sender"`
	PullRequest *webhookPullRequest `json:"pull_request"`
	CheckSuite  *webhookCheckObj    `json:"check_suite"`
	CheckRun    *webhookCheckObj    `json:"check_run"`
	Review      *webhookReview      `json:"review"`
	Comment     *webhookComment     `json:"comment"`
	Issue       *webhookIssue       `json:"issue"`
}

func decodeWebhookObject(rawBody []byte, dst *webhookPayload) error {
	trimmed := bytes.TrimSpace(rawBody)
	if len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return errno.GitHubValidationError.WithMessage("GitHub webhook payload must be a valid JSON object.")
	}
	if err := json.Unmarshal(trimmed, dst); err != nil {
		return errno.GitHubValidationError.WithMessage("Invalid GitHub webhook JSON payload.").WithCause(err)
	}
	return nil
}

type webhookEventMaker func(evType string, num int64, title, body, link string, baseBranch, headSHA *string, suffix string, extra map[string]string) GitHubNormalizedEvent

// NormalizeGitHubWebhookPayload converts a verified GitHub webhook JSON payload
// into canonical untrusted-boundary events and snapshot upserts.
func NormalizeGitHubWebhookPayload(
	githubEvent, deliveryID string,
	payload webhookPayload,
	ownerGitHubID *string,
	whitelistPeerIDs []string,
	now time.Time,
) ([]GitHubNormalizedEvent, []SnapshotUpsertInput) {
	evKey := strings.ToLower(strings.TrimSpace(githubEvent))
	if evKey == "ping" || payload.Repository == nil {
		return nil, nil
	}
	owner, repo, ok := strings.Cut(strings.TrimSpace(payload.Repository.FullName), "/")
	if !ok || owner == "" || repo == "" {
		return nil, nil
	}
	host := extractWebhookHost(payload.Repository.HTMLURL)
	actorID, actorLogin := extractWebhookSender(payload.Sender)
	occurredAt := dal.FormatISO(now)

	makeEvent := func(evType string, num int64, title, body, link string, baseBranch, headSHA *string, suffix string, extra map[string]string) GitHubNormalizedEvent {
		subject := fmt.Sprintf("%s/%s#%d", owner, repo, num)
		if suffix == "" {
			suffix = deliveryID
		}
		rawKey := fmt.Sprintf("%s|%s|%s|%s", host, subject, evType, suffix)
		sum := sha256.Sum256([]byte(rawKey))
		return GitHubNormalizedEvent{
			EventType:         evType,
			Host:              host,
			Owner:             owner,
			Repo:              repo,
			Number:            num,
			Subject:           subject,
			DeliveryID:        deliveryID,
			StateKey:          hex.EncodeToString(sum[:])[:20],
			ActorID:           actorID,
			ActorLogin:        actorLogin,
			ActorLevel:        ClassifyGitHubActorLevel(evType, actorID, ownerGitHubID, whitelistPeerIDs),
			Title:             title,
			Body:              body,
			URL:               link,
			BaseBranch:        baseBranch,
			HeadSHA:           headSHA,
			OccurredAt:        occurredAt,
			Source:            "webhook",
			UntrustedBoundary: true,
			Extra:             extra,
		}
	}

	switch evKey {
	case "pull_request":
		return normalizeWebhookPR(payload, host, owner, repo, makeEvent)
	case "check_suite":
		return normalizeWebhookCheck(payload.CheckSuite, "check_suite", host, owner, repo, makeEvent)
	case "check_run":
		return normalizeWebhookCheck(payload.CheckRun, "check_run", host, owner, repo, makeEvent)
	default:
		return normalizeWebhookCommentOrReview(evKey, payload, makeEvent), nil
	}
}

func extractWebhookSender(sender *webhookUser) (actorID, actorLogin *string) {
	if sender == nil {
		return nil, nil
	}
	if sender.ID > 0 {
		actorID = FormatGitHubActorID(strconv.FormatInt(sender.ID, 10))
	}
	if l := strings.TrimSpace(sender.Login); l != "" {
		actorLogin = &l
	}
	return actorID, actorLogin
}

func normalizeWebhookCommentOrReview(evKey string, payload webhookPayload, makeEvent webhookEventMaker) []GitHubNormalizedEvent {
	switch evKey {
	case "pull_request_review":
		if payload.Review == nil || payload.PullRequest == nil || payload.PullRequest.Number < 1 {
			return nil
		}
		link := firstNonEmpty(payload.Review.HTMLURL, payload.PullRequest.HTMLURL)
		return []GitHubNormalizedEvent{makeEvent(
			"github.pr_review_submitted", payload.PullRequest.Number, payload.PullRequest.Title,
			payload.Review.Body, link, nil, nil, "", map[string]string{"review_state": strings.ToUpper(payload.Review.State)},
		)}
	case "pull_request_review_comment":
		if payload.Comment == nil || payload.PullRequest == nil || payload.PullRequest.Number < 1 {
			return nil
		}
		link := firstNonEmpty(payload.Comment.HTMLURL, payload.PullRequest.HTMLURL)
		return []GitHubNormalizedEvent{makeEvent(
			"github.pr_review_comment", payload.PullRequest.Number, payload.PullRequest.Title,
			payload.Comment.Body, link, nil, nil, "", map[string]string{"path": payload.Comment.Path},
		)}
	case "issue_comment":
		act := strings.ToLower(strings.TrimSpace(payload.Action))
		if (act != "created" && act != "edited") || payload.Comment == nil || payload.Issue == nil || payload.Issue.Number < 1 {
			return nil
		}
		link := firstNonEmpty(payload.Comment.HTMLURL, payload.Issue.HTMLURL)
		isPR := "false"
		if len(bytes.TrimSpace(payload.Issue.PullRequest)) > 0 {
			isPR = "true"
		}
		return []GitHubNormalizedEvent{makeEvent(
			"github.issue_comment", payload.Issue.Number, payload.Issue.Title,
			payload.Comment.Body, link, nil, nil, "", map[string]string{"is_pr": isPR},
		)}
	default:
		return nil
	}
}

func normalizeWebhookPR(
	payload webhookPayload,
	host, owner, repo string,
	makeEvent webhookEventMaker,
) ([]GitHubNormalizedEvent, []SnapshotUpsertInput) {
	pr := payload.PullRequest
	if pr == nil || pr.Number < 1 {
		return nil, nil
	}
	act := strings.ToLower(strings.TrimSpace(payload.Action))
	merged, state, mergeable := deriveWebhookPRStatus(pr)
	link := firstNonEmpty(pr.HTMLURL, fmt.Sprintf("https://%s/%s/%s/pull/%d", host, owner, repo, pr.Number))
	headSHA := optionalTrimmedPtr(pr.Head.SHA)
	baseBranch := optionalTrimmedPtr(pr.Base.Ref)

	var ciStatus, ciSummary *string
	if act == "opened" || act == "synchronize" || act == "reopened" {
		st, sum := "pending", ""
		ciStatus, ciSummary = &st, &sum
	}
	snap := SnapshotUpsertInput{
		Host: host, Owner: owner, Repo: repo, Kind: "pr", Number: pr.Number,
		Title: pr.Title, URL: link, State: &state, Mergeable: mergeable,
		CIStatus: ciStatus, CISummary: ciSummary, HeadSHA: headSHA, BaseBranch: baseBranch,
	}
	shaTag := firstNonEmpty(derefString(headSHA), "no-sha")
	var events []GitHubNormalizedEvent
	if act == "closed" {
		evType, suffix := "github.pr_closed", "closed:"+shaTag
		if merged {
			evType, suffix = "github.pr_merged", "merged:"+shaTag
		}
		events = append(events, makeEvent(evType, pr.Number, pr.Title, pr.Body, link, baseBranch, headSHA, suffix, nil))
	}
	if mergeable != nil && *mergeable == "conflicted" {
		events = append(events, makeEvent("github.pr_conflicted", pr.Number, pr.Title, pr.Body, link, baseBranch, headSHA, "conflicted:"+shaTag, nil))
	}
	return events, []SnapshotUpsertInput{snap}
}

func deriveWebhookPRStatus(pr *webhookPullRequest) (merged bool, state string, mergeable *string) {
	merged = pr.Merged || strings.TrimSpace(pr.MergedAt) != ""
	state = "open"
	if merged {
		state = "merged"
	} else if strings.EqualFold(pr.State, "closed") {
		state = "closed"
	} else if pr.Draft {
		state = "draft"
	}
	if (pr.Mergeable != nil && !*pr.Mergeable) || strings.EqualFold(pr.MergeableState, "dirty") {
		v := "conflicted"
		mergeable = &v
	} else if pr.Mergeable != nil && *pr.Mergeable {
		v := "mergeable"
		mergeable = &v
	}
	return merged, state, mergeable
}

func optionalTrimmedPtr(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	v := s
	return &v
}

func normalizeWebhookCheck(
	obj *webhookCheckObj,
	eventKey, host, owner, repo string,
	makeEvent webhookEventMaker,
) ([]GitHubNormalizedEvent, []SnapshotUpsertInput) {
	if obj == nil || !strings.EqualFold(strings.TrimSpace(obj.Status), "completed") {
		return nil, nil
	}
	conc := strings.ToLower(strings.TrimSpace(obj.Conclusion))
	ciStatus := "failed"
	if conc == "success" || conc == "neutral" || conc == "skipped" {
		ciStatus = "passed"
	}
	ciSummary := fmt.Sprintf("%s: %s", eventKey, conc)
	if conc == "" {
		ciSummary = eventKey + ": completed"
	}
	var headSHA *string
	shaTag := "no-sha"
	if obj.HeadSHA != "" {
		h := obj.HeadSHA
		headSHA = &h
		shaTag = h
	}
	var events []GitHubNormalizedEvent
	var snaps []SnapshotUpsertInput
	for _, prRef := range obj.PullRequests {
		if prRef.Number < 1 {
			continue
		}
		link := fmt.Sprintf("https://%s/%s/%s/pull/%d", host, owner, repo, prRef.Number)
		stCopy, sumCopy := ciStatus, ciSummary
		snaps = append(snaps, SnapshotUpsertInput{
			Host: host, Owner: owner, Repo: repo, Kind: "pr", Number: prRef.Number,
			URL: link, CIStatus: &stCopy, CISummary: &sumCopy, HeadSHA: headSHA,
		})
		primary := "github.ci_failed"
		keyTag := "ci_failed"
		if ciStatus == "passed" {
			primary = "github.ci_passed"
			keyTag = "ci_passed"
		}
		title := fmt.Sprintf("PR #%d", prRef.Number)
		events = append(events,
			makeEvent(primary, prRef.Number, title, ciSummary, link, nil, headSHA, keyTag+":"+shaTag, nil),
			makeEvent("github.ci_finished", prRef.Number, title, ciSummary, link, nil, headSHA, "ci_finished:"+ciStatus+":"+shaTag, nil),
		)
	}
	return events, snaps
}

func extractWebhookHost(htmlURL string) string {
	if strings.Contains(htmlURL, "://") {
		if u, err := url.Parse(htmlURL); err == nil && u.Hostname() != "" {
			return strings.ToLower(u.Hostname())
		}
	}
	return "github.com"
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
