// Package github implements the GitHub connector adapter, REST/GraphQL/CLI
// security guards, multi-mode authentication (gh CLI, PAT, GitHub App JWT),
// conditional ETag caching and per-account rate-limit tracking, PR snapshot
// persistence, one-shot watch-pr orchestration, and HMAC-SHA256 webhook
// ingestion.
//
// Package github depends only on connector/core and never on connector/feishu.
package github

import (
	"context"
	"encoding/json"
	"time"

	"github.com/LunaY77/ello/server/biz/service/connector/core"
)

// KindGitHub is the canonical adapter kind for GitHub connectors.
const KindGitHub = "github"

// AuthMode selects how GitHub API credentials are obtained.
type AuthMode string

// Supported GitHub authentication modes.
const (
	GitHubAuthCLI AuthMode = "gh_cli"
	GitHubAuthPAT AuthMode = "pat"
	GitHubAuthApp AuthMode = "github_app"
)

// ActorLevel classifies the trust level of a GitHub event actor.
type ActorLevel string

// Supported GitHub actor trust levels.
const (
	GitHubActorSystem ActorLevel = "system"
	GitHubActorOwner  ActorLevel = "owner"
	GitHubActorMember ActorLevel = "member"
	GitHubActorOther  ActorLevel = "other"
)

// AccountBinding binds a project to a specific (host, user) gh account.
type AccountBinding struct {
	Host string `json:"host"`
	User string `json:"user"`
}

// GhAccountInfo describes one authenticated account discovered from `gh auth status`.
type GhAccountInfo struct {
	Host       string   `json:"host"`
	User       string   `json:"user"`
	Active     bool     `json:"active"`
	Source     string   `json:"source"`
	Scopes     []string `json:"scopes"`
	TokenValid bool     `json:"token_valid"`
	Error      *string  `json:"error,omitempty"`
}

// GhScopeCheck reports presence of one required or optional GitHub token scope.
type GhScopeCheck struct {
	Scope    string `json:"scope"`
	Required bool   `json:"required"`
	Present  bool   `json:"present"`
}

// GhAuthInventory aggregates local `gh auth status` diagnostics across hosts.
type GhAuthInventory struct {
	GhInstalled         bool                `json:"gh_installed"`
	Accounts            []GhAccountInfo     `json:"accounts"`
	ActiveHost          *string             `json:"active_host"`
	ActiveUser          *string             `json:"active_user"`
	ScopeChecks         []GhScopeCheck      `json:"scope_checks"`
	MissingScopesByHost map[string][]string `json:"missing_scopes_by_host"`
	RefreshCommands     map[string]string   `json:"refresh_commands"`
	RawWarning          *string             `json:"raw_warning,omitempty"`
}

// RateLimitSnapshot captures per-(host, account) GitHub core REST rate-limit state.
type RateLimitSnapshot struct {
	Host            string  `json:"host"`
	Account         string  `json:"account"`
	Limit           int     `json:"limit"`
	Remaining       int     `json:"remaining"`
	Used            int     `json:"used"`
	ResetAt         *string `json:"reset_at"`
	RetryAfterUntil *string `json:"retry_after_until"`
	Degraded        bool    `json:"degraded"`
}

// LinkSnapshotView represents a synced GitHub PR or Issue snapshot.
type LinkSnapshotView struct {
	Host              string  `json:"host"`
	Owner             string  `json:"owner"`
	Repo              string  `json:"repo"`
	Kind              string  `json:"kind"`
	Number            int64   `json:"number"`
	Title             string  `json:"title"`
	URL               string  `json:"url"`
	State             string  `json:"state"`
	Mergeable         string  `json:"mergeable"`
	CIStatus          string  `json:"ci_status"`
	CISummary         string  `json:"ci_summary"`
	UnresolvedThreads int64   `json:"unresolved_threads"`
	HeadSHA           *string `json:"head_sha"`
	BaseBranch        *string `json:"base_branch"`
	SyncedAt          string  `json:"synced_at"`
}

// RepoMappingView maps a managed project remote to a canonical GitHub repo.
type RepoMappingView struct {
	ProjectID    string          `json:"project_id"`
	ProjectName  string          `json:"project_name"`
	RawHost      string          `json:"raw_host"`
	ResolvedHost string          `json:"resolved_host"`
	FullName     string          `json:"full_name"`
	Aliased      bool            `json:"aliased"`
	BoundAccount *AccountBinding `json:"bound_account"`
}

