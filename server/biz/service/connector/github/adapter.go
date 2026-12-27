package github

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/connector/core"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	githubWebhookDeliveryCap   = 4096
	githubWebhookIdemTTL       = 24 * time.Hour
	githubWebhookEnrichTimeout = 4 * time.Second
)

// Adapter implements core.Adapter for GitHub connectors, supporting
// credential verification on Connect, status diagnostics, PR/Issue comment
// delivery, and HMAC-authenticated webhook ingestion with transactional dedupe rollback.
type Adapter struct {
	cfg        core.RuntimeConfig
	adapterCfg AdapterConfig
	secrets    core.SecretStore
	ghService  *Service
	onEvent    EventCallback

	mu        sync.Mutex
	state     core.ConnectionState
	lastError *string
	rt        *core.RuntimeContext
	poller    *WatchPoller
	seenDeliv *lru.Cache[string, struct{}]
}

// NewGitHubAdapter constructs a Adapter backed by ghService.
func NewGitHubAdapter(
	cfg core.RuntimeConfig,
	secrets core.SecretStore,
	ghService *Service,
	onEvent EventCallback,
) (*Adapter, error) {
	acfg := AdapterConfig{
		AuthMode: GitHubAuthCLI,
		Host:     "github.com",
	}
	trimmed := strings.TrimSpace(string(cfg.ConfigJSON))
	if trimmed != "" && trimmed != "{}" && trimmed != "null" {
		if err := json.Unmarshal([]byte(trimmed), &acfg); err != nil {
			return nil, errno.ValidationError.WithMessage("Invalid GitHub connector config JSON.").WithCause(err)
		}
	}
	if acfg.AuthMode == "" {
		acfg.AuthMode = GitHubAuthCLI
	}
	if strings.TrimSpace(acfg.Host) == "" {
		acfg.Host = "github.com"
	}
	if _, err := ValidateGitHubHost(acfg.Host); err != nil {
		return nil, errno.ValidationError.WithMessage(err.Error()).WithCause(err)
	}
	seenCache, err := lru.New[string, struct{}](githubWebhookDeliveryCap)
	if err != nil {
		return nil, err
	}
	return &Adapter{
		cfg:        cfg,
		adapterCfg: acfg,
		secrets:    secrets,
		ghService:  ghService,
		onEvent:    onEvent,
		state:      core.StateDisconnected,
		seenDeliv:  seenCache,
	}, nil
}

// Kind returns KindGitHub.
func (a *Adapter) Kind() string { return KindGitHub }

// ChunkLimit returns the outbound chunk character limit for GitHub comments.
func (a *Adapter) ChunkLimit() int { return 65000 }

// DedupeWindow returns the outbox deduplication window.
func (a *Adapter) DedupeWindow() time.Duration { return time.Hour }

// Connect validates that GitHub credentials for the configured auth_mode are
// resolvable before marking the adapter StateConnected. Unlike a no-op stub,
// missing or invalid credentials fail closed and record StateError.
func (a *Adapter) Connect(ctx context.Context, rt core.RuntimeContext) error {
	if a.ghService == nil {
		return a.failConnect(ctx, rt, errno.ServiceUnavailable.WithMessage("GitHub service is not configured."))
	}
	appID := core.DerefString(a.cfg.AppID)
	if _, _, err := a.ghService.auth.ResolveToken(
		ctx, a.adapterCfg.AuthMode, a.adapterCfg.Host, nil, a.secrets, a.cfg.SecretRef, appID, a.adapterCfg.InstallationID,
	); err != nil {
		return a.failConnect(ctx, rt, err)
	}

	poller := NewWatchPoller(a.ghService, WatchPollerConfig{
		Host:           a.adapterCfg.Host,
		AuthMode:       a.adapterCfg.AuthMode,
		Secrets:        a.secrets,
		SecretRef:      a.cfg.SecretRef,
		AppID:          appID,
		InstallationID: a.adapterCfg.InstallationID,
		OnEvent:        a.onEvent,
	})
	a.mu.Lock()
	prevPoller := a.poller
	rtCopy := rt
	a.rt = &rtCopy
	a.poller = poller
	a.state = core.StateConnected
	a.lastError = nil
	a.mu.Unlock()
	if prevPoller != nil {
		prevPoller.Stop()
	}
	poller.Start(context.WithoutCancel(ctx))
	if rt.OnStateChange != nil {
		if cbErr := rt.OnStateChange(ctx, core.StateConnected, nil); cbErr != nil {
			slog.WarnContext(ctx, "github adapter state callback failed", "connector_id", a.cfg.ConnectorID, "err", cbErr)
		}
	}
	return nil
}

