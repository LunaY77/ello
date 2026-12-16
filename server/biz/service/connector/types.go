// Package connector implements external connector lifecycle management,
// AES-256-GCM secret storage, peer whitelists, Bot ACL governance, outbound
// delivery, Feishu WebSocket long-connection, and GitHub integration.
package connector

import (
	"context"
	"encoding/json"
	"time"
)

// TransportMode identifies how a connector exchanges traffic with its remote service.
type TransportMode string

// Supported connector transport modes stored in connectors.transport_mode.
const (
	TransportForward   TransportMode = "forward"
	TransportReverse   TransportMode = "reverse"
	TransportWebsocket TransportMode = "websocket"
	TransportPolling   TransportMode = "polling"
)

// IsValidTransportMode reports whether mode is one of the supported transport modes.
func IsValidTransportMode(mode TransportMode) bool {
	switch mode {
	case TransportForward, TransportReverse, TransportWebsocket, TransportPolling:
		return true
	default:
		return false
	}
}

// ConnectionState represents the runtime lifecycle state of a connector.
type ConnectionState string

// Supported connector lifecycle states stored in connectors.connection_state.
const (
	StateConnected    ConnectionState = "connected"
	StateConnecting   ConnectionState = "connecting"
	StateDisconnected ConnectionState = "disconnected"
	StateError        ConnectionState = "error"
)

// PeerKind classifies an external peer conversation type.
type PeerKind string

// Supported external peer conversation kinds.
const (
	PeerKindDM    PeerKind = "dm"
	PeerKindGroup PeerKind = "group"
)

// SecretSource classifies where a connector secret reference resolves from.
type SecretSource string

// Supported secret reference source types.
const (
	SecretSourceVault SecretSource = "keyring"
	SecretSourceEnv   SecretSource = "env"
	SecretSourceNone  SecretSource = "none"
)

// OutboxKind classifies outbound connector message delivery intent.
type OutboxKind string

// Supported outbox message kinds stored in outbox_items.kind.
const (
	OutboxKindReply       OutboxKind = "reply"
	OutboxKindProactive   OutboxKind = "proactive"
	OutboxKindInboxPrompt OutboxKind = "inbox_prompt"
	OutboxKindWorkflow    OutboxKind = "workflow"
)

// OutboxStatus tracks outbound delivery state stored in outbox_items.status.
type OutboxStatus string

// Supported outbox delivery statuses.
const (
	OutboxStatusPending   OutboxStatus = "pending"
	OutboxStatusSending   OutboxStatus = "sending"
	OutboxStatusSent      OutboxStatus = "sent"
	OutboxStatusUncertain OutboxStatus = "uncertain"
	OutboxStatusDead      OutboxStatus = "dead"
	OutboxStatusCancelled OutboxStatus = "cancelled"
)

// AuthMode describes the authentication mode of a Bot harness for compliance checks.
type AuthMode string

// Supported harness authentication modes.
const (
	AuthModeAPIKey               AuthMode = "api_key"
	AuthModeEnterpriseADC        AuthMode = "enterprise_adc"
	AuthModePersonalSubscription AuthMode = "personal_subscription"
	AuthModeUnknown              AuthMode = "unknown"
)

// EncryptKeyRefField is the internal config_json key storing the secondary
// encryption/webhook key reference handle.
const EncryptKeyRefField = "encrypt_key_ref"

// DefaultOutboxChunkLimit is the default per-chunk character limit for outbound messages.
const DefaultOutboxChunkLimit = 4000

// SecretRedactor scrubs sensitive credentials from text outputs and errors.
type SecretRedactor interface {
	RedactText(text string, extraSecrets ...string) string
}

// SecretRegistrar registers runtime secret plaintext with the global redactor.
type SecretRegistrar interface {
	RegisterSecret(secret string)
}

// DrainChecker reports whether the server is draining write traffic.
type DrainChecker interface {
	IsDraining() bool
}

// AuthModeResolver resolves the authentication mode of a harness identifier.
type AuthModeResolver interface {
	ResolveAuthMode(ctx context.Context, harnessID string) (AuthMode, error)
}

// CallerScope carries the authenticated internal run token scope across
// internal GitHub Agent Bridge operations.
type CallerScope struct {
	RunID      string
	SessionID  string
	BotID      string
	ProjectID  *string
	SwarmID    *string
	DispatchID *string
}

