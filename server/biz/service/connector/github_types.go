package connector

import (
	"context"
	"encoding/json"
	"time"
)

// KindGitHub is the canonical adapter kind for GitHub connectors.
const KindGitHub = "github"

// GitHubAuthMode selects how GitHub API credentials are obtained.
type GitHubAuthMode string

// Supported GitHub authentication modes.
const (
	GitHubAuthCLI GitHubAuthMode = "gh_cli"
	GitHubAuthPAT GitHubAuthMode = "pat"
	GitHubAuthApp GitHubAuthMode = "github_app"
)

// GitHubActorLevel classifies the trust level of a GitHub event actor.
type GitHubActorLevel string

// Supported GitHub actor trust levels.
const (
	GitHubActorSystem GitHubActorLevel = "system"
	GitHubActorOwner  GitHubActorLevel = "owner"
	GitHubActorMember GitHubActorLevel = "member"
	GitHubActorOther  GitHubActorLevel = "other"
)

// GitHubAccountBinding binds a project to a specific (host, user) gh account.
type GitHubAccountBinding struct {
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

// GitHubLinkSnapshotView represents a synced GitHub PR or Issue snapshot.
type GitHubLinkSnapshotView struct {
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

// GitHubRepoMappingView maps a managed project remote to a canonical GitHub repo.
type GitHubRepoMappingView struct {
	ProjectID    string                `json:"project_id"`
	ProjectName  string                `json:"project_name"`
	RawHost      string                `json:"raw_host"`
	ResolvedHost string                `json:"resolved_host"`
	FullName     string                `json:"full_name"`
	Aliased      bool                  `json:"aliased"`
	BoundAccount *GitHubAccountBinding `json:"bound_account"`
}

// GitHubConnectorStatusView is the structured diagnostic snapshot returned by
// GET /v1/connectors/:cid/github/status and GET /internal/v1/github/status.
type GitHubConnectorStatusView struct {
	OK              bool                    `json:"ok"`
	AuthMode        GitHubAuthMode          `json:"auth_mode"`
	TransportMode   string                  `json:"transport_mode"`
	Host            string                  `json:"host"`
	ActiveUser      *string                 `json:"active_user"`
	OwnerGitHubID   *string                 `json:"owner_github_id"`
	Accounts        []GhAccountInfo         `json:"accounts"`
	ScopeChecks     []GhScopeCheck          `json:"scope_checks"`
	RefreshCommands map[string]string       `json:"refresh_commands"`
	RateLimit       *RateLimitSnapshot      `json:"rate_limit"`
	RepoMappings    []GitHubRepoMappingView `json:"repo_mappings"`
	ActiveWatches   int                     `json:"active_watches"`
	WebhookPath     *string                 `json:"webhook_path"`
	Error           *string                 `json:"error,omitempty"`
}

// GitHubNormalizedEvent is a canonical event synthesized from webhooks or polling.
// All external content is explicitly tagged with UntrustedBoundary=true.
type GitHubNormalizedEvent struct {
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
	ActorLevel        GitHubActorLevel  `json:"actor_level"`
	Title             string            `json:"title"`
	Body              string            `json:"body"`
	URL               string            `json:"url"`
	BaseBranch        *string           `json:"base_branch,omitempty"`
	HeadSHA           *string           `json:"head_sha,omitempty"`
	OccurredAt        string            `json:"occurred_at"`
	Source            string            `json:"source"`
	UntrustedBoundary bool              `json:"untrusted_boundary"`
	Extra             map[string]string `json:"extra,omitempty"`
}

// WatchPRInput carries validated parameters for registering a one-shot PR watch.
type WatchPRInput struct {
	Subject        string
	BotID          string
	SessionID      *string
	WorkItemID     *string
	TimeoutSeconds int
	MaxFix         int
	FixAttempt     int
	Host           string
	Prompt         *string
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
	Snapshot    GitHubLinkSnapshotView `json:"snapshot"`
	NotModified bool                   `json:"not_modified"`
	Spend       int                    `json:"spend"`
	RateLimit   RateLimitSnapshot      `json:"rate_limit"`
}

// GitHubWebhookResult reports the outcome of processing one GitHub webhook delivery.
type GitHubWebhookResult struct {
	Accepted       bool                    `json:"accepted"`
	Duplicate      bool                    `json:"duplicate"`
	DeliveryID     string                  `json:"delivery_id"`
	GitHubEvent    string                  `json:"github_event"`
	EmittedEvents  []GitHubNormalizedEvent `json:"-"`
	EmittedCount   int                     `json:"emitted_count"`
	InboundMessage *InboundMessage         `json:"-"`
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