func (a *Adapter) failConnect(ctx context.Context, rt core.RuntimeContext, err error) error {
	msg := err.Error()
	if a.ghService != nil {
		msg = a.ghService.scrub(msg)
	}
	a.mu.Lock()
	a.state = core.StateError
	a.lastError = &msg
	a.rt = nil
	a.mu.Unlock()
	if rt.OnStateChange != nil {
		if cbErr := rt.OnStateChange(ctx, core.StateError, &msg); cbErr != nil {
			slog.WarnContext(ctx, "github adapter error state callback failed", "connector_id", a.cfg.ConnectorID, "err", cbErr)
		}
	}
	return err
}

// Disconnect stops the GitHub connector adapter and its on-demand watch poller.
func (a *Adapter) Disconnect(_ context.Context) error {
	a.mu.Lock()
	poller := a.poller
	a.poller = nil
	a.state = core.StateDisconnected
	a.lastError = nil
	a.rt = nil
	a.mu.Unlock()
	if poller != nil {
		poller.Stop()
	}
	return nil
}

// Health returns the current adapter health snapshot.
func (a *Adapter) Health(_ context.Context) core.AdapterHealth {
	a.mu.Lock()
	st := a.state
	lastErr := a.lastError
	a.mu.Unlock()
	detail := string(st)
	return core.AdapterHealth{
		State:     st,
		Ready:     st == core.StateConnected,
		Detail:    &detail,
		LastError: lastErr,
		CheckedAt: dal.FormatISO(time.Now().UTC()),
	}
}

// Send posts a comment to a GitHub PR/Issue peer (`owner/repo#number`).
func (a *Adapter) Send(ctx context.Context, peerID string, payload core.OutboundPayload) (core.DeliveryReceipt, error) {
	if a.ghService == nil {
		return core.DeliveryReceipt{}, &core.DeliveryError{
			Outcome:   core.DeliveryOutcomeRejected,
			Retryable: false,
			ErrorCode: "GITHUB_SERVICE_UNAVAILABLE",
			Message:   "GitHub service is not configured.",
		}
	}
	parsed, err := ParseGitHubRef(peerID, a.adapterCfg.Host, "pr")
	if err != nil {
		return core.DeliveryReceipt{}, &core.DeliveryError{
			Outcome:   core.DeliveryOutcomeRejected,
			Retryable: false,
			ErrorCode: "GITHUB_INVALID_PEER",
			Message:   err.Error(),
			Cause:     err,
		}
	}
	appID := core.DerefString(a.cfg.AppID)
	token, account, err := a.ghService.auth.ResolveToken(
		ctx, a.adapterCfg.AuthMode, parsed.Host, nil, a.secrets, a.cfg.SecretRef, appID, a.adapterCfg.InstallationID,
	)
	if err != nil {
		return core.DeliveryReceipt{}, &core.DeliveryError{
			Outcome:   core.DeliveryOutcomeRejected,
			Retryable: false,
			ErrorCode: "GITHUB_AUTH_ERROR",
			Message:   err.Error(),
			Cause:     err,
		}
	}
	ep := fmt.Sprintf("/repos/%s/%s/issues/%d/comments", parsed.Owner, parsed.Repo, parsed.Number)
	commentBody, err := json.Marshal(struct {
		Body string `json:"body"`
	}{Body: payload.Text})
	if err != nil {
		return core.DeliveryReceipt{}, &core.DeliveryError{
			Outcome:   core.DeliveryOutcomeRejected,
			Retryable: false,
			ErrorCode: "GITHUB_COMMENT_ENCODE_FAILED",
			Message:   err.Error(),
			Cause:     err,
		}
	}
	raw, err := a.ghService.client.MutateJSON(ctx, "POST", parsed.Host, account, token, ep, commentBody)
	if err != nil {
		return core.DeliveryReceipt{}, &core.DeliveryError{
			Outcome:   core.DeliveryOutcomeRejected,
			Retryable: true,
			ErrorCode: "GITHUB_COMMENT_FAILED",
			Message:   err.Error(),
			Cause:     err,
		}
	}
	var created struct {
		ID int64 `json:"id"`
	}
	if uErr := json.Unmarshal(raw, &created); uErr != nil {
		slog.WarnContext(ctx, "github comment response decode failed", "peer", peerID, "err", uErr)
	}
	var extID *string
	if created.ID > 0 {
		s := strconv.FormatInt(created.ID, 10)
		extID = &s
	}
	return core.DeliveryReceipt{
		ExternalMessageID: extID,
		DeliveredAt:       dal.FormatISO(time.Now().UTC()),
		Metadata:          map[string]string{"peer_id": peerID},
	}, nil
}