// RuntimeConfig is the immutable configuration snapshot passed to an Adapter.
// It carries only secret reference handles, never plaintext secrets.
type RuntimeConfig struct {
	ConnectorID   string
	Kind          string
	Name          string
	Enabled       bool
	TransportMode *TransportMode
	Endpoint      *string
	AppID         *string
	SecretRef     *string
	ConfigJSON    json.RawMessage
	DefaultBotID  *string
}

// InboundAttachment carries metadata for an inbound image or file attachment.
type InboundAttachment struct {
	Kind      string  `json:"kind"`
	Name      string  `json:"name"`
	Path      string  `json:"path"`
	MediaType *string `json:"media_type,omitempty"`
	SizeBytes int64   `json:"size_bytes"`
}

// InboundMessage is the normalized inbound payload received from an external connector.
type InboundMessage struct {
	ConnectorID string              `json:"connector_id"`
	PeerID      string              `json:"peer_id"`
	PeerKind    PeerKind            `json:"peer_kind"`
	MessageID   string              `json:"message_id"`
	Text        string              `json:"text"`
	ReplyToID   *string             `json:"reply_to_id,omitempty"`
	Attachments []InboundAttachment `json:"attachments,omitempty"`
	ReceivedAt  string              `json:"received_at"`
	Metadata    map[string]string   `json:"metadata,omitempty"`
}

// InboundDispatchResult summarizes how an InboundSink handled an inbound message.
type InboundDispatchResult struct {
	Action      string  `json:"action"`
	ConnectorID string  `json:"connector_id"`
	PeerID      string  `json:"peer_id"`
	BotID       *string `json:"bot_id,omitempty"`
	SessionID   *string `json:"session_id,omitempty"`
	RunID       *string `json:"run_id,omitempty"`
	Detail      *string `json:"detail,omitempty"`
}

// InboundSink receives validated inbound messages from running adapters.
type InboundSink interface {
	HandleInbound(ctx context.Context, msg InboundMessage) (InboundDispatchResult, error)
}

// OutboundPayload carries a single outbound message chunk to deliver.
type OutboundPayload struct {
	Text      string            `json:"text"`
	Kind      OutboxKind        `json:"kind"`
	ReplyTo   *string           `json:"reply_to,omitempty"`
	IdemKey   string            `json:"idem_key"`
	PartIndex int               `json:"part_index"`
	PartTotal int               `json:"part_total"`
	Metadata  map[string]string `json:"metadata,omitempty"`
}

// DeliveryReceipt records a successful outbound delivery acknowledgement.
type DeliveryReceipt struct {
	ExternalMessageID *string           `json:"external_message_id,omitempty"`
	DeliveredAt       string            `json:"delivered_at"`
	Metadata          map[string]string `json:"metadata,omitempty"`
}

// AdapterHealth captures the live health state of a connector adapter.
type AdapterHealth struct {
	State     ConnectionState `json:"state"`
	Ready     bool            `json:"ready"`
	Detail    *string         `json:"detail,omitempty"`
	LastError *string         `json:"last_error,omitempty"`
	CheckedAt string          `json:"checked_at"`
}

// AdapterProbeResult captures the outcome of a non-destructive connectivity probe.
type AdapterProbeResult struct {
	OK           bool     `json:"ok"`
	Kind         string   `json:"kind"`
	LatencyMS    int64    `json:"latency_ms"`
	Detail       *string  `json:"detail,omitempty"`
	Error        *string  `json:"error,omitempty"`
	Capabilities []string `json:"capabilities"`
}

// View is the sanitized control-plane view of a connector. It never exposes
// plaintext secrets, only secret presence and source metadata.
type View struct {
	ID               string          `json:"id"`
	Kind             string          `json:"kind"`
	Name             string          `json:"name"`
	Mark             string          `json:"mark"`
	Enabled          bool            `json:"enabled"`
	TransportMode    *TransportMode  `json:"transport_mode"`
	Endpoint         *string         `json:"endpoint"`
	AppID            *string         `json:"app_id"`
	HasSecret        bool            `json:"has_secret"`
	SecretSource     SecretSource    `json:"secret_source"`
	HasEncryptKey    bool            `json:"has_encrypt_key"`
	EncryptKeySource SecretSource    `json:"encrypt_key_source"`
	Config           json.RawMessage `json:"config"`
	DefaultBotID     *string         `json:"default_bot_id"`
	ConnectionState  ConnectionState `json:"connection_state"`
	LastError        *string         `json:"last_error"`
	LastConnectedAt  *string         `json:"last_connected_at"`
	WhitelistCount   int             `json:"whitelist_count"`
	AllowedBotIDs    []string        `json:"allowed_bot_ids"`
	Revision         int64           `json:"revision"`
	CreatedAt        string          `json:"created_at"`
	UpdatedAt        string          `json:"updated_at"`
}