// ConnectorStatusView is the structured diagnostic snapshot returned by
// GET /v1/connectors/:cid/github/status and GET /v1/github/status.
type ConnectorStatusView struct {
	OK              bool               `json:"ok"`
	AuthMode        AuthMode           `json:"auth_mode"`
	TransportMode   string             `json:"transport_mode"`
	Host            string             `json:"host"`
	ActiveUser      *string            `json:"active_user"`
	OwnerGitHubID   *string            `json:"owner_github_id"`
	Accounts        []GhAccountInfo    `json:"accounts"`
	ScopeChecks     []GhScopeCheck     `json:"scope_checks"`
	RefreshCommands map[string]string  `json:"refresh_commands"`
	RateLimit       *RateLimitSnapshot `json:"rate_limit"`
	RepoMappings    []RepoMappingView  `json:"repo_mappings"`
	ActiveWatches   int                `json:"active_watches"`
	WebhookPath     *string            `json:"webhook_path"`
	Error           *string            `json:"error,omitempty"`
}

// NormalizedEvent is a canonical event synthesized from verified GitHub webhooks
// or watch-pr polling transitions. All external content is explicitly tagged
// with UntrustedBoundary=true so downstream prompt builders keep user-authored
// text strictly separated from instructions.
type NormalizedEvent struct {
	EventType         string            `json:"event_type"`
	Host              string            `json:"host"`
	Owner             string            `json:"owner"`
	Repo              string            `json:"repo"`
	Number            int64             `json:"number"`
	Subject           string            `json:"subject"`
	DeliveryID        string            `json:"delivery_id"`
	StateKey          string            `json:"state_key"`
	ActorID           *string           `json:"actor_id,omitempty"`
	ActorLogin        *string           `json:"actor_login,omitempty"`
	ActorLevel        ActorLevel        `json:"actor_level"`
	Title             string            `json:"title"`
	Body              string            `json:"body"`
	URL               string            `json:"url"`
	BaseBranch        *string           `json:"base_branch,omitempty"`
	HeadSHA           *string           `json:"head_sha,omitempty"`
	OccurredAt        string            `json:"occurred_at"`
	Source            string            `json:"source"`
	UntrustedBoundary bool              `json:"untrusted_boundary"`
	Extra             map[string]string `json:"extra,omitempty"`
	Wakeup            *WakeupContext    `json:"wakeup,omitempty"`
}

// WakeupContext bundles high-signal pull request status, failing CI check
// details, and actionable review feedback attached to a NormalizedEvent when
// waking a target session. All string fields inside WakeupContext originate from
// external GitHub APIs or webhook payloads and remain strictly inside the
// untrusted security fence after secret redaction.
type WakeupContext struct {
	PR                  WakeupPRSnapshot     `json:"pr"`
	FailedChecks        []WakeupFailedCheck  `json:"failed_checks,omitempty"`
	TotalFailedChecks   int                  `json:"total_failed_checks,omitempty"`
	FailedChecksOmitted int                  `json:"failed_checks_omitted,omitempty"`
	Reviews             []WakeupReviewDigest `json:"reviews,omitempty"`
	TotalReviews        int                  `json:"total_reviews,omitempty"`
	ReviewsOmitted      int                  `json:"reviews_omitted,omitempty"`
	PartialDegraded     bool                 `json:"partial_degraded,omitempty"`
	EventHeadSHA        string               `json:"event_head_sha,omitempty"`
	StaleEventSHA       bool                 `json:"stale_event_sha,omitempty"`
}

// WakeupPRSnapshot captures pull request coordinates, HEAD SHA, lifecycle state,
// and mergeability at wakeup time so woken sessions have immediate state context.
type WakeupPRSnapshot struct {
	Subject    string `json:"subject"`
	URL        string `json:"url,omitempty"`
	Title      string `json:"title,omitempty"`
	State      string `json:"state"`
	Mergeable  string `json:"mergeable"`
	HeadSHA    string `json:"head_sha,omitempty"`
	BaseBranch string `json:"base_branch,omitempty"`
}

// WakeupFailedCheck describes one failing, timed-out, cancelled, or
// action-required GitHub Check Run or Commit Status entry.
type WakeupFailedCheck struct {
	Name       string `json:"name"`
	Conclusion string `json:"conclusion"`
	DetailsURL string `json:"details_url,omitempty"`
	Summary    string `json:"summary,omitempty"`
}

// WakeupReviewDigest summarizes one CHANGES_REQUESTED review, inline review
// comment, or unresolved review thread with optional path:line location.
type WakeupReviewDigest struct {
	Author   string `json:"author"`
	State    string `json:"state"`
	Location string `json:"location,omitempty"`
	URL      string `json:"url,omitempty"`
	Body     string `json:"body,omitempty"`
}

// EnrichWakeupOptions configures credential resolution when collecting
// supplemental pull request diagnostics on actionable wakeup events.
type EnrichWakeupOptions struct {
	AuthMode       AuthMode
	AccountBinding *AccountBinding
	Secrets        core.SecretStore
	SecretRef      *string
	AppID          string
	InstallationID string
}