// Probe checks GitHub authentication and rate-limit connectivity.
func (a *Adapter) Probe(ctx context.Context) core.AdapterProbeResult {
	start := time.Now()
	caps := []string{"webhook", "pr_status", "watch_pr", "comments"}
	status, err := a.BuildStatusView(ctx, false)
	elapsed := max(int64(0), time.Since(start).Milliseconds())
	if err != nil {
		e := err.Error()
		return core.AdapterProbeResult{OK: false, Kind: KindGitHub, LatencyMS: elapsed, Error: &e, Capabilities: caps}
	}
	if !status.OK {
		return core.AdapterProbeResult{OK: false, Kind: KindGitHub, LatencyMS: elapsed, Error: status.Error, Capabilities: caps}
	}
	detail := fmt.Sprintf("github_authenticated:%s", status.Host)
	return core.AdapterProbeResult{OK: true, Kind: KindGitHub, LatencyMS: elapsed, Detail: &detail, Capabilities: caps}
}

// BuildStatusView returns structured diagnostics for this GitHub connector.
func (a *Adapter) BuildStatusView(ctx context.Context, requireWorkflowScope bool) (ConnectorStatusView, error) {
	if a.ghService == nil {
		return ConnectorStatusView{}, errno.ServiceUnavailable.WithMessage("GitHub service is not configured.")
	}
	transport := ""
	if a.cfg.TransportMode != nil {
		transport = string(*a.cfg.TransportMode)
	}
	return a.ghService.BuildStatus(ctx, StatusOptions{
		AuthMode:             a.adapterCfg.AuthMode,
		TransportMode:        transport,
		Host:                 a.adapterCfg.Host,
		Secrets:              a.secrets,
		SecretRef:            a.cfg.SecretRef,
		AppID:                core.DerefString(a.cfg.AppID),
		InstallationID:       a.adapterCfg.InstallationID,
		OwnerGitHubID:        a.adapterCfg.OwnerGitHubID,
		ConnectorID:          a.cfg.ConnectorID,
		RequireWorkflowScope: requireWorkflowScope,
	})
}

