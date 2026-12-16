package connector

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	githubWebhookDeliveryCap = 4096
	githubWebhookIdemTTL     = 24 * time.Hour
)

// GitHubEventCallback receives normalized, untrusted-boundary GitHub events.
type GitHubEventCallback func(ctx context.Context, event GitHubNormalizedEvent) error

// GitHubAdapterConfig holds typed non-sensitive configuration for a GitHub connector.
type GitHubAdapterConfig struct {
	AuthMode              GitHubAuthMode `json:"auth_mode"`
	Host                  string         `json:"host"`
	InstallationID        string         `json:"installation_id"`
	OwnerGitHubID         *string        `json:"owner_github_id"`
	EnableChannelMentions bool           `json:"enable_channel_mentions"`
}

// GitHubAdapter implements Adapter for GitHub connectors, supporting status
// diagnostics and HMAC-authenticated webhook ingestion.
type GitHubAdapter struct {
	cfg        RuntimeConfig
	adapterCfg GitHubAdapterConfig
	secrets    SecretStore
	ghService  *GitHubService
	onEvent    GitHubEventCallback

	mu        sync.Mutex
	state     ConnectionState
	lastError *string
	rt        *RuntimeContext
	seenDeliv *boundedStringLRU
}

// NewGitHubAdapter constructs a GitHubAdapter backed by ghService.
func NewGitHubAdapter(
	cfg RuntimeConfig,
	secrets SecretStore,
	ghService *GitHubService,
	onEvent GitHubEventCallback,
) (*GitHubAdapter, error) {
	acfg := GitHubAdapterConfig{
		AuthMode: GitHubAuthCLI,
		Host:     "github.com",
	}
	trimmed := strings.TrimSpace(string(cfg.ConfigJSON))
	if trimmed != "" && trimmed != "{}" && trimmed != "null" {
		if err := json.Unmarshal([]byte(trimmed), &acfg); err != nil {
			return nil, errno.ConnectorInvalidConfig.WithMessage("Invalid GitHub connector config JSON.").WithCause(err)
		}
	}
	if acfg.AuthMode == "" {
		acfg.AuthMode = GitHubAuthCLI
	}
	if strings.TrimSpace(acfg.Host) == "" {
		acfg.Host = "github.com"
	}
	if _, err := ValidateGitHubHost(acfg.Host); err != nil {
		return nil, errno.ConnectorInvalidConfig.WithMessage(err.Error()).WithCause(err)
	}
	return &GitHubAdapter{
		cfg:        cfg,
		adapterCfg: acfg,
		secrets:    secrets,
		ghService:  ghService,
		onEvent:    onEvent,
		state:      StateDisconnected,
		seenDeliv:  newBoundedStringLRU(githubWebhookDeliveryCap),
	}, nil
}

// Kind returns KindGitHub.
func (a *GitHubAdapter) Kind() string { return KindGitHub }

// ChunkLimit returns the outbound chunk character limit for GitHub comments.
func (a *GitHubAdapter) ChunkLimit() int { return 65000 }

// DedupeWindow returns the outbox deduplication window.
func (a *GitHubAdapter) DedupeWindow() time.Duration { return time.Hour }

// Connect activates the GitHub connector adapter.
func (a *GitHubAdapter) Connect(ctx context.Context, rt RuntimeContext) error {
	a.mu.Lock()
	rtCopy := rt
	a.rt = &rtCopy
	a.state = StateConnected
	a.lastError = nil
	a.mu.Unlock()
	if rt.OnStateChange != nil {
		_ = rt.OnStateChange(ctx, StateConnected, nil)
	}
	return nil
}

// Disconnect stops the GitHub connector adapter.
func (a *GitHubAdapter) Disconnect(_ context.Context) error {
	a.mu.Lock()
	a.state = StateDisconnected
	a.lastError = nil
	a.rt = nil
	a.mu.Unlock()
	return nil
}

// Health returns the current adapter health snapshot.
func (a *GitHubAdapter) Health(_ context.Context) AdapterHealth {
	a.mu.Lock()
	st := a.state
	lastErr := a.lastError
	a.mu.Unlock()
	detail := string(st)
	return AdapterHealth{
		State:     st,
		Ready:     st == StateConnected,
		Detail:    &detail,
		LastError: lastErr,
		CheckedAt: dal.FormatISO(time.Now().UTC()),
	}
}