// ListResult holds a cursor-paginated slice of sanitized connector views.
type ListResult struct {
	Items      []View  `json:"items"`
	NextCursor *string `json:"next_cursor"`
	HasMore    bool    `json:"has_more"`
}

// ListFilter narrows connector listings by kind, enabled state, and cursor.
type ListFilter struct {
	Kind        *string
	EnabledOnly bool
	Cursor      string
	Limit       int
}

// WhitelistMemberView is the public view of a whitelisted external peer.
type WhitelistMemberView struct {
	ConnectorID string   `json:"connector_id"`
	PeerID      string   `json:"peer_id"`
	PeerKind    PeerKind `json:"peer_kind"`
	DisplayName string   `json:"display_name"`
	Note        string   `json:"note"`
	CreatedAt   string   `json:"created_at"`
}

// BotACLEntryView represents an authorized (connector_id, bot_id) binding.
type BotACLEntryView struct {
	ConnectorID string `json:"connector_id"`
	BotID       string `json:"bot_id"`
}

// CreateInput holds validated parameters for creating a connector.
type CreateInput struct {
	Kind          string
	Name          string
	Mark          string
	Enabled       bool
	TransportMode *TransportMode
	Endpoint      *string
	AppID         *string
	SecretRef     *string
	AppSecret     *string
	EncryptKeyRef *string
	EncryptKey    *string
	Config        json.RawMessage
	DefaultBotID  *string
	AutoStart     bool
}

// UpdateInput holds validated PATCH parameters with explicit presence flags so
// omitted fields remain untouched while explicit JSON null clears columns to SQL NULL.
type UpdateInput struct {
	ExpectedRevision int64

	HasName bool
	Name    *string

	HasMark bool
	Mark    *string

	HasEnabled bool
	Enabled    *bool

	HasTransportMode bool
	TransportMode    *TransportMode

	HasEndpoint bool
	Endpoint    *string

	HasAppID bool
	AppID    *string

	SecretRef   *string
	AppSecret   *string
	ClearSecret bool

	EncryptKeyRef   *string
	EncryptKey      *string
	ClearEncryptKey bool

	HasConfig bool
	Config    json.RawMessage

	HasDefaultBotID bool
	DefaultBotID    *string
}

// WhitelistMemberInput holds validated parameters for upserting a peer whitelist entry.
type WhitelistMemberInput struct {
	PeerID      string
	PeerKind    PeerKind
	DisplayName string
	Note        string
}

// RuntimeContext provides unidirectional callbacks injected into an Adapter on Connect.
type RuntimeContext struct {
	ConnectorID   string
	Config        RuntimeConfig
	Secrets       SecretStore
	Redactor      SecretRedactor
	OnInbound     func(ctx context.Context, msg InboundMessage) error
	OnStateChange func(ctx context.Context, state ConnectionState, lastError *string) error
	IsPeerAllowed func(ctx context.Context, peerID string) (bool, error)
	IsBotAllowed  func(ctx context.Context, botID string) (bool, error)
}

// Adapter is the pluggable external connector runtime contract.
type Adapter interface {
	Kind() string
	ChunkLimit() int
	DedupeWindow() time.Duration
	Connect(ctx context.Context, rt RuntimeContext) error
	Disconnect(ctx context.Context) error
	Health(ctx context.Context) AdapterHealth
	Send(ctx context.Context, peerID string, payload OutboundPayload) (DeliveryReceipt, error)
	Probe(ctx context.Context) AdapterProbeResult
}

// AdapterFactory instantiates an Adapter for a specific connector kind.
type AdapterFactory interface {
	Kind() string
	Create(cfg RuntimeConfig, secrets SecretStore) (Adapter, error)
}