// HandleWebhook verifies X-Hub-Signature-256 (fail-closed), validates JSON,
// deduplicates X-GitHub-Delivery atomically, updates snapshots, and dispatches events.
//
// Reliability invariant: if snapshot persistence or event dispatch fails after
// reserving the delivery key, both the in-memory LRU entry and the SQLite
// idempotency reservation are rolled back so GitHub webhook retries succeed.
func (a *Adapter) HandleWebhook(
	ctx context.Context,
	rawBody []byte,
	githubEvent, deliveryID, signature256 string,
	whitelistPeerIDs []string,
) (WebhookResult, error) {
	webhookSecret, err := a.resolveWebhookSecret(ctx)
	if err != nil {
		return WebhookResult{}, err
	}
	if err := VerifyGitHubWebhookSignature(webhookSecret, rawBody, signature256); err != nil {
		return WebhookResult{}, err
	}

	var payload webhookPayload
	if err := decodeWebhookObject(rawBody, &payload); err != nil {
		return WebhookResult{}, err
	}

	cleanDelivery := strings.TrimSpace(deliveryID)
	if cleanDelivery == "" {
		sum := sha256.Sum256(rawBody)
		cleanDelivery = hex.EncodeToString(sum[:])[:32]
	}
	dedupeKey, isNew, err := a.claimDelivery(ctx, cleanDelivery, githubEvent, rawBody)
	if err != nil {
		return WebhookResult{}, err
	}
	if !isNew {
		return WebhookResult{
			Accepted:    true,
			Duplicate:   true,
			DeliveryID:  cleanDelivery,
			GitHubEvent: githubEvent,
		}, nil
	}

	nowUTC := time.Now().UTC()
	if a.ghService != nil && a.ghService.db != nil {
		nowUTC = a.ghService.db.Now()
	}
	events, snapshots := NormalizeGitHubWebhookPayload(
		githubEvent, cleanDelivery, payload, a.adapterCfg.OwnerGitHubID, whitelistPeerIDs, nowUTC,
	)
	if a.ghService != nil {
		for _, snap := range snapshots {
			if _, upErr := a.ghService.UpsertSnapshot(ctx, snap); upErr != nil {
				a.rollbackDelivery(ctx, dedupeKey)
				return WebhookResult{}, upErr
			}
			a.ghService.RecordWebhookDelivery(snap.Host, fmt.Sprintf("%s/%s#%d", snap.Owner, snap.Repo, snap.Number), nowUTC)
		}
		enrichCtx, cancelEnrich := context.WithTimeout(ctx, githubWebhookEnrichTimeout)
		events = a.ghService.EnrichEventsForWakeup(enrichCtx, events, EnrichWakeupOptions{
			AuthMode:       a.adapterCfg.AuthMode,
			Secrets:        a.secrets,
			SecretRef:      a.cfg.SecretRef,
			AppID:          core.DerefString(a.cfg.AppID),
			InstallationID: a.adapterCfg.InstallationID,
		})
		cancelEnrich()
	}
	for _, ev := range events {
		if a.ghService != nil {
			a.ghService.RecordWebhookDelivery(ev.Host, ev.Subject, nowUTC)
		}
		if a.onEvent != nil {
			if evErr := a.onEvent(ctx, ev); evErr != nil {
				a.rollbackDelivery(ctx, dedupeKey)
				return WebhookResult{}, evErr
			}
		}
	}
	return WebhookResult{
		Accepted:      true,
		Duplicate:     false,
		DeliveryID:    cleanDelivery,
		GitHubEvent:   githubEvent,
		EmittedEvents: events,
		EmittedCount:  len(events),
	}, nil
}

func (a *Adapter) resolveWebhookSecret(ctx context.Context) (string, error) {
	if a.secrets == nil {
		return "", errno.AuthUnauthenticated.WithMessage("Webhook secret is not configured on this GitHub connector.")
	}
	encRef := core.ExtractEncryptKeyRef(string(a.cfg.ConfigJSON))
	if encRef != nil {
		val, ok, err := a.secrets.Resolve(ctx, encRef)
		if err != nil {
			return "", errno.AuthUnauthenticated.WithMessage("Failed to resolve webhook secret.").WithCause(err)
		}
		if ok && strings.TrimSpace(val) != "" {
			return strings.TrimSpace(val), nil
		}
	}
	if a.cfg.SecretRef != nil {
		val, ok, err := a.secrets.Resolve(ctx, a.cfg.SecretRef)
		if err != nil {
			return "", errno.AuthUnauthenticated.WithMessage("Failed to resolve webhook secret.").WithCause(err)
		}
		if ok && strings.TrimSpace(val) != "" {
			return strings.TrimSpace(val), nil
		}
	}
	return "", errno.AuthUnauthenticated.WithMessage("Webhook secret is not configured on this GitHub connector.")
}

