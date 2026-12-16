// Package connector provides thin Hertz HTTP handlers for the 18 public
// connector control-plane/webhook routes (/v1/connectors/*) and 4 internal
// GitHub Agent Bridge routes (/internal/v1/github/*).
package connector

import (
	"encoding/json"

	svc "github.com/LunaY77/ello/server/biz/service/connector"
)

// ListConnectorsRequest binds query parameters for GET /v1/connectors.
type ListConnectorsRequest struct {
	Kind        *string `query:"kind" json:"-"`
	EnabledOnly bool    `query:"enabled_only" json:"-"`
	Cursor      string  `query:"cursor" json:"-"`
	Limit       *int    `query:"limit" json:"-"`
}

// IDPathRequest binds the :cid path parameter.
type IDPathRequest struct {
	CID string `path:"cid" json:"-"`
}

// CreateConnectorRequest binds the strict JSON body for POST /v1/connectors.
type CreateConnectorRequest struct {
	Kind          string          `json:"kind"`
	Name          string          `json:"name"`
	Mark          string          `json:"mark"`
	Enabled       *bool           `json:"enabled"`
	TransportMode *string         `json:"transport_mode"`
	Endpoint      *string         `json:"endpoint"`
	AppID         *string         `json:"app_id"`
	SecretRef     *string         `json:"secret_ref"`
	AppSecret     *string         `json:"app_secret"`
	EncryptKeyRef *string         `json:"encrypt_key_ref"`
	EncryptKey    *string         `json:"encrypt_key"`
	Config        json.RawMessage `json:"config"`
	DefaultBotID  *string         `json:"default_bot_id"`
	AutoStart     bool            `json:"auto_start"`
}

// UpdateConnectorRequest binds :cid path and strict PATCH JSON body for PATCH /v1/connectors/:cid.
type UpdateConnectorRequest struct {
	CID              string          `path:"cid" json:"cid"`
	ExpectedRevision int64           `json:"expected_revision"`
	Name             *string         `json:"name"`
	Mark             *string         `json:"mark"`
	Enabled          *bool           `json:"enabled"`
	TransportMode    *string         `json:"transport_mode"`
	Endpoint         *string         `json:"endpoint"`
	AppID            *string         `json:"app_id"`
	SecretRef        *string         `json:"secret_ref"`
	AppSecret        *string         `json:"app_secret"`
	ClearSecret      bool            `json:"clear_secret"`
	EncryptKeyRef    *string         `json:"encrypt_key_ref"`
	EncryptKey       *string         `json:"encrypt_key"`
	ClearEncryptKey  bool            `json:"clear_encrypt_key"`
	Config           json.RawMessage `json:"config"`
	DefaultBotID     *string         `json:"default_bot_id"`
}

// UpsertWhitelistRequest binds :cid path and strict JSON body for POST /v1/connectors/:cid/whitelist.
type UpsertWhitelistRequest struct {
	CID         string `path:"cid" json:"cid"`
	PeerID      string `json:"peer_id"`
	PeerKind    string `json:"peer_kind"`
	DisplayName string `json:"display_name"`
	Note        string `json:"note"`
}

// WhitelistPeerPathRequest binds :cid and :peer_id path parameters.
type WhitelistPeerPathRequest struct {
	CID    string `path:"cid" json:"-"`
	PeerID string `path:"peer_id" json:"-"`
}

// GrantBotACLRequest binds :cid path and strict JSON body for POST /v1/connectors/:cid/bot-acl.
type GrantBotACLRequest struct {
	CID   string `path:"cid" json:"cid"`
	BotID string `json:"bot_id"`
}

// BotACLPathRequest binds :cid and :bot_id path parameters.
type BotACLPathRequest struct {
	CID   string `path:"cid" json:"-"`
	BotID string `path:"bot_id" json:"-"`
}

// WhitelistListResponse wraps peer whitelist entries.
type WhitelistListResponse struct {
	Items []svc.WhitelistMemberView `json:"items"`
}

// BotACLListResponse wraps Bot ACL entries.
type BotACLListResponse struct {
	Items []svc.BotACLEntryView `json:"items"`
}

// GitHubWebhookResponse is returned by POST /v1/connectors/:cid/webhooks/github.
type GitHubWebhookResponse struct {
	Accepted     bool   `json:"accepted"`
	Duplicate    bool   `json:"duplicate"`
	DeliveryID   string `json:"delivery_id"`
	GitHubEvent  string `json:"github_event"`
	EmittedCount int    `json:"emitted_count"`
}

// InternalGitHubStatusRequest binds query params for GET /internal/v1/github/status.
type InternalGitHubStatusRequest struct {
	RequireWorkflowScope bool `query:"require_workflow_scope" json:"-"`
}

// InternalGitHubPRRequest binds query params for GET /internal/v1/github/pr.
type InternalGitHubPRRequest struct {
	Ref     string `query:"ref" json:"-"`
	Host    string `query:"host" json:"-"`
	Refresh bool   `query:"refresh" json:"-"`
}

// InternalWatchPRRequest binds strict JSON body for POST /internal/v1/github/watch-pr.
type InternalWatchPRRequest struct {
	Subject        string  `json:"subject"`
	Bot            *string `json:"bot"`
	ItemID         *string `json:"item_id"`
	TimeoutSeconds *int    `json:"timeout_seconds"`
	MaxFix         *int    `json:"max_fix"`
	FixAttempt     *int    `json:"fix_attempt"`
	Host           *string `json:"host"`
	Prompt         *string `json:"prompt"`
}

// InternalCancelWatchPRRequest binds :wait_id for DELETE /internal/v1/github/watch-pr/:wait_id.
type InternalCancelWatchPRRequest struct {
	WaitID string `path:"wait_id" json:"-"`
}

// InternalErrorResponse matches the canonical Internal Agent Bridge error envelope.
type InternalErrorResponse struct {
	OK        bool              `json:"ok"`
	ErrorCode string            `json:"error_code"`
	Message   string            `json:"message"`
	Retryable bool              `json:"retryable"`
	Details   map[string]string `json:"details"`
}