// WatchPRInput carries validated parameters for registering a one-shot PR watch.
type WatchPRInput struct {
	Subject                   string
	BotID                     string
	SessionID                 *string
	WorkItemID                *string
	TimeoutSeconds            int
	MaxFix                    int
	FixAttempt                int
	Host                      string
	Prompt                    *string
	EnforceWorkItemWriteScope bool
}

// WatchPRView represents an armed or cancelled watch-pr record.
type WatchPRView struct {
	WaitID         string   `json:"wait_id"`
	Host           string   `json:"host"`
	Repo           string   `json:"repo"`
	Number         int64    `json:"number"`
	Subject        string   `json:"subject"`
	OwnerBotID     string   `json:"owner_bot_id"`
	OwnerSessionID *string  `json:"owner_session_id"`
	WorkItemID     *string  `json:"work_item_id"`
	Events         []string `json:"events"`
	DeadlineAt     string   `json:"deadline_at"`
	FixAttempt     int      `json:"fix_attempt"`
	MaxFix         int      `json:"max_fix"`
	State          string   `json:"state"`
}

// CancelWatchResult is returned after cancelling a watch-pr record.
type CancelWatchResult struct {
	ID             string          `json:"id"`
	OwnerBotID     string          `json:"owner_bot_id"`
	OwnerSessionID *string         `json:"owner_session_id"`
	WorkItemID     *string         `json:"work_item_id"`
	EventType      string          `json:"event_type"`
	EventFilter    json.RawMessage `json:"event_filter"`
	DeadlineAt     string          `json:"deadline_at"`
	State          string          `json:"state"`
	ConsumedAt     *string         `json:"consumed_at"`
}

// PRViewResult bundles a PR snapshot alongside conditional-request telemetry.
type PRViewResult struct {
	Snapshot    LinkSnapshotView  `json:"snapshot"`
	NotModified bool              `json:"not_modified"`
	Spend       int               `json:"spend"`
	RateLimit   RateLimitSnapshot `json:"rate_limit"`
}

// ViewPROptions configures Service.ViewPRWithOptions, supporting gh CLI,
// PAT, and GitHub App authentication modes as well as per-project account bindings.
type ViewPROptions struct {
	Ref            string
	DefaultHost    string
	BypassCache    bool
	AuthMode       AuthMode
	AccountBinding *AccountBinding
	Secrets        core.SecretStore
	SecretRef      *string
	AppID          string
	InstallationID string
}

// StatusOptions customizes Service.BuildStatus diagnostics.
type StatusOptions struct {
	AuthMode             AuthMode
	TransportMode        string
	Host                 string
	AccountBinding       *AccountBinding
	Secrets              core.SecretStore
	SecretRef            *string
	AppID                string
	InstallationID       string
	OwnerGitHubID        *string
	ConnectorID          string
	RequireWorkflowScope bool
	FailOnAuthError      bool
}

// SnapshotUpsertInput supplies partial or complete fields for github_object_snapshots.
type SnapshotUpsertInput struct {
	Host              string
	Owner             string
	Repo              string
	Kind              string
	Number            int64
	Title             string
	URL               string
	State             *string
	Mergeable         *string
	CIStatus          *string
	CISummary         *string
	UnresolvedThreads *int64
	HeadSHA           *string
	BaseBranch        *string
	ETag              *string
}

// WebhookResult reports the outcome of processing one GitHub webhook delivery.
type WebhookResult struct {
	Accepted       bool                 `json:"accepted"`
	Duplicate      bool                 `json:"duplicate"`
	DeliveryID     string               `json:"delivery_id"`
	GitHubEvent    string               `json:"github_event"`
	EmittedEvents  []NormalizedEvent    `json:"-"`
	EmittedCount   int                  `json:"emitted_count"`
	InboundMessage *core.InboundMessage `json:"-"`
}

// EventCallback receives normalized, untrusted-boundary GitHub events.
type EventCallback func(ctx context.Context, event NormalizedEvent) error

// AdapterConfig holds typed non-sensitive configuration for a GitHub connector.
type AdapterConfig struct {
	AuthMode              AuthMode `json:"auth_mode"`
	Host                  string   `json:"host"`
	InstallationID        string   `json:"installation_id"`
	OwnerGitHubID         *string  `json:"owner_github_id"`
	EnableChannelMentions bool     `json:"enable_channel_mentions"`
}

// CommandResult captures stdout, stderr, and exit status from an external subprocess.
type CommandResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
}

// CommandRunner executes external CLI binaries such as `gh` or `ssh`.
type CommandRunner interface {
	Run(ctx context.Context, argv []string, env []string, timeout time.Duration) (CommandResult, error)
}