func (a *Adapter) claimDelivery(ctx context.Context, deliveryID, githubEvent string, rawBody []byte) (string, bool, error) {
	dedupeKey := fmt.Sprintf("gh_webhook:%s:%s", a.cfg.ConnectorID, deliveryID)
	a.mu.Lock()
	exists, _ := a.seenDeliv.ContainsOrAdd(dedupeKey, struct{}{})
	a.mu.Unlock()
	if exists {
		return dedupeKey, false, nil
	}
	if a.ghService != nil && a.ghService.db != nil {
		sum := sha256.Sum256(rawBody)
		respJSON, _ := json.Marshal(struct {
			DeliveryID  string `json:"delivery_id"`
			GitHubEvent string `json:"github_event"`
		}{DeliveryID: deliveryID, GitHubEvent: githubEvent})
		reserved, err := a.ghService.db.Idempotency().TryReserve(ctx, &model.IdempotencyKey{
			IdemKey:      dedupeKey,
			Method:       "POST",
			Route:        fmt.Sprintf("/v1/connectors/%s/webhooks/github", a.cfg.ConnectorID),
			RequestHash:  hex.EncodeToString(sum[:]),
			StatusCode:   200,
			ResponseJSON: string(respJSON),
		}, githubWebhookIdemTTL)
		if err != nil {
			a.mu.Lock()
			a.seenDeliv.Remove(dedupeKey)
			a.mu.Unlock()
			return dedupeKey, false, err
		}
		return dedupeKey, reserved, nil
	}
	return dedupeKey, true, nil
}

func (a *Adapter) rollbackDelivery(ctx context.Context, dedupeKey string) {
	a.mu.Lock()
	a.seenDeliv.Remove(dedupeKey)
	a.mu.Unlock()
	if a.ghService == nil || a.ghService.db == nil {
		return
	}
	rbCtx := context.WithoutCancel(ctx)
	if err := a.ghService.db.WriteTx(rbCtx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		ik := tx.IdempotencyKey
		_, delErr := ik.WithContext(rbCtx).Where(ik.IdemKey.Eq(dedupeKey)).Delete()
		return nil, delErr
	}); err != nil {
		slog.WarnContext(ctx, "github webhook dedupe rollback failed", "key", dedupeKey, "err", err)
	}
}

// AdapterFactory registers KindGitHub with core.AdapterRegistry.
type AdapterFactory struct {
	GitHubService *Service
	OnEvent       EventCallback
}

// Kind returns KindGitHub.
func (f *AdapterFactory) Kind() string { return KindGitHub }

// Create instantiates a GitHub Adapter for cfg.
func (f *AdapterFactory) Create(cfg core.RuntimeConfig, secrets core.SecretStore) (core.Adapter, error) {
	return NewGitHubAdapter(cfg, secrets, f.GitHubService, f.OnEvent)
}

// RegisterGitHubAdapter registers AdapterFactory on registry.
func RegisterGitHubAdapter(registry *core.AdapterRegistry, factory *AdapterFactory, replace bool) error {
	if factory == nil {
		factory = &AdapterFactory{}
	}
	return registry.Register(factory, replace)
}

