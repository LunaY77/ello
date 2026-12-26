// Package core implements the channel-agnostic connector control plane:
// adapter contracts and registry, AES-256-GCM secret vaulting, CRUD and
// lifecycle management, peer whitelists, Bot ACL and compliance governance,
// and reliable chunked outbox delivery.
//
// Channel implementations (connector/feishu and connector/github) depend only
// on package core and never on each other, keeping the dependency graph acyclic.
package core

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"gorm.io/gen/field"

	"github.com/LunaY77/ello/server/pkg/errno"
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
	OutboxKindAutomation  OutboxKind = "automation"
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

// DeliveryOutcome classifies an adapter outbound failure for retry decisions.
type DeliveryOutcome string

// Supported outbound delivery failure outcomes.
const (
	DeliveryOutcomeRejected DeliveryOutcome = "rejected"
	DeliveryOutcomeUnknown  DeliveryOutcome = "unknown"
)

// DeliveryError carries structured retry semantics for outbound send failures.
type DeliveryError struct {
	Outcome   DeliveryOutcome
	Retryable bool
	ErrorCode string
	Message   string
	Cause     error
}

// Error implements error.
func (e *DeliveryError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("[%s] %s: %v", e.ErrorCode, e.Message, e.Cause)
	}
	return fmt.Sprintf("[%s] %s", e.ErrorCode, e.Message)
}

// Unwrap exposes the underlying cause error.
func (e *DeliveryError) Unwrap() error { return e.Cause }

// ToErrNo converts a DeliveryError into a canonical structured *errno.Error.
func (e *DeliveryError) ToErrNo() *errno.Error {
	spec := errno.UpstreamError
	switch e.ErrorCode {
	case errno.ConnectorAuthError.Code, "GITHUB_AUTH_ERROR", "FEISHU_CREDENTIALS_MISSING":
		spec = errno.ConnectorAuthError
	case errno.InternalError.Code, "OUTBOX_CORRUPT_PAYLOAD":
		spec = errno.InternalError
	case errno.ServiceUnavailable.Code, "CONNECTOR_OFFLINE", "GITHUB_SERVICE_UNAVAILABLE", "FEISHU_NOT_CONNECTED":
		spec = errno.ServiceUnavailable
	}
	out := spec.WithMessage(e.Message).
		WithCause(e.Cause).
		WithDiagnosis(errno.CategoryUpstream, errno.StageConnectorIO, e.ErrorCode)
	if e.ErrorCode != "" {
		out = out.WithDetails(map[string]string{
			"upstream":   "connector",
			"outcome":    string(e.Outcome),
			"error_code": e.ErrorCode,
		})
	}
	return out
}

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

// AdapterRegistry maps connector kinds to pluggable AdapterFactory instances.
type AdapterRegistry struct {
	mu        sync.RWMutex
	factories map[string]AdapterFactory
}

// NewAdapterRegistry constructs an empty AdapterRegistry.
func NewAdapterRegistry() *AdapterRegistry {
	return &AdapterRegistry{factories: make(map[string]AdapterFactory)}
}

// Register binds factory to its normalized kind. When replace is false,
// registering an already-present kind returns an error.
func (r *AdapterRegistry) Register(factory AdapterFactory, replace bool) error {
	if factory == nil {
		return errno.ValidationError.WithMessage("Adapter factory must not be nil.")
	}
	kind := strings.ToLower(strings.TrimSpace(factory.Kind()))
	if kind == "" {
		return errno.ValidationError.WithMessage("Adapter factory kind must not be empty.")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.factories[kind]; exists && !replace {
		return errno.Conflict.WithMessage(fmt.Sprintf("Connector adapter kind %q is already registered.", kind))
	}
	r.factories[kind] = factory
	return nil
}

// Unregister removes the factory for kind and reports whether it existed.
func (r *AdapterRegistry) Unregister(kind string) bool {
	norm := strings.ToLower(strings.TrimSpace(kind))
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.factories[norm]; !exists {
		return false
	}
	delete(r.factories, norm)
	return true
}

// Has reports whether an adapter factory is registered for kind.
func (r *AdapterRegistry) Has(kind string) bool {
	norm := strings.ToLower(strings.TrimSpace(kind))
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.factories[norm]
	return ok
}

// Kinds returns a sorted snapshot of registered adapter kinds.
func (r *AdapterRegistry) Kinds() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.factories))
	for k := range r.factories {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Get returns the factory registered for kind or errno.ValidationError.
func (r *AdapterRegistry) Get(kind string) (AdapterFactory, error) {
	norm := strings.ToLower(strings.TrimSpace(kind))
	r.mu.RLock()
	factory, ok := r.factories[norm]
	r.mu.RUnlock()
	if !ok {
		return nil, errno.ValidationError.
			WithMessage(fmt.Sprintf("Connector adapter %q is not registered.", kind)).
			WithDetails(map[string]string{"kind": kind})
	}
	return factory, nil
}

// Create builds a new Adapter instance for cfg.Kind.
func (r *AdapterRegistry) Create(cfg RuntimeConfig, secrets SecretStore) (Adapter, error) {
	factory, err := r.Get(cfg.Kind)
	if err != nil {
		return nil, err
	}
	return factory.Create(cfg, secrets)
}

// --- Shared utility helpers exported for channel sub-packages ---

// ExtractEncryptKeyRef reads the internal encrypt_key_ref handle from configJSON.
func ExtractEncryptKeyRef(configJSON string) *string {
	m, err := parseConfigMap(json.RawMessage(configJSON))
	if err != nil {
		return nil
	}
	raw, ok := m[EncryptKeyRefField]
	if !ok {
		return nil
	}
	var ref string
	if err := json.Unmarshal(raw, &ref); err != nil || ref == "" {
		return nil
	}
	return &ref
}

// CleanOptionalStr trims s and returns nil when s is nil or whitespace-only.
func CleanOptionalStr(s *string) *string {
	if s == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*s)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

// ScrubWithExtra redacts text using redactor along with any extra secret literals.
func ScrubWithExtra(redactor SecretRedactor, text string, extra ...string) string {
	if redactor == nil {
		return text
	}
	return redactor.RedactText(text, extra...)
}

// DerefString safely dereferences p, returning "" when nil.
func DerefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// NullableStringAssign builds a GORM Gen assignment that writes SQL NULL when val is nil.
func NullableStringAssign(col field.String, val *string) field.AssignExpr {
	if val == nil {
		return col.Null()
	}
	return col.Value(*val)
}

// BoolToInt64 converts a boolean to SQLite integer representation (1 or 0).
func BoolToInt64(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