// Send posts a comment to a GitHub PR/Issue peer (`owner/repo#number`).
func (a *GitHubAdapter) Send(ctx context.Context, peerID string, payload OutboundPayload) (DeliveryReceipt, error) {
	if a.ghService == nil {
		return DeliveryReceipt{}, &DeliveryError{
			Outcome:   DeliveryOutcomeRejected,
			Retryable: false,
			ErrorCode: "GITHUB_SERVICE_UNAVAILABLE",
			Message:   "GitHub service is not configured.",
		}
	}
	parsed, err := ParseGitHubRef(peerID, a.adapterCfg.Host, "pr")
	if err != nil {
		return DeliveryReceipt{}, &DeliveryError{
			Outcome:   DeliveryOutcomeRejected,
			Retryable: false,
			ErrorCode: "GITHUB_INVALID_PEER",
			Message:   err.Error(),
			Cause:     err,
		}
	}
	appID := derefString(a.cfg.AppID)
	token, account, err := a.ghService.auth.ResolveToken(
		ctx, a.adapterCfg.AuthMode, parsed.Host, nil, a.secrets, a.cfg.SecretRef, appID, a.adapterCfg.InstallationID,
	)
	if err != nil {
		return DeliveryReceipt{}, &DeliveryError{
			Outcome:   DeliveryOutcomeRejected,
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
		return DeliveryReceipt{}, &DeliveryError{
			Outcome:   DeliveryOutcomeRejected,
			Retryable: false,
			ErrorCode: "GITHUB_COMMENT_ENCODE_FAILED",
			Message:   err.Error(),
			Cause:     err,
		}
	}
	raw, err := a.ghService.client.MutateJSON(ctx, "POST", parsed.Host, account, token, ep, commentBody)
	if err != nil {
		return DeliveryReceipt{}, &DeliveryError{
			Outcome:   DeliveryOutcomeRejected,
			Retryable: true,
			ErrorCode: "GITHUB_COMMENT_FAILED",
			Message:   err.Error(),
			Cause:     err,
		}
	}
	var created struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(raw, &created)
	var extID *string
	if created.ID > 0 {
		s := strconv.FormatInt(created.ID, 10)
		extID = &s
	}
	return DeliveryReceipt{
		ExternalMessageID: extID,
		DeliveredAt:       dal.FormatISO(time.Now().UTC()),
		Metadata:          map[string]string{"peer_id": peerID},
	}, nil
}

// Probe checks GitHub authentication and rate-limit connectivity.
func (a *GitHubAdapter) Probe(ctx context.Context) AdapterProbeResult {
	start := time.Now()
	caps := []string{"webhook", "polling", "pr_status", "watch_pr", "comments"}
	status, err := a.BuildStatusView(ctx, false)
	elapsed := max(int64(0), time.Since(start).Milliseconds())
	if err != nil {
		e := err.Error()
		return AdapterProbeResult{OK: false, Kind: KindGitHub, LatencyMS: elapsed, Error: &e, Capabilities: caps}
	}
	if !status.OK {
		return AdapterProbeResult{OK: false, Kind: KindGitHub, LatencyMS: elapsed, Error: status.Error, Capabilities: caps}
	}
	detail := fmt.Sprintf("github_authenticated:%s", status.Host)
	return AdapterProbeResult{OK: true, Kind: KindGitHub, LatencyMS: elapsed, Detail: &detail, Capabilities: caps}
}

// BuildStatusView returns structured diagnostics for this GitHub connector.
func (a *GitHubAdapter) BuildStatusView(ctx context.Context, requireWorkflowScope bool) (GitHubConnectorStatusView, error) {
	if a.ghService == nil {
		return GitHubConnectorStatusView{}, errno.ServiceUnavailable.WithMessage("GitHub service is not configured.")
	}
	transport := ""
	if a.cfg.TransportMode != nil {
		transport = string(*a.cfg.TransportMode)
	}
	return a.ghService.BuildStatus(ctx, GitHubStatusOptions{
		AuthMode:             a.adapterCfg.AuthMode,
		TransportMode:        transport,
		Host:                 a.adapterCfg.Host,
		Secrets:              a.secrets,
		SecretRef:            a.cfg.SecretRef,
		AppID:                derefString(a.cfg.AppID),
		InstallationID:       a.adapterCfg.InstallationID,
		OwnerGitHubID:        a.adapterCfg.OwnerGitHubID,
		ConnectorID:          a.cfg.ConnectorID,
		RequireWorkflowScope: requireWorkflowScope,
	})
}

// HandleWebhook verifies X-Hub-Signature-256 (fail-closed), validates JSON,
// deduplicates X-GitHub-Delivery atomically, updates snapshots, and dispatches events.
func (a *GitHubAdapter) HandleWebhook(
	ctx context.Context,
	rawBody []byte,
	githubEvent, deliveryID, signature256 string,
	whitelistPeerIDs []string,
) (GitHubWebhookResult, error) {
	webhookSecret, err := a.resolveWebhookSecret(ctx)
	if err != nil {
		return GitHubWebhookResult{}, err
	}
	if err := VerifyGitHubWebhookSignature(webhookSecret, rawBody, signature256); err != nil {
		return GitHubWebhookResult{}, err
	}

	var payload webhookPayload
	if err := decodeWebhookObject(rawBody, &payload); err != nil {
		return GitHubWebhookResult{}, err
	}

	cleanDelivery := strings.TrimSpace(deliveryID)
	if cleanDelivery == "" {
		sum := sha256.Sum256(rawBody)
		cleanDelivery = hex.EncodeToString(sum[:])[:32]
	}
	isNew, err := a.claimDelivery(ctx, cleanDelivery, githubEvent, rawBody)
	if err != nil {
		return GitHubWebhookResult{}, err
	}
	if !isNew {
		return GitHubWebhookResult{
			Accepted:    true,
			Duplicate:   true,
			DeliveryID:  cleanDelivery,
			GitHubEvent: githubEvent,
		}, nil
	}

	events, snapshots := NormalizeGitHubWebhookPayload(
		githubEvent, cleanDelivery, payload, a.adapterCfg.OwnerGitHubID, whitelistPeerIDs, time.Now().UTC(),
	)
	if a.ghService != nil {
		for _, snap := range snapshots {
			if _, upErr := a.ghService.UpsertSnapshot(ctx, snap); upErr != nil {
				return GitHubWebhookResult{}, upErr
			}
		}
	}
	for _, ev := range events {
		if a.onEvent != nil {
			if evErr := a.onEvent(ctx, ev); evErr != nil {
				return GitHubWebhookResult{}, evErr
			}
		}
	}
	return GitHubWebhookResult{
		Accepted:      true,
		Duplicate:     false,
		DeliveryID:    cleanDelivery,
		GitHubEvent:   githubEvent,
		EmittedEvents: events,
		EmittedCount:  len(events),
	}, nil
}

func (a *GitHubAdapter) resolveWebhookSecret(ctx context.Context) (string, error) {
	if a.secrets == nil {
		return "", errno.GitHubWebhookSignatureInvalid.WithMessage("Webhook secret is not configured on this GitHub connector.")
	}
	encRef := extractEncryptKeyRef(string(a.cfg.ConfigJSON))
	if encRef != nil {
		val, ok, err := a.secrets.Resolve(ctx, encRef)
		if err != nil {
			return "", errno.GitHubWebhookSignatureInvalid.WithMessage("Failed to resolve webhook secret.").WithCause(err)
		}
		if ok && strings.TrimSpace(val) != "" {
			return strings.TrimSpace(val), nil
		}
	}
	if a.cfg.SecretRef != nil {
		val, ok, err := a.secrets.Resolve(ctx, a.cfg.SecretRef)
		if err != nil {
			return "", errno.GitHubWebhookSignatureInvalid.WithMessage("Failed to resolve webhook secret.").WithCause(err)
		}
		if ok && strings.TrimSpace(val) != "" {
			return strings.TrimSpace(val), nil
		}
	}
	return "", errno.GitHubWebhookSignatureInvalid.WithMessage("Webhook secret is not configured on this GitHub connector.")
}

func (a *GitHubAdapter) claimDelivery(ctx context.Context, deliveryID, githubEvent string, rawBody []byte) (bool, error) {
	dedupeKey := fmt.Sprintf("gh_webhook:%s:%s", a.cfg.ConnectorID, deliveryID)
	if !a.seenDeliv.addIfNew(dedupeKey) {
		return false, nil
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
			return false, err
		}
		return reserved, nil
	}
	return true, nil
}

// GitHubAdapterFactory registers KindGitHub with AdapterRegistry.
type GitHubAdapterFactory struct {
	GitHubService *GitHubService
	OnEvent       GitHubEventCallback
}

// Kind returns KindGitHub.
func (f *GitHubAdapterFactory) Kind() string { return KindGitHub }

// Create instantiates a GitHubAdapter for cfg.
func (f *GitHubAdapterFactory) Create(cfg RuntimeConfig, secrets SecretStore) (Adapter, error) {
	return NewGitHubAdapter(cfg, secrets, f.GitHubService, f.OnEvent)
}

// RegisterGitHubAdapter registers GitHubAdapterFactory on registry.
func RegisterGitHubAdapter(registry *AdapterRegistry, factory *GitHubAdapterFactory, replace bool) error {
	if factory == nil {
		factory = &GitHubAdapterFactory{}
	}
	return registry.Register(factory, replace)
}