// ComputeGitHubSignature256 computes the canonical GitHub `sha256=<hex>` HMAC signature.
func ComputeGitHubSignature256(secret string, rawBody []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(rawBody)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// VerifyGitHubWebhookSignature performs constant-time HMAC-SHA256 verification
// of X-Hub-Signature-256. Missing/blank secrets or malformed/mismatched
// signatures always fail closed with errno.AuthUnauthenticated.
func VerifyGitHubWebhookSignature(secret string, rawBody []byte, signatureHeader string) error {
	cleanSecret := strings.TrimSpace(secret)
	if cleanSecret == "" {
		return errno.AuthUnauthenticated.WithMessage("Webhook secret is not configured on this GitHub connector.")
	}
	sig := strings.TrimSpace(signatureHeader)
	if !strings.HasPrefix(sig, "sha256=") {
		return errno.AuthUnauthenticated.WithMessage("Missing or malformed X-Hub-Signature-256 header.")
	}
	providedHex := sig[len("sha256="):]
	if !isLowerHex64(providedHex) {
		return errno.AuthUnauthenticated.WithMessage("Malformed X-Hub-Signature-256 digest.")
	}
	providedMAC, err := hex.DecodeString(providedHex)
	if err != nil || len(providedMAC) != sha256.Size {
		return errno.AuthUnauthenticated.WithMessage("Malformed X-Hub-Signature-256 digest.")
	}
	mac := hmac.New(sha256.New, []byte(cleanSecret))
	_, _ = mac.Write(rawBody)
	expectedMAC := mac.Sum(nil)
	if !hmac.Equal(expectedMAC, providedMAC) {
		return errno.AuthUnauthenticated.WithMessage("GitHub webhook signature verification failed.")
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
		Ref string `json:"ref"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

type webhookCheckObj struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	HeadSHA    string `json:"head_sha"`
	HTMLURL    string `json:"html_url"`
	DetailsURL string `json:"details_url"`
	Output     struct {
		Title   string `json:"title"`
		Summary string `json:"summary"`
	} `json:"output"`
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
	ID           int64  `json:"id"`
	Body         string `json:"body"`
	HTMLURL      string `json:"html_url"`
	Path         string `json:"path"`
	Line         *int64 `json:"line"`
	OriginalLine *int64 `json:"original_line"`
	InReplyToID  *int64 `json:"in_reply_to_id"`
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
		return errno.ValidationError.WithMessage("GitHub webhook payload must be a valid JSON object.")
	}
	if err := json.Unmarshal(trimmed, dst); err != nil {
		return errno.ValidationError.WithMessage("Invalid GitHub webhook JSON payload.").WithCause(err)
	}
	return nil
}

type webhookEventMaker func(evType string, num int64, title, body, link string, baseBranch, headSHA *string, suffix string, extra map[string]string) NormalizedEvent

// NormalizeGitHubWebhookPayload converts a verified GitHub webhook JSON payload
// into canonical untrusted-boundary events and snapshot upserts.
func NormalizeGitHubWebhookPayload(
	githubEvent, deliveryID string,
	payload webhookPayload,
	ownerGitHubID *string,
	whitelistPeerIDs []string,
	now time.Time,
) ([]NormalizedEvent, []SnapshotUpsertInput) {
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

	makeEvent := func(evType string, num int64, title, body, link string, baseBranch, headSHA *string, suffix string, extra map[string]string) NormalizedEvent {
		subject := fmt.Sprintf("%s/%s#%d", owner, repo, num)
		if suffix == "" {
			suffix = deliveryID
		}
		rawKey := fmt.Sprintf("%s|%s|%s|%s", host, subject, evType, suffix)
		sum := sha256.Sum256([]byte(rawKey))
		return NormalizedEvent{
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

func normalizeWebhookCommentOrReview(evKey string, payload webhookPayload, makeEvent webhookEventMaker) []NormalizedEvent {
	switch evKey {
	case "pull_request_review":
		if payload.Review == nil || payload.PullRequest == nil || payload.PullRequest.Number < 1 {
			return nil
		}
		link := firstNonEmpty(payload.Review.HTMLURL, payload.PullRequest.HTMLURL)
		_, prState, prMergeable := deriveWebhookPRStatus(payload.PullRequest)
		extra := map[string]string{
			"review_state": strings.ToUpper(strings.TrimSpace(payload.Review.State)),
			"state":        prState,
		}
		if prMergeable != nil {
			extra["mergeable"] = *prMergeable
		}
		return []NormalizedEvent{makeEvent(
			"github.pr_review_submitted", payload.PullRequest.Number, payload.PullRequest.Title,
			payload.Review.Body, link,
			optionalTrimmedPtr(payload.PullRequest.Base.Ref),
			optionalTrimmedPtr(payload.PullRequest.Head.SHA),
			"", extra,
		)}
	case "pull_request_review_comment":
		if payload.Comment == nil || payload.PullRequest == nil || payload.PullRequest.Number < 1 {
			return nil
		}
		link := firstNonEmpty(payload.Comment.HTMLURL, payload.PullRequest.HTMLURL)
		_, prState, prMergeable := deriveWebhookPRStatus(payload.PullRequest)
		extra := map[string]string{
			"path":  payload.Comment.Path,
			"state": prState,
		}
		if prMergeable != nil {
			extra["mergeable"] = *prMergeable
		}
		if lineNum := firstPositiveLine(payload.Comment.Line, payload.Comment.OriginalLine); lineNum > 0 {
			extra["line"] = strconv.FormatInt(lineNum, 10)
		}
		return []NormalizedEvent{makeEvent(
			"github.pr_review_comment", payload.PullRequest.Number, payload.PullRequest.Title,
			payload.Comment.Body, link,
			optionalTrimmedPtr(payload.PullRequest.Base.Ref),
			optionalTrimmedPtr(payload.PullRequest.Head.SHA),
			"", extra,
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
		return []NormalizedEvent{makeEvent(
			"github.issue_comment", payload.Issue.Number, payload.Issue.Title,
			payload.Comment.Body, link, nil, nil, "", map[string]string{"is_pr": isPR},
		)}
	default:
		return nil
	}
}

func firstPositiveLine(primary, fallback *int64) int64 {
	if primary != nil && *primary > 0 {
		return *primary
	}
	if fallback != nil && *fallback > 0 {
		return *fallback
	}
	return 0
}

func normalizeWebhookPR(
	payload webhookPayload,
	host, owner, repo string,
	makeEvent webhookEventMaker,
) ([]NormalizedEvent, []SnapshotUpsertInput) {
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
	shaTag := firstNonEmpty(core.DerefString(headSHA), "no-sha")
	var events []NormalizedEvent
	if act == "closed" {
		evType, suffix := "github.pr_closed", "closed:"+shaTag
		if merged {
			evType, suffix = "github.pr_merged", "merged:"+shaTag
		}
		events = append(events, makeEvent(evType, pr.Number, pr.Title, pr.Body, link, baseBranch, headSHA, suffix, nil))
	}
	if mergeable != nil && *mergeable == "conflicted" {
		events = append(events, makeEvent(
			"github.pr_conflicted", pr.Number, pr.Title, pr.Body, link, baseBranch, headSHA, "conflicted:"+shaTag,
			map[string]string{"state": state, "mergeable": *mergeable},
		))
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
) ([]NormalizedEvent, []SnapshotUpsertInput) {
	if obj == nil || !strings.EqualFold(strings.TrimSpace(obj.Status), "completed") {
		return nil, nil
	}
	conc := strings.ToLower(strings.TrimSpace(obj.Conclusion))
	ciStatus := "failed"
	if conc == "success" || conc == "neutral" || conc == "skipped" {
		ciStatus = "passed"
	}
	checkName := strings.TrimSpace(obj.Name)
	checkLink := strings.TrimSpace(firstNonEmpty(obj.DetailsURL, obj.HTMLURL))
	checkOut := strings.TrimSpace(firstNonEmpty(obj.Output.Title, obj.Output.Summary))
	ciSummary := fmt.Sprintf("%s: %s", firstNonEmpty(checkName, eventKey), firstNonEmpty(conc, "completed"))
	var headSHA *string
	shaTag := "no-sha"
	if obj.HeadSHA != "" {
		h := obj.HeadSHA
		headSHA = &h
		shaTag = h
	}
	var events []NormalizedEvent
	var snaps []SnapshotUpsertInput
	for _, prRef := range obj.PullRequests {
		if prRef.Number < 1 {
			continue
		}
		prURL := fmt.Sprintf("https://%s/%s/%s/pull/%d", host, owner, repo, prRef.Number)
		evURL := firstNonEmpty(checkLink, prURL)
		stCopy, sumCopy := ciStatus, ciSummary
		snaps = append(snaps, SnapshotUpsertInput{
			Host: host, Owner: owner, Repo: repo, Kind: "pr", Number: prRef.Number,
			URL: prURL, CIStatus: &stCopy, CISummary: &sumCopy, HeadSHA: headSHA,
		})
		primary := "github.ci_failed"
		keyTag := "ci_failed"
		if ciStatus == "passed" {
			primary = "github.ci_passed"
			keyTag = "ci_passed"
		}
		extra := map[string]string{
			"ci_status":  ciStatus,
			"conclusion": conc,
		}
		if checkName != "" {
			extra["check_name"] = checkName
		}
		if checkLink != "" {
			extra["details_url"] = checkLink
		}
		if checkOut != "" {
			extra["check_summary"] = checkOut
		}
		title := fmt.Sprintf("PR #%d", prRef.Number)
		events = append(events,
			makeEvent(primary, prRef.Number, title, ciSummary, evURL, nil, headSHA, keyTag+":"+shaTag, cloneStringMap(extra)),
			makeEvent("github.ci_finished", prRef.Number, title, ciSummary, evURL, nil, headSHA, "ci_finished:"+ciStatus+":"+shaTag, extra),
		)
	}
	return events, snaps
}

func cloneStringMap(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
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
